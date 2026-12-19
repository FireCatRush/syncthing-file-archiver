// Package transfer coordinates archive commits and per-file confirmations.
// Syncthing owns the data path. A channel contains no second payload on a client.
package transfer

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"syncthing-file-archiver/internal/localfile"
)

type Event struct {
	Time   time.Time `json:"time"`
	Stage  string    `json:"stage"`
	ID     string    `json:"id,omitempty"`
	File   string    `json:"file,omitempty"`
	Bytes  int64     `json:"bytes,omitempty"`
	Detail string    `json:"detail,omitempty"`
}

// Request is metadata only. File is relative to the Syncthing data folder.
// Keying by path keeps exactly one current request per path. Nonce binds each
// new delivery to one ACK, even if the path and bytes are reused.
type Request struct {
	Version int    `json:"version"`
	File    string `json:"file"`
	Size    int64  `json:"size"`
	SHA256  string `json:"sha256"`
	Stamp   string `json:"stamp"`
	Nonce   string `json:"nonce"`
	Epoch   string `json:"epoch,omitempty"`
}
type Channel struct {
	Requests, Receipts string
	notify             func(Event)
	lastError          string
	lastAt             time.Time
}

func NewChannel(dir string, notify func(Event)) (*Channel, error) {
	q := &Channel{Requests: filepath.Join(dir, "requests"), Receipts: filepath.Join(dir, "receipts"), notify: notify}
	for _, p := range []string{q.Requests, q.Receipts} {
		if err := os.MkdirAll(p, 0700); err != nil {
			return nil, err
		}
		st, err := os.Lstat(p)
		if err != nil {
			return nil, err
		}
		if !st.IsDir() {
			return nil, fmt.Errorf("工作目录不可用 %s", p)
		}
	}
	return q, nil
}
func (q *Channel) emit(stage, id, name string, size int64, detail string) {
	if q.notify != nil {
		q.notify(Event{Time: time.Now(), Stage: stage, ID: id, File: name, Bytes: size, Detail: detail})
	}
}
func (q *Channel) retry(name string, err error) {
	msg := err.Error()
	if msg == q.lastError && time.Since(q.lastAt) < time.Minute {
		return
	}
	q.lastError = msg
	q.lastAt = time.Now()
	q.emit("RETRY", "", name, 0, msg)
}

// Stop between chunks, including when the last read and cancellation race.
// A reusable buffer avoids allocating a copy buffer for every file.
type copyBuffer [64 << 10]byte

var copyBuffers = sync.Pool{New: func() any { return new(copyBuffer) }}

type transferReader struct {
	ctx context.Context
	r   io.Reader
}

func (r transferReader) Read(p []byte) (int, error) {
	if r.ctx != nil && r.ctx.Err() != nil {
		return 0, r.ctx.Err()
	}
	return r.r.Read(p)
}

func copyData(ctx context.Context, dst io.Writer, src io.Reader) (int64, error) {
	buf := copyBuffers.Get().(*copyBuffer)
	defer copyBuffers.Put(buf)
	n, err := io.CopyBuffer(dst, transferReader{ctx, src}, buf[:])
	if err == nil && ctx != nil {
		err = ctx.Err()
	}
	return n, err
}

func digest(ctx context.Context, r io.Reader) (string, error) {
	h := sha256.New()
	_, err := copyData(ctx, h, r)
	return hex.EncodeToString(h.Sum(nil)), err
}
func Hash(s string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(s))) }

var hex64 = regexp.MustCompile(`^[0-9a-f]{64}$`)
var nonceRE = regexp.MustCompile(`^[0-9a-f]{32}$`)

func Token() string {
	var token [16]byte
	rand.Read(token[:])
	return hex.EncodeToString(token[:])
}
func requestKey(name string) string              { return Hash(name) }
func (q *Channel) requestPath(key string) string { return filepath.Join(q.Requests, key+".json") }
func (q *Channel) receiptPath(key string) string { return filepath.Join(q.Receipts, key+".ok") }

func readSmall(path string, limit int64) ([]byte, error) {
	st, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() || st.Size() > limit {
		return nil, errors.New("元数据类型或大小无效")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(b)) > limit {
		return nil, errors.New("元数据过大")
	}
	return b, nil
}
func (q *Channel) readRequest(key string) (Request, string, error) {
	var h Request
	if !hex64.MatchString(key) {
		return h, "", errors.New("投递文件名不合法")
	}
	b, err := readSmall(q.requestPath(key), 65536)
	if err != nil {
		return h, "", err
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if dec.Decode(&h) != nil || dec.Decode(new(any)) != io.EOF || h.Version != 1 || h.Size < 0 || h.Size >= 1<<62 || requestKey(h.File) != key ||
		!hex64.MatchString(h.SHA256) || !hex64.MatchString(h.Stamp) || !nonceRE.MatchString(h.Nonce) ||
		h.Epoch != "" && !hex64.MatchString(h.Epoch) {
		return h, "", errors.New("投递记录格式无效")
	}
	if _, err = checkName(h.File); err != nil {
		return h, "", err
	}
	return h, Hash(string(b)), nil
}
func (q *Channel) writeRequest(h Request) (string, error) {
	b, err := json.Marshal(h)
	if err != nil {
		return "", err
	}
	if err = localfile.Write(q.requestPath(requestKey(h.File)), b); err != nil {
		return "", err
	}
	return Hash(string(b)), nil
}
func (q *Channel) confirmed(key, id string) bool {
	if !hex64.MatchString(id) || !hex64.MatchString(key) {
		return false
	}
	b, err := readSmall(q.receiptPath(key), 65)
	return err == nil && string(b) == id+"\n"
}
func keys(dir, ext string) ([]string, error) {
	ls, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, d := range ls {
		key, ok := strings.CutSuffix(d.Name(), ext)
		if ok && hex64.MatchString(key) && d.Type().IsRegular() {
			out = append(out, key)
		}
	}
	return out, nil
}

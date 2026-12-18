package main

import (
	"bufio"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

type Header struct {
	Path     string
	Size     int64
	Delivery string `json:",omitempty"`
}

var packetRE = regexp.MustCompile("^[0-9a-f]{64}\\.pkt$")

func atomicWrite(path string, data []byte) error {
	f, e := os.CreateTemp(filepath.Dir(path), ".writing-*")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	if _, e = f.Write(data); e == nil {
		e = f.Sync()
	}
	ec := f.Close()
	if e != nil {
		return e
	}
	if ec != nil {
		return ec
	}
	return os.Rename(f.Name(), path)
}
func pathKey(name string) string      { return fmt.Sprintf("%x", sha256.Sum256([]byte(name))) }
func packet(id string) string         { return filepath.Join("state", "spool", id+".pkt") }
func receipt(id string) string        { return filepath.Join("state", "receipts", id+".ok") }
func cleanupReceipt(id string) string { return filepath.Join("state", "receipts", id+".done") }
func confirmed(id string) bool        { return receiptMatches(receipt(id), id) }
func cleanupConfirmed(id string) bool { return receiptMatches(cleanupReceipt(id), id) }
func receiptMatches(path, id string) bool {
	if len(id) != 64 {
		return false
	}
	st, e := os.Lstat(path)
	if e != nil || !st.Mode().IsRegular() || st.Size() != 65 {
		return false
	}
	f, e := os.Open(path)
	if e != nil {
		return false
	}
	defer f.Close()
	b, e := io.ReadAll(io.LimitReader(f, 70))
	return e == nil && string(b) == id+"\n"
}
func checkName(name string) (string, error) {
	if name == "." || !fs.ValidPath(name) || len(name) > 8000 || strings.ContainsAny(name, "\\:*?\"<>|") || !utf8.ValidString(name) {
		return "", fmt.Errorf("不兼容的相对路径 %q", name)
	}
	for _, s := range strings.Split(name, "/") {
		if strings.HasSuffix(s, ".") || strings.HasSuffix(s, " ") || len([]rune(s)) > 250 {
			return "", fmt.Errorf("不兼容的路径段 %q", s)
		}
		for _, r := range s {
			if r < 32 {
				return "", errors.New("文件名含控制字符")
			}
		}
	}
	return filepath.Localize(name)
}

type Scanner struct {
	cleanup bool
	root    *os.Root
	last    map[string]string
	staged  map[string]string
}

func newScanner(source string, cleanup bool) *Scanner {
	if windows {
		return nil
	}
	r, e := os.OpenRoot(source)
	fail(e)
	return &Scanner{root: r, cleanup: cleanup, last: map[string]string{}, staged: map[string]string{}}
}
func (s *Scanner) tick() {
	// Process each receipt independently, including those that arrived during a restart.
	ls, e := os.ReadDir("state/spool")
	if e != nil {
		log.Print(e)
		return
	}
	for _, entry := range ls {
		if !packetRE.MatchString(entry.Name()) || !entry.Type().IsRegular() {
			continue
		}
		id := entry.Name()[:64]
		if cleanupConfirmed(id) || confirmed(id) {
			if e = s.complete(id); e != nil {
				log.Printf("RETRY %s %v", id, e)
			}
		}
	}
	next := map[string]string{}
	e = fs.WalkDir(s.root.FS(), ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil {
			log.Print(err)
			return nil
		}
		if d.IsDir() {
			if strings.HasPrefix(d.Name(), holdPrefix) {
				log.Printf("HOLD %q 请核对上次清理留下的文件，未自动删除", name)
				return fs.SkipDir
			}
			if d.Name() == ".stfolder" || d.Name() == ".stversions" {
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || strings.HasPrefix(d.Name(), ".syncthing.") || strings.HasSuffix(d.Name(), ".part") || strings.HasSuffix(d.Name(), ".tmp") {
			return nil
		}
		st, e := d.Info()
		if e != nil {
			log.Print(e)
			return nil
		}
		if !st.Mode().IsRegular() {
			return nil
		}
		mark := stamp(st)
		next[name] = mark
		if s.last[name] != mark || s.staged[name] == mark || time.Since(st.ModTime()) < 4*time.Second {
			return nil
		}
		if e = s.stage(name, mark); e != nil {
			log.Printf("RETRY %q: %v", name, e)
		} else {
			s.staged[name] = mark
		}
		return nil
	})
	if e != nil {
		log.Print(e)
	}
	for n := range s.staged {
		if _, ok := next[n]; !ok {
			delete(s.staged, n)
		}
	}
	s.last = next
}
func (s *Scanner) stage(name, mark string) error {
	local, e := checkName(name)
	if e != nil {
		return e
	}
	index := filepath.Join("state", "sent", pathKey(name))
	if b, e := os.ReadFile(index); e == nil {
		fields := strings.Split(string(b), "\n")
		if len(fields) == 2 && fields[0] == mark && packetRE.MatchString(fields[1]+".pkt") {
			if _, e = os.Stat(packet(fields[1])); e == nil || confirmed(fields[1]) || cleanupConfirmed(fields[1]) {
				return nil
			}
		}
	}
	src, e := s.root.Open(local)
	if e != nil {
		return e
	}
	defer src.Close()
	before, e := src.Stat()
	if e != nil {
		return e
	}
	if !before.Mode().IsRegular() || stamp(before) != mark {
		return errors.New("文件正在改变")
	}
	head := Header{Path: name, Size: before.Size()}
	if s.cleanup {
		var nonce [16]byte
		if _, e = rand.Read(nonce[:]); e != nil {
			return e
		}
		head.Delivery = fmt.Sprintf("%x", nonce)
	}
	h, e := json.Marshal(head)
	if e != nil {
		return e
	}
	if s.cleanup {
		if e = roomForPacket(before.Size()); e != nil {
			return e
		}
	}
	tmp, e := os.CreateTemp("state/work", "pending-")
	if e != nil {
		return e
	}
	defer os.Remove(tmp.Name())
	defer tmp.Close()
	hash := sha256.New()
	out := io.MultiWriter(tmp, hash)
	if _, e = out.Write(append(h, '\n')); e != nil {
		return e
	}
	n, e := io.Copy(out, src)
	if e != nil {
		return e
	}
	after, e := s.root.Lstat(local)
	if e != nil {
		return e
	}
	if n != before.Size() || stamp(after) != mark {
		return errors.New("读取期间文件发生变化")
	}
	if e = tmp.Sync(); e != nil {
		return e
	}
	if e = tmp.Close(); e != nil {
		return e
	}
	id := fmt.Sprintf("%x", hash.Sum(nil))
	if s.cleanup || !confirmed(id) {
		if e = os.Rename(tmp.Name(), packet(id)); e != nil {
			return e
		}
		log.Printf("QUEUED %s %d bytes %q", id, n, name)
	}
	return atomicWrite(index, []byte(mark+"\n"+id))
}
func receive() {
	ls, e := os.ReadDir("state/spool")
	if e != nil {
		log.Print(e)
		return
	}
	archive, e := os.OpenRoot("Archive")
	if e != nil {
		log.Print(e)
		return
	}
	defer archive.Close()
	pruneReceipts()
	for _, d := range ls {
		if !packetRE.MatchString(d.Name()) || !d.Type().IsRegular() {
			continue
		}
		id := d.Name()[:64]
		if confirmed(id) || cleanupConfirmed(id) {
			continue
		}
		if e = archiveOne(archive, id); e != nil {
			log.Printf("RETRY %s %v", id, e)
		}
	}
}
func auditFile(root *os.Root, relative, expected string) (bool, error) {
	st, e := root.Lstat(relative)
	if e != nil {
		return false, e
	}
	if !st.Mode().IsRegular() {
		return false, errors.New("归档目标不是普通文件")
	}
	f, e := root.Open(relative)
	if e != nil {
		return false, e
	}
	defer f.Close()
	hash, e := digest(f)
	return hash == expected, e
}
func archiveOne(root *os.Root, id string) error {
	src, e := os.Open(packet(id))
	if e != nil {
		return e
	}
	defer src.Close()
	buf := bufio.NewReaderSize(src, 65536)
	data, e := buf.ReadSlice('\n')
	if e != nil {
		return e
	}
	var header Header
	if e = json.Unmarshal(data, &header); e != nil {
		return e
	}
	local, e := checkName(header.Path)
	if e != nil {
		return e
	}
	info, e := src.Stat()
	if e != nil {
		return e
	}
	if header.Size < 0 || info.Size()-int64(len(data)) != header.Size {
		return errors.New("长度不符")
	}
	hash := sha256.New()
	hash.Write(data)
	body := sha256.New()
	var nonce [16]byte
	if _, e = rand.Read(nonce[:]); e != nil {
		return e
	}
	pending := fmt.Sprintf(".partial-%x", nonce)
	f, e := root.OpenFile(pending, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	if e != nil {
		return e
	}
	defer root.Remove(pending)
	defer f.Close()
	n, e := io.Copy(io.MultiWriter(f, hash, body), buf)
	if e != nil {
		return e
	}
	if n != header.Size || fmt.Sprintf("%x", hash.Sum(nil)) != id {
		return errors.New("SHA-256 校验失败，不发回执")
	}
	if e = f.Sync(); e != nil {
		return e
	}
	if e = f.Close(); e != nil {
		return e
	}
	if e = root.MkdirAll(filepath.Dir(local), 0700); e != nil {
		return e
	}
	expected := fmt.Sprintf("%x", body.Sum(nil))
	ext := filepath.Ext(local)
	choices := []string{local, strings.TrimSuffix(local, ext) + "__" + expected[:16] + ext}
	// NTFS hard links publish an already flushed file without replacing a name.
	for _, dest := range choices {
		e = root.Link(pending, dest)
		if e != nil && !errors.Is(e, os.ErrExist) {
			return e
		}
		ok, err := auditFile(root, dest, expected)
		if err != nil {
			return err
		}
		if !ok {
			continue
		}
		path := receipt(id)
		if header.Delivery != "" {
			path = cleanupReceipt(id)
		}
		if err = atomicWrite(path, []byte(id+"\n")); err != nil {
			return err
		}
		log.Printf("ARCHIVED %s bytes=%d sha256=%s file=%q", id, n, expected, dest)
		return nil
	}
	return errors.New("目标同名冲突，保留队列")
}

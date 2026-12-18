package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

const holdPrefix = ".monitorpilot-hold-"

var deliveryRE = regexp.MustCompile("^[a-f0-9]{32}$")
var doneRE = regexp.MustCompile("^[a-f0-9]{64}\\.done$")

// Fail closed. In particular a duplicate key cannot silently enable deletion.
func deleteSetting(path string) (bool, error) {
	b, e := os.ReadFile(path)
	if errors.Is(e, os.ErrNotExist) {
		return false, nil
	}
	if e != nil {
		return false, e
	}
	b = bytes.TrimPrefix(b, []byte{0xef, 0xbb, 0xbf})
	dec := json.NewDecoder(bytes.NewReader(b))
	invalid := errors.New("config.json 无效，请只填写布尔开关 delete_after_upload，未启动传输")
	if t, e := dec.Token(); e != nil || t != json.Delim('{') {
		return false, invalid
	}
	if k, e := dec.Token(); e != nil || k != "delete_after_upload" {
		return false, invalid
	}
	v, e := dec.Token()
	enabled, ok := v.(bool)
	if e != nil || !ok {
		return false, invalid
	}
	if t, e := dec.Token(); e != nil || t != json.Delim('}') {
		return false, invalid
	}
	if _, e = dec.Token(); e != io.EOF {
		return false, invalid
	}
	return enabled, nil
}

func (s *Scanner) complete(id string) error {
	if !packetRE.MatchString(id + ".pkt") {
		return errors.New("投递编号无效")
	}
	auto := cleanupConfirmed(id)
	if !auto && !confirmed(id) {
		return nil
	}
	// A legacy or non-deleting delivery can never authorize a source deletion.
	if s.cleanup && auto {
		if err := s.removeConfirmedSource(id); err != nil {
			return err
		}
	} else {
		log.Printf("KEEP %s 仅释放队列副本", id)
	}
	if err := os.Remove(packet(id)); err != nil {
		return err
	}
	log.Printf("ACK %s 接收端已确认，已释放队列副本", id)
	return nil
}
func (s *Scanner) removeConfirmedSource(id string) error {
	f, e := os.Open(packet(id))
	if e != nil {
		return e
	}
	line, e := bufio.NewReaderSize(f, 65536).ReadSlice('\n')
	f.Close()
	if e != nil || len(line) > 65536 {
		return errors.New("队列头读取失败")
	}
	var h Header
	if e = json.Unmarshal(line, &h); e != nil {
		return e
	}
	if !deliveryRE.MatchString(h.Delivery) {
		return errors.New("缺少本次投递标识")
	}
	local, e := checkName(h.Path)
	if e != nil {
		return e
	}
	index := filepath.Join("state", "sent", pathKey(h.Path))
	b, e := os.ReadFile(index)
	if e != nil && !errors.Is(e, os.ErrNotExist) {
		return e
	}
	mark, seq, ok := strings.Cut(string(b), "\n")
	if !ok || seq != id || mark == "" {
		log.Printf("KEEP %s %q 文件已重新入队或原投递记录不存在", id, h.Path)
		return nil
	}
	removed, reason, e := removeExact(s.root, local, mark, line, id)
	if e != nil {
		return fmt.Errorf("%q 未完成清理，保留队列：%w", h.Path, e)
	}
	if removed {
		log.Printf("DELETED %s %q 已确认并删除原件", id, h.Path)
	} else {
		log.Printf("KEEP %s %q %s", id, h.Path, reason)
	}
	// Release the tiny per-source record as well. A newly staged version has its own id.
	if now, err := os.ReadFile(index); err == nil && bytes.Equal(now, b) {
		if err = os.Remove(index); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

// The receiver sees the packet disappear only after its receipt has arrived
// at the sender. Prune only the new single-use receipts, never legacy ones.
func pruneReceipts() {
	ls, e := os.ReadDir("state/receipts")
	if e != nil {
		log.Print(e)
		return
	}
	for _, d := range ls {
		if !doneRE.MatchString(d.Name()) || !d.Type().IsRegular() {
			continue
		}
		id := d.Name()[:64]
		if _, err := os.Lstat(packet(id)); errors.Is(err, os.ErrNotExist) {
			if err = os.Remove(cleanupReceipt(id)); err != nil {
				log.Print(err)
			}
		}
	}
}

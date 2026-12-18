package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestArchive(t *testing.T) {
	t.Chdir(t.TempDir())
	for _, path := range []string{"state/spool", "state/receipts", "Archive"} {
		if e := os.MkdirAll(path, 0700); e != nil {
			t.Fatal(e)
		}
	}
	a, e := os.OpenRoot("Archive")
	if e != nil {
		t.Fatal(e)
	}
	defer a.Close()
	save := func(name, payload string, bad bool) string {
		h, e := json.Marshal(Header{Path: name, Size: int64(len(payload))})
		if e != nil {
			t.Fatal(e)
		}
		b := append(append(h, '\n'), payload...)
		id := fmt.Sprintf("%x", sha256.Sum256(b))
		if bad {
			b[len(b)-1] ^= 0x40
		}
		if e = os.WriteFile(packet(id), b, 0600); e != nil {
			t.Fatal(e)
		}
		return id
	}
	for _, name := range []string{"../escape", "/escape", "c:/escape", "a\\b", "sub/../escape", "a:b", "x/./b", "a//b", "x.", "\t"} {
		t.Run("block "+name, func(t *testing.T) {
			id := save(name, "block", false)
			if archiveOne(a, id) == nil || confirmed(id) {
				t.Fatal("path accepted")
			}
		})
	}
	t.Run("corruption", func(t *testing.T) {
		id := save("bad.txt", "content", true)
		if archiveOne(a, id) == nil || confirmed(id) {
			t.Fatal("corrupt content acknowledged")
		}
		if _, e := os.Stat("Archive/bad.txt"); !os.IsNotExist(e) {
			t.Fatal("corrupt file published")
		}
	})
	t.Run("receipt only after commit", func(t *testing.T) {
		id := save("sub/a.txt", "original", false)
		if e := archiveOne(a, id); e != nil || !confirmed(id) {
			t.Fatalf("archive %v", e)
		}
		if e := archiveOne(a, id); e != nil {
			t.Fatal(e)
		}
		id = save("sub/a.txt", "changed", false)
		if e := archiveOne(a, id); e != nil || !confirmed(id) {
			t.Fatalf("version %v", e)
		}
		b, e := os.ReadFile("Archive/sub/a.txt")
		if e != nil || !bytes.Equal(b, []byte("original")) {
			t.Fatal("original lost")
		}
		v, _ := filepath.Glob("Archive/sub/a__*.txt")
		if len(v) != 1 {
			t.Fatal("unexpected versions")
		}
		d, e := os.ReadFile(v[0])
		if e != nil || string(d) != "changed" {
			t.Fatal("new version not saved")
		}
	})
	t.Run("receipts require the exact id", func(t *testing.T) {
		id := strings.Repeat("c", 64)
		e := os.WriteFile(receipt(id), []byte(strings.Repeat("d", 64)+"\n"), 0600)
		if e != nil || confirmed(id) {
			t.Fatal("wrong receipt accepted")
		}
	})
}
func TestModes(t *testing.T) {
	a := strings.Repeat("A", 63)
	d := config(a, Settings{Peer: a, Mode: "direct", Listen: "127.0.0.1:24876", Target: "127.0.0.1:24877"})
	for _, s := range []string{"<globalAnnounceEnabled>false", "<natEnabled>false", "<localAnnounceEnabled>false", "<relaysEnabled>false", "<gui enabled=\"false\"", "tcp://127.0.0.1:24876", "tcp://127.0.0.1:24877"} {
		if !strings.Contains(d, s) {
			t.Fatal("missing", s)
		}
	}
}

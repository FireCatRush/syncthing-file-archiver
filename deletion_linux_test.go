package main

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func must(t *testing.T, e error) {
	t.Helper()
	if e != nil {
		t.Fatal(e)
	}
}
func initTest(t *testing.T, mode bool) *Scanner {
	t.Helper()
	t.Chdir(t.TempDir())
	for _, d := range []string{"source", "Archive", "state/sent", "state/spool", "state/work", "state/receipts"} {
		must(t, os.MkdirAll(d, 0700))
	}
	s := newScanner("source", mode)
	t.Cleanup(func() { s.root.Close() })
	return s
}
func issue(t *testing.T, s *Scanner, name, body string) string {
	t.Helper()
	must(t, s.root.WriteFile(name, []byte(body), 0600))
	st, e := s.root.Lstat(name)
	must(t, e)
	must(t, s.stage(name, stamp(st)))
	b, e := os.ReadFile(filepath.Join("state", "sent", pathKey(name)))
	must(t, e)
	return strings.Split(string(b), "\n")[1]
}
func commit(t *testing.T, id string) {
	t.Helper()
	a, e := os.OpenRoot("Archive")
	must(t, e)
	defer a.Close()
	must(t, archiveOne(a, id))
}
func contents(t *testing.T, path, expected string) {
	t.Helper()
	b, e := os.ReadFile(path)
	must(t, e)
	if string(b) != expected {
		t.Fatalf("unexpected contents %q", b)
	}
}
func absent(t *testing.T, path string) {
	t.Helper()
	if _, e := os.Lstat(path); !errors.Is(e, os.ErrNotExist) {
		t.Fatalf("still present %s %v", path, e)
	}
}
func TestAutoCleanup(t *testing.T) {
	t.Run("no ack, wrong ack, then exact ack", func(t *testing.T) {
		s := initTest(t, true)
		id := issue(t, s, "a.txt", "example")
		must(t, s.complete(id))
		contents(t, "source/a.txt", "example")
		must(t, os.WriteFile(cleanupReceipt(id), []byte(strings.Repeat("0", 64)+"\n"), 0600))
		must(t, s.complete(id))
		contents(t, "source/a.txt", "example")
		commit(t, id)
		must(t, s.complete(id))
		absent(t, "source/a.txt")
		absent(t, packet(id))
		contents(t, "Archive/a.txt", "example")
		latest := issue(t, s, "a.txt", "example")
		if latest == id {
			t.Fatal("repeated upload reused receipt")
		}
		must(t, s.complete(latest))
		contents(t, "source/a.txt", "example")
		commit(t, latest)
		must(t, s.complete(latest))
		absent(t, "source/a.txt")
		pruneReceipts()
		absent(t, cleanupReceipt(id))
		absent(t, cleanupReceipt(latest))
	})
	t.Run("preserve old delivery when toggled on", func(t *testing.T) {
		s := initTest(t, false)
		id := issue(t, s, "a", "off")
		commit(t, id)
		s.cleanup = true
		must(t, s.complete(id))
		contents(t, "source/a", "off")
	})
	t.Run("disable before ACK", func(t *testing.T) {
		s := initTest(t, true)
		id := issue(t, s, "a", "off")
		commit(t, id)
		s.cleanup = false
		must(t, s.complete(id))
		contents(t, "source/a", "off")
	})
	t.Run("writer prevents unlink until close", func(t *testing.T) {
		s := initTest(t, true)
		id := issue(t, s, "a", "original")
		commit(t, id)
		writer, e := s.root.OpenFile("a", os.O_WRONLY, 0)
		must(t, e)
		if s.complete(id) == nil {
			t.Fatal("file still open for writing")
		}
		contents(t, "source/a", "original")
		must(t, writer.Close())
		must(t, s.complete(id))
		absent(t, "source/a")
	})
	t.Run("same name same size new inode", func(t *testing.T) {
		s := initTest(t, true)
		id := issue(t, s, "a", "original")
		commit(t, id)
		f, e := s.root.Lstat("a")
		must(t, e)
		must(t, s.root.WriteFile("b", []byte("replaced"), 0600))
		must(t, s.root.Chtimes("b", f.ModTime(), f.ModTime()))
		must(t, s.root.Rename("b", "a"))
		must(t, s.complete(id))
		contents(t, "source/a", "replaced")
	})
	t.Run("newer pending packet wins", func(t *testing.T) {
		s := initTest(t, true)
		id := issue(t, s, "a", "first")
		id2 := issue(t, s, "a", "next")
		commit(t, id)
		must(t, s.complete(id))
		contents(t, "source/a", "next")
		commit(t, id2)
		must(t, s.complete(id2))
		absent(t, "source/a")
	})
	t.Run("source changed with matching mocked stamp", func(t *testing.T) {
		s := initTest(t, true)
		id := issue(t, s, "a", "original")
		commit(t, id)
		must(t, s.root.WriteFile("a", []byte("replaced"), 0600))
		st, e := s.root.Lstat("a")
		must(t, e)
		must(t, os.WriteFile(filepath.Join("state/sent", pathKey("a")), []byte(stamp(st)+"\n"+id), 0600))
		must(t, s.complete(id))
		contents(t, "source/a", "replaced")
	})
	t.Run("symlink replacement and hardlink", func(t *testing.T) {
		s := initTest(t, true)
		id := issue(t, s, "a", "original")
		commit(t, id)
		must(t, s.root.Rename("a", "other"))
		must(t, s.root.Symlink("other", "a"))
		must(t, s.complete(id))
		contents(t, "source/other", "original")
		contents(t, "source/a", "original")
		id = issue(t, s, "b", "linked")
		commit(t, id)
		must(t, s.root.Link("b", "c"))
		must(t, s.complete(id))
		contents(t, "source/b", "linked")
	})
	t.Run("final rename race", func(t *testing.T) {
		s := initTest(t, true)
		id := issue(t, s, "a", "original")
		commit(t, id)
		f, e := s.root.Open("a")
		must(t, e)
		defer f.Close()
		st, e := f.Stat()
		must(t, e)
		must(t, s.root.Rename("a", "old"))
		must(t, s.root.WriteFile("a", []byte("incoming"), 0600))
		removed, _, e := claimAndRemove(s.root, "a", st, f, id)
		must(t, e)
		if removed {
			t.Fatal("newer file removed")
		}
		contents(t, "source/a", "incoming")
		contents(t, "source/old", "original")
	})
	t.Run("corrupt transfer never deleted", func(t *testing.T) {
		s := initTest(t, true)
		id := issue(t, s, "a", "original")
		p, e := os.ReadFile(packet(id))
		must(t, e)
		must(t, os.WriteFile(packet(id), bytes.Replace(p, []byte("original"), []byte("tampered"), 1), 0600))
		receive()
		must(t, s.complete(id))
		contents(t, "source/a", "original")
		absent(t, "Archive/a")
	})
}
func TestSetting(t *testing.T) {
	t.Chdir(t.TempDir())
	enabled, e := deleteSetting("config.json")
	if enabled || e != nil {
		t.Fatal("missing config must keep")
	}
	for _, v := range []string{"false", "true", "1", "\"true\"", "null", "true,\"delete_after_upload\":false", "true,\"x\":1", "true} {}"} {
		must(t, os.WriteFile("config.json", []byte("{\"delete_after_upload\":"+v+"}"), 0600))
		got, e := deleteSetting("config.json")
		if got != (v == "true") || (e == nil) != (v == "true" || v == "false") {
			t.Fatalf("config %s: %v %v", v, got, e)
		}
	}
}

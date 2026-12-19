package localfile

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLogRotationRecoversWhileChildPipeKeepsDraining(t *testing.T) {
	path := filepath.Join(t.TempDir(), "transport.log")
	log, err := OpenLog(path, 3)
	if err != nil {
		t.Fatal(err)
	}
	defer log.Close()
	sink := log.PipeWriter()
	if _, err := log.Write([]byte("one")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path+".1", 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := log.Write([]byte("blocked")); err == nil {
		t.Fatal("rotation failure hidden from regular writer")
	}
	for range 5 {
		if n, err := sink.Write([]byte("abc")); n != 3 || err != nil {
			t.Fatal("child pipe closed on log issue", n, err)
		}
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "one" || !log.Failed() {
		t.Fatal("unbounded append or no warning", string(b), err)
	}
	if err := os.Remove(path + ".1"); err != nil {
		t.Fatal(err)
	}
	if _, err := sink.Write([]byte("new")); err != nil || log.Failed() {
		t.Fatal("no recovery", err)
	}
	if err := log.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := log.Write([]byte("closed")); err != os.ErrClosed {
		t.Fatal("closed log reopened", err)
	}
	for file, want := range map[string]string{path: "new", path + ".1": "one"} {
		if b, err := os.ReadFile(file); err != nil || string(b) != want {
			t.Fatal(file, string(b), err)
		}
	}
}

func TestAtomicAndRotation(t *testing.T) {
	dir := t.TempDir()
	name := filepath.Join(dir, "profile")
	for _, s := range []string{"previous", "changed"} {
		if e := Write(name, []byte(s)); e != nil {
			t.Fatal(e)
		}
		if b, e := os.ReadFile(name); e != nil || string(b) != s {
			t.Fatal(e, string(b))
		}
	}
	if files, e := os.ReadDir(dir); e != nil || len(files) != 1 {
		t.Fatal("temporary file left behind")
	}
	path := filepath.Join(dir, "activity.log")
	l, e := OpenLog(path, 3)
	if e != nil {
		t.Fatal(e)
	}
	for _, s := range []string{"one", "two", "end"} {
		if _, e := l.Write([]byte(s)); e != nil {
			t.Fatal(e)
		}
	}
	if e := l.Close(); e != nil {
		t.Fatal(e)
	}
	for file, want := range map[string]string{path: "end", path + ".1": "two"} {
		if b, e := os.ReadFile(file); e != nil || string(b) != want {
			t.Fatal(file, e, string(b))
		}
	}
}

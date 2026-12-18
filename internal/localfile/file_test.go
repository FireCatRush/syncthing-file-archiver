package localfile

import (
	"os"
	"path/filepath"
	"testing"
)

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

package bundle

import (
	"bytes"
	"testing"
)

func TestRoundTrip(t *testing.T) {
	files := Files{"client": {[]byte("test"), true}, "vendor/说明.md": {[]byte("说明"), false}}
	for _, ext := range []string{".zip", ".tar.gz"} {
		a, e := files.Encode("root", ext)
		if e != nil {
			t.Fatal(e)
		}
		b, e := files.Encode("root", ext)
		if e != nil || !bytes.Equal(a, b) {
			t.Fatal("not deterministic", e)
		}
		result, e := Read("out"+ext, a)
		if e != nil {
			t.Fatal(e)
		}
		for name, in := range files {
			out := result["root/"+name]
			if in.Executable != out.Executable || !bytes.Equal(in.Data, out.Data) {
				t.Fatal("changed entry", name)
			}
		}
	}
	for _, key := range []string{"../bad", "a//b", "/file", `C:\data`} {
		if _, e := (Files{key: {}}).Encode("root", ".zip"); e == nil {
			t.Error("unsafe archive path", key)
		}
	}
}

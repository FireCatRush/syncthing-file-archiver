package transfer

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRetainedFileDoesNotGainDeletePermissionOnMetadataChange(t *testing.T) {
	for _, oldCleanup := range []bool{false, true} {
		t.Run(map[bool]string{false: "kept", true: "prior-epoch"}[oldCleanup], func(t *testing.T) {
			f := setup(t, oldCleanup)
			old, oldID := f.issue(t, "sample.csv", "original")
			if oldCleanup {
				f.SetEpoch("")
			}
			f.archive(t, old.File, "original")
			ok, err := f.complete(old, oldID)
			must(t, err)
			if !ok {
				t.Fatal("missing initial receipt")
			}
			f.SetEpoch(Token())
			path := filepath.Join(f.src, old.File)
			d := time.Now().Add(-5 * time.Hour)
			must(t, os.Chtimes(path, d, d))
			info, err := os.Stat(path)
			must(t, err)
			key := requestKey(old.File)
			_, err = f.process(old.File, key, stamp(info))
			must(t, err)
			h, id, err := f.readRequest(key)
			must(t, err)
			if h.Epoch != "" || id == oldID || h.SHA256 != old.SHA256 {
				t.Fatal("unexpected renewed request")
			}
			f.archive(t, h.File, "original")
			ok, err = f.complete(h, id)
			must(t, err)
			if !ok {
				t.Fatal("missing second receipt")
			}
			contents(t, path, "original")
			contents(t, filepath.Join(f.out, h.File), "original")
			next, _ := f.issue(t, "different.csv", "original")
			if next.Epoch == "" {
				t.Fatal("new file should follow selected cleanup policy")
			}
		})
	}
}

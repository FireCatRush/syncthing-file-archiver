package transfer

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRenameRace(t *testing.T) {
	f := setup(t, true)
	h, id := f.issue(t, "a", "original")
	f.archive(t, h.File, "original")
	stream, e := f.root.Open("a")
	must(t, e)
	defer stream.Close()
	st, e := stream.Stat()
	must(t, e)
	must(t, f.root.Rename("a", "old"))
	must(t, f.root.WriteFile("a", []byte("incoming"), 0600))
	removed, _, e := f.claimAndRemove(f.root, "a", st, stream, requestKey("a"), id)
	must(t, e)
	if removed {
		t.Fatal("newer file removed")
	}
	contents(t, filepath.Join(f.src, "a"), "incoming")
	contents(t, filepath.Join(f.src, "old"), "original")
}
func TestSymlinkSwap(t *testing.T) {
	f := setup(t, true)
	h, id := f.issue(t, "a", "original")
	f.archive(t, "a", "original")
	must(t, f.root.Rename("a", "other"))
	must(t, f.root.Symlink("other", "a"))
	_, e := f.complete(h, id)
	must(t, e)
	contents(t, filepath.Join(f.src, "other"), "original")
	if _, e = os.Readlink(filepath.Join(f.src, "a")); e != nil {
		t.Fatal(e)
	}
}

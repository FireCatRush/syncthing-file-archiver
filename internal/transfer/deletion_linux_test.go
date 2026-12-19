package transfer

import (
	"io"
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

// The data must be read through a fresh open of the same inode, even if a
// namesake or a symlink appears between the lease and the second open.
func TestDigestUnderLease(t *testing.T) {
	f := setup(t, true)
	h, _ := f.issue(t, "file", "payload")
	guard, err := f.root.Open(h.File)
	must(t, err)
	defer guard.Close()
	pinned, err := guard.Stat()
	must(t, err)
	must(t, readLease(guard))
	got, err := digestUnderLease(nil, f.root, h.File, pinned)
	must(t, err)
	if got != h.SHA256 || !leaseIntact(guard) {
		t.Fatal("digest or read lease lost")
	}
	offset, err := guard.Seek(0, io.SeekCurrent)
	must(t, err)
	if offset != 0 {
		t.Fatal("digest read through the leased file description")
	}
	must(t, f.root.Symlink(h.File, "alias"))
	if _, err = digestUnderLease(nil, f.root, "alias", pinned); err == nil {
		t.Fatal("symlink accepted")
	}
	must(t, f.root.Rename(h.File, "old"))
	must(t, f.root.WriteFile(h.File, []byte("payload"), 0600))
	if _, err = digestUnderLease(nil, f.root, h.File, pinned); err == nil {
		t.Fatal("replacement accepted")
	}
	contents(t, filepath.Join(f.src, "old"), "payload")
	contents(t, filepath.Join(f.src, h.File), "payload")
}

// Upgrading an already paired client must finish an outstanding cleanup
// without authorising files registered before the current cleanup period.
func TestResumePendingCleanup(t *testing.T) {
	f := setup(t, false)
	kept, _ := f.issue(t, "first.txt", "keep")
	f.archive(t, kept.File, "keep")
	epoch := Token()
	f.SetEpoch(epoch)
	h, id := f.issue(t, "sub/second.txt", "delete after archive")
	f.archive(t, h.File, "delete after archive")
	must(t, f.Close())
	next, err := f.Channel.NewSender(f.src, epoch, "first")
	must(t, err)
	f.Sender = next
	f.events = nil
	for _, request := range []Request{kept, h} {
		st, err := next.root.Lstat(request.File)
		must(t, err)
		done, err := next.process(request.File, requestKey(request.File), stamp(st))
		must(t, err)
		if !done {
			t.Fatalf("delivery still pending: %s", request.File)
		}
	}
	contents(t, filepath.Join(f.src, kept.File), "keep")
	contents(t, filepath.Join(f.out, kept.File), "keep")
	contents(t, filepath.Join(f.out, h.File), "delete after archive")
	absent(t, filepath.Join(f.src, h.File))
	absent(t, f.requestPath(requestKey(h.File)))
	var stages []string
	for _, event := range f.events {
		if event.ID == id {
			stages = append(stages, event.Stage)
		}
	}
	if len(stages) != 2 || stages[0] != "ACK" || stages[1] != "DELETED" {
		t.Fatalf("unexpected cleanup events: %+v", f.events)
	}
}

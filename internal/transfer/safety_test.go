package transfer

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestCancellationKeepsSource(t *testing.T) {
	f := setup(t, true)
	h, id := f.issue(t, "file", "data")
	f.archive(t, h.File, "data")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	f.run = ctx
	if ok, _ := f.complete(h, id); ok {
		t.Fatal("accepted deletion after shutdown")
	}
	contents(t, filepath.Join(f.src, h.File), "data")
}

func TestRestartAndStaleReceipts(t *testing.T) {
	f := setup(t, true)
	h, id := f.issue(t, "file", "data")
	f.archive(t, h.File, "data")
	f.SetEpoch(Token())
	if ok, e := f.complete(h, id); e != nil || !ok {
		t.Fatal("valid receipt should be kept", e)
	}
	contents(t, filepath.Join(f.src, h.File), "data")
	must(t, os.Remove(f.requestPath(requestKey(h.File))))
	newer, nextID := f.issue(t, h.File, "data")
	if nextID == id {
		t.Fatal("nonce reused")
	}
	ok, e := f.complete(newer, nextID)
	if e != nil || ok {
		t.Fatal("stale receipt accepted")
	}
	contents(t, filepath.Join(f.src, h.File), "data")
	f.archive(t, h.File, "data")
	ok, e = f.complete(newer, nextID)
	if e != nil || !ok {
		t.Fatal("current receipt rejected", e)
	}
	absent(t, filepath.Join(f.src, h.File))
	f.receiver.Reconcile(context.Background())
	absent(t, f.receiptPath(requestKey(h.File)))
	contents(t, filepath.Join(f.out, h.File), "data")
}

func TestIncomingLinkAndArchiveFailure(t *testing.T) {
	f := setup(t, true)
	h, id := f.issue(t, "sub/test", "safe")
	must(t, os.MkdirAll(filepath.Join(f.in, "sub"), 0700))
	must(t, os.WriteFile(filepath.Join(f.in, h.File), []byte("safe"), 0600))
	must(t, os.WriteFile(filepath.Join(f.out, "sub"), []byte("cannot create subdirectory"), 0600))
	if n, _ := f.receiver.Reconcile(context.Background()); n != 1 || f.confirmed(requestKey(h.File), id) {
		t.Fatal("ACK without archived file")
	}
	contents(t, filepath.Join(f.src, h.File), "safe")
	linked := setup(t, true)
	h, id = linked.issue(t, "link", "outside")
	if e := os.Symlink(filepath.Join(linked.src, h.File), filepath.Join(linked.in, h.File)); e != nil {
		t.Log("symlinks unavailable", e)
		return
	}
	if n, _ := linked.receiver.Reconcile(context.Background()); n != 1 || linked.confirmed(requestKey(h.File), id) {
		t.Fatal("ACK of symlink")
	}
	absent(t, filepath.Join(linked.out, h.File))
}

func TestDropOwnership(t *testing.T) {
	f := setup(t, true)
	if e := PrepareDrop(f.src, "second", true); e == nil {
		t.Fatal("another client took over a dedicated Drop")
	}
	h, id := f.issue(t, "still-here", "data")
	f.archive(t, h.File, "data")
	must(t, os.Remove(filepath.Join(f.src, ".stignore")))
	if e := PrepareDrop(f.src, "first", false); e == nil {
		t.Fatal("a missing marker was recreated on startup")
	}
	if done, _ := f.complete(h, id); done {
		t.Fatal("cleanup outlived its source binding")
	}
	contents(t, filepath.Join(f.src, h.File), "data")
}

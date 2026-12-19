package transfer

import (
	"context"
	"path/filepath"
	"testing"
)

func TestObservingRetainedFileDoesNotInventBacklog(t *testing.T) {
	f := setup(t, false)
	h, id := f.issue(t, "ready.txt", "retained")
	f.archive(t, h.File, "retained")
	if done, e := f.complete(h, id); !done || e != nil {
		t.Fatal(done, e)
	}
	next, e := f.Channel.NewSender(f.src, Token(), "first")
	must(t, e)
	defer next.Close()
	if n, again := next.Reconcile(context.Background()); n != 0 || !again {
		t.Fatalf("initial stability check reported %d pending, recheck=%v", n, again)
	}
	contents(t, filepath.Join(f.src, h.File), "retained")
}

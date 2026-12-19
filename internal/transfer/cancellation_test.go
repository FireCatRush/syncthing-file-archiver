package transfer

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type cancelReader struct {
	cancel context.CancelFunc
	last   bool
	calls  int
}

func (r *cancelReader) Read(p []byte) (int, error) {
	r.calls++
	if r.calls > 1 {
		return 0, errors.New("read after cancellation")
	}
	r.cancel()
	if r.last {
		return len(p), io.EOF
	}
	return len(p), nil
}

func TestDigestStopsAtChunkBoundary(t *testing.T) {
	for _, last := range []bool{true, false} {
		ctx, cancel := context.WithCancel(context.Background())
		r := &cancelReader{cancel: cancel, last: last}
		_, err := digest(ctx, r)
		cancel()
		if !errors.Is(err, context.Canceled) || r.calls != 1 {
			t.Fatal(last, r.calls, err)
		}
	}
}

func TestCanceledArchiveCanRetryWithoutPrematureReceipt(t *testing.T) {
	for _, stopAt := range []int{1, 2} {
		f := setup(t, true)
		body := strings.Repeat("sample", 100000)
		h, id := f.issue(t, "large.bin", body)
		key := requestKey(h.File)
		must(t, os.WriteFile(filepath.Join(f.in, h.File), []byte(body), 0600))
		ctx, cancel := context.WithCancel(context.Background())
		checks := 0
		f.receiver.CheckArchive = func() error {
			checks++
			if checks == stopAt {
				cancel()
			}
			return nil
		}
		f.receiver.Reconcile(ctx)
		cancel()
		if checks != stopAt || f.confirmed(key, id) {
			t.Fatal("premature receipt", stopAt, checks)
		}
		temp, e := filepath.Glob(filepath.Join(f.out, ".partial-*"))
		must(t, e)
		if len(temp) != 0 {
			t.Fatal("temporary file leaked", temp)
		}
		if stopAt == 1 {
			absent(t, filepath.Join(f.out, h.File))
		}
		contents(t, filepath.Join(f.src, h.File), body)
		f.receiver.CheckArchive = nil
		f.receiver.Reconcile(context.Background())
		if !f.confirmed(key, id) {
			t.Fatal("retry did not confirm")
		}
		contents(t, filepath.Join(f.out, h.File), body)
		f.run = ctx
		if done, e := f.complete(h, id); done || e == nil {
			t.Fatal("canceled cleanup accepted", done, e)
		}
		contents(t, filepath.Join(f.src, h.File), body)
		f.run = nil
		ok, e := f.complete(h, id)
		must(t, e)
		if !ok {
			t.Fatal("valid receipt lost")
		}
		absent(t, filepath.Join(f.src, h.File))
	}
}

func TestDisableVetoPreservesSourceEvenWithReceipt(t *testing.T) {
	for _, pauseAt := range []int{1, 2, 3} {
		f := setup(t, true)
		h, id := f.issue(t, "sample.bin", "content")
		f.archive(t, h.File, "content")
		checks := 0
		f.CleanupPaused = func() bool { checks++; return checks >= pauseAt }
		done, _ := f.complete(h, id)
		if done || checks < pauseAt {
			t.Fatal("veto ignored", pauseAt, checks)
		}
		contents(t, filepath.Join(f.src, h.File), "content")
		contents(t, filepath.Join(f.out, h.File), "content")
		if !f.confirmed(requestKey(h.File), id) {
			t.Fatal("lost receipt")
		}
		f.SetEpoch("")
		f.CleanupPaused = nil
		done, err := f.complete(h, id)
		must(t, err)
		if !done {
			t.Fatal("retention did not resume")
		}
		contents(t, filepath.Join(f.src, h.File), "content")
	}
}

func TestPruneMissingChecksLivePathAndOwnership(t *testing.T) {
	f := setup(t, false)
	h, id := f.issue(t, "returned.bin", "retained")
	key := requestKey(h.File)
	keep := func() {
		t.Helper()
		_, current, err := f.readRequest(key)
		must(t, err)
		if current != id {
			t.Fatal("lost original request")
		}
	}
	ctx := context.Background()
	// The same name arrived after the walk.
	must(t, f.pruneMissing(ctx, key))
	keep()
	must(t, os.Remove(filepath.Join(f.src, h.File)))
	stopped, cancel := context.WithCancel(ctx)
	cancel()
	if e := f.pruneMissing(stopped, key); !errors.Is(e, context.Canceled) {
		t.Fatal(e)
	}
	keep()
	marker := filepath.Join(f.src, ".stignore")
	rules, e := os.ReadFile(marker)
	must(t, e)
	must(t, os.Remove(marker))
	if e := f.pruneMissing(ctx, key); e == nil {
		t.Fatal("missing directory marker accepted")
	}
	keep()
	must(t, os.WriteFile(marker, rules, 0600))
	must(t, f.pruneMissing(ctx, key))
	absent(t, f.requestPath(key))
	if f.events[len(f.events)-1].Stage != "MISSING" {
		t.Fatal("no missing alert")
	}
}

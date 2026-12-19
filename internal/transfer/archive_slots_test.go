package transfer

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
)

func stageForArchive(t *testing.T, f *fixture, name string) (Request, string) {
	t.Helper()
	h, id := f.issue(t, name, "completed file")
	must(t, os.WriteFile(filepath.Join(f.in, name), []byte("completed file"), 0600))
	return h, id
}

func TestArchiveSlotsCancellationAndReplacement(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		f := setup(t, false)
		h, id := stageForArchive(t, f, "sample.dat")
		key := requestKey(h.File)
		slots := make(chan struct{}, 1)
		f.receiver.ArchiveSlots = slots
		slots <- struct{}{} // a different device is using the archive disk
		finished := make(chan error, 1)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		go func() { finished <- f.receiver.archiveOne(ctx, h, key, id) }()
		synctest.Wait()
		if len(finished) != 0 {
			t.Fatal("did not wait for the occupied slot")
		}
		cancel()
		if err := <-finished; !errors.Is(err, context.Canceled) || len(slots) != 1 {
			t.Fatal("canceled waiter consumed a slot", err, len(slots))
		}
		absent(t, filepath.Join(f.out, h.File))
		absent(t, f.receiptPath(key))

		// The new delivery has identical bytes but a different request ID.
		// Neither a stale archive nor a stale receipt may be committed.
		go func() { finished <- f.receiver.archiveOne(context.Background(), h, key, id) }()
		synctest.Wait()
		next := h
		next.Nonce = Token()
		nextID, err := f.writeRequest(next)
		must(t, err)
		<-slots
		if err := <-finished; err == nil || len(slots) != 0 {
			t.Fatal("stale request was accepted or leaked its slot", err)
		}
		absent(t, filepath.Join(f.out, h.File))
		absent(t, f.receiptPath(key))

		f.receiver.CheckArchive = func() error { return errors.New("disk unavailable") }
		if err := f.receiver.archiveOne(context.Background(), next, key, nextID); err == nil || len(slots) != 0 {
			t.Fatal("failed destination check leaked its slot", err)
		}
		f.receiver.CheckArchive = nil
		must(t, f.receiver.archiveOne(context.Background(), next, key, nextID))
		if !f.confirmed(key, nextID) || len(slots) != 0 {
			t.Fatal("retry did not acknowledge and release")
		}
	})
}

func TestArchiveSlotsLimit(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		slots := make(chan struct{}, 2)
		entered := make(chan int, 3)
		finished := make(chan error, 3)
		var release [3]chan struct{}
		for i := range release {
			f := setup(t, false)
			h, id := stageForArchive(t, f, "sample.dat")
			release[i] = make(chan struct{})
			r := f.receiver
			r.ArchiveSlots = slots
			first := true
			r.CheckArchive = func() error {
				if first {
					first = false
					entered <- i
					<-release[i]
				}
				return nil
			}
			go func() { finished <- r.archiveOne(context.Background(), h, requestKey(h.File), id) }()
		}
		synctest.Wait()
		if len(entered) != 2 || len(slots) != 2 {
			t.Fatal("wrong number of devices working", len(entered), len(slots))
		}
		a, b := <-entered, <-entered
		close(release[a])
		synctest.Wait()
		if len(entered) != 1 || len(slots) != 2 || len(finished) != 1 {
			t.Fatal("waiting device did not get the next slot")
		}
		c := <-entered
		close(release[b])
		close(release[c])
		for range release {
			must(t, <-finished)
		}
		if len(slots) != 0 {
			t.Fatal("slot leak")
		}
	})
}

func TestArchiveSlotsRotateBetweenFiles(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		slots := make(chan struct{}, 1)
		long, short := setup(t, false), setup(t, false)
		for _, name := range []string{"a.dat", "b.dat", "c.dat"} {
			stageForArchive(t, long, name)
		}
		stageForArchive(t, short, "probe.dat")
		order := make(chan string, 4)
		done := make(chan int, 2)
		for _, f := range []*fixture{long, short} {
			f.receiver.ArchiveSlots = slots
			f.notify = func(e Event) {
				if e.Stage == "ARCHIVED" {
					order <- e.File
				}
			}
		}
		// Hold the first file until the second device has actually blocked
		// on the shared slot. No sleeps or filesystem timing assumptions.
		gate := make(chan struct{})
		long.receiver.CheckArchive = func() error { <-gate; return nil }
		run := func(f *fixture) {
			pending, _ := f.receiver.Reconcile(context.Background())
			done <- pending
		}
		go run(long)
		synctest.Wait()
		go run(short)
		synctest.Wait()
		close(gate)
		if a, b := <-done, <-done; a != 0 || b != 0 || len(order) != 4 {
			t.Fatal("not all files were archived", a, b, len(order))
		}
		if first, second := <-order, <-order; first == "probe.dat" || second != "probe.dat" {
			t.Fatal("long queue monopolized the disk", first, second)
		}
	})
}

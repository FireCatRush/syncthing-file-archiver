package app

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"syncthing-file-archiver/internal/profile"
	"syncthing-file-archiver/internal/transfer"
)

type reconciler interface {
	Reconcile(context.Context) (int, bool)
	Close() error
}
type worker struct {
	agent  reconciler
	link   profile.Link
	notify chan struct{}
	dirty  bool // owned by App.op, not the worker goroutine
	cancel context.CancelFunc
	done   chan struct{}
}

func (w *worker) wake() {
	select {
	case w.notify <- struct{}{}:
	default:
	}
}
func (w *worker) stop() { w.cancel(); <-w.done }

func directory(path string) error {
	if err := os.MkdirAll(path, 0700); err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("不能使用链接或文件作为目录 %q", path)
	}
	return nil
}

func folderFor(p profile.Profile) string {
	if p.Role == profile.Client && p.Source != "" {
		return p.Source
	}
	if p.Role == profile.Server {
		return p.ArchiveRoot()
	}
	path, _ := filepath.Abs("Drop")
	return path
}

func prepare(p profile.Profile, initial bool) error {
	if err := p.Validate(); err != nil {
		return err
	}
	if err := directory("state/channels"); err != nil {
		return err
	}
	if initial {
		managed := p.Role == profile.Server && p.Archive == ""
		if p.Role == profile.Client {
			def, err := profile.SourceDir("")
			managed = err == nil && p.Source == def
		}
		if managed {
			if err := directory(folderFor(p)); err != nil {
				return err
			}
		}
	}
	if err := checkSeparation(p, initial); err != nil {
		return err
	}
	if p.Role == profile.Server {
		if err := prepareArchive(p, initial); err != nil {
			return err
		}
	} else {
		if err := transfer.PrepareDrop(p.Source, p.Self, initial); err != nil {
			return err
		}
	}
	// Catch case-insensitive aliases on the actual destination volume.
	var folders []os.FileInfo
	for _, l := range p.Links() {
		for _, path := range []string{l.Dir, l.Path, l.Payload, l.FolderPath("requests"), l.FolderPath("receipts")} {
			if err := directory(path); err != nil {
				return err
			}
		}
		stat, err := os.Stat(l.Path)
		if err != nil {
			return err
		}
		for _, other := range folders {
			if os.SameFile(stat, other) {
				return errors.New("两台设备指向相同的归档目录，请换一个名称")
			}
		}
		folders = append(folders, stat)
	}
	return nil
}

const archiveParallelism = 2

// A notification always preempts backoff. Two quick follow-ups allow a newly
// closed file to pass the age and stability checks without waiting for a scan.
func reconcileDelay(pending int, again bool, retries int) time.Duration {
	switch {
	case again:
		return min(30*time.Second, (2*time.Second)<<min(4, max(0, retries-1)))
	case pending > 0:
		return min(time.Minute, (12*time.Second)<<min(3, retries))
	default:
		return 3 * time.Minute
	}
}

func (a *App) newWorker(p profile.Profile, l profile.Link) (*worker, error) {
	ch, e := transfer.NewChannel(l.Dir, func(v transfer.Event) { a.event(l.Device, v) })
	if e != nil {
		return nil, e
	}
	w := &worker{link: l, notify: make(chan struct{}, 1), done: make(chan struct{})}
	if p.Role == profile.Client {
		s, err := ch.NewSender(l.Path, p.Epoch, p.Self)
		if err != nil {
			return nil, err
		}
		s.CleanupPaused = a.cleanupPaused
		w.agent = s
	} else {
		r, err := ch.NewReceiver(l.Payload, l.Path)
		if err != nil {
			return nil, err
		}
		if a.archiveSlots == nil {
			a.archiveSlots = make(chan struct{}, archiveParallelism)
		}
		r.ArchiveSlots = a.archiveSlots
		r.CheckArchive = func() error { return verifyArchive(p) }
		w.agent = r
	}
	ctx, cancel := context.WithCancel(a.ctx)
	w.cancel = cancel
	go func() {
		defer close(w.done)
		defer w.agent.Close()
		// Do not process the saved cleanup policy until the authenticated
		// management endpoint is listening. Startup failure cancels the wait.
		if a.managementReady != nil {
			select {
			case <-ctx.Done():
				return
			case <-a.managementReady:
			}
		}
		tick := time.NewTimer(0)
		defer tick.Stop()
		queued := true
		retries, previous, unstable := 0, 0, false
		// Merge bursts of index updates, keep a slower retry for dropped
		// events and a low-frequency reconciliation pass while idle.
		for {
			select {
			case <-ctx.Done():
				return
			case <-w.notify:
				retries = 0
				if !queued {
					tick.Reset(350 * time.Millisecond)
					queued = true
				}
			case <-tick.C:
				queued = false
				pending, again := w.agent.Reconcile(ctx)
				if ctx.Err() != nil {
					return
				}
				a.pending(l.ID, pending)
				if previous != pending || unstable != again || pending == 0 && !again {
					retries = 0
				}
				tick.Reset(reconcileDelay(pending, again, retries))
				previous, unstable = pending, again
				retries = min(retries+1, 5)
			}
		}
	}()
	return w, nil
}
func (a *App) syncWorkers(p profile.Profile) error {
	keep := map[string]bool{}
	links := p.Links()
	for _, l := range links {
		if l.Paused {
			continue
		}
		keep[l.ID] = true
		if a.workers[l.ID] != nil {
			continue
		}
		w, e := a.newWorker(p, l)
		if e != nil {
			return e
		}
		a.workers[l.ID] = w
	}
	for id, w := range a.workers {
		if !keep[id] {
			w.stop()
			delete(a.workers, id)
		}
	}
	a.links = links
	a.indexFolders(p.Role)
	return nil
}

func (a *App) indexFolders(role profile.Role) {
	a.routes = make(map[string]folderRoute, 3*len(a.workers))
	for _, w := range a.workers {
		w.dirty = true
		a.routes[w.link.Folder("data")] = folderRoute{w, true}
		a.routes[w.link.Folder("requests")] = folderRoute{w, role == profile.Server}
		a.routes[w.link.Folder("receipts")] = folderRoute{w, role == profile.Client}
	}
}

func (a *App) stopWorkers() {
	a.routes = nil
	a.links = nil
	for id, w := range a.workers {
		w.stop()
		delete(a.workers, id)
	}
}

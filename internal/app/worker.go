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
func (a *App) newWorker(p profile.Profile, l profile.Link) (*worker, error) {
	ch, e := transfer.NewChannel(l.Dir, func(v transfer.Event) { a.event(l.Device, v) })
	if e != nil {
		return nil, e
	}
	w := &worker{link: l, notify: make(chan struct{}, 1), done: make(chan struct{})}
	if p.Role == profile.Client {
		w.agent, e = ch.NewSender(l.Path, p.Epoch, p.Self)
	} else {
		r, err := ch.NewReceiver(l.Payload, l.Path)
		if err != nil {
			return nil, err
		}
		r.CheckArchive = func() error { return verifyArchive(p) }
		w.agent = r
	}
	if e != nil {
		return nil, e
	}
	ctx, cancel := context.WithCancel(a.ctx)
	w.cancel = cancel
	go func() {
		defer close(w.done)
		defer w.agent.Close()
		tick := time.NewTimer(0)
		defer tick.Stop()
		queued := true
		// Merge bursts of index updates, keep a slower retry for dropped
		// events and a low-frequency reconciliation pass while idle.
		for {
			select {
			case <-ctx.Done():
				return
			case <-w.notify:
				if !queued {
					tick.Reset(350 * time.Millisecond)
					queued = true
				}
			case <-tick.C:
				queued = false
				pending, again := w.agent.Reconcile(ctx)
				a.pending(l.ID, pending)
				wait := 90 * time.Second
				if pending > 0 {
					wait = 12 * time.Second
				}
				if again {
					wait = 2 * time.Second
				}
				tick.Reset(wait)
			}
		}
	}()
	return w, nil
}
func (a *App) syncWorkers(p profile.Profile) error {
	keep := map[string]bool{}
	for _, l := range p.Links() {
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
	return nil
}
func (a *App) stopWorkers() {
	for id, w := range a.workers {
		w.stop()
		delete(a.workers, id)
	}
}

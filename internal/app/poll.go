package app

import (
	"context"
	"fmt"
	"strings"
	"time"

	"syncthing-file-archiver/internal/transport"
)

func (a *App) requestSample() {
	select {
	case a.resample <- struct{}{}:
	default:
	}
}

const (
	activePeriod = 2 * time.Second
	idlePeriod   = 30 * time.Second
)

func (d *DeviceState) active(now time.Time) bool {
	recent := d.Pending > 0 && (d.PendingSince.IsZero() || now.Sub(d.PendingSince) < idlePeriod)
	return recent || d.State == "syncing" || d.State == "scanning" || d.Progress != nil && d.Progress.NeedBytes > 0
}

func samplePeriod(v *Snapshot, now time.Time) time.Duration {
	if v.Engine != "ready" {
		return activePeriod
	}
	wait := idlePeriod
	if v.Error != "" || v.DiskWarning != "" || v.Mode == "relay" && !v.Relay {
		wait = 10 * time.Second
	}
	for _, d := range v.Devices {
		if d.Paused {
			continue
		}
		if !d.Connected {
			if d.OfflineSince.IsZero() || now.Sub(d.OfflineSince) < 20*time.Second {
				return activePeriod
			}
			continue
		}
		if d.Error != "" {
			wait = 10 * time.Second
			continue
		}
		if d.active(now) {
			return activePeriod
		}
	}
	return wait
}

func needsDetails(old *DeviceState, conn transport.Connection, dirty bool, now time.Time) bool {
	if old.Paused {
		return false
	}
	if dirty || old.Connected != conn.Connected || old.sampledAt.IsZero() || now.Sub(old.sampledAt) >= idlePeriod {
		return true
	}
	if old.Error != "" {
		return now.Sub(old.sampledAt) >= 10*time.Second
	}
	return conn.Connected && old.active(now)
}

// Use one timer regardless of device count. A closed child channel wakes
// recovery immediately. An event burst can request at most one full status
// sample per active period. Worker wakeups never wait for this timer.
func (a *App) monitor() {
	timer := time.NewTimer(0)
	defer timer.Stop()
	var exited <-chan struct{}
	var last time.Time
	wake := a.resample
	for {
		select {
		case <-a.ctx.Done():
			return
		case <-exited:
		case <-timer.C:
		case <-wake:
			if delay := activePeriod - time.Since(last); delay > 0 {
				timer.Reset(delay)
				wake = nil
				continue
			}
		}
		last = time.Now()
		a.poll()
		a.op.Lock()
		wait := idlePeriod
		exited = nil
		if a.engine != nil {
			exited = a.engine.Done()
			a.mu.RLock()
			wait = samplePeriod(&a.view, time.Now())
			a.mu.RUnlock()
		} else if a.p.Mode != "" && !a.retryAt.IsZero() {
			wait = max(100*time.Millisecond, time.Until(a.retryAt))
		}
		a.op.Unlock()
		timer.Reset(wait)
		wake = a.resample
	}
}

func (a *App) ensure() {
	if a.p.Mode == "" || a.ctx.Err() != nil {
		return
	}
	if a.cleanupBlocked {
		if !time.Now().Before(a.retryAt) {
			p := a.p
			p.Epoch = ""
			_ = a.configure(p)
		}
		return
	}
	if a.engine != nil && (a.engine.Exited() || a.failures >= 4) {
		a.disconnect()
		a.phase("error", "本机 Syncthing 意外停止或没有响应，正在尝试恢复")
		a.retryAt = time.Now().Add(5 * time.Second)
	}
	if a.engine == nil && !time.Now().Before(a.retryAt) {
		if err := a.prepareSaved(); err != nil {
			a.failed(err)
			return
		}
		if err := a.syncWorkers(a.p); err != nil {
			a.failed(err)
			return
		}
		_ = a.start()
	}
}
func (a *App) failed(err error) {
	a.phase("error", err.Error())
	a.retryAt = time.Now().Add(30 * time.Second)
}

func (a *App) poll() {
	a.op.Lock()
	a.ensure()
	e, p, rev := a.engine, a.p, a.revision
	a.op.Unlock()
	if e == nil || a.ctx.Err() != nil {
		return
	}
	ctx, cancel := context.WithTimeout(a.ctx, 10*time.Second)
	defer cancel()
	free, total, diskErr := transport.Disk(folderFor(p))
	warning := diskNotice(free, total, diskErr)
	if warning == "" {
		sf, st, se := transport.Disk("state")
		if msg := diskNotice(sf, st, se); msg != "" {
			warning = "程序工作区：" + msg
		}
	}
	if warning == "" && (a.journal.Failed() || a.translog.Failed()) {
		warning = "最近一次日志写入失败，部分记录可能缺失。请检查工作区空间、权限和日志占用。"
	}
	if p.Role == "server" {
		if err := verifyArchive(p); err != nil {
			warning = "归档位置未通过检查，已暂停新回执。请恢复原盘和归档目录。"
		}
	}
	status, err := e.Status(ctx)
	var conns map[string]transport.Connection
	if err == nil {
		conns, err = e.Connections(ctx)
	}
	if err != nil {
		a.op.Lock()
		defer a.op.Unlock()
		if rev == a.revision {
			a.failures++
			a.phase("error", err.Error())
		}
		return
	}
	relay := false
	notice := ""
	for _, s := range status.Listeners {
		for _, addr := range s.WAN {
			if strings.HasPrefix(addr, "relay://") {
				relay = true
			}
		}
		if s.Error != "" {
			notice = "传输监听异常，请检查网络、地址和端口。" + s.Error
		}
	}
	if p.Mode == "relay" && notice == "" && len(status.Discovery) > 0 {
		failed := 0
		for _, s := range status.Discovery {
			if s.Error != "" {
				failed++
			}
		}
		if failed == len(status.Discovery) {
			notice = "公共发现服务暂不可用，请检查外网访问和系统时间"
		}
	}
	// A peer in flight should not force four REST requests per idle peer.
	// Consume only the hints received so far. Hints arriving during the
	// calls remain queued for the next round.
	a.op.Lock()
	if rev != a.revision {
		a.op.Unlock()
		return
	}
	links, first := a.links, a.nextDevice
	if first >= len(links) {
		first = 0
	}
	type observation struct {
		details        bool
		state, problem string
		progress       *transport.Progress
	}
	observations := make([]observation, len(links))
	now := time.Now()
	a.mu.RLock()
	for i, l := range links {
		w := a.workers[l.ID]
		if w == nil {
			continue
		}
		observations[i].details = needsDetails(&a.view.Devices[i], conns[l.ID], w.dirty, now)
		w.dirty = false
	}
	a.mu.RUnlock()
	a.op.Unlock()
	timedOut := -1
	for n := range links {
		i := (first + n) % len(links)
		d := &observations[i]
		if !d.details {
			continue
		}
		if ctx.Err() != nil {
			timedOut = n
			break
		}
		l := links[i]
		if conns[l.ID].Connected {
			if v, err := e.Completion(ctx, l, p.Role); err == nil {
				d.progress = &v
			}
		}
		for _, kind := range []string{"data", "requests", "receipts"} {
			v, err := e.FolderStatus(ctx, l.Folder(kind))
			if err != nil {
				d.problem = err.Error()
				break
			}
			if kind == "data" {
				d.state = v.State
			}
			if v.Invalid != "" || v.Errors+v.PullErrors > 0 || v.State == "error" {
				d.problem = fmt.Sprintf("%s 同步异常，请打开官方面板查看。%s", kind, v.Invalid)
				break
			}
		}
		if ctx.Err() != nil {
			timedOut = n
			break
		}
	}
	a.op.Lock()
	defer a.op.Unlock()
	if rev != a.revision {
		return
	}
	a.failures = 0
	if timedOut >= 0 {
		// A short overall deadline is not evidence of a fault on every
		// unvisited folder. Retain its previous details and rotate priority.
		a.nextDevice = (first + timedOut + 1) % len(links)
		if notice == "" {
			notice = "部分设备状态更新较慢，暂时显示上次结果。"
		}
	} else {
		a.nextDevice = 0
	}
	a.phase("ready", notice)
	a.mu.Lock()
	defer a.mu.Unlock()
	a.view.Relay = relay
	a.view.Free, a.view.Total, a.view.DiskWarning = free, total, warning
	for n := range links {
		i := (first + n) % len(links)
		old := &a.view.Devices[i]
		if old.Paused {
			continue
		}
		conn := conns[links[i].ID]
		old.Connected, old.Connection = conn.Connected, conn.Type
		if !old.Connected {
			old.Connection = ""
			old.Progress = nil
		}
		old.observeConnection(now)
		d := &observations[i]
		if !d.details {
			continue
		}
		if timedOut >= 0 && n >= timedOut {
			if w := a.workers[links[i].ID]; w != nil {
				w.dirty = true
			}
			continue
		}
		old.Progress, old.State, old.Error = d.progress, d.state, d.problem
		old.sampledAt = now
	}
}

func (d *DeviceState) observeConnection(now time.Time) {
	if d.Connected || d.Paused {
		d.OfflineSince = time.Time{}
		return
	}
	if d.OfflineSince.IsZero() {
		d.OfflineSince = now
	}
}

func diskNotice(free, total uint64, err error) string {
	switch {
	case err != nil || total == 0:
		return "无法读取磁盘容量，请检查目录和挂载。"
	case free <= total/100+(4<<20):
		return "磁盘空间严重不足，请尽快释放空间。不要删除待确认的成品。"
	case free < total/20 || free < 256<<20:
		return "可用空间低于总容量的 5% 或 256 MiB，请检查积压与磁盘容量。"
	}
	return ""
}

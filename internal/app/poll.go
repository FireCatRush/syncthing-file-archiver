package app

import (
	"context"
	"fmt"
	"strings"
	"time"

	"syncthing-file-archiver/internal/transport"
)

func (a *App) monitor() {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	for {
		a.poll()
		select {
		case <-a.ctx.Done():
			return
		case <-ticker.C:
		}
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
	links := p.Links()
	observations := make([]DeviceState, len(links))
	for i, l := range links {
		if l.Paused {
			observations[i].State = "paused"
			continue
		}
		c := conns[l.ID]
		d := &observations[i]
		d.Connected = c.Connected
		if d.Connected {
			d.Connection = c.Type
			if v, err := e.Completion(ctx, l, p.Role); err == nil {
				d.Progress = &v
			}
		}
		for _, kind := range []string{"data", "requests", "receipts"} {
			v, err := e.FolderStatus(ctx, l.Folder(kind))
			if err != nil {
				d.Error = err.Error()
				break
			}
			if kind == "data" {
				d.State = v.State
			}
			if v.Invalid != "" || v.Errors+v.PullErrors > 0 || v.State == "error" {
				d.Error = fmt.Sprintf("%s 同步异常，请打开官方面板查看。%s", kind, v.Invalid)
				break
			}
		}
	}
	a.op.Lock()
	defer a.op.Unlock()
	if rev != a.revision {
		return
	}
	a.failures = 0
	a.phase("ready", notice)
	a.mu.Lock()
	defer a.mu.Unlock()
	a.view.Relay = relay
	a.view.Free, a.view.Total, a.view.DiskWarning = free, total, warning
	for i, d := range observations {
		old := &a.view.Devices[i]
		old.Connected, old.Connection, old.Progress, old.State, old.Error = d.Connected, d.Connection, d.Progress, d.State, d.Error
		old.observeConnection(time.Now())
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

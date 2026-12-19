package app

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	archiver "syncthing-file-archiver"
	"syncthing-file-archiver/internal/localfile"
	"syncthing-file-archiver/internal/profile"
	"syncthing-file-archiver/internal/transfer"
	"syncthing-file-archiver/internal/transport"
)

var Version = archiver.Version
var Commit = "dev"

type App struct {
	ctx               context.Context
	setupOnly         bool
	serveErr          chan error
	resample          chan struct{}
	managementReady   chan struct{}
	disablingCleanup  atomic.Int32
	cancel            context.CancelFunc
	identity          *transport.Identity
	journal, translog *localfile.Log

	op             sync.Mutex // serializes configuration and child lifecycle
	p              profile.Profile
	engine         *transport.Engine
	stopWatch      context.CancelFunc
	workers        map[string]*worker
	archiveSlots   chan struct{}
	routes         map[string]folderRoute
	links          []profile.Link
	nextDevice     int
	cleanupBlocked bool
	retryAt        time.Time
	failures       int
	revision       uint64

	mu          sync.RWMutex // readers of the dashboard never wait on a network operation
	view        Snapshot
	lastSuccess map[string]*Activity
	kept        map[string]struct{}
	keptOrder   []string
}

func (a *App) start() error {
	a.revision++
	a.phase("starting", "")
	e, err := a.identity.Start(a.ctx, a.p, a.translog.PipeWriter())
	if err != nil {
		a.phase("error", err.Error())
		a.retryAt = time.Now().Add(30 * time.Second)
		return err
	}
	a.engine = e
	a.failures = 0
	ctx, cancel := context.WithCancel(a.ctx)
	a.stopWatch = cancel
	a.phase("ready", "")
	a.requestSample()
	go e.Watch(ctx, func(ch transport.Changes) {
		if ctx.Err() != nil {
			return
		}
		if ch.All || len(ch.Folders) > 0 {
			a.op.Lock()
			if ctx.Err() == nil {
				a.route(ch)
			}
			a.op.Unlock()
		}
		a.requestSample()
	})
	return nil
}

// Route changes by folder ID so a busy device does not repeatedly wake
// hundreds of idle peers. These fields are protected by the operations lock.
type folderRoute struct {
	owner *worker
	input bool
}

func (a *App) route(ch transport.Changes) {
	if ch.All {
		for _, w := range a.workers {
			w.dirty = true
			w.wake()
		}
		return
	}
	for folder, changed := range ch.Folders {
		if dst, ok := a.routes[folder]; ok {
			dst.owner.dirty = true
			if dst.input && changed {
				dst.owner.wake()
			}
		}
	}
}

func (a *App) disconnect() {
	a.revision++
	if a.engine != nil {
		a.stopWatch()
		a.engine.Stop()
		a.engine = nil
	}
}
func (a *App) close() {
	a.cancel()
	a.op.Lock()
	defer a.op.Unlock()
	a.stopWorkers()
	a.disconnect()
	a.journal.Close()
	a.translog.Close()
}

// Persist a legacy install's first successful archive check before creating
// any worker. A failed save leaves the process unable to send receipts.
func (a *App) prepareSaved() error {
	if err := prepare(a.p, false); err != nil {
		return err
	}
	if a.p.Role == profile.Server && !a.p.ArchiveBound {
		p := a.p
		p.ArchiveBound, p.Version = true, profile.BoundArchiveVersion
		if err := p.Save(); err != nil {
			return fmt.Errorf("未能保存归档盘绑定，已暂停回执：%w", err)
		}
		a.p = p
	}
	return nil
}

// A saved profile is the source of truth across crashes. An online server
// changes its shares in one Syncthing API call without restarting other peers.
func (a *App) configure(p profile.Profile) error {
	// Closing the cleanup switch must remain possible if the marker file
	// was lost. A restarted worker still has to validate the directory.
	disabling := a.p.Epoch != "" && p.Epoch == ""
	initial := a.p.Mode == ""
	if initial && p.Role == profile.Server && p.Mode == "direct" {
		if !profile.ValidAddress(p.Address) {
			return errors.New("请填写本机的内网 IPv4 地址和有效端口")
		}
		ln, err := net.Listen("tcp4", p.Address)
		if err != nil {
			return fmt.Errorf("无法监听 %s，请用本机的内网 IP 和空闲端口", p.Address)
		}
		ln.Close()
	}
	if !disabling {
		if err := prepare(p, initial); err != nil {
			return err
		}
	}
	if p.Role == profile.Server {
		p.ArchiveBound, p.Version = true, profile.BoundArchiveVersion
	}
	changeCleanup := p.Epoch != a.p.Epoch
	if changeCleanup {
		a.stopWorkers()
	}
	save := p.Save
	if disabling {
		save = p.SaveCleanupOff
	}
	if err := save(); err != nil {
		if disabling {
			// Never resume the previous deletion policy after the operator
			// asked to stop. Preserve it only for retrying the durable update.
			a.cleanupBlocked = true
			a.disconnect()
			a.mu.Lock()
			a.view.CleanupBlocked = true
			a.mu.Unlock()
			failure := fmt.Errorf("本次已暂停传输和清理，但关闭设置未保存。请检查工作区空间与权限并重试关闭，重启可能沿用旧设置：%w", err)
			a.failed(failure)
			return failure
		}
		if changeCleanup {
			return errors.Join(err, a.syncWorkers(a.p))
		}
		return err
	}
	a.p = p
	a.cleanupBlocked = false
	if a.setupOnly {
		return nil
	}
	a.revision++
	a.refresh(p)
	a.requestSample()
	if disabling {
		if err := prepare(p, false); err != nil {
			a.disconnect()
			a.failed(err)
			return nil
		}
	}
	if err := a.syncWorkers(p); err != nil {
		a.disconnect()
		a.phase("error", err.Error())
		a.retryAt = time.Now().Add(30 * time.Second)
		return err
	}
	if a.engine == nil || a.engine.Exited() {
		a.disconnect()
		return a.start()
	}
	if p.Role == profile.Server {
		if err := a.engine.Apply(a.ctx, p); err != nil {
			// Never leave a newly paused peer connected on a rejected edit.
			fmt.Println("配置热更新失败，将从已保存的配置重新加载", err)
			a.disconnect()
			return a.start()
		}
	}
	return nil
}

type Action struct {
	Kind    string `json:"kind"`
	ID      string `json:"id,omitempty"`
	Name    string `json:"name,omitempty"`
	Mode    string `json:"mode,omitempty"`
	Address string `json:"address,omitempty"`
	Invite  string `json:"invite,omitempty"`
	Source  string `json:"source,omitempty"`
	Archive string `json:"archive,omitempty"`
	Enable  bool   `json:"enable,omitempty"`
	Confirm string `json:"confirm,omitempty"`
}
type Result struct {
	Message  string `json:"message,omitempty"`
	File     string `json:"file,omitempty"`
	URL      string `json:"url,omitempty"`
	User     string `json:"user,omitempty"`
	Password string `json:"password,omitempty"`
}

func message(s string) Result { return Result{Message: s} }

func (a *App) cleanupPaused() bool { return a.disablingCleanup.Load() != 0 }

func (a *App) act(cmd Action) (Result, error) {
	// A disable request has already passed authentication. Let it veto
	// removal even when a slow engine restart owns the operations lock.
	// Count overlapping requests so that one cannot undo another's pause.
	if cmd.Kind == "cleanup" && !cmd.Enable {
		a.disablingCleanup.Add(1)
		defer a.disablingCleanup.Add(-1)
	}
	a.op.Lock()
	defer a.op.Unlock()
	if a.ctx.Err() != nil {
		return Result{}, errors.New("应用正在退出")
	}
	p := a.p
	p.Devices = append([]profile.Device(nil), p.Devices...)
	server := p.Role == profile.Server
	if a.cleanupBlocked && !(cmd.Kind == "cleanup" && !cmd.Enable || cmd.Kind == "open") {
		return Result{}, errors.New("清理关闭设置未保存，传输暂停。请修复工作区并重试关闭清理")
	}
	empty := p.Mode == ""
	switch cmd.Kind {
	case "configure":
		if !server || !empty {
			break
		}
		dir, err := profile.ArchiveDir(cmd.Archive)
		if err != nil {
			return Result{}, err
		}
		p.Archive = dir
		p.ArchiveBound, p.Version = true, profile.BoundArchiveVersion
		p.Mode = cmd.Mode
		p.Address = strings.TrimSpace(cmd.Address)
		return message("已建立服务端，请复制配对信息"), a.configure(p)
	case "join":
		if server || !empty {
			break
		}
		mode, addr, id, err := profile.ParseInvitation(cmd.Invite)
		if err != nil {
			return Result{}, err
		}
		dir, err := profile.SourceDir(cmd.Source)
		if err != nil {
			return Result{}, err
		}
		p.Mode, p.Address, p.Source = mode, addr, dir
		p.Devices = []profile.Device{{ID: id, Name: "服务端"}}
		return message("请将本机设备 ID 交给服务端添加"), a.configure(p)
	case "add":
		if !server || empty {
			break
		}
		id, err := profile.NormalizeID(cmd.ID)
		if err != nil {
			return Result{}, err
		}
		p.Devices = append(p.Devices, profile.Device{ID: id, Name: strings.TrimSpace(cmd.Name)})
		return message("已添加设备，正在等待连接"), a.configure(p)
	case "pause", "resume":
		if !server || empty {
			break
		}
		for i, d := range p.Devices {
			if d.ID == cmd.ID {
				p.Devices[i].Paused = cmd.Kind == "pause"
				return message("已更新设备状态"), a.configure(p)
			}
		}
		return Result{}, errors.New("设备不存在")
	case "probe":
		if server || empty {
			break
		}
		w := a.workers[p.Devices[0].ID]
		if w == nil {
			return Result{}, errors.New("发送目录尚未就绪")
		}
		name, err := w.agent.(*transfer.Sender).Probe()
		if err != nil {
			return Result{}, err
		}
		a.trackProbe(name)
		w.wake()
		return Result{Message: "已创建 " + name + "，请等待归档回执", File: name}, nil
	case "cleanup":
		if server || empty {
			break
		}
		if cmd.Enable == (p.Epoch != "") {
			return message("清理设置未改变"), nil
		}
		if cmd.Enable {
			if !a.Snapshot().HasReceipt {
				return Result{}, errors.New("请先发送测试文件并等到归档回执")
			}
			if cmd.Confirm != "DELETE" {
				return Result{}, errors.New("启用后会删除本机原件，请输入 DELETE 确认")
			}
			p.Epoch = transfer.Token()
			if err := a.configure(p); err != nil {
				if a.p.Epoch == p.Epoch {
					return Result{}, fmt.Errorf("自动清理已开启并保存，后台启动异常。已确认的文件仍可能被清理。如需保留原件，请立即关闭清理或执行 client cleanup off。%w", err)
				}
				return Result{}, err
			}
			return message("本次开启后新登记的文件（含目录中尚未登记的原件）会在回执与复核通过后永久删除"), nil
		}
		p.Epoch = ""
		return message("已关闭自动清理，保留现场原件"), a.configure(p)
	case "open":
		if a.Snapshot().Runtime == "service" {
			return Result{}, errors.New("服务模式下请复制路径，在本机资源管理器打开")
		}
		if empty {
			break
		}
		path := folderFor(p)
		if cmd.ID != "" {
			path = ""
			for _, l := range p.Links() {
				if l.ID == cmd.ID {
					path = l.Path
				}
			}
			if path == "" {
				return Result{}, errors.New("设备不存在")
			}
		}
		if st, err := os.Lstat(path); err != nil || !st.IsDir() {
			return Result{}, errors.New("目标目录已移动或被替换，请检查路径")
		}
		return Result{}, transport.OpenLocal(path)
	case "official":
		if a.engine == nil || a.engine.Exited() {
			return Result{}, errors.New("Syncthing 尚未运行")
		}
		return Result{URL: a.engine.URL, User: "sfa", Password: a.engine.Password}, nil
	case "reconnect":
		if empty {
			break
		}
		// A replaced mount invalidates the old os.Root handles. Reopen every
		// worker on an explicit reconnect, even when the device IDs match.
		a.stopWorkers()
		a.disconnect()
		if err := a.prepareSaved(); err != nil {
			a.failed(err)
			return Result{}, err
		}
		if err := a.syncWorkers(a.p); err != nil {
			a.stopWorkers()
			a.failed(err)
			return Result{}, err
		}
		return message("已复核目录并重新启动本机 Syncthing"), a.start()
	}
	return Result{}, errors.New("当前角色或配置状态不支持这项操作")
}

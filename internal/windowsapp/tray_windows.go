package windowsapp

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"syncthing-file-archiver/internal/app"
	"syncthing-file-archiver/internal/profile"
	"syncthing-file-archiver/internal/transport"
)

const (
	dim = iota
	good
	waiting
	problem
)

type observation struct {
	active   bool
	snapshot app.Snapshot
	message  string
	tone     int
}

func describe(s app.Snapshot, err error) observation {
	if err != nil {
		return observation{message: "后台已停止，或正在启动", tone: dim}
	}
	v := observation{active: true, snapshot: s}
	mode := map[string]string{"service": "系统服务", "desktop": "用户后台", "foreground": "前台"}[s.Runtime]
	if mode == "" {
		mode = "运行中"
	}
	ready, total, pending := 0, 0, 0
	failure := false
	for _, d := range s.Devices {
		if d.Paused {
			continue
		}
		total++
		pending += d.Pending
		if d.Connected {
			ready++
		}
		if d.Error != "" {
			failure = true
		}
		if d.Last.NeedsReview() {
			failure = true
		}
	}
	switch {
	case s.Engine == "setup":
		v.message, v.tone = "等待首次配置", waiting
	case s.Engine == "error" || failure:
		v.message, v.tone = "出现问题，请打开面板查看", problem
	case s.DiskWarning != "":
		v.message, v.tone = "磁盘空间提醒", problem
	case s.Engine != "ready":
		v.message, v.tone = "正在启动", waiting
	case s.Error != "":
		v.message, v.tone = "运行提醒，请打开面板查看", waiting
	case total == 0 && len(s.Devices) > 0:
		v.message, v.tone = "设备已全部暂停", dim
	case total == 0:
		v.message, v.tone = "等待添加设备", waiting
	default:
		v.message = fmt.Sprintf("已连接 %d/%d · 待确认 %d", ready, total, pending)
		v.tone = good
		if ready < total {
			v.tone = waiting
		}
	}
	v.message = mode + " · " + v.message
	return v
}

const (
	wmClose           = 0x10
	wmDestroy         = 2
	wmEndSession      = 0x16
	wmQueryEndSession = 0x11
	wmTray            = 0x8001
	wmRefresh         = 0x8002
	wmFinished        = 0x8003
	wmContextMenu     = 0x7b
	wmDoubleClick     = 0x203
	ninKeySelect      = 0x401

	openPanel    = 1
	openFolder   = 2
	reconnect    = 3
	loginToggle  = 4
	stopWorker   = 5
	leaveTray    = 6
	serviceStart = 7
)

type point struct{ X, Y int32 }
type windowMessage struct {
	Window  uintptr
	ID      uint32
	WP, LP  uintptr
	Time    uint32
	Cursor  point
	Private uint32
}
type windowClass struct {
	Size, Style                        uint32
	Proc                               uintptr
	ClassExtra, WindowExtra            int32
	Instance, Icon, Cursor, Background uintptr
	Menu, Name                         *uint16
	SmallIcon                          uintptr
}

type actionResult struct {
	err    error
	silent bool
}

type tray struct {
	installation
	window, taskbar uintptr
	icons           [4]uintptr
	installed, busy bool
	stopping        bool
	info            observation
	latest          atomic.Pointer[observation]
	completed       chan actionResult
	loginFailed     bool
	refresh         chan struct{}
	notify          func(uintptr, *notification) bool
}

var (
	defWindowProc = user.NewProc("DefWindowProcW")
	postMessage   = user.NewProc("PostMessageW")
	destroyWindow = user.NewProc("DestroyWindow")
)

func (i installation) tray(login bool) error {
	t := &tray{installation: i, notify: notifyIcon,
		info:      observation{message: "正在连接本机后台", tone: waiting},
		completed: make(chan actionResult, 1), refresh: make(chan struct{}, 1)}
	closed := make(chan struct{})
	defer close(closed)
	return t.messageLoop(func() {
		go t.observe(closed)
		t.action(func() error { return i.activate(!login) }, login)
	})
}

// The message loop and icon lifetime are confined to one OS thread.
func (t *tray) messageLoop(start func()) error {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	for tone := range t.icons {
		icon, err := newIcon(tone)
		if err != nil {
			return err
		}
		t.icons[tone] = icon
		defer user.NewProc("DestroyIcon").Call(icon)
	}
	instance, _, e := kernel.NewProc("GetModuleHandleW").Call(0)
	if instance == 0 {
		return e
	}
	t.taskbar, _, _ = user.NewProc("RegisterWindowMessageW").Call(uintptr(unsafe.Pointer(wide("TaskbarCreated"))))
	class := windowClass{Instance: instance, Name: wide(t.name + "-tray"), Proc: syscall.NewCallback(t.wndProc)}
	class.Size = uint32(unsafe.Sizeof(class))
	atom, _, e := user.NewProc("RegisterClassExW").Call(uintptr(unsafe.Pointer(&class)))
	if atom == 0 {
		return e
	}
	defer user.NewProc("UnregisterClassW").Call(atom, instance)
	// A hidden top-level window also receives the Explorer restart broadcast.
	wnd, _, e := user.NewProc("CreateWindowExW").Call(0, atom, 0, 0, 0, 0, 0, 0, 0, 0, instance, 0)
	if wnd == 0 {
		return e
	}
	t.window = wnd
	defer t.remove()
	t.update()
	start()
	var msg windowMessage
	get := user.NewProc("GetMessageW")
	translate := user.NewProc("TranslateMessage")
	dispatch := user.NewProc("DispatchMessageW")
	for {
		ret, _, e := get.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(ret) == -1 {
			return e
		}
		if ret == 0 {
			return nil
		}
		translate.Call(uintptr(unsafe.Pointer(&msg)))
		dispatch.Call(uintptr(unsafe.Pointer(&msg)))
	}
}

func (v observation) period() time.Duration {
	if v.active && v.snapshot.Engine == "ready" && v.snapshot.Error == "" && v.tone != problem {
		for _, d := range v.snapshot.Devices {
			if !d.Paused && (d.Pending > 0 || d.State == "syncing" || d.State == "scanning") {
				return 5 * time.Second
			}
		}
		return 20 * time.Second
	}
	return 5 * time.Second
}

func (t *tray) requestRefresh() {
	select {
	case t.refresh <- struct{}{}:
	default:
	}
}

func (t *tray) observe(closed <-chan struct{}) {
	ticker := time.NewTimer(0)
	defer ticker.Stop()
	for {
		previous := t.latest.Load()
		v := describe(app.LocalStatus(t.role))
		// Ignore an in-flight response from a worker stopped while polling.
		if t.latest.CompareAndSwap(previous, &v) {
			postMessage.Call(t.window, wmRefresh, 0, 0)
		}
		ticker.Reset(v.period())
		select {
		case <-closed:
			return
		case <-ticker.C:
		case <-t.refresh:
		}
	}
}

// Blocking HTTP, SCM and browser operations never run on the window thread.
func (t *tray) action(f func() error, silent bool) {
	if t.busy {
		return
	}
	t.busy = true
	go func() {
		t.completed <- actionResult{f(), silent}
		postMessage.Call(t.window, wmFinished, 0, 0)
	}()
}

func (t *tray) stop(f func() error) {
	if t.busy {
		return
	}
	t.stopping = true
	t.info.message, t.info.tone = "正在停止后台传输", waiting
	t.update()
	t.action(f, false)
}

func (t *tray) wndProc(hwnd, msg, wp, lp uintptr) uintptr {
	switch {
	case msg == t.taskbar && msg != 0:
		t.installed = false
		t.update()
	case msg == wmRefresh:
		if v := t.latest.Load(); v != nil && !t.stopping {
			t.info = *v
			if v.active {
				t.loginFailed = false
			}
			if t.loginFailed {
				t.info.message, t.info.tone = "登录启动失败，双击图标重试", problem
			}
			t.update()
		}
	case msg == wmFinished:
		select {
		case result := <-t.completed:
			t.busy = false
			if t.stopping {
				t.stopping = false
				v := observation{message: "后台已停止", tone: dim}
				if result.err != nil {
					v = t.info
					v.message, v.tone = "停止未完成，请检查后台状态", problem
				}
				t.latest.Store(&v)
				t.info = v
				t.update()
			}
			if result.silent {
				t.loginFailed = result.err != nil
			}
			t.requestRefresh()
			if result.err != nil && !result.silent {
				alert(t.role, result.err.Error())
			}
		default:
		}
	case msg == wmTray:
		switch uint16(lp) {
		case wmDoubleClick, ninKeySelect:
			t.action(func() error { return t.activate(true) }, false)
		case wmContextMenu:
			t.menu(int32(int16(wp)), int32(int16(wp>>16)))
		case 0x205: // Fallback for a shell supporting only version 3.
			var p point
			user.NewProc("GetCursorPos").Call(uintptr(unsafe.Pointer(&p)))
			t.menu(p.X, p.Y)
		}
	case msg == wmQueryEndSession:
		return 1
	case msg == wmEndSession && wp != 0:
		if !t.stopping && t.info.active && t.info.snapshot.Runtime == "desktop" {
			// Ask only our own user worker to finish, never stop an SCM job.
			done := make(chan struct{})
			go func() { _, _ = app.LocalAction(t.role, app.Action{Kind: "stop"}); close(done) }()
			select {
			case <-done:
			case <-time.After(1500 * time.Millisecond):
			}
		}
		destroyWindow.Call(hwnd)
	case msg == wmClose:
		destroyWindow.Call(hwnd)
	case msg == wmDestroy:
		t.remove()
		user.NewProc("PostQuitMessage").Call(0)
	default:
		n, _, _ := defWindowProc.Call(hwnd, msg, wp, lp)
		return n
	}
	return 0
}

func (t *tray) menu(x, y int32) {
	t.requestRefresh()
	menu, _, err := user.NewProc("CreatePopupMenu").Call()
	if menu == 0 {
		alert(t.role, err.Error())
		return
	}
	defer user.NewProc("DestroyMenu").Call(menu)
	add := func(id uintptr, label string, enabled, checked bool) {
		var flags uintptr
		if label == "" {
			flags = 0x800
		} // MF_SEPARATOR
		if !enabled {
			flags |= 1
		} // MF_GRAYED
		if checked {
			flags |= 8
		}
		user.NewProc("AppendMenuW").Call(menu, flags, id, uintptr(unsafe.Pointer(wide(label))))
	}
	sep := func() { add(0, "", true, false) }
	v := t.info
	idle := !t.busy
	installed, serviceErr := t.registered()
	if v.snapshot.Runtime == "service" {
		installed = true
	}
	on, loginErr := t.loginEnabled()
	add(0, caption(t.role), false, false)
	add(0, v.message, false, false)
	sep()
	switch {
	case v.active:
		add(openPanel, "打开管理面板", idle, false)
	case installed:
		add(serviceStart, "启动 Windows 服务（需权限）", idle, false)
	default:
		add(openPanel, "启动后台并打开面板", idle, false)
	}
	folder := "打开发送目录"
	if t.role == profile.Server {
		folder = "打开归档目录"
	}
	configured := v.active && v.snapshot.Mode != ""
	add(openFolder, folder, configured && idle, false)
	add(reconnect, "重新连接 Syncthing", configured && idle, false)
	sep()
	if installed && !on {
		add(0, "开机启动由 Windows 服务管理", false, false)
	} else {
		add(loginToggle, "登录 Windows 后启动", idle, on)
	}
	if v.active {
		label := "停止后台传输…"
		if v.snapshot.Runtime == "service" {
			label = "停止 Windows 服务…"
		}
		add(stopWorker, label, idle, false)
	}
	add(leaveTray, "退出托盘（不停止传输）", true, false)
	user.NewProc("SetForegroundWindow").Call(t.window)
	choice, _, _ := user.NewProc("TrackPopupMenu").Call(menu, 0x182, uintptr(x), uintptr(y), 0, t.window, 0)
	postMessage.Call(t.window, 0, 0, 0)
	switch choice {
	case openPanel:
		t.action(func() error { return t.activate(true) }, false)
	case serviceStart:
		t.action(func() error { return ServiceCommand(t.role, []string{"start"}) }, false)
	case openFolder:
		t.action(func() error { return t.openData(v.snapshot) }, false)
	case reconnect:
		t.action(func() error { _, err := app.LocalAction(t.role, app.Action{Kind: "reconnect"}); return err }, false)
	case loginToggle:
		if loginErr != nil {
			alert(t.role, loginErr.Error())
			return
		}
		if serviceErr != nil && !on {
			alert(t.role, serviceErr.Error())
			return
		}
		if !on && !confirm(t.role, "让当前用户登录 Windows 时静默启动 SFA？\n\n注销后传输停止。需要无人登录也能传输时，请安装 Windows 服务。") {
			return
		}
		t.action(func() error { return t.setLogin(!on) }, false)
	case stopWorker:
		if !confirm(t.role, "确定停止后台传输？\n\n未确认的原件会保留。下次启动后继续处理。") {
			return
		}
		t.stop(func() error {
			if v.snapshot.Runtime == "service" {
				return ServiceCommand(t.role, []string{"stop"})
			}
			_, err := app.LocalAction(t.role, app.Action{Kind: "stop"})
			return err
		})
	case leaveTray:
		destroyWindow.Call(t.window)
	}
}

func (i installation) openData(s app.Snapshot) error {
	if s.Mode == "" || !localPath(s.Path) || filepath.Clean(s.Path) != s.Path {
		return errors.New("数据目录不可用，请检查配置")
	}
	st, err := os.Lstat(s.Path)
	if err != nil || !st.IsDir() {
		return errors.New("找不到本机数据目录，或目录已被替换")
	}
	return transport.OpenLocal(s.Path)
}

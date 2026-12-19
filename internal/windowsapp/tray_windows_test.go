package windowsapp

import (
	"slices"
	"strings"
	"syscall"
	"testing"
	"time"

	"syncthing-file-archiver/internal/app"
	"syncthing-file-archiver/internal/profile"
)

func TestTrayObservationPeriod(t *testing.T) {
	s := app.Snapshot{Runtime: "desktop", Engine: "ready", Devices: []app.DeviceState{{Connected: true}}}
	if got := describe(s, nil).period(); got != 20*time.Second {
		t.Fatal("idle", got)
	}
	s.Devices[0].Pending = 1
	if got := describe(s, nil).period(); got != 5*time.Second {
		t.Fatal("active", got)
	}
	s.Devices[0].Pending = 0
	s.DiskWarning = "full"
	if got := describe(s, nil).period(); got != 5*time.Second {
		t.Fatal("warning", got)
	}
	tr := tray{refresh: make(chan struct{}, 1)}
	for range 500 {
		tr.requestRefresh()
	}
	if len(tr.refresh) != 1 {
		t.Fatal("menu/action refresh not coalesced")
	}
}

func TestStopKeepsTrayBusyUntilReleased(t *testing.T) {
	tr := &tray{installation: installation{role: profile.Server, name: "SFA-hidden-stop-test"},
		completed: make(chan actionResult, 1), refresh: make(chan struct{}, 1)}
	tr.info = describe(app.Snapshot{Runtime: "desktop", Engine: "ready"}, nil)
	old := tr.info
	tr.latest.Store(&old)
	unblock := make(chan struct{})
	tr.notify = func(uintptr, *notification) bool { return true }
	err := tr.messageLoop(func() {
		go func() {
			select {
			case <-tr.refresh:
			case <-time.After(3 * time.Second):
				t.Error("tray never completed the pending stop")
			}
			postMessage.Call(tr.window, wmClose, 0, 0)
		}()
		tr.stop(func() error { <-unblock; return nil })
		tr.wndProc(tr.window, wmRefresh, 0, 0)
		if !tr.busy || !tr.stopping || tr.info.message != "正在停止后台传输" {
			t.Error("prematurely offered restart", tr.info.message)
		}
		close(unblock)
	})
	if err != nil {
		t.Fatal(err)
	}
	if tr.info.message != "后台已停止" || tr.info.active || tr.stopping || tr.busy {
		t.Error("next launch still unavailable")
	}
	if tr.latest.CompareAndSwap(&old, &old) {
		t.Error("outdated poll could overwrite the stopped state")
	}
}

// Exercise a real hidden Win32 window and callback/message pump. Only the
// Explorer notification boundary is substituted: there is no icon on the
// user's taskbar, foreground window, login entry, service or worker process.
func TestHiddenWindowAndExplorerRestart(t *testing.T) {
	var events []uintptr
	tr := &tray{installation: installation{role: profile.Server, name: "SFA-hidden-message-test"}}
	tr.notify = func(op uintptr, n *notification) bool {
		events = append(events, op)
		if n.Window == 0 || n.Icon == 0 || n.Message != wmTray {
			t.Error("incomplete tray notification")
		}
		if op == 1 && !strings.Contains(syscall.UTF16ToString(n.Tip[:]), "1/1") {
			t.Error("status tooltip was not updated")
		}
		if op == 4 && n.Version != 4 {
			t.Error("keyboard notification protocol missing")
		}
		return true
	}
	err := tr.messageLoop(func() {
		if visible, _, _ := user.NewProc("IsWindowVisible").Call(tr.window); visible != 0 {
			t.Error("tray window unexpectedly visible")
		}
		if tr.taskbar == 0 {
			t.Error("missing Explorer restart hook")
		}
		info := describe(app.Snapshot{Runtime: "desktop", Engine: "ready", Devices: []app.DeviceState{{Connected: true}}}, nil)
		tr.latest.Store(&info)
		for _, event := range []uintptr{wmRefresh, tr.taskbar, wmClose} {
			if ok, _, e := postMessage.Call(tr.window, event, 0, 0); ok == 0 {
				t.Error(e)
				destroyWindow.Call(tr.window)
				return
			}
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(events, []uintptr{0, 4, 1, 0, 4, 2}) || tr.installed {
		t.Fatal("Explorer event sequence", events)
	}
}

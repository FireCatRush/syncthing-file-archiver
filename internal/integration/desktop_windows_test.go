package integration

import (
	"debug/pe"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"unsafe"

	"syncthing-file-archiver/internal/app"
)

// Never open a real tray, browser, login entry or SCM service. Both roles
// use an extracted package, fresh identities and a local loopback listener.
func TestWindowsBackground(t *testing.T) {
	packageDir(t)
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	s := install(t, "server", nativeFiles(t, "server"))
	a := install(t, "client", nativeFiles(t, "client"))
	s.cli("setup", "--mode", "direct", "--address", addr)
	server := launchWatch(t, s)
	a.cli("setup", "--invite", server.Invite)
	initial := launchWatch(t, a)
	s.cli("add", initial.ID, "桌面测试")
	a.until("first connection", func(v app.Snapshot) bool { return len(v.Devices) == 1 && v.Devices[0].Connected })
	interruptTestWorker(t, a)
	restored := a.until("worker recovery", func(v app.Snapshot) bool {
		return v.Runtime == "desktop" && v.Engine == "ready" && v.StartedAt.After(initial.StartedAt)
	})
	if restored.ID != initial.ID || restored.Cleanup {
		t.Fatal("restart changed identity or cleanup policy")
	}
	a.cli("probe")
	a.until("archive after restart", func(v app.Snapshot) bool {
		for _, e := range v.Activity {
			if e.Stage == "KEEP" && exists(filepath.Join(a.dir, "Drop", e.File)) && exists(filepath.Join(s.dir, "Archive", "桌面测试", e.File)) {
				return true
			}
		}
		return false
	})
	for _, inst := range []*instance{a, s} {
		inst.stop() // waits for the supervisor to exit, not just the HTTP listener
		if _, live := inst.status(); live || exists(filepath.Join(inst.dir, "state", "session.json")) {
			t.Fatal("explicit stop was ignored")
		}
	}
}

func launchWatch(t *testing.T, i *instance) app.Snapshot {
	t.Helper()
	exe := filepath.Join(i.dir, "SFA.exe")
	file, err := pe.Open(exe)
	if err != nil {
		t.Fatal(err)
	}
	hdr, ok := file.OptionalHeader.(*pe.OptionalHeader64)
	file.Close()
	if !ok || hdr.Subsystem != pe.IMAGE_SUBSYSTEM_WINDOWS_GUI {
		t.Fatal("expected a Windows GUI launcher")
	}
	i.cli("service", "status")
	cmd := exec.Command(exe, "--watch")
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd.Stderr = writer
	err = cmd.Start()
	// Simulate closing the initiating tray. Background recovery must not
	// depend on its original stderr pipe being available.
	reader.Close()
	writer.Close()
	if err != nil {
		t.Fatal(err)
	}
	i.child = cmd
	i.done = make(chan error, 1)
	go func() { i.done <- cmd.Wait() }()
	return i.until("managed Windows startup", func(v app.Snapshot) bool {
		return v.Engine == "ready" && v.Runtime == "desktop" && v.Platform == "windows"
	})
}

// Only terminate the direct worker child of this test's live supervisor.
// Confirm the complete path under t.TempDir on the very same kernel handle.
func interruptTestWorker(t *testing.T, i *instance) {
	t.Helper()
	snapshot, err := syscall.CreateToolhelp32Snapshot(syscall.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer syscall.CloseHandle(snapshot)
	var p syscall.ProcessEntry32
	p.Size = uint32(unsafe.Sizeof(p))
	// Windows CI may spell TEMP using the short 8.3 account alias.
	want, err := filepath.EvalSymlinks(filepath.Join(i.dir, "SFA.exe"))
	if err != nil {
		t.Fatal(err)
	}
	for err = syscall.Process32First(snapshot, &p); err == nil; err = syscall.Process32Next(snapshot, &p) {
		if p.ParentProcessID != uint32(i.child.Process.Pid) || !strings.EqualFold(syscall.UTF16ToString(p.ExeFile[:]), "SFA.exe") {
			continue
		}
		h, e := syscall.OpenProcess(0x1000|syscall.PROCESS_TERMINATE, false, p.ProcessID)
		if e != nil {
			t.Fatal(e)
		}
		defer syscall.CloseHandle(h)
		var path [32768]uint16
		n := uint32(len(path))
		ok, _, e := syscall.NewLazyDLL("kernel32.dll").NewProc("QueryFullProcessImageNameW").Call(uintptr(h), 0, uintptr(unsafe.Pointer(&path[0])), uintptr(unsafe.Pointer(&n)))
		if ok == 0 {
			t.Fatal(e)
		}
		actual, err := filepath.EvalSymlinks(syscall.UTF16ToString(path[:n]))
		if err != nil || !strings.EqualFold(actual, want) {
			t.Fatal("refusing to interrupt a different application")
		}
		if e = syscall.TerminateProcess(h, 1); e != nil {
			t.Fatal(e)
		}
		return
	}
	if err != nil && !errors.Is(err, syscall.ERROR_NO_MORE_FILES) {
		t.Fatal(err)
	}
	t.Fatal("isolated worker not found")
}

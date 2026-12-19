package windowsapp

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"syncthing-file-archiver/internal/app"
	"syncthing-file-archiver/internal/profile"
)

// Distinguish a reported error from an abrupt TerminateProcess exit (often 1).
const workerError = 78

// Run only presents dialogs for interactive launches. Background failures go
// to the launching process. A login or SCM start must never need a desktop.
func Run(args []string) int {
	i, err := current()
	if err == nil {
		err = os.Chdir(i.dir)
	}
	if err == nil {
		switch {
		case len(args) == 0:
			err = i.desktop(false)
		case len(args) != 1:
			err = errors.New("请双击 SFA.exe 打开面板")
		case args[0] == "--login":
			err = i.desktop(true)
		case args[0] == "--watch":
			err = i.supervise()
		case args[0] == "--background":
			err = i.background()
		case args[0] == "--service":
			err = i.dispatch()
		default:
			err = errors.New("请双击 SFA.exe 打开面板")
		}
	}
	if err != nil {
		if len(args) == 0 {
			alert(i.role, err.Error())
		} else {
			fmt.Fprintln(os.Stderr, err)
		}
		if len(args) == 1 && args[0] == "--background" {
			return workerError
		}
		return 1
	}
	return 0
}

func (i installation) configured() error {
	// A removable data volume can appear after logon. Let the running
	// worker report and retry unavailable paths; never recreate them here.
	_, err := profile.ReadConfigured(i.role)
	if errors.Is(err, os.ErrNotExist) {
		return errors.New("请先打开管理面板完成配置，再启用自动启动")
	}
	return err
}

func (i installation) desktop(login bool) error {
	h, first, err := i.singleton("tray")
	if err != nil {
		return err
	}
	defer syscall.CloseHandle(h)
	if !first {
		if login {
			return nil
		}
		return i.activate(true)
	}
	return i.tray(login)
}

// CheckForeground is called while the CLI holds the directory lock. Use
// the same identity as SCM even when the optional GUI binary is missing.
func CheckForeground(role profile.Role) error {
	root, err := executableRoot()
	if err != nil {
		return err
	}
	return checkService(role, installationFor(root, role).registered)
}

func checkService(role profile.Role, registered func() (bool, error)) error {
	exists, err := registered()
	if err != nil {
		return err
	}
	if exists {
		return fmt.Errorf("本目录由 Windows 服务管理，请使用 .\\%s.exe service start 启动", role)
	}
	return nil
}

func (i installation) background() error {
	if err := checkService(i.role, i.registered); err != nil {
		return err
	}
	return app.RunManaged(context.Background(), i.role, "desktop")
}

func (i installation) hiddenCommand(arg string) *exec.Cmd {
	c := exec.Command(i.exe, arg)
	c.Dir = i.dir
	c.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x08000000} // CREATE_NO_WINDOW
	return c
}

// A stop releases the worker's directory lock slightly before its supervisor
// exits. A quick restart must wait for that supervisor to retire, or reuse
// an authenticated live worker. Close each duplicate handle before waiting:
// a mutex exists until the last process closes its handle.
func (i installation) claimWatch(ready func() bool, until time.Time) (syscall.Handle, error) {
	for {
		h, first, err := i.singleton("watch")
		if err != nil || first {
			return h, err
		}
		syscall.CloseHandle(h)
		if ready() {
			return 0, nil
		}
		if !time.Now().Before(until) {
			return 0, errors.New("上一次后台进程仍未就绪或退出，请稍后重试")
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// The tray may leave at any time. A small independent owner waits for the
// worker process; losing the browser or tray cannot terminate a transfer.
// The worker exits successfully for an explicit stop, including a stop
// requested through the CLI. Repeated startup failures have a finite budget.
func (i installation) supervise() error {
	h, err := i.claimWatch(func() bool {
		_, err := app.LocalStatus(i.role)
		return err == nil
	}, time.Now().Add(50*time.Second))
	if err != nil || h == 0 {
		return err
	}
	defer syscall.CloseHandle(h)
	return supervise(func() error {
		if _, err := app.LocalStatus(i.role); err == nil {
			return nil
		}
		if ok, e := i.registered(); e != nil {
			return e
		} else if ok {
			return nil
		}
		cmd := i.hiddenCommand("--background")
		// The worker is never coupled to the tray's pipe or the lifetime
		// of a launching terminal. Forward only bounded startup failures.
		var note startupNote
		cmd.Stderr = &note
		err := cmd.Run()
		if err != nil && note.buf.Len() != 0 {
			return fmt.Errorf("%w: %s", err, strings.TrimSpace(note.buf.String()))
		}
		return err
	}, time.Now, time.Sleep)
}

type startupNote struct{ buf bytes.Buffer }

func (s *startupNote) Write(p []byte) (int, error) {
	n := min(len(p), 4096-s.buf.Len())
	s.buf.Write(p[:n])
	return len(p), nil
}

func supervise(run func() error, now func() time.Time, wait func(time.Duration)) error {
	delays := []time.Duration{3 * time.Second, 10 * time.Second, 30 * time.Second}
	failures := 0
	for {
		start := now()
		err := run()
		if err == nil {
			return nil
		}
		elapsed := now().Sub(start)
		if elapsed >= 3*time.Minute {
			failures = 0
		}
		// A configuration/permission error before the worker started is
		// actionable immediately. Other process deaths can be retried.
		var exit interface{ ExitCode() int }
		if !errors.As(err, &exit) || (exit.ExitCode() == workerError && elapsed < 2*time.Second) || failures == len(delays) {
			return err
		}
		wait(delays[failures])
		failures++
	}
}

func (i installation) activate(open bool) error {
	if _, err := app.LocalStatus(i.role); err != nil {
		installed, e := i.registered()
		if e != nil {
			return e
		}
		if installed {
			if !open {
				return nil
			} // Signing in never starts a deliberately stopped service.
			return errors.New("Windows 服务尚未就绪，请在服务管理器中检查 " + i.name + " 的状态")
		}
		if !open {
			if err := i.configured(); err != nil {
				return err
			}
		}
		if err := i.launch(); err != nil {
			return err
		}
	}
	if open {
		if err := app.OpenPanel(i.role); err != nil {
			return fmt.Errorf("无法打开本机面板，请检查默认浏览器，或稍后从托盘重试：%w", err)
		}
	}
	return nil
}

func (i installation) launch() error {
	cmd := i.hiddenCommand("--watch")
	var output bytes.Buffer
	cmd.Stderr = &output
	if err := cmd.Start(); err != nil {
		return err
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	deadline := time.NewTimer(55 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(250 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ticker.C:
			if _, err := app.LocalStatus(i.role); err == nil {
				return nil
			}
		case err := <-done:
			if err != nil {
				if msg := strings.TrimSpace(output.String()); msg != "" {
					return fmt.Errorf("后台启动失败。\n%.500s", msg)
				}
				return fmt.Errorf("后台启动失败，请检查目录权限和程序完整性：%w", err)
			}
			// A duplicate supervisor now waits for an authenticated owner
			// before exiting. Never spend the launch timeout on a dead one.
			if _, err := app.LocalStatus(i.role); err != nil {
				return errors.New("后台已停止，请重新启动或检查 Windows 服务状态")
			}
			return nil
		case <-deadline.C:
			return errors.New("后台尚未就绪。请检查可用空间、目录权限与同目录下的程序，稍后从托盘重试")
		}
	}
}

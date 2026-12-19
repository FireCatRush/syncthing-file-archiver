package systemd

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"syncthing-file-archiver/internal/app"
	"syncthing-file-archiver/internal/profile"
)

func (m manager) flag() string {
	if m.user {
		return " --user"
	}
	return ""
}

func (m manager) systemctl(privileged bool, args ...string) *exec.Cmd {
	if m.user {
		args = append([]string{"--user"}, args...)
	}
	return command(privileged && !m.user, control, append([]string{"--no-pager"}, args...)...)
}

func (m manager) ctl(privileged bool, args ...string) error {
	if err := m.systemctl(privileged, args...).Run(); err != nil {
		return fmt.Errorf("systemctl%s %s 未完成：%w", m.flag(), strings.Join(args, " "), err)
	}
	return nil
}

type unitState struct {
	load, active, fragment string
	pid                    int
}

func (u unitState) absent() bool {
	return u.load == "not-found" && u.active == "inactive" && u.fragment == "" && u.pid == 0
}

func (u unitState) summary(user bool) string {
	scope := "系统服务"
	if user {
		scope = "用户服务"
	}
	state := map[string]string{
		"active": "运行中", "activating": "启动中", "inactive": "已停止",
		"deactivating": "停止中", "failed": "启动或运行失败",
	}[u.active]
	if state == "" {
		state = u.active
	}
	return fmt.Sprintf("%s · %s。连接和归档回执请用 ./client status 查看。", scope, state)
}

func parseState(out string) (unitState, error) {
	var u unitState
	for line := range strings.SplitSeq(out, "\n") {
		key, value, _ := strings.Cut(line, "=")
		switch key {
		case "LoadState":
			u.load = value
		case "ActiveState":
			u.active = value
		case "FragmentPath":
			u.fragment = value
		case "MainPID":
			pid, err := strconv.Atoi(value)
			if err != nil || pid < 0 {
				return u, errors.New("无法确认 systemd 的主进程编号")
			}
			u.pid = pid
		}
	}
	if u.load == "" || u.active == "" {
		return u, errors.New("无法确认 systemd 的单元状态")
	}
	return u, nil
}

func (m manager) inspect() (unitState, error) {
	cmd := m.systemctl(false, "show", name, "-p", "LoadState,ActiveState,FragmentPath,MainPID")
	cmd.Stdout = nil
	out, err := cmd.Output()
	if err != nil {
		return unitState{}, fmt.Errorf("无法访问 systemd，请检查 systemctl%s status %s：%w", m.flag(), name, err)
	}
	return parseState(string(out))
}

// Do not operate on a distribution service, a higher-priority override or
// a different user's manager simply because the unit name matches.
func (m manager) matches(u unitState) error {
	if u.load == "loaded" {
		if u.fragment == m.file() {
			return nil
		}
		a, ea := os.Stat(u.fragment)
		b, eb := os.Stat(m.file())
		if ea == nil && eb == nil && os.SameFile(a, b) {
			return nil
		}
	}
	return fmt.Errorf("systemd 加载的单元与 %s 不符，请核对 systemctl%s show %s -p FragmentPath", m.file(), m.flag(), name)
}

func (m manager) bound() (unitState, error) {
	u, err := m.inspect()
	if err != nil {
		return u, err
	}
	return u, m.matches(u)
}

func (u unitState) checkInstance(s app.Snapshot) error {
	if u.active != "active" || u.pid <= 0 || s.Runtime != "systemd" || s.PID != u.pid {
		return errors.New("本机运行的客户端与该服务的主进程不符，请核对 ./client status 和服务启动方式")
	}
	if s.Engine != "ready" {
		return errors.New("进程已启动，但本机传输尚未就绪。请运行 ./client status 检查目录和挂载")
	}
	return nil
}

func (m manager) ready() error {
	deadline := time.Now().Add(55 * time.Second)
	for time.Now().Before(deadline) {
		u, err := m.bound()
		if err != nil {
			return err
		}
		if u.active == "failed" || u.active == "inactive" {
			break
		}
		if u.active == "active" && u.pid > 0 {
			if s, e := app.LocalStatus(profile.Client); e == nil && s.Engine != "starting" {
				if err = u.checkInstance(s); err != nil {
					return err
				}
				fmt.Println("本机传输已启动。运行 ./client status 查看连接，配对后运行 ./client probe --wait 验证归档回执。")
				return nil
			}
		}
		time.Sleep(time.Second)
	}
	return fmt.Errorf("服务未就绪，请查看 ./client doctor 和 journalctl%s -u %s", m.flag(), name)
}

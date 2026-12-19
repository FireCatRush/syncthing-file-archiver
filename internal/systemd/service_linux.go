// Package systemd installs only this client's unit. The client always runs
// under the file producer's account, never as root. The privileged helper
// gets fixed program names, a fixed destination and no shell command.
package systemd

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"unicode"

	"syncthing-file-archiver/internal/profile"
	"syncthing-file-archiver/internal/transfer"
	"syncthing-file-archiver/internal/transport"
	"syncthing-file-archiver/internal/upstream"
)

const name = "sfa-client.service"
const systemUnits = "/etc/systemd/system"
const control = "/usr/bin/systemctl"
const help = `./client service install             开机启动，使用 sudo 写入系统服务，仍以当前用户运行
./client service install --user      当前用户登录后启动，不需要 sudo
./client service print [--user]      只查看将使用的单元文件
./client service status [--user]     查看是否启动、是否启用
./client service start|stop|restart [--user]
./client service uninstall [--user]  停止并移除服务，保留程序、配对和全部数据
同一目录仅选一种启动方式，切换前请先卸载原服务。
首次使用先运行 ./client setup，或直接运行 ./install.sh。不要用 sudo 启动 client。`

type manager struct {
	user        bool
	uid         int
	root, units string
}

func (m manager) file() string { return filepath.Join(m.units, name) }
func (m manager) marker() string {
	return "# Managed by SFA 3 · " + transfer.Hash(fmt.Sprintf("%d/%t/%s", m.uid, m.user, m.root)) + "\n"
}

func validPath(p string) bool {
	return filepath.IsAbs(p) && filepath.Clean(p) == p && p != "/" && strings.IndexFunc(p, unicode.IsControl) < 0
}

func quoted(s string) string {
	// systemd unit paths are not shell commands. Quote spaces, backslashes
	// and quotes as one token. Percent is a unit specifier even in quotes.
	return strconv.Quote(strings.ReplaceAll(s, "%", "%%"))
}

func (m manager) execLine() string {
	// ':' suppresses variable expansion. The client changes the working
	// directory using its own executable, as in interactive mode.
	return "ExecStart=:" + quoted(filepath.Join(m.root, "client")) + " service run"
}

func (m manager) render(source string) ([]byte, error) {
	if m.uid <= 0 || !validPath(m.root) || !validPath(source) {
		return nil, errors.New("请用非 root 采集账号和不含控制字符的绝对路径安装服务")
	}
	var out strings.Builder
	out.WriteString(m.marker())
	// The executable and identity must live on a ready disk. A separate
	// data volume may mount later. The app checks its ownership marker
	// and retries while keeping status and diagnostics available.
	fmt.Fprintf(&out, "[Unit]\nDescription=Syncthing File Archiver client\nAfter=network.target\nRequiresMountsFor=%s\n", quoted(m.root))
	out.WriteString("StartLimitIntervalSec=180\nStartLimitBurst=5\n\n[Service]\nType=simple\n")
	target := "default.target"
	if !m.user {
		fmt.Fprintf(&out, "User=%d\n", m.uid)
		target = "multi-user.target"
	}
	out.WriteString(m.execLine() + "\n")
	out.WriteString("UMask=0077\nNoNewPrivileges=yes\nRestart=on-failure\nRestartSec=5\nKillMode=mixed\nTimeoutStopSec=45\nStandardOutput=null\nStandardError=journal\n\n[Install]\nWantedBy=" + target + "\n")
	return []byte(out.String()), nil
}

func command(privileged bool, program string, args ...string) *exec.Cmd {
	if privileged {
		args = append([]string{"--", program}, args...)
		program = "/usr/bin/sudo"
	}
	cmd := exec.Command(program, args...)
	cmd.Stderr = os.Stderr
	cmd.Stdout = os.Stdout
	return cmd
}

func (m manager) prepareInstall(p profile.Profile, current []byte) error {
	if _, err := upstream.Verify(); err != nil {
		return err
	}
	if err := p.Validate(); err != nil {
		return err
	}
	if err := transfer.PrepareDrop(p.Source, p.Self, false); err != nil {
		return err
	}
	for _, file := range []string{"state/syncthing/cert.pem", "state/syncthing/key.pem"} {
		if info, err := os.Lstat(file); err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			return errors.New("身份文件缺失，请恢复原状态目录")
		}
	}
	data, err := m.render(p.Source)
	if err != nil {
		return err
	}
	if current != nil && !bytes.Equal(current, data) {
		return errors.New("已有单元的内容不同，请核对并卸载旧服务后再安装")
	}
	lock, err := transport.Acquire()
	if err != nil {
		return errors.New("客户端仍在运行或目录无法独占，请查看 ./client status，先停止当前实例再安装")
	}
	defer lock.Close()
	if current == nil {
		u, err := m.inspect()
		if err != nil {
			return err
		}
		if !u.absent() {
			return errors.New("系统中存在同名服务，请先用 systemctl 检查")
		}
		fmt.Println("安装服务单元", m.file())
		if err := m.writeFile(data); err != nil {
			return fmt.Errorf("写入单元失败：%w", err)
		}
	}
	if err = m.ctl(true, "daemon-reload"); err != nil {
		return fmt.Errorf("%w。服务文件已写入，可在恢复 systemd 后重新安装，或用 ./client service uninstall%s 撤销", err, m.flag())
	}
	if err = m.unchanged(data); err != nil {
		return err
	}
	_, err = m.bound()
	return err
}

func (m manager) install(p profile.Profile, current []byte) error {
	if err := m.prepareInstall(p, current); err != nil {
		return err
	}
	// prepareInstall released the instance lock for the new worker.
	// Keep the cross-scope administration lock through ready().
	if err := m.ctl(true, "enable", "--now", name); err != nil {
		return fmt.Errorf("%w。配置已保留，请核对 ./client service status%s，或用 ./client service uninstall%s 撤销", err, m.flag(), m.flag())
	}
	if m.user {
		fmt.Println("使用用户服务。默认需登录，未自动启用 linger。无人登录开机优先使用系统服务。")
	} else {
		fmt.Printf("系统服务已启用，运行账号 UID %d。\n", m.uid)
	}
	return m.ready()
}

func Command(args []string) error {
	if len(args) == 0 || len(args) == 1 && (args[0] == "help" || args[0] == "--help" || args[0] == "-h") {
		fmt.Println(help)
		return nil
	}
	user := len(args) == 2 && args[1] == "--user"
	if len(args) != 1 && !user {
		return errors.New(help)
	}
	op := args[0]
	switch op {
	case "install", "print", "status", "start", "stop", "restart", "uninstall":
	default:
		return errors.New(help)
	}
	if os.Geteuid() == 0 || os.Getuid() != os.Geteuid() {
		return errors.New("请退出 root 身份，以采集文件的普通用户运行。系统服务安装会单独请求 sudo")
	}
	root, err := os.Getwd()
	if err != nil {
		return err
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return err
	}
	m, err := newManager(root, os.Geteuid(), user)
	if err != nil {
		return err
	}
	var p profile.Profile
	if op == "install" || op == "print" {
		p, err = profile.ReadConfigured(profile.Client)
		if err != nil {
			return fmt.Errorf("请先运行 ./client setup 完成配对：%w", err)
		}
	}
	if op == "print" {
		data, e := m.render(p.Source)
		if e == nil {
			_, e = os.Stdout.Write(data)
		}
		return e
	}
	if _, err = os.Stat("/run/systemd/system"); err != nil {
		return errors.New("当前环境没有运行 systemd，请使用 ./start.sh 前台运行")
	}
	if op != "status" {
		lock, err := m.lock()
		if err != nil {
			return err
		}
		defer lock.Close()
	}
	if op == "install" || op == "start" || op == "restart" {
		other, err := newManager(m.root, m.uid, !m.user)
		if err != nil {
			return err
		}
		if err = other.checkUnused(); err != nil {
			return err
		}
	}
	current, err := m.current()
	if err != nil {
		return err
	}
	if op == "install" {
		return m.install(p, current)
	}
	if current == nil {
		return fmt.Errorf("没有找到此目录对应的 %s，请检查安装路径和 --user 选项", name)
	}
	u, err := m.inspect()
	if err != nil {
		return err
	}
	// A previous installation may have stopped between publishing the file
	// and reloading the manager. Only refresh an absent unit, never replace
	// another package's loaded unit or control it by name.
	if op == "uninstall" && u.absent() {
		if err = m.ctl(true, "daemon-reload"); err != nil {
			return err
		}
		if u, err = m.inspect(); err != nil {
			return err
		}
	}
	if err = m.matches(u); err != nil {
		return err
	}
	switch op {
	case "status":
		fmt.Println(u.summary(m.user))
		return m.ctl(false, "show", name, "-p", "ActiveState,SubState,UnitFileState,MainPID,NRestarts,Result,FragmentPath")
	case "uninstall":
		if err = m.ctl(true, "disable", "--now", name); err != nil {
			return err
		}
		if err = m.removeFile(current); err != nil {
			return err
		}
		if err = m.ctl(true, "daemon-reload"); err != nil {
			return err
		}
		fmt.Println("服务已移除，配对、归档和发送目录均已保留。")
		return nil
	default:
		if err = m.ctl(true, op, name); err != nil {
			return err
		}
		if op != "stop" {
			return m.ready()
		}
		fmt.Println("已停止此服务，开机或登录启动设置不变。")
		return nil
	}
}

package systemd

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
)

// Administrative transactions share a directory lock across both scopes.
// It outlives the running-instance lock during the handoff to systemd.
func (m manager) lock() (*os.File, error) {
	f, err := os.Open(m.root)
	if err != nil {
		return nil, err
	}
	if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		return nil, fmt.Errorf("无法独占服务管理操作，请等待其他安装、启停或卸载操作结束：%w", err)
	}
	return f, nil
}

func newManager(root string, uid int, user bool) (manager, error) {
	m := manager{root: root, uid: uid, user: user, units: systemUnits}
	if user {
		dir, err := os.UserConfigDir()
		if err != nil || !validPath(filepath.Clean(dir)) {
			return m, errors.New("无法定位当前用户的 systemd 目录")
		}
		m.units = filepath.Join(dir, "systemd", "user")
	}
	return m, nil
}

// Inspect the actual unit file even when the other manager has no running
// session. A stopped or disabled unit still owns its installation.
func (other manager) checkUnused() error {
	data, err := readUnit(other.file())
	if err != nil {
		return fmt.Errorf("无法检查另一启动方式 %s：%w", other.file(), err)
	}
	if bytes.HasPrefix(data, []byte(other.marker())) ||
		bytes.Contains(data, []byte("\n"+other.execLine()+"\n")) {
		return fmt.Errorf("此目录已安装另一种服务。切换前请先运行 ./client service uninstall%s，配对与文件将保留", other.flag())
	}
	return nil
}

func readUnit(path string) ([]byte, error) {
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	const limit = 64 << 10
	if !st.Mode().IsRegular() || st.Size() > limit {
		return nil, errors.New("存在同名单元或链接，请先核对服务来源")
	}
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err == nil && len(data) > limit {
		return nil, errors.New("服务单元内容过大")
	}
	return data, err
}

func (m manager) current() ([]byte, error) {
	data, err := readUnit(m.file())
	if err != nil {
		return nil, err
	}
	if data != nil && !bytes.HasPrefix(data, []byte(m.marker())) {
		return nil, fmt.Errorf("%s 已由其他安装管理，拒绝操作", m.file())
	}
	return data, nil
}

func (m manager) unchanged(expected []byte) error {
	now, err := m.current()
	if err != nil {
		return err
	}
	if now == nil || !bytes.Equal(now, expected) {
		return fmt.Errorf("%s 在操作期间发生变化，已中止，请重新核对", m.file())
	}
	return nil
}

func (m manager) writeFile(data []byte) (err error) {
	if !m.user {
		if m.units != systemUnits {
			return errors.New("系统服务只能写入固定的 systemd 目录")
		}
		return publishSystem(m.units, data, func(path string, args ...string) *exec.Cmd {
			return command(true, path, args...)
		})
	}
	if err := os.MkdirAll(m.units, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(m.units, ".sfa-client.*")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.Remove(f.Name())) }()
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Link(f.Name(), m.file())
}

// Only the hard link publishes a complete file. ln -T without -f refuses
// any existing destination, even a symlink or directory created while sudo
// was prompting. The temporary name lives in the same root-owned directory.
// Tests run these same commands without sudo in a private scratch directory.
func publishSystem(dir string, data []byte, run func(string, ...string) *exec.Cmd) (err error) {
	const pattern = ".sfa-client.XXXXXXXXXX"
	create := run("/usr/bin/mktemp", "--tmpdir="+dir, pattern)
	create.Stdout = nil
	out, err := create.Output()
	if err != nil {
		return fmt.Errorf("创建服务临时文件失败：%w", err)
	}
	tmp := strings.TrimSpace(string(out))
	if filepath.Dir(tmp) != dir || filepath.Clean(tmp) != tmp ||
		!strings.HasPrefix(filepath.Base(tmp), ".sfa-client.") || len(filepath.Base(tmp)) != len(pattern) {
		return errors.New("未能确认系统服务临时文件位置")
	}
	defer func() {
		if e := run("/usr/bin/unlink", "--", tmp).Run(); e != nil {
			err = errors.Join(err, fmt.Errorf("请核对临时文件 %s：%w", tmp, e))
		}
	}()
	// Stream stdin instead of reopening /dev/stdin as a regular source.
	// The latter is not portable across coreutils implementations.
	copyFile := run("/usr/bin/tee", "--", tmp)
	copyFile.Stdin = bytes.NewReader(data)
	copyFile.Stdout = nil
	if err = copyFile.Run(); err != nil {
		return fmt.Errorf("写入服务临时文件失败：%w", err)
	}
	if err = run("/usr/bin/chmod", "0644", "--", tmp).Run(); err != nil {
		return fmt.Errorf("设置服务文件权限失败：%w", err)
	}
	got, err := readUnit(tmp)
	if err != nil || !bytes.Equal(got, data) {
		return errors.New("服务文件内容校验失败，未发布单元")
	}
	if err = run("/usr/bin/ln", "-T", "--", tmp, filepath.Join(dir, name)).Run(); err != nil {
		return fmt.Errorf("发布系统服务失败，请核对同名文件和目录权限：%w", err)
	}
	return nil
}

func (m manager) removeFile(expected []byte) error {
	if err := m.unchanged(expected); err != nil {
		return err
	}
	if m.user {
		return os.Remove(m.file())
	}
	if m.units != systemUnits {
		return errors.New("不能删除非标准目录中的系统服务")
	}
	return command(true, "/usr/bin/unlink", "--", m.file()).Run()
}

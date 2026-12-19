package transport

import (
	"fmt"
	"os"
	"os/exec"
	"syscall"
)

func Acquire() (*os.File, error) {
	f, e := os.OpenFile("state/active.lock", os.O_CREATE|os.O_RDWR, 0600)
	if e != nil {
		return nil, e
	}
	if e = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); e != nil {
		f.Close()
		return nil, e
	}
	return f, nil
}
func prepareCommand(*exec.Cmd) {}
func setupChild(c *exec.Cmd) error {
	c.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGTERM}
	return nil
}
func attachChild(c *exec.Cmd) error { return nil }
func Disk(dir string) (available, total uint64, err error) {
	var st syscall.Statfs_t
	if err = syscall.Statfs(dir, &st); err != nil {
		return
	}
	if st.Bsize <= 0 {
		return 0, 0, fmt.Errorf("未知的磁盘块大小")
	}
	return st.Bavail * uint64(st.Bsize), st.Blocks * uint64(st.Bsize), nil
}
func OpenLocal(target string) error { return fmt.Errorf("请手动打开 %s", target) }

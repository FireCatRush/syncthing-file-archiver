package main

import (
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"syscall"
)

var stHash = map[string]string{"amd64": "84d811382ba052f7cd124ef87a5350f3f4e245e3e862e695bc80bbb27db2e2eb", "arm64": "08c65f99147646bf0938b9092216b4624cba4b5d85c35adfc8263728e24d5d77"}[runtime.GOARCH]

func acquire() (*os.File, error) {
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
func setupChild(c *exec.Cmd) { c.SysProcAttr = &syscall.SysProcAttr{Pdeathsig: syscall.SIGTERM} }
func stamp(s os.FileInfo) string {
	a := s.Sys().(*syscall.Stat_t)
	return fmt.Sprintf("%d/%d/%d/%d/%d", a.Ino, a.Ctim.Sec, a.Ctim.Nsec, s.ModTime().UnixNano(), s.Size())
}

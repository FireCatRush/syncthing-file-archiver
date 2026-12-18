package main

import (
	"os"
	"os/exec"
	"syscall"
	"unsafe"
)

const stHash = "e844a794eb7698dd2b9e315117cb3bdf90f79bdd8126badb77d6dd0e1a047ce8"

func acquire() (*os.File, error) {
	p, e := syscall.UTF16PtrFromString("state\\active.lock")
	if e != nil {
		return nil, e
	}
	h, e := syscall.CreateFile(p, syscall.GENERIC_READ|syscall.GENERIC_WRITE, 0, nil, syscall.OPEN_ALWAYS, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if e != nil {
		return nil, e
	}
	return os.NewFile(uintptr(h), "pilot.lock"), nil
}
func setupChild(c *exec.Cmd) {
	// A private, non-inheritable job owns the transport when the console closes.
	k := syscall.NewLazyDLL("kernel32.dll")
	h, _, e := k.NewProc("CreateJobObjectW").Call(0, 0)
	if h == 0 {
		fail(e)
	}
	var info [144]byte
	*(*uint32)(unsafe.Pointer(&info[16])) = 0x2000
	if ok, _, e := k.NewProc("SetInformationJobObject").Call(h, 9, uintptr(unsafe.Pointer(&info[0])), uintptr(len(info))); ok == 0 {
		fail(e)
	}
	self, err := syscall.GetCurrentProcess()
	fail(err)
	if ok, _, e := k.NewProc("AssignProcessToJobObject").Call(h, uintptr(self)); ok == 0 {
		fail(e)
	}
	c.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x08000000}
}
func stamp(s os.FileInfo) string { return s.ModTime().String() }

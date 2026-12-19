package transport

import (
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"syscall"
	"unsafe"
)

var kernel = syscall.NewLazyDLL("kernel32.dll")

func Acquire() (*os.File, error) {
	p, e := syscall.UTF16PtrFromString("state\\active.lock")
	if e != nil {
		return nil, e
	}
	h, e := syscall.CreateFile(p, syscall.GENERIC_READ|syscall.GENERIC_WRITE, 0, nil, syscall.OPEN_ALWAYS, syscall.FILE_ATTRIBUTE_NORMAL, 0)
	if e != nil {
		return nil, e
	}
	return os.NewFile(uintptr(h), "active.lock"), nil
}

// One non-inheritable job covers all child restarts in this process. The last
// handle closes at process exit, including when the terminal is closed.
var jobOnce sync.Once
var jobError error
var job uintptr

func createJob() error {
	h, _, e := kernel.NewProc("CreateJobObjectW").Call(0, 0)
	if h == 0 {
		return e
	}
	// JOBOBJECT_EXTENDED_LIMIT_INFORMATION on the supported Windows amd64 target.
	var info [144]byte
	*(*uint32)(unsafe.Pointer(&info[16])) = 0x2000
	if ok, _, err := kernel.NewProc("SetInformationJobObject").Call(h, 9, uintptr(unsafe.Pointer(&info[0])), uintptr(len(info))); ok == 0 {
		syscall.CloseHandle(syscall.Handle(h))
		return err
	}
	job = h
	return nil
}
func prepareCommand(c *exec.Cmd) {
	c.SysProcAttr = &syscall.SysProcAttr{CreationFlags: 0x08000000} // CREATE_NO_WINDOW
}
func setupChild(c *exec.Cmd) error {
	jobOnce.Do(func() { jobError = createJob() })
	return jobError
}
func attachChild(c *exec.Cmd) error {
	child, err := syscall.OpenProcess(0x0100|0x0001, false, uint32(c.Process.Pid))
	if err != nil {
		return err
	}
	defer syscall.CloseHandle(child)
	if ok, _, err := kernel.NewProc("AssignProcessToJobObject").Call(job, uintptr(child)); ok == 0 {
		return err
	}
	return nil
}
func Disk(dir string) (available, total uint64, err error) {
	p, e := syscall.UTF16PtrFromString(dir)
	if e != nil {
		return 0, 0, e
	}
	ok, _, e := kernel.NewProc("GetDiskFreeSpaceExW").Call(uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(&available)), uintptr(unsafe.Pointer(&total)), 0)
	if ok == 0 {
		return 0, 0, e
	}
	return available, total, nil
}

// ShellExecute receives a trusted local directory or loopback URL as a single
// argument. No command interpreter is involved.
func OpenLocal(target string) error {
	verb, _ := syscall.UTF16PtrFromString("open")
	value, err := syscall.UTF16PtrFromString(target)
	if err != nil {
		return err
	}
	shell := syscall.NewLazyDLL(filepath.Join(os.Getenv("SystemRoot"), "System32", "shell32.dll"))
	rc, _, _ := shell.NewProc("ShellExecuteW").Call(0, uintptr(unsafe.Pointer(verb)), uintptr(unsafe.Pointer(value)), 0, 0, 1)
	if rc <= 32 {
		return syscall.Errno(rc)
	}
	return nil
}

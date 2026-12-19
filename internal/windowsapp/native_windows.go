// Package windowsapp contains the separate Windows user interface and the
// Windows Service Control Manager adapter. All credentials stay in the app
// package, whose local actions have the same checks as the CLI.
package windowsapp

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"syncthing-file-archiver/internal/profile"
)

var (
	kernel = syscall.NewLazyDLL("kernel32.dll")
	advapi = systemDLL("advapi32.dll")
	shell  = systemDLL("shell32.dll")
	user   = systemDLL("user32.dll")
)

// All DLLs except the known kernel library come from the system directory,
// never from a portable package, the current working directory or PATH.
func systemDLL(name string) *syscall.LazyDLL {
	var b [syscall.MAX_PATH + 1]uint16
	n, _, _ := kernel.NewProc("GetSystemDirectoryW").Call(uintptr(unsafe.Pointer(&b[0])), uintptr(len(b)))
	if n == 0 || n >= uintptr(len(b)) {
		panic("无法定位 Windows 系统目录")
	}
	return syscall.NewLazyDLL(filepath.Join(syscall.UTF16ToString(b[:n]), name))
}

func wide(s string) *uint16 {
	p, _ := syscall.UTF16PtrFromString(strings.ReplaceAll(s, "\x00", "�"))
	return p
}

func caption(role profile.Role) string {
	switch role {
	case profile.Server:
		return "SFA 文件归档 · 服务端"
	case profile.Client:
		return "SFA 文件回传 · 客户端"
	default:
		return "Syncthing File Archiver"
	}
}

func alert(role profile.Role, message string) {
	user.NewProc("MessageBoxW").Call(0, uintptr(unsafe.Pointer(wide(message))), uintptr(unsafe.Pointer(wide(caption(role)))), 0x10)
}

func confirm(role profile.Role, message string) bool {
	// MB_YESNO | MB_ICONQUESTION | MB_DEFBUTTON2
	r, _, _ := user.NewProc("MessageBoxW").Call(0, uintptr(unsafe.Pointer(wide(message))), uintptr(unsafe.Pointer(wide(caption(role)))), 0x124)
	return r == 6
}

type installation struct {
	role           profile.Role
	dir, exe, name string
}

func executableRoot() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(filepath.Dir(exe))
}

func current() (installation, error) {
	root, err := executableRoot()
	if err != nil {
		return installation{}, err
	}
	return locate(root)
}

// The GUI is identical in both packages. It must never guess a role from a
// running session or user-supplied flags if the package is ambiguous.
func locate(root string) (installation, error) {
	var i installation
	i.dir = root
	i.exe = filepath.Join(root, "SFA.exe")
	for _, r := range []profile.Role{profile.Client, profile.Server} {
		st, err := os.Lstat(filepath.Join(root, string(r)+".exe"))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return i, err
		}
		if !st.Mode().IsRegular() {
			return i, fmt.Errorf("%s.exe 不是普通文件，请重新解压", r)
		}
		if i.role != "" {
			return i, errors.New("服务端和客户端需要分别解压到两个文件夹")
		}
		i.role = r
	}
	if i.role == "" {
		return i, errors.New("缺少 server.exe 或 client.exe，请完整解压对应的运行包")
	}
	if st, err := os.Lstat(i.exe); err != nil || !st.Mode().IsRegular() {
		return i, errors.New("缺少 SFA.exe，请完整解压对应的运行包")
	}
	return installationFor(root, i.role), nil
}

func installationFor(root string, role profile.Role) installation {
	exe := filepath.Join(root, "SFA.exe")
	digest := sha256.Sum256([]byte(strings.ToUpper(exe)))
	return installation{role: role, dir: root, exe: exe, name: fmt.Sprintf("SFA-%s-%x", role, digest[:8])}
}

// Each named mutex is scoped to a single interactive logon session. The
// engine itself uses a separate directory lock across all sessions.
func (i installation) singleton(kind string) (syscall.Handle, bool, error) {
	name := wide(`Local\` + i.name + "-" + kind)
	h, _, e := kernel.NewProc("CreateMutexW").Call(0, 0, uintptr(unsafe.Pointer(name)))
	if h == 0 {
		return 0, false, e
	}
	return syscall.Handle(h), !errors.Is(e, syscall.ERROR_ALREADY_EXISTS), nil
}

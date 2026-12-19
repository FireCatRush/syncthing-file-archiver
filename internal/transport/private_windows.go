package transport

import (
	"errors"
	"fmt"
	"path/filepath"
	"syscall"
	"unsafe"
)

// MakeState protects newly generated keys, local control tokens and all
// descendants at directory creation. On Windows Mkdir(0700) alone inherits
// the surrounding DACL, which may include unrelated users. Existing installs
// retain their permissions, including an explicitly authorized service SID.
func MakeState() error {
	const dir = "state"
	name, err := syscall.UTF16PtrFromString(dir)
	if err != nil {
		return err
	}
	existing := func() error {
		a, e := syscall.GetFileAttributes(name)
		if e != nil {
			return e
		}
		if a&syscall.FILE_ATTRIBUTE_DIRECTORY == 0 || a&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
			return errors.New("state 必须是本机普通目录，不能是文件或链接")
		}
		return nil
	}
	if err = existing(); !errors.Is(err, syscall.ERROR_FILE_NOT_FOUND) {
		return err
	}
	if err = privateVolume(); err != nil {
		return err
	}
	token, err := syscall.OpenCurrentProcessToken()
	if err != nil {
		return err
	}
	defer token.Close()
	user, err := token.GetTokenUser()
	if err != nil {
		return err
	}
	sid, err := user.User.Sid.String()
	if err != nil {
		return err
	}
	// P protects the DACL against inherited ACEs; OI and CI pass these
	// rights down to files and subdirectories, including Syncthing's keys.
	sddl, err := syscall.UTF16PtrFromString("D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;FA;;;" + sid + ")")
	if err != nil {
		return err
	}
	var sys [syscall.MAX_PATH + 1]uint16
	n, _, e := kernel.NewProc("GetSystemDirectoryW").Call(uintptr(unsafe.Pointer(&sys[0])), uintptr(len(sys)))
	if n == 0 || n >= uintptr(len(sys)) {
		return fmt.Errorf("找不到系统目录：%w", e)
	}
	dll := syscall.NewLazyDLL(filepath.Join(syscall.UTF16ToString(sys[:n]), "advapi32.dll"))
	var sd syscall.Handle
	ok, _, e := dll.NewProc("ConvertStringSecurityDescriptorToSecurityDescriptorW").Call(uintptr(unsafe.Pointer(sddl)), 1, uintptr(unsafe.Pointer(&sd)), 0)
	if ok == 0 {
		return fmt.Errorf("创建私有目录权限失败：%w", e)
	}
	defer syscall.LocalFree(sd)
	sa := syscall.SecurityAttributes{SecurityDescriptor: uintptr(sd)}
	sa.Length = uint32(unsafe.Sizeof(sa))
	err = syscall.CreateDirectory(name, &sa)
	if errors.Is(err, syscall.ERROR_ALREADY_EXISTS) {
		return existing()
	}
	return err
}

// FAT/exFAT may succeed in CreateDirectory while silently ignoring the DACL.
func privateVolume() error {
	name, _ := syscall.UTF16PtrFromString(".")
	h, err := syscall.CreateFile(name, 0, syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE|syscall.FILE_SHARE_DELETE, nil, syscall.OPEN_EXISTING, syscall.FILE_FLAG_BACKUP_SEMANTICS, 0)
	if err != nil {
		return err
	}
	defer syscall.CloseHandle(h)
	var flags uint32
	ok, _, e := kernel.NewProc("GetVolumeInformationByHandleW").Call(uintptr(h), 0, 0, 0, 0, uintptr(unsafe.Pointer(&flags)), 0, 0)
	if ok == 0 {
		return fmt.Errorf("无法检查安装盘的权限支持：%w", e)
	}
	if flags&8 == 0 {
		return errors.New("本机磁盘不支持私有文件权限，请将程序完整解压到 NTFS 目录")
	}
	return nil
}

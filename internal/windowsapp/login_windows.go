package windowsapp

import (
	"errors"
	"fmt"
	"strings"
	"syscall"
	"unsafe"
)

const loginKey = `Software\Microsoft\Windows\CurrentVersion\Run`

// The operator can toggle this exact value from the tray. No credentials,
// device identifiers or pairing data are placed on a command line.
func (i installation) loginCommand() (string, error) {
	if !localPath(i.exe) || strings.ContainsAny(i.exe, "\"\r\n\x00") {
		return "", errors.New("登录启动需要本地磁盘上的有效程序路径")
	}
	cmd := `"` + i.exe + `" --login`
	if len(syscall.StringToUTF16(cmd))-1 > 260 {
		return "", errors.New("登录启动命令超过 Windows 的 260 字符限制，请使用较短的解压路径")
	}
	return cmd, nil
}

func (i installation) loginEnabled() (bool, error) {
	var h syscall.Handle
	err := syscall.RegOpenKeyEx(syscall.HKEY_CURRENT_USER, wide(loginKey), 0, syscall.KEY_QUERY_VALUE, &h)
	if errors.Is(err, syscall.ERROR_FILE_NOT_FOUND) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer syscall.RegCloseKey(h)
	return i.queryLogin(h)
}

func (i installation) queryLogin(h syscall.Handle) (bool, error) {
	var data [261]uint16
	var typ uint32
	size := uint32(unsafe.Sizeof(data))
	err := syscall.RegQueryValueEx(h, wide(i.name), nil, &typ, (*byte)(unsafe.Pointer(&data[0])), &size)
	if errors.Is(err, syscall.ERROR_FILE_NOT_FOUND) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	want, err := i.loginCommand()
	if err != nil {
		return false, err
	}
	if typ != syscall.REG_SZ || size > uint32(unsafe.Sizeof(data)) || size%2 != 0 || size < 2 || data[size/2-1] != 0 || !strings.EqualFold(syscall.UTF16ToString(data[:size/2]), want) || len(syscall.StringToUTF16(want))*2 != int(size) {
		return false, errors.New("同名登录项内容不同，已拒绝覆盖或删除，请检查 Windows 启动设置")
	}
	return true, nil
}

func (i installation) setLogin(enable bool) error {
	cmd, err := i.loginCommand()
	if err != nil {
		return err
	}
	if enable {
		if err := i.configured(); err != nil {
			return err
		}
		exists, err := i.registered()
		if err != nil {
			return err
		}
		if exists {
			return errors.New("此目录已注册 Windows 服务，请使用系统服务管理开机启动")
		}
	}
	var h syscall.Handle
	access := uint32(syscall.KEY_QUERY_VALUE | syscall.KEY_SET_VALUE)
	err = syscall.RegOpenKeyEx(syscall.HKEY_CURRENT_USER, wide(loginKey), 0, access, &h)
	if errors.Is(err, syscall.ERROR_FILE_NOT_FOUND) {
		if !enable {
			return nil
		}
		rc, _, _ := advapi.NewProc("RegCreateKeyExW").Call(syscall.HKEY_CURRENT_USER, uintptr(unsafe.Pointer(wide(loginKey))), 0, 0, 0, uintptr(access), 0, uintptr(unsafe.Pointer(&h)), 0)
		if rc != 0 {
			return syscall.Errno(rc)
		}
	} else if err != nil {
		return err
	}
	defer syscall.RegCloseKey(h)
	existing, err := i.queryLogin(h)
	if err != nil {
		return err
	}
	if existing == enable {
		return nil
	}
	name := wide(i.name)
	var rc uintptr
	if enable {
		val := syscall.StringToUTF16(cmd)
		rc, _, _ = advapi.NewProc("RegSetValueExW").Call(uintptr(h), uintptr(unsafe.Pointer(name)), 0, syscall.REG_SZ, uintptr(unsafe.Pointer(&val[0])), uintptr(len(val)*2))
	} else {
		rc, _, _ = advapi.NewProc("RegDeleteValueW").Call(uintptr(h), uintptr(unsafe.Pointer(name)))
	}
	if rc != 0 {
		return fmt.Errorf("登录启动设置未生效，请检查账号权限及公司策略：%w", syscall.Errno(rc))
	}
	return nil
}

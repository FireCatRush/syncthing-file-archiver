package windowsapp

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"

	"syncthing-file-archiver/internal/profile"
)

const (
	readExecute  = 0x1200a9
	modify       = 0x1301bf
	inheritBoth  = 3 // OBJECT_INHERIT_ACE | CONTAINER_INHERIT_ACE
	inherited    = 0x10
	objectFile   = 1
	securityDACL = 4
	readControl  = 0x20000
	writeDACL    = 0x40000
)

func localPath(path string) bool {
	volume := filepath.VolumeName(path)
	return filepath.IsAbs(path) && len(volume) == 2 && volume[1] == ':' &&
		!strings.ContainsAny(path[2:], ":\"\x00\r\n")
}

func (i installation) checkInstall() error {
	if !localPath(i.dir) || filepath.Dir(i.dir) == i.dir {
		return errors.New("系统服务需要独立的本地固定磁盘目录")
	}
	root := wide(filepath.VolumeName(i.dir) + `\`)
	drive, _, _ := kernel.NewProc("GetDriveTypeW").Call(uintptr(unsafe.Pointer(root)))
	if drive != 3 {
		return errors.New("请在本地固定磁盘上部署系统服务")
	}
	var fs [64]uint16
	ok, _, err := kernel.NewProc("GetVolumeInformationW").Call(uintptr(unsafe.Pointer(root)), 0, 0, 0, 0, 0, uintptr(unsafe.Pointer(&fs[0])), uintptr(len(fs)))
	if ok == 0 {
		return err
	}
	if !strings.EqualFold(syscall.UTF16ToString(fs[:]), "NTFS") {
		return errors.New("系统服务安装目录需要使用 NTFS")
	}
	return nil
}

type permission struct {
	name               string
	mask               uint32
	directory, private bool
}

func (i installation) targets(install bool) ([]permission, error) {
	paths := []permission{
		{".", readExecute, true, false},
		{"SFA.exe", readExecute, false, false},
		{string(i.role) + ".exe", readExecute, false, false},
		{"vendor", readExecute, true, false},
		{`vendor\syncthing.exe`, readExecute, false, false},
		{"state", modify, true, true},
	}
	name := "Drop"
	if i.role == profile.Server {
		name = "Archive"
	}
	if install {
		b, err := os.ReadFile(filepath.Join(i.dir, profile.Config))
		if err != nil {
			return nil, err
		}
		var p profile.Profile
		if json.Unmarshal(b, &p) != nil || p.Role != i.role {
			return nil, errors.New("请先确认设备配置")
		}
		// Never change the ACL on a custom path supplied in profile.json.
		if i.role == profile.Server && p.Archive != "" || i.role == profile.Client && !strings.EqualFold(p.Source, filepath.Join(i.dir, name)) {
			return paths, nil
		}
	}
	return append(paths, permission{name, modify, true, false}), nil
}

type aclHeader struct {
	Revision, Pad         byte
	Size, Count, Reserved uint16
}
type ace struct {
	Kind, Flags byte
	Size        uint16
	Mask, SID   uint32
}
type trustee struct {
	Multiple              uintptr
	Operation, Form, Kind uint32
	SID                   *syscall.SID
}
type explicitAccess struct {
	Mask, Mode, Inherit uint32
	Trustee             trustee
}
type accessChange struct {
	handle        syscall.Handle
	security      syscall.Handle
	before, after *aclHeader
}

func (c *accessChange) close() {
	if c.after != nil {
		syscall.LocalFree(syscall.Handle(unsafe.Pointer(c.after)))
	}
	if c.security != 0 {
		syscall.LocalFree(c.security)
	}
	if c.handle != 0 {
		syscall.CloseHandle(c.handle)
	}
}

func (c *accessChange) apply(acl *aclHeader) error {
	rc, _, _ := advapi.NewProc("SetSecurityInfo").Call(uintptr(c.handle), objectFile, securityDACL, 0, 0, uintptr(unsafe.Pointer(acl)), 0)
	if rc != 0 {
		return syscall.Errno(rc)
	}
	return nil
}

type principals struct {
	operator, service string
	serviceSID        *syscall.SID
}

func (p principals) trusted(sid string) bool {
	return sid == p.operator || sid == p.service || sid == "S-1-5-18" || sid == "S-1-5-32-544"
}

func (p principals) allowed(sid string, mask uint32, flags byte, private bool) bool {
	if p.trusted(sid) || sid == "S-1-3-0" && flags&8 != 0 {
		return true
	} // inherit-only CREATOR OWNER
	// Reject foreign write, delete or permission-changing rights on code.
	// Private state also cannot be readable by an unrelated local account.
	const writes = 0x500d0156
	return !private && mask&writes == 0
}

// Open the file itself, not a link target. Holding the directory handles until
// commit also prevents an untrusted rename between inspection and ACL update.
func (c *accessChange) prepare(path string, item permission, p principals, install bool) error {
	f, err := syscall.CreateFile(wide(path), readControl|writeDACL, syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE, nil, syscall.OPEN_EXISTING, syscall.FILE_FLAG_BACKUP_SEMANTICS|syscall.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return err
	}
	c.handle = f
	var st syscall.ByHandleFileInformation
	if err = syscall.GetFileInformationByHandle(f, &st); err != nil {
		return err
	}
	isDir := st.FileAttributes&syscall.FILE_ATTRIBUTE_DIRECTORY != 0
	if item.directory != isDir || st.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0 || !isDir && st.NumberOfLinks != 1 {
		return errors.New("不能对重解析点、硬链接或被替换的安装文件授权")
	}
	var owner *syscall.SID
	rc, _, _ := advapi.NewProc("GetSecurityInfo").Call(uintptr(f), objectFile, securityDACL|1,
		uintptr(unsafe.Pointer(&owner)), 0, uintptr(unsafe.Pointer(&c.before)), 0, uintptr(unsafe.Pointer(&c.security)))
	if rc != 0 {
		return syscall.Errno(rc)
	}
	if owner == nil || c.before == nil {
		return errors.New("无法确认目录的所有者与权限")
	}
	own, err := owner.String()
	if err != nil {
		return err
	}
	if install && !p.trusted(own) {
		return errors.New("所有者与当前账号不符，请由同一部署账号提升权限安装，或使用独立的受信目录重新配置")
	}
	var flags uint32
	if item.mask == modify {
		flags = inheritBoth
	}
	found := false
	for j := uint16(0); j < c.before.Count; j++ {
		var a *ace
		ok, _, e := advapi.NewProc("GetAce").Call(uintptr(unsafe.Pointer(c.before)), uintptr(j), uintptr(unsafe.Pointer(&a)))
		if ok == 0 {
			return e
		}
		if a.Kind == 1 {
			continue
		} // ACCESS_DENIED_ACE_TYPE
		if a.Kind != 0 {
			return errors.New("包含特殊访问规则，请由管理员核查权限")
		}
		sid, err := (*syscall.SID)(unsafe.Pointer(&a.SID)).String()
		if err != nil {
			return err
		}
		if install && !p.allowed(sid, a.Mask, a.Flags, item.private) {
			return errors.New("其他账号能改变程序或读取私密状态，请使用仅当前账号和管理员可访问的 NTFS 目录")
		}
		if sid == p.service && a.Flags&inherited == 0 {
			if found || a.Mask != item.mask || uint32(a.Flags) != flags {
				return errors.New("检测到手动配置的服务权限，已拒绝覆盖，请由管理员核对")
			}
			found = true
		}
	}
	if install == found {
		return nil
	}
	entry := explicitAccess{Mask: item.mask, Mode: 1, Inherit: flags, Trustee: trustee{Kind: 1, SID: p.serviceSID}}
	if !install {
		entry.Mode = 4
	} // REVOKE_ACCESS for this installation's SID only
	rc, _, _ = advapi.NewProc("SetEntriesInAclW").Call(1, uintptr(unsafe.Pointer(&entry)), uintptr(unsafe.Pointer(c.before)), uintptr(unsafe.Pointer(&c.after)))
	if rc != 0 {
		return syscall.Errno(rc)
	}
	return nil
}

// Only the explicit administrative install / uninstall operations may enter
// this path. Approval is scoped to a dedicated, private installation; existing
// ACLs of ordinary users and all custom data directories remain untouched.
func (i installation) permissions(install bool, finish func() error) error {
	service, _, _, err := syscall.LookupSID("", i.account())
	if err != nil {
		return fmt.Errorf("无法解析专用服务账号 %s：%w", i.account(), err)
	}
	token, err := syscall.OpenCurrentProcessToken()
	if err != nil {
		return err
	}
	defer token.Close()
	u, err := token.GetTokenUser()
	if err != nil {
		return err
	}
	operator, err := u.User.Sid.String()
	if err != nil {
		return err
	}
	account, err := service.String()
	if err != nil {
		return err
	}
	users := principals{operator, account, service}
	targets, err := i.targets(install)
	if err != nil {
		return err
	}
	var changes []*accessChange
	for _, t := range targets {
		c := new(accessChange)
		defer c.close()
		if err := c.prepare(filepath.Join(i.dir, t.name), t, users, install); err != nil {
			if !install && errors.Is(err, os.ErrNotExist) {
				continue
			}
			return fmt.Errorf("检查 %s 权限失败：%w", t.name, err)
		}
		if c.after != nil {
			changes = append(changes, c)
		}
	}
	rollback := func(n int, cause error) error {
		for k := n - 1; k >= 0; k-- {
			cause = errors.Join(cause, changes[k].apply(changes[k].before))
		}
		return cause
	}
	for j, c := range changes {
		if err := c.apply(c.after); err != nil {
			return fmt.Errorf("为 %s 更新权限失败：%w", i.account(), rollback(j, err))
		}
	}
	if err := finish(); err != nil {
		return fmt.Errorf("提交 Windows 服务设置失败：%w", rollback(len(changes), err))
	}
	return nil
}

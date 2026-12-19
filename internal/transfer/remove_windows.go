package transfer

import (
	"errors"
	"fmt"
	"os"
	"syscall"
	"unsafe"
)

var (
	kernel32 = syscall.NewLazyDLL("kernel32.dll")
	getDisk  = kernel32.NewProc("GetDiskFreeSpaceExW")
	getInfo  = kernel32.NewProc("GetFileInformationByHandleEx")
	reopen   = kernel32.NewProc("ReOpenFile")
	setInfo  = kernel32.NewProc("SetFileInformationByHandle")
)

func roomForArchive(dir string, n int64) error {
	p, err := syscall.UTF16PtrFromString(dir)
	if err != nil {
		return err
	}
	var avail, total uint64
	ok, _, err := getDisk.Call(uintptr(unsafe.Pointer(p)), uintptr(unsafe.Pointer(&avail)), uintptr(unsafe.Pointer(&total)), 0)
	if ok == 0 {
		return err
	}
	if avail <= uint64(n)+total/100+(4<<20) {
		return errors.New("归档磁盘空间不足，请先腾出空间")
	}
	return nil
}
func stamp(st os.FileInfo) string {
	data := st.Sys().(*syscall.Win32FileAttributeData)
	return fmt.Sprintf("%d/%d/%d", data.CreationTime.Nanoseconds(), st.ModTime().UnixNano(), st.Size())
}
func handleInfo(f *os.File) (syscall.ByHandleFileInformation, error) {
	var v syscall.ByHandleFileInformation
	err := syscall.GetFileInformationByHandle(syscall.Handle(f.Fd()), &v)
	return v, err
}
func fileIdentity(f *os.File, st os.FileInfo) (string, error) {
	v, err := handleInfo(f)
	if err != nil {
		return "", err
	}
	// FileBasicInfo includes ChangeTime, so changing a name or rewriting
	// identical bytes cannot cause an old confirmation to authorise removal.
	var basic [5]int64
	ok, _, e := getInfo.Call(f.Fd(), 0, uintptr(unsafe.Pointer(&basic)), unsafe.Sizeof(basic))
	if ok == 0 {
		return "", e
	}
	return fmt.Sprintf("%s/%d/%d/%d/%d", stamp(st), v.VolumeSerialNumber, v.FileIndexHigh, v.FileIndexLow, basic[3]), nil
}
func (s *Sender) removeExact(local string, h Request, key, id string) (bool, string, error) {
	st, err := s.root.Lstat(local)
	if errors.Is(err, os.ErrNotExist) {
		return false, "源文件已不存在", nil
	}
	if err != nil {
		return false, "", err
	}
	if !st.Mode().IsRegular() {
		return false, "文件类型已变化", nil
	}
	f, err := s.root.Open(local)
	if err != nil {
		return false, "", err
	}
	defer f.Close()
	// Reopen the pinned file (never an untrusted path) with DELETE rights.
	// Deny concurrent data writes and renames while hashing and committing.
	const deleteAccess = 0x10000
	raw, _, e := reopen.Call(f.Fd(), syscall.GENERIC_READ|deleteAccess, syscall.FILE_SHARE_READ, 0)
	if raw == uintptr(syscall.InvalidHandle) {
		return false, "", fmt.Errorf("文件正在使用或无删除权限，保留并重试：%w", e)
	}
	locked := os.NewFile(raw, local)
	defer locked.Close()
	f.Close()
	pinned, err := locked.Stat()
	if err != nil {
		return false, "", err
	}
	ident, err := fileIdentity(locked, pinned)
	if err != nil {
		return false, "", err
	}
	if !pinned.Mode().IsRegular() || Hash(ident) != h.Stamp || pinned.Size() != h.Size {
		return false, "文件已被替换或修改", nil
	}
	hash, err := digest(s.run, locked)
	if err != nil {
		return false, "", err
	}
	v, err := handleInfo(locked)
	if err != nil {
		return false, "", err
	}
	if v.NumberOfLinks != 1 || v.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return false, "存在其他硬链接或重解析点", nil
	}
	check, err := fileIdentity(locked, pinned)
	if err != nil {
		return false, "", err
	}
	if hash != h.SHA256 || check != ident {
		return false, "复核时源文件已改变", nil
	}
	if !s.stillCurrent(key, id) {
		return false, "", errors.New("投递记录或回执已失效")
	}
	const fileDispositionInfo = 4
	remove := int32(1)
	ok, _, e := setInfo.Call(locked.Fd(), fileDispositionInfo, uintptr(unsafe.Pointer(&remove)), unsafe.Sizeof(remove))
	if ok == 0 {
		return false, "", e
	}
	if err = locked.Close(); err != nil {
		return false, "", err
	}
	return true, "", nil
}

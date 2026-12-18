package main

import (
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
)

func roomForPacket(n int64) error {
	var st syscall.Statfs_t
	if e := syscall.Statfs("state/work", &st); e != nil {
		return e
	}
	// Leave Syncthing its configured 1% minimum, plus room for receipts.
	block := uint64(st.Bsize)
	reserve := st.Blocks/100 + (4<<20)/block
	if st.Bavail <= reserve || (uint64(n)+65536)/block >= st.Bavail-reserve {
		return errors.New("队列磁盘空间不足，暂缓复制，保留原文件")
	}
	return nil
}
func readLease(f *os.File) error {
	// Only a closed, ordinary file is eligible. Linux rejects a read lease
	// when any process still has a writable descriptor or writable mapping.
	signal.Ignore(syscall.SIGIO)
	_, _, errno := syscall.Syscall(syscall.SYS_FCNTL, f.Fd(), syscall.F_SETLEASE, syscall.F_RDLCK)
	if errno != 0 {
		return fmt.Errorf("无法锁定已完成的文件，请检查写入进程、属主与文件系统支持：%w", errno)
	}
	return nil
}
func leaseIntact(f *os.File) bool {
	typ, _, e := syscall.Syscall(syscall.SYS_FCNTL, f.Fd(), syscall.F_GETLEASE, 0)
	return e == 0 && typ == syscall.F_RDLCK
}
func regular(st os.FileInfo) bool {
	return st.Mode().IsRegular() && st.Sys().(*syscall.Stat_t).Nlink == 1
}
func removeExact(root *os.Root, local, mark string, line []byte, id string) (bool, string, error) {
	parent, e := root.OpenRoot(filepath.Dir(local))
	if errors.Is(e, os.ErrNotExist) {
		return false, "原目录已不存在", nil
	}
	if e != nil {
		return false, "", e
	}
	defer parent.Close()
	name := filepath.Base(local)
	old, e := parent.Lstat(name)
	if errors.Is(e, os.ErrNotExist) {
		return false, "源文件已不存在", nil
	}
	if e != nil {
		return false, "", e
	}
	if !regular(old) || stamp(old) != mark {
		return false, "文件身份或时间戳已改变，或存在其他硬链接", nil
	}
	f, e := parent.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if e != nil {
		return false, "", e
	}
	defer f.Close()
	pinned, e := f.Stat()
	if e != nil {
		return false, "", e
	}
	if !os.SameFile(old, pinned) || !regular(pinned) || stamp(pinned) != mark {
		return false, "打开时文件已变化", nil
	}
	if e = readLease(f); e != nil {
		return false, "", e
	}
	hash := sha256.New()
	hash.Write(line)
	if _, e = io.Copy(hash, f); e != nil {
		return false, "", e
	}
	if fmt.Sprintf("%x", hash.Sum(nil)) != id {
		return false, "原件内容与本次归档不同", nil
	}
	cur, e := parent.Lstat(name)
	if e != nil {
		return false, "", e
	}
	if !os.SameFile(pinned, cur) || stamp(cur) != mark || !regular(cur) {
		return false, "复核时文件已改变", nil
	}
	if !leaseIntact(f) || !cleanupConfirmed(id) {
		return false, "", errors.New("复核期间有新的写入请求或回执失效")
	}
	return claimAndRemove(parent, name, pinned, f, id)
}

// Move the directory entry out of the producer's namespace before unlinking.
// A newly arrived namesake must not be unlinked by the old transfer.
func claimAndRemove(parent *os.Root, name string, pinned os.FileInfo, f *os.File, id string) (bool, string, error) {
	var token [12]byte
	if _, e := rand.Read(token[:]); e != nil {
		return false, "", e
	}
	dir := fmt.Sprintf("%s%x", holdPrefix, token)
	if e := parent.Mkdir(dir, 0700); e != nil {
		return false, "", e
	}
	hold := filepath.Join(dir, name)
	if e := parent.Rename(name, hold); e != nil {
		parent.Remove(dir)
		return false, "", e
	}
	cur, e := parent.Lstat(hold)
	if e == nil && os.SameFile(cur, pinned) && regular(cur) && cur.Size() == pinned.Size() && cur.ModTime().Equal(pinned.ModTime()) && leaseIntact(f) && cleanupConfirmed(id) {
		if e = parent.Remove(hold); e == nil {
			parent.Remove(dir)
			return true, "", nil
		}
	}
	// Link back without replacing any newer file at the original name.
	if cur != nil && cur.Mode().IsRegular() {
		if err := parent.Link(hold, name); err == nil {
			if err = parent.Remove(hold); err == nil {
				parent.Remove(dir)
				return false, "最终核对未通过，已还原", nil
			}
		}
	}
	return false, "", fmt.Errorf("未删除原件，请检查同目录下 %q，保留待人工核对", hold)
}

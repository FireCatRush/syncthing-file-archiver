package transfer

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
)

func roomForArchive(dir string, n int64) error {
	var st syscall.Statfs_t
	if e := syscall.Statfs(dir, &st); e != nil {
		return e
	}
	// Leave Syncthing its configured 1% minimum, plus room for receipts.
	block := uint64(st.Bsize)
	reserve := st.Blocks/100 + (4<<20)/block
	if st.Bavail <= reserve || (uint64(n)+65536)/block >= st.Bavail-reserve {
		return errors.New("归档磁盘空间不足，请先腾出空间")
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

// F_SETLEASE sets FASYNC on its open file description. Older OverlayFS
// kernels reject reads through that description with EIO. Use a separate
// open (not dup) for hashing and verify it is the very file under lease.
func digestUnderLease(ctx context.Context, parent *os.Root, name string, pinned os.FileInfo) (string, error) {
	reader, err := parent.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return "", err
	}
	defer reader.Close()
	st, err := reader.Stat()
	if err != nil {
		return "", err
	}
	// os.Root can resolve symlinks inside the root. Check the entry too.
	entry, err := parent.Lstat(name)
	if err != nil {
		return "", err
	}
	if !regular(st) || !regular(entry) || !os.SameFile(pinned, st) || !os.SameFile(st, entry) || stamp(st) != stamp(pinned) {
		return "", errors.New("复核时文件已替换或发生变化")
	}
	return digest(ctx, reader)
}

func (s *Sender) removeExact(local string, h Request, key, id string) (bool, string, error) {
	parent, e := s.root.OpenRoot(filepath.Dir(local))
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
	if !regular(old) || Hash(stamp(old)) != h.Stamp {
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
	if !os.SameFile(old, pinned) || !regular(pinned) || Hash(stamp(pinned)) != h.Stamp {
		return false, "打开时文件已变化", nil
	}
	if e = readLease(f); e != nil {
		return false, "", e
	}
	hash, e := digestUnderLease(s.run, parent, name, pinned)
	if e != nil {
		return false, "", fmt.Errorf("已收到归档回执，清理前复核失败，保留原件并重试（%w）", e)
	}
	if hash != h.SHA256 {
		return false, "原件内容与本次归档不同", nil
	}
	cur, e := parent.Lstat(name)
	if e != nil {
		return false, "", e
	}
	if !os.SameFile(pinned, cur) || Hash(stamp(cur)) != h.Stamp || !regular(cur) {
		return false, "复核时文件已改变", nil
	}
	if !leaseIntact(f) || !s.stillCurrent(key, id) {
		return false, "", errors.New("复核期间有新的写入请求或回执失效")
	}
	return s.claimAndRemove(parent, name, pinned, f, key, id)
}

// Move the directory entry out of the producer's namespace before unlinking.
// A newly arrived namesake must not be unlinked by the old transfer.
func (s *Sender) claimAndRemove(parent *os.Root, name string, pinned os.FileInfo, f *os.File, key, id string) (bool, string, error) {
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
	if e == nil && os.SameFile(cur, pinned) && regular(cur) && cur.Size() == pinned.Size() && cur.ModTime().Equal(pinned.ModTime()) && leaseIntact(f) && s.stillCurrent(key, id) {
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

func stamp(st os.FileInfo) string {
	a := st.Sys().(*syscall.Stat_t)
	return fmt.Sprintf("%d/%d/%d/%d/%d/%d", a.Dev, a.Ino, a.Ctim.Sec, a.Ctim.Nsec, st.ModTime().UnixNano(), st.Size())
}
func fileIdentity(_ *os.File, st os.FileInfo) (string, error) { return stamp(st), nil }

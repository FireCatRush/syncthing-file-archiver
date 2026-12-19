package transfer

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"
)

// IgnoreRules are installed only in a dedicated, application-managed Drop.
const IgnoreRules = ".*\n(?i)*.part\n(?i)*.tmp\n*~\n"
const holdPrefix = ".sfa-hold-"

func ignored(s string) bool {
	lower := strings.ToLower(s)
	return strings.HasPrefix(s, ".") || strings.HasSuffix(lower, ".part") || strings.HasSuffix(lower, ".tmp") || strings.HasSuffix(s, "~")
}

func checkName(name string) (string, error) {
	if name == "." || !fs.ValidPath(name) || len(name) > 8000 || strings.ContainsAny(name, "\\:*?\"<>|") || !utf8.ValidString(name) {
		return "", fmt.Errorf("不兼容的相对路径 %q", name)
	}
	for _, s := range strings.Split(name, "/") {
		base, _, _ := strings.Cut(strings.ToUpper(s), ".")
		base = strings.TrimRight(base, " ")
		reserved := base == "CON" || base == "PRN" || base == "AUX" || base == "NUL" || base == "CONIN$" || base == "CONOUT$" ||
			(len(base) == 4 && (strings.HasPrefix(base, "COM") || strings.HasPrefix(base, "LPT")) && base[3] >= '1' && base[3] <= '9')
		if ignored(s) || strings.HasSuffix(s, ".") || strings.HasSuffix(s, " ") || len([]rune(s)) > 235 || reserved {
			return "", fmt.Errorf("不兼容的路径段 %q", s)
		}
		for _, r := range s {
			if r < 32 {
				return "", errors.New("文件名含控制字符")
			}
		}
	}
	return filepath.Localize(name)
}

// Keep a single observation per path, keyed like the durable request.
// Rebuild it only from the current walk. This cache never authorizes cleanup.
type observation struct {
	mark string
	done bool
}

type Sender struct {
	*Channel
	root  *os.Root
	owner string
	epoch string
	last  map[string]observation
	run   context.Context // reconciliation and cleanup run on the same worker
	// Optional owner veto. It can only stop deletion, never authorize it.
	CleanupPaused func() bool
}

func (q *Channel) NewSender(source, epoch, owner string) (*Sender, error) {
	if err := PrepareDrop(source, owner, false); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(source)
	if err != nil {
		return nil, err
	}
	s := &Sender{Channel: q, root: root, owner: owner, last: map[string]observation{}}
	s.SetEpoch(epoch)
	return s, nil
}
func (s *Sender) Close() error { return s.root.Close() }

// Changing the cleanup policy never authorises a delivery from an earlier period.
func (s *Sender) SetEpoch(epoch string) {
	s.epoch = ""
	if epoch != "" {
		s.epoch = Hash(epoch)
	}
}

// Probe exercises the normal data, request and receipt paths with no user data.
func (s *Sender) Probe() (string, error) {
	if err := s.checkDrop(); err != nil {
		return "", err
	}
	name := "SFA-test-" + Token()[:12] + ".txt"
	f, err := s.root.OpenFile(name+".part", os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return "", err
	}
	defer s.root.Remove(name + ".part")
	_, e := fmt.Fprintln(f, "Syncthing File Archiver", time.Now().UTC().Format(time.RFC3339))
	if err = f.Close(); err != nil {
		return "", err
	}
	if e != nil {
		return "", e
	}
	return name, s.root.Rename(name+".part", name)
}

// Reconcile is driven by Syncthing index events, with a periodic recovery pass.
// The client stores small requests only. The producer keeps each immutable
// file under a unique name until the server acknowledges its archive.
func (s *Sender) Reconcile(ctx context.Context) (pending int, again bool) {
	if ctx.Err() != nil {
		return 0, false
	}
	if err := s.checkDrop(); err != nil {
		s.retry("", err)
		return 0, true
	}
	s.run = ctx
	defer func() { s.run = nil }()
	next := make(map[string]observation, len(s.last))
	incomplete := false
	err := fs.WalkDir(s.root.FS(), ".", func(name string, d fs.DirEntry, e error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if e != nil {
			incomplete = true
			s.retry(name, e)
			again = true
			return nil
		}
		if name == "." {
			return nil
		}
		if strings.HasPrefix(d.Name(), holdPrefix) {
			s.emit("HOLD", "", name, 0, "上次清理未完成，请核对原件与归档")
		}
		if ignored(d.Name()) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() || !d.Type().IsRegular() {
			return nil
		}
		key := requestKey(name)

		st, e := d.Info()
		if e != nil {
			incomplete = true
			s.retry(name, e)
			again = true
			return nil
		}
		if !st.Mode().IsRegular() {
			return nil
		}
		mark := stamp(st)
		old := s.last[key]
		next[key] = observation{mark: mark}
		if old.mark != mark || time.Since(st.ModTime()) < 3*time.Second {
			// An observation is not a new delivery. Reopening a worker after
			// a policy change must not turn retained files into backlog.
			again = true
			return nil
		}
		if old.done {
			next[key] = old
			return nil
		}
		done, e := s.process(name, key, mark)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if e != nil {
			s.retry(name, e)
			again = true
		}
		if done {
			next[key] = observation{mark: mark, done: true}
		} else {
			pending++
		}
		return nil
	})
	if err != nil {
		if ctx.Err() == nil {
			s.retry("", err)
		}
		return pending, true
	}
	s.last = next
	if incomplete {
		return pending, true
	}
	if ctx.Err() != nil {
		return pending, false
	}
	existing, err := keys(s.Requests, ".json")
	if err != nil {
		s.retry("", err)
		return pending, true
	}
	for _, key := range existing {
		if ctx.Err() != nil {
			return pending, false
		}
		if _, present := next[key]; present {
			continue
		}
		if err := s.pruneMissing(ctx, key); err != nil {
			if ctx.Err() != nil {
				return pending, false
			}
			s.retry("", err)
			again = true
		}
	}
	return pending, again
}

// A completed walk is only a hint. A late file, a changed mount, a
// replacement request or cancellation must not erase its cleanup history.
func (s *Sender) pruneMissing(ctx context.Context, key string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	h, id, err := s.readRequest(key)
	if err != nil {
		return err
	}
	local, err := checkName(h.File)
	if err != nil {
		return err
	}
	confirmed := s.confirmed(key, id)
	if err := s.checkDrop(); err != nil {
		return err
	}
	_, current, err := s.readRequest(key)
	if err != nil || current != id {
		return err
	}
	if _, err = s.root.Lstat(local); !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if err = os.Remove(s.requestPath(key)); err != nil {
		return err
	}
	if !confirmed {
		s.emit("MISSING", id, h.File, h.Size, "确认前原件已消失，无法补传，请核对现场数据")
	}
	return nil
}

func (s *Sender) process(name, key, mark string) (bool, error) {
	local, e := checkName(name)
	if e != nil {
		return false, e
	}
	src, e := s.root.Open(local)
	if e != nil {
		return false, e
	}
	defer src.Close()
	st, e := src.Stat()
	if e != nil {
		return false, e
	}
	if !st.Mode().IsRegular() || stamp(st) != mark {
		return false, errors.New("文件正在改变")
	}
	identity, e := fileIdentity(src, st)
	if e != nil {
		return false, e
	}
	h, id, e := s.readRequest(key)
	if e != nil && !errors.Is(e, os.ErrNotExist) {
		return false, e
	}
	if e == nil && h.Stamp == Hash(identity) && h.Size == st.Size() {
		src.Close()
		if !s.confirmed(key, id) {
			return false, nil
		}
		return s.complete(h, id)
	}
	hash, e := digest(s.run, io.LimitReader(src, st.Size()+1))
	if e != nil {
		return false, e
	}
	after, e := s.root.Lstat(local)
	if e != nil {
		return false, e
	}
	if !os.SameFile(st, after) || stamp(after) != mark || !after.Mode().IsRegular() {
		return false, errors.New("读取期间文件发生变化")
	}
	epoch := s.epoch
	// Permissions, ACL inheritance, or a timestamp change can invalidate a
	// local identity without producing a new file. Never turn a retained
	// delivery into a deletion candidate by re-registering the same bytes.
	if h.File == name && h.Size == st.Size() && h.SHA256 == hash && h.Epoch != epoch {
		epoch = ""
	}
	h = Request{Version: 1, File: name, Size: st.Size(), SHA256: hash, Stamp: Hash(identity), Nonce: Token(), Epoch: epoch}
	if s.run != nil && s.run.Err() != nil {
		return false, s.run.Err()
	}
	id, e = s.writeRequest(h)
	if e == nil {
		s.emit("QUEUED", id, name, h.Size, "已登记，等待服务端归档")
	}
	return false, e
}

// A comment in the local Syncthing ignore file binds a dedicated directory
// to one client without adding any other tracking files there.
func PrepareDrop(dir, owner string, initial bool) error {
	if owner == "" {
		return errors.New("发送目录缺少归属信息")
	}
	rules := "// SFA3 " + Hash(owner) + "\n" + IgnoreRules
	path := filepath.Join(dir, ".stignore")
	data, err := readSmall(path, 65536)
	if err == nil {
		if strings.ReplaceAll(string(data), "\r\n", "\n") != rules {
			return errors.New("发送目录归属或忽略规则发生变化，请使用独立成品目录并保留原 .stignore")
		}
		return nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if !initial {
		return errors.New("发送目录的 .stignore 已丢失，请检查路径、挂载和目录备份，清理已暂停")
	}
	if _, e := os.Lstat(filepath.Join(dir, ".stfolder")); e == nil {
		return errors.New("该目录已经由其他 Syncthing 实例管理")
	} else if !errors.Is(e, os.ErrNotExist) {
		return e
	}
	// Exclusive creation prevents two fresh clients from claiming the same Drop.
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	if _, err = f.WriteString(rules); err == nil {
		err = f.Sync()
	}
	return errors.Join(err, f.Close())
}

func (s *Sender) checkDrop() error {
	pinned, e := s.root.Stat(".")
	if e != nil {
		return e
	}
	current, e := os.Lstat(s.root.Name())
	if e != nil {
		return e
	}
	if !current.IsDir() || !os.SameFile(current, pinned) {
		return errors.New("发送目录已被替换，暂停清理和登记")
	}
	return PrepareDrop(s.root.Name(), s.owner, false)
}

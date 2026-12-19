package transfer

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"syncthing-file-archiver/internal/localfile"
)

type Receiver struct {
	*Channel
	incoming, archive *os.Root
	// CheckArchive verifies the configured root before committing a receipt.
	CheckArchive func() error
	// ArchiveSlots is shared across devices. Set it before starting the
	// receiver. A nil channel leaves the receiver unrestricted.
	ArchiveSlots chan struct{}
}

func (q *Channel) NewReceiver(incoming, archive string) (*Receiver, error) {
	in, err := os.OpenRoot(incoming)
	if err != nil {
		return nil, err
	}
	out, err := os.OpenRoot(archive)
	if err != nil {
		in.Close()
		return nil, err
	}
	return &Receiver{Channel: q, incoming: in, archive: out}, nil
}
func (r *Receiver) Close() error {
	return errors.Join(r.incoming.Close(), r.archive.Close())
}

func (r *Receiver) Reconcile(ctx context.Context) (pending int, again bool) {
	if ctx.Err() != nil {
		return 0, false
	}
	entries, err := keys(r.Requests, ".json")
	if err != nil {
		r.retry("", err)
		return 0, true
	}
	for _, key := range entries {
		if ctx.Err() != nil {
			return pending, false
		}
		h, id, e := r.readRequest(key)
		if e != nil {
			r.retry("", e)
			pending++
			continue
		}
		if r.confirmed(key, id) {
			continue
		}
		e = r.archiveOne(ctx, h, key, id)
		if ctx.Err() != nil {
			return pending, false
		}
		if e != nil {
			pending++
			// Metadata and data arrive independently. On missing payloads the
			// next Syncthing event will retry, even after a restart.
			if !errors.Is(e, os.ErrNotExist) {
				r.retry(h.File, e)
				again = true
			}
		}
	}
	r.pruneReceipts(ctx)
	return pending, again
}

func (r *Receiver) pruneReceipts(ctx context.Context) {
	if ctx.Err() != nil {
		return
	}
	ids, err := keys(r.Receipts, ".ok")
	if err != nil {
		r.retry("", err)
		return
	}
	for _, key := range ids {
		if ctx.Err() != nil {
			return
		}
		if _, e := os.Lstat(r.requestPath(key)); errors.Is(e, os.ErrNotExist) && ctx.Err() == nil {
			if e = os.Remove(r.receiptPath(key)); e != nil {
				r.retry("", e)
			}
		}
	}
}
func auditFile(ctx context.Context, root *os.Root, relative, expected string) (bool, error) {
	st, err := root.Lstat(relative)
	if err != nil {
		return false, err
	}
	if !st.Mode().IsRegular() {
		return false, errors.New("归档目标不是普通文件")
	}
	f, err := root.Open(relative)
	if err != nil {
		return false, err
	}
	defer f.Close()
	hash, err := digest(ctx, f)
	return hash == expected, err
}

func (r *Receiver) checkDestination() error {
	if r.CheckArchive != nil {
		if err := r.CheckArchive(); err != nil {
			return fmt.Errorf("归档根目录未通过检查，暂停回执：%v", err)
		}
	}
	pinned, err := r.archive.Stat(".")
	if err != nil {
		return err
	}
	current, err := os.Lstat(r.archive.Name())
	if err != nil || !current.IsDir() || !os.SameFile(current, pinned) {
		return errors.New("设备归档目录已移动或被替换，请恢复原目录并重新连接")
	}
	return nil
}

func (r *Receiver) checkRequest(h Request, key, id string) error {
	current, currentID, err := r.readRequest(key)
	if err != nil {
		return err
	}
	if currentID != id || current != h {
		return errors.New("投递记录已更新，等待下一轮复核")
	}
	return nil
}

func (r *Receiver) archiveOne(ctx context.Context, h Request, key, id string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	// Hold a slot for one file only. A device with a large queue must
	// release it before trying the next file so other devices can progress.
	if slots := r.ArchiveSlots; slots != nil {
		select {
		case slots <- struct{}{}:
			defer func() { <-slots }()
		case <-ctx.Done():
			return ctx.Err()
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		// The request may have changed while this receiver was waiting.
		if err := r.checkRequest(h, key, id); err != nil {
			return err
		}
	}
	if err := r.checkDestination(); err != nil {
		return err
	}
	local, err := checkName(h.File)
	if err != nil {
		return err
	}
	st, err := r.incoming.Lstat(local)
	if err != nil {
		return err
	}
	if !st.Mode().IsRegular() || st.Size() != h.Size {
		return errors.New("待收文件尚未就绪，等待同步")
	}
	src, err := r.incoming.Open(local)
	if err != nil {
		return err
	}
	defer src.Close()
	if err = roomForArchive(r.archive.Name(), h.Size); err != nil {
		return err
	}
	pending := ".partial-" + Token()
	f, err := r.archive.OpenFile(pending, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer r.archive.Remove(pending)
	defer f.Close()
	body := sha256.New()
	n, err := copyData(ctx, io.MultiWriter(f, body), io.LimitReader(src, h.Size+1))
	if err != nil {
		return err
	}
	if n != h.Size || fmt.Sprintf("%x", body.Sum(nil)) != h.SHA256 {
		return errors.New("文件与投递记录的 SHA-256 不符，等待新版本，不发回执")
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if err = r.archive.MkdirAll(filepath.Dir(local), 0700); err != nil {
		return err
	}
	ext := filepath.Ext(local)
	choices := []string{local, strings.TrimSuffix(local, ext) + "__" + h.SHA256[:16] + ext}
	// Hard links are used only within the independent archive, never into the
	// Syncthing tree. No operation replaces an existing archive.
	for _, dest := range choices {
		if err = ctx.Err(); err != nil {
			return err
		}
		// A large copy may have spanned another delivery at this path.
		if err = r.checkRequest(h, key, id); err != nil {
			return err
		}
		if err = ctx.Err(); err != nil {
			return err
		}
		err = r.archive.Link(pending, dest)
		if err != nil && !errors.Is(err, os.ErrExist) {
			return err
		}
		ok, err := auditFile(ctx, r.archive, dest, h.SHA256)
		if err != nil {
			return err
		}
		if !ok {
			continue
		}
		if err = r.checkRequest(h, key, id); err != nil {
			return err
		}
		if err = r.checkDestination(); err != nil {
			return err
		}
		if err = ctx.Err(); err != nil {
			return err
		}
		if err = localfile.Write(r.receiptPath(key), []byte(id+"\n")); err != nil {
			return err
		}
		r.emit("ARCHIVED", id, dest, n, h.SHA256)
		return nil
	}
	return errors.New("目标同名冲突，未发回执")
}

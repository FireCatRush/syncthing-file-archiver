package app

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"syncthing-file-archiver/internal/profile"
	"syncthing-file-archiver/internal/transfer"
)

const archiveMarker = ".sfa-archive"

var errOverlap = errors.New("发送和归档目录必须相互独立，不能与其他同步目录、应用目录重叠或相互包含")

func hasMarker(path string) (bool, error) {
	_, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

// Check both directions. In particular, a network loopback trial may run
// a client and a server on the same machine. A nested archive would be
// submitted forever, and a nested application could expose private state.
func checkSeparation(p profile.Profile, initial bool) error {
	root := folderFor(p)
	base, err := os.Stat(".")
	if err != nil {
		return err
	}
	for dir := root; ; dir = filepath.Dir(dir) {
		// On Windows TEMP commonly contains an 8.3 alias (RUNNER~1).
		// The canonical spelling may differ from the launch directory.
		if dir != root {
			if st, e := os.Stat(dir); e == nil && os.SameFile(base, st) {
				break
			}
		}
		var markers []string
		if dir != root || p.Role != profile.Client {
			markers = append(markers, ".stignore", ".stfolder")
		}
		if dir != root || p.Role != profile.Server {
			markers = append(markers, archiveMarker)
		}
		for _, name := range markers {
			exists, err := hasMarker(filepath.Join(dir, name))
			if err != nil {
				return err
			}
			if exists {
				return errOverlap
			}
		}
		// An instance's own state directory is private, including before
		// pairing. A different portable installation must remain private too.
		if _, err := os.Lstat(filepath.Join(dir, "state", "active.lock")); err == nil {
			return errOverlap
		}
		if _, err := os.Lstat(filepath.Join(dir, "state", "profile.json")); err == nil {
			return errOverlap
		}
		if filepath.Dir(dir) == dir {
			break
		}
	}
	if p.Role != profile.Client || !initial {
		return nil
	}
	return filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if path == root {
			return nil
		}
		name := strings.ToLower(d.Name())
		if name == archiveMarker || name == ".stfolder" || name == ".stignore" {
			if name != archiveMarker && filepath.Dir(path) == root {
				return nil
			} // PrepareDrop checks owner
			return errOverlap
		}
		parent := strings.ToLower(filepath.Base(filepath.Dir(path)))
		if parent == "state" && (name == "profile.json" || name == "active.lock" || name == "session.json") ||
			parent == "vendor" && (name == "syncthing" || name == "syncthing.exe") {
			return errOverlap
		}
		return nil
	})
}

func verifyArchive(p profile.Profile) error {
	root := folderFor(p)
	st, err := os.Lstat(root)
	if err != nil || !st.IsDir() {
		return errors.New("归档目录不可用，请核对磁盘挂载和原路径")
	}
	file := filepath.Join(root, archiveMarker)
	info, err := os.Lstat(file)
	if errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err != nil || !info.Mode().IsRegular() || info.Size() > 128 {
		return errors.New("归档目录标记异常，请检查磁盘和目录权限")
	}
	data, err := os.ReadFile(file)
	if err != nil || string(data) != "SFA3 "+transfer.Hash(p.Self)+"\n" {
		return errors.New("归档目录属于另一台设备或标记异常，请核对归档盘")
	}
	return nil
}

func prepareArchive(p profile.Profile, initial bool) error {
	err := verifyArchive(p)
	if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if !initial && p.ArchiveBound {
		return errors.New("未找到原归档标记，请核对挂载和备份，已暂停归档与回执")
	}
	root := folderFor(p)
	if initial {
		d, err := os.Open(root)
		if err != nil {
			return err
		}
		_, err = d.Readdirnames(1)
		d.Close()
		if err == nil {
			return errors.New("请为首次归档选择一个空文件夹，避免与已有文件混用")
		}
		if !errors.Is(err, io.EOF) {
			return err
		}
	}
	// An existing RC.2 default Archive can acquire the marker in place.
	f, err := os.OpenFile(filepath.Join(root, archiveMarker), os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintln(f, "SFA3", transfer.Hash(p.Self))
	if err == nil {
		err = f.Sync()
	}
	return errors.Join(err, f.Close())
}

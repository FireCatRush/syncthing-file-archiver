package profile

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

func installationRoot() (string, error) {
	base, err := filepath.Abs(".")
	if err != nil {
		return "", err
	}
	return filepath.EvalSymlinks(base)
}

func (p Profile) ArchiveRoot() string {
	if p.Archive != "" {
		return p.Archive
	}
	path, _ := filepath.Abs("Archive")
	return path
}

// A custom archive must already exist outside the portable installation.
// Missing mounts must never create a look-alike folder on the system disk.
func ArchiveDir(input string) (string, error) {
	if input == "" {
		return "", nil
	}
	if !filepath.IsAbs(input) {
		return "", errors.New("请填写归档目录的完整绝对路径，留空可使用默认 Archive")
	}
	base, err := installationRoot()
	if err != nil {
		return "", err
	}
	if filepath.Clean(input) == filepath.Join(base, "Archive") {
		return "", nil
	}
	dir, err := filepath.EvalSymlinks(input)
	if err != nil {
		return "", errors.New("找不到归档目录，请检查路径、挂载和权限")
	}
	home, _ := os.UserHomeDir()
	st, err := os.Lstat(dir)
	if err != nil || !st.IsDir() || contains(base, dir) || contains(dir, base) || filepath.Dir(dir) == dir ||
		strings.EqualFold(dir, home) || runtime.GOOS == "windows" && strings.HasPrefix(dir, `\\`) {
		return "", errors.New("请指定独立的本地归档目录，或留空使用默认 Archive")
	}
	return dir, nil
}

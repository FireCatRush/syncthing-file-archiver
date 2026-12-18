// Package upstream describes the unmodified external application.
// The same allowlist is embedded in the launcher and used by the release tool.
package upstream

import (
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
)

//go:embed syncthing.json
var raw []byte

type Asset struct {
	Filename     string `json:"filename"`
	SHA256       string `json:"sha256"`
	BinarySHA256 string `json:"binarySHA256"`
}
type Manifest struct {
	Version      string           `json:"version"`
	Source       string           `json:"source"`
	SourceSHA256 string           `json:"sourceSHA256"`
	Platforms    map[string]Asset `json:"platforms"`
}

var Locked = func() Manifest {
	var m Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		panic(err)
	}
	return m
}()

func Verify() (string, error) {
	platform := runtime.GOOS + "-" + runtime.GOARCH
	a, ok := Locked.Platforms[platform]
	if !ok {
		return "", fmt.Errorf("不支持的平台 %s", platform)
	}
	name := "syncthing"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	path, err := filepath.Abs(filepath.Join("vendor", name))
	if err != nil {
		return "", err
	}
	f, err := os.Open(path)
	if err != nil {
		return "", fmt.Errorf("缺少原版 Syncthing，请完整解压对应平台的发布包：%w", err)
	}
	defer f.Close()
	h := sha256.New()
	if _, err = io.Copy(h, f); err != nil {
		return "", err
	}
	if fmt.Sprintf("%x", h.Sum(nil)) != a.BinarySHA256 {
		return "", errors.New("Syncthing 校验失败，请重新解压完整发布包")
	}
	return path, nil
}

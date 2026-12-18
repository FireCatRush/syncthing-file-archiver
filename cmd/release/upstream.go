package main

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"syncthing-file-archiver/internal/bundle"
	"syncthing-file-archiver/internal/localfile"
	"syncthing-file-archiver/internal/upstream"
)

func download(url string) ([]byte, error) {
	client := http.Client{Timeout: 2 * time.Minute, CheckRedirect: func(r *http.Request, prev []*http.Request) error {
		if r.URL.Scheme != "https" || len(prev) > 8 {
			return errors.New("refused redirect")
		}
		return nil
	}}
	resp, e := client.Get(url)
	if e != nil {
		return nil, e
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	return io.ReadAll(io.LimitReader(resp.Body, 100<<20))
}
func official(cache string, offline bool, platform string) (bundle.Files, error) {
	spec, ok := upstream.Locked.Platforms[platform]
	if !ok || filepath.Base(spec.Filename) != spec.Filename {
		return nil, errors.New("missing upstream asset")
	}
	path := filepath.Join(cache, spec.Filename)
	raw, e := os.ReadFile(path)
	if !offline && errors.Is(e, os.ErrNotExist) {
		tag := "v" + upstream.Locked.Version
		for _, base := range []string{"https://release.syncthingcdn.net/", "https://github.com/syncthing/syncthing/releases/download/"} {
			url := base + tag + "/" + spec.Filename
			fmt.Println("Fetching", url)
			raw, e = download(url)
			if e == nil {
				break
			}
			fmt.Println("Download failed", e)
		}
		if e == nil && bundle.Sum(raw) == spec.SHA256 {
			e = localfile.Write(path, raw)
		}
	}
	if e != nil {
		return nil, e
	}
	if bundle.Sum(raw) != spec.SHA256 {
		return nil, fmt.Errorf("%s: upstream archive SHA-256 mismatch", path)
	}
	files, e := bundle.Read(spec.Filename, raw)
	if e != nil {
		return nil, e
	}
	exe := "syncthing"
	meta := ".metadata/"
	if strings.HasPrefix(platform, "windows-") {
		exe += ".exe"
		meta = "metadata/"
	}
	dir := "syncthing-" + platform + "-v" + upstream.Locked.Version + "/"
	keep := bundle.Files{}
	for _, name := range []string{exe, "LICENSE.txt", "README.txt", "AUTHORS.txt", meta + "release.sig"} {
		f, ok := files[dir+name]
		if !ok || len(f.Data) == 0 {
			return nil, fmt.Errorf("upstream file missing: %s", name)
		}
		if name == exe && bundle.Sum(f.Data) != spec.BinarySHA256 {
			return nil, errors.New("upstream executable SHA-256 mismatch")
		}
		f.Executable = name == exe
		keep["vendor/"+strings.TrimPrefix(name, meta)] = f
	}
	return keep, nil
}

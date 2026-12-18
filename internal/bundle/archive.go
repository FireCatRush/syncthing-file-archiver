// Package bundle reads and writes the small, fixed set of files in a release.
// It never extracts upstream paths to disk.
package bundle

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"slices"
	"strings"
	"time"
)

type Entry struct {
	Data       []byte
	Executable bool
}
type Files map[string]Entry

func Sum(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func valid(name string) bool {
	return fs.ValidPath(name) && name != "." && !strings.ContainsAny(name, ":\\\x00")
}

func (files Files) add(path string, mode fs.FileMode, src io.Reader) error {
	if !valid(path) || !mode.IsRegular() {
		return fmt.Errorf("invalid archive member %q", path)
	}
	if _, ok := files[path]; ok {
		return fmt.Errorf("duplicate archive member %q", path)
	}
	const limit = 128 << 20
	data, err := io.ReadAll(io.LimitReader(src, limit+1))
	if err != nil {
		return err
	}
	if len(data) > limit {
		return errors.New("archive member too large")
	}
	files[path] = Entry{data, mode&0111 != 0}
	return nil
}

func Read(name string, raw []byte) (Files, error) {
	files := Files{}
	if strings.HasSuffix(name, ".zip") {
		reader, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
		if err != nil {
			return nil, err
		}
		for _, f := range reader.File {
			if f.FileInfo().IsDir() {
				continue
			}
			src, err := f.Open()
			if err != nil {
				return nil, err
			}
			err = files.add(f.Name, f.Mode(), src)
			src.Close()
			if err != nil {
				return nil, err
			}
		}
		return files, nil
	}
	var r io.Reader = bytes.NewReader(raw)
	if strings.HasSuffix(name, ".tar.gz") {
		zipped, err := gzip.NewReader(r)
		if err != nil {
			return nil, err
		}
		defer zipped.Close()
		r = zipped
	} else if !strings.HasSuffix(name, ".tar") {
		return nil, errors.New("unsupported archive")
	}
	tr := tar.NewReader(r)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return files, nil
		}
		if err != nil {
			return nil, err
		}
		if h.Typeflag == tar.TypeDir || h.Typeflag == tar.TypeXGlobalHeader {
			continue
		}
		if err = files.add(h.Name, h.FileInfo().Mode(), tr); err != nil {
			return nil, err
		}
	}
}

var epoch = time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)

// Fixed ordering and timestamps make the archive independent of local clocks,
// checkout paths and local file permissions.
func (files Files) Encode(root, format string) ([]byte, error) {
	if !valid(root) {
		return nil, errors.New("invalid root folder")
	}
	var buf bytes.Buffer
	var zw *zip.Writer
	var gz *gzip.Writer
	var tw *tar.Writer
	switch format {
	case ".zip":
		zw = zip.NewWriter(&buf)
	case ".tar.gz":
		gz = gzip.NewWriter(&buf)
		tw = tar.NewWriter(gz)
	default:
		return nil, errors.New("unknown release format")
	}
	for _, key := range slices.Sorted(maps.Keys(files)) {
		if !valid(key) {
			return nil, fmt.Errorf("invalid path %q", key)
		}
		file := files[key]
		mode := fs.FileMode(0644)
		if file.Executable {
			mode = 0755
		}
		name := root + "/" + key
		var w io.Writer
		var err error
		if zw != nil {
			h := &zip.FileHeader{Name: name, Method: zip.Deflate, Modified: epoch}
			h.SetMode(mode)
			w, err = zw.CreateHeader(h)
		} else {
			h := &tar.Header{Name: name, Size: int64(len(file.Data)), Mode: int64(mode), ModTime: epoch, Typeflag: tar.TypeReg}
			err = tw.WriteHeader(h)
			w = tw
		}
		if err != nil {
			return nil, err
		}
		if _, err = w.Write(file.Data); err != nil {
			return nil, err
		}
	}
	if zw != nil {
		if err := zw.Close(); err != nil {
			return nil, err
		}
	} else {
		if err := tw.Close(); err != nil {
			return nil, err
		}
		if err := gz.Close(); err != nil {
			return nil, err
		}
	}
	return buf.Bytes(), nil
}

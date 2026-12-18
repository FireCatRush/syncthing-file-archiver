// Package integration tests release archives using only loopback, disposable
// identities and synthetic files. No running installation is used.
package integration

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	archiver "syncthing-file-archiver"
	"syncthing-file-archiver/internal/bundle"
	"syncthing-file-archiver/internal/upstream"
)

func packageDir(t *testing.T) string {
	t.Helper()
	dir := os.Getenv("SFA_RELEASE_DIR")
	if dir == "" {
		t.Skip("set SFA_RELEASE_DIR to the absolute directory containing release archives")
	}
	if !filepath.IsAbs(dir) {
		t.Fatal("SFA_RELEASE_DIR must be absolute")
	}
	return dir
}

func read(t *testing.T, file string) []byte {
	t.Helper()
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
func write(t *testing.T, name string, b []byte, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, b, mode); err != nil {
		t.Fatal(err)
	}
}
func filename(role, platform string) string {
	ext := ".tar.gz"
	if strings.HasPrefix(platform, "windows-") {
		ext = ".zip"
	}
	return "sfa-" + role + "-" + platform + "-v" + archiver.Version + ext
}
func unpack(t *testing.T, name string) bundle.Files {
	t.Helper()
	files, err := bundle.Read(name, read(t, filepath.Join(packageDir(t), name)))
	if err != nil {
		t.Fatal(err)
	}
	return files
}
func nativeFiles(t *testing.T, role string) bundle.Files {
	return unpack(t, filename(role, runtime.GOOS+"-"+runtime.GOARCH))
}
func TestReleaseContents(t *testing.T) {
	root := packageDir(t)
	sums := string(read(t, filepath.Join(root, "SHA256SUMS")))
	var manifest struct {
		Version, Commit string
		Programs        map[string]string `json:"programSHA256"`
		Packages        map[string]string `json:"packageSHA256"`
	}
	raw := read(t, filepath.Join(root, "manifest.json"))
	if err := json.Unmarshal(raw, &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.Version != archiver.Version || !strings.Contains(sums, bundle.Sum(raw)+"  manifest.json\n") {
		t.Fatal("manifest mismatch")
	}
	for name, digest := range manifest.Packages {
		if !filepath.IsLocal(name) || filepath.Base(name) != name || bundle.Sum(read(t, filepath.Join(root, name))) != digest ||
			!strings.Contains(sums, digest+"  "+name+"\n") {
			t.Fatal("bad package checksum", name)
		}
	}
	for _, pair := range [][2]string{{"server", "windows-amd64"}, {"client", "windows-amd64"}, {"client", "linux-amd64"}, {"client", "linux-arm64"}} {
		role, platform := pair[0], pair[1]
		name := filename(role, platform)
		t.Run(name, func(t *testing.T) {
			prefix := "sfa-" + role + "-" + platform + "/"
			start, exe := "start.sh", ""
			if strings.HasPrefix(platform, "windows-") {
				start, exe = "Start.cmd", ".exe"
			}
			files := unpack(t, name)
			expected := []string{"LICENSE", "VERSION", "THIRD_PARTY_NOTICES.md", "README.md", "TROUBLESHOOTING.md", start, role + exe,
				"vendor/README.txt", "vendor/AUTHORS.txt", "vendor/LICENSE.txt", "vendor/release.sig", "vendor/syncthing" + exe, "licenses/syncthing.json", "licenses/go-LICENSE.txt"}
			if len(files) != len(expected) {
				t.Fatal("unexpected release contents", len(files))
			}
			for _, f := range expected {
				if len(files[prefix+f].Data) == 0 {
					t.Fatal("missing", f)
				}
			}
			if strings.TrimSpace(string(files[prefix+"VERSION"].Data)) != archiver.Version {
				t.Fatal("outdated package version")
			}
			if !strings.Contains(string(files[prefix+"README.md"].Data), name) {
				t.Fatal("outdated deployment instructions")
			}
			if exe == "" {
				for _, p := range []string{role, "vendor/syncthing", start} {
					if !files[prefix+p].Executable {
						t.Fatal("not executable", p)
					}
				}
				if bytes.Contains(files[prefix+start].Data, []byte{'\r'}) {
					t.Fatal("wrong line endings")
				}
			} else if !bytes.Contains(files[prefix+start].Data, []byte("\r\n")) {
				t.Fatal("bad cmd line endings")
			}
			if bundle.Sum(files[prefix+"vendor/syncthing"+exe].Data) != upstream.Locked.Platforms[platform].BinarySHA256 {
				t.Fatal("official program changed")
			}
			if bundle.Sum(files[prefix+role+exe].Data) != manifest.Programs[name] || manifest.Packages[name] == "" {
				t.Fatal("application digest mismatch")
			}
		})
	}
	if manifest.Commit != "dev" {
		version := "syncthing-file-archiver-v" + archiver.Version
		source := unpack(t, version+"-source.zip")
		for _, path := range []string{"VERSION", "go.mod", "LICENSE", "cmd/client/main.go", "cmd/server/main.go", ".github/workflows/release.yml", "docs/releases/v" + archiver.Version + ".md"} {
			if len(source[version+"/"+path].Data) == 0 {
				t.Fatal("missing source", path)
			}
		}
	}
}

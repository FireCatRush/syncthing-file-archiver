// Package integration tests release archives using only loopback, disposable
// identities and synthetic files. No running installation is used.
package integration

import (
	"bytes"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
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

// An explicitly requested revision always means a release. In particular,
// a manifest marked as a preview cannot opt out of the source ZIP checks.
func checkPackageRevision(commit, expected string) error {
	if commit == "dev" {
		if expected != "" {
			return errors.New("expected a release commit, got a development preview")
		}
		return nil
	}
	if !regexp.MustCompile("^[0-9a-f]{40}$").MatchString(commit) {
		return errors.New("invalid package commit id")
	}
	if expected != "" && expected != commit {
		return errors.New("package does not match source revision")
	}
	return nil
}

func TestPackageRevision(t *testing.T) {
	const sha = "0123456789abcdef0123456789abcdef01234567"
	for _, tc := range []struct {
		commit, expected string
		valid            bool
	}{
		{"dev", "", true},
		{"dev", sha, false},
		{"dev", "dev", false},
		{sha, sha, true},
		{sha, strings.Repeat("a", 40), false},
		{"", sha, false},
		{"123", "123", false},
	} {
		if err := checkPackageRevision(tc.commit, tc.expected); (err == nil) != tc.valid {
			t.Errorf("commit=%q expected=%q: %v", tc.commit, tc.expected, err)
		}
	}
}

func TestReleaseContents(t *testing.T) {
	root := packageDir(t)
	sums := string(read(t, filepath.Join(root, "SHA256SUMS")))
	var manifest struct {
		Version, Commit string
		Syncthing       upstream.Manifest
		Programs        map[string]string `json:"programSHA256"`
		Desktop         map[string]string `json:"desktopSHA256"`
		Packages        map[string]string `json:"packageSHA256"`
	}
	raw := read(t, filepath.Join(root, "manifest.json"))
	if err := json.Unmarshal(raw, &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.Version != archiver.Version || !strings.Contains(sums, bundle.Sum(raw)+"  manifest.json\n") {
		t.Fatal("manifest mismatch")
	}
	if !reflect.DeepEqual(manifest.Syncthing, upstream.Locked) {
		t.Fatal("manifest does not match the locked Syncthing release")
	}
	want, pinned := os.LookupEnv("SFA_EXPECT_COMMIT")
	if pinned && want == "" {
		t.Fatal("SFA_EXPECT_COMMIT must not be empty")
	}
	if !pinned && manifest.Commit != "dev" {
		if out, err := exec.Command("git", "rev-parse", "HEAD").Output(); err == nil {
			want = strings.TrimSpace(string(out))
		}
	}
	if err := checkPackageRevision(manifest.Commit, want); err != nil {
		t.Fatal(err)
	}
	wanted := map[string]bool{}
	for _, target := range [][2]string{{"server", "windows-amd64"}, {"client", "windows-amd64"}, {"client", "linux-amd64"}, {"client", "linux-arm64"}} {
		wanted[filename(target[0], target[1])] = true
	}
	if manifest.Commit != "dev" {
		wanted["syncthing-file-archiver-v"+archiver.Version+"-source.zip"] = true
		entries, err := os.ReadDir(root)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) != len(wanted)+2 {
			t.Fatal("release directory must contain only four runtime packages, source, manifest and checksum list")
		}
		for _, e := range entries {
			if !e.Type().IsRegular() || !wanted[e.Name()] && e.Name() != "manifest.json" && e.Name() != "SHA256SUMS" {
				t.Fatal("unexpected artifact", e.Name())
			}
		}
	}
	if len(manifest.Programs) != 4 || len(manifest.Desktop) != 2 || len(manifest.Packages) != len(wanted) {
		t.Fatal("incorrect manifest inventory")
	}
	checksums := maps.Clone(manifest.Packages)
	checksums["manifest.json"] = bundle.Sum(raw)
	var expectedSums strings.Builder
	for _, name := range slices.Sorted(maps.Keys(checksums)) {
		expectedSums.WriteString(checksums[name] + "  " + name + "\n")
	}
	if sums != expectedSums.String() {
		t.Fatal("SHA256SUMS does not match the exact manifest inventory")
	}
	for name, digest := range manifest.Packages {
		if !wanted[name] {
			t.Fatal("unknown package", name)
		}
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
			expected := []string{"LICENSE", "VERSION", "THIRD_PARTY_NOTICES.md", "README.md", "TROUBLESHOOTING.md", "RESOURCES.md", start, role + exe,
				"vendor/README.txt", "vendor/AUTHORS.txt", "vendor/LICENSE.txt", "vendor/release.sig", "vendor/syncthing" + exe, "licenses/syncthing.json", "licenses/go-LICENSE.txt"}
			if exe == "" {
				expected = append(expected, "install.sh")
			} else {
				expected = append(expected, "SFA.exe", "WINDOWS.md", "开始使用.txt")
				guide := files[prefix+"开始使用.txt"].Data
				if !bytes.HasPrefix(guide, []byte{0xef, 0xbb, 0xbf}) || !bytes.Contains(guide, []byte("SFA.exe")) || !bytes.Contains(guide, []byte("\r\n")) {
					t.Fatal("missing or invalid quick start file")
				}
				if bundle.Sum(files[prefix+"SFA.exe"].Data) != manifest.Desktop[name] {
					t.Fatal("desktop digest mismatch")
				}
			}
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
				for _, p := range []string{role, "vendor/syncthing", start, "install.sh"} {
					if !files[prefix+p].Executable {
						t.Fatal("not executable", p)
					}
				}
				if bytes.Contains(files[prefix+start].Data, []byte{'\r'}) || bytes.Contains(files[prefix+"install.sh"].Data, []byte{'\r'}) {
					t.Fatal("wrong line endings")
				}
			} else if !bytes.Contains(files[prefix+start].Data, []byte("\r\n")) {
				t.Fatal("bad cmd line endings")
			}
			var license upstream.Manifest
			if err := json.Unmarshal(files[prefix+"licenses/syncthing.json"].Data, &license); err != nil || !reflect.DeepEqual(license, upstream.Locked) {
				t.Fatal("package does not contain the expected Syncthing source and platform checksums")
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
		// A source archive can be tested outside of Git. Inside a checkout
		// (always in release CI) also check the complete tree, including QA,
		// dependencies, dotfiles and docs beyond the required entry points.
		if want != "" {
			tree, err := exec.Command("git", "ls-tree", "--full-tree", "-rz", "--name-only", manifest.Commit).Output()
			if err != nil {
				t.Fatal("cannot list the expected release commit", err)
			}
			names := strings.Split(strings.TrimSuffix(string(tree), "\x00"), "\x00")
			if len(names) != len(source) {
				t.Fatalf("source inventory has %d paths, commit has %d", len(source), len(names))
			}
			for _, path := range names {
				if _, ok := source[version+"/"+path]; !ok {
					t.Fatal("commit path missing from source", path)
				}
			}
		}
		for _, path := range []string{
			"VERSION", "go.mod", "LICENSE", "cmd/client/main.go", "cmd/server/main.go", "cmd/sfa-desktop/main_windows.go",
			".github/workflows/release.yml", "deploy/linux/install.sh", "docs/windows-background.md", "docs/resources.md",
			"docs/releases/v" + archiver.Version + ".md", "docs/validation/v3/rc.3.md", "docs/validation/v3/performance.md",
			"scripts/measure-idle.ps1", "scripts/measure-linux.sh", "scripts/ux/relay.mjs", "scripts/ux/package-lock.json",
		} {
			if len(source[version+"/"+path].Data) == 0 {
				t.Fatal("missing source", path)
			}
		}
	}
}

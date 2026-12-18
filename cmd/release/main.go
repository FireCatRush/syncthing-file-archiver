// Command release produces four independent portable packages, a source
// snapshot and checksums. It never copies a running installation.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"

	archiver "syncthing-file-archiver"
	"syncthing-file-archiver/internal/bundle"
	"syncthing-file-archiver/internal/localfile"
	"syncthing-file-archiver/internal/upstream"
)

type target struct{ role, platform string }

var targets = []target{
	{"server", "windows-amd64"},
	{"client", "windows-amd64"},
	{"client", "linux-amd64"},
	{"client", "linux-arm64"},
}

type manifest struct {
	Version   string            `json:"version"`
	Commit    string            `json:"commit"`
	Go        string            `json:"go"`
	Syncthing upstream.Manifest `json:"syncthing"`
	Programs  map[string]string `json:"programSHA256"`
	Packages  map[string]string `json:"packageSHA256"`
}

var tag = "v" + archiver.Version

func main() {
	preview := flag.Bool("preview", false, "use working files, skip source snapshot and write only to build/preview")
	offline := flag.Bool("offline", false, "require verified local upstream archives")
	cache := flag.String("cache", "build/upstream", "local upstream cache")
	prepare := flag.Bool("prepare", false, "verify or download upstream applications only")
	out := flag.String("out", "", "output directory (default releases/"+tag+")")
	flag.Parse()
	if flag.NArg() != 0 {
		flag.Usage()
		os.Exit(2)
	}
	if e := run(*cache, *out, *preview, *offline, *prepare); e != nil {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(1)
	}
}

func run(cache, out string, preview, offline, prepare bool) error {
	if !regexp.MustCompile(`^v[0-9]+\.[0-9]+\.[0-9]+(-rc\.[0-9]+)?$`).MatchString(tag) {
		return errors.New("invalid VERSION")
	}
	if _, err := os.Stat("internal/upstream/syncthing.json"); err != nil {
		return errors.New("run from the repository root")
	}
	if err := os.MkdirAll(cache, 0700); err != nil {
		return err
	}
	officialFiles := map[string]bundle.Files{}
	for _, p := range slices.Sorted(maps.Keys(upstream.Locked.Platforms)) {
		files, err := official(cache, offline, p)
		if err != nil {
			return err
		}
		officialFiles[p] = files
		fmt.Println("Verified Syncthing", upstream.Locked.Version, p)
	}
	if prepare {
		return nil
	}
	m := manifest{Version: archiver.Version, Commit: "dev", Go: runtime.Version(), Syncthing: upstream.Locked, Programs: map[string]string{}, Packages: map[string]string{}}
	if preview {
		if out != "" {
			return errors.New("preview cannot use -out")
		}
		out = filepath.Join("build", "preview")
	} else {
		if out == "" {
			out = filepath.Join("releases", tag)
		}
		commit, e := cleanCommit()
		if e != nil {
			return e
		}
		m.Commit = commit
	}
	scratch, err := os.MkdirTemp("build", "compile-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(scratch)
	assets := map[string][]byte{}
	for _, target := range targets {
		files := maps.Clone(officialFiles[target.platform])
		name, data, program, e := assemble(target, files, scratch, m.Commit)
		if e != nil {
			return e
		}
		assets[name] = data
		m.Programs[name] = program
		fmt.Println("Built", name)
	}
	if !preview {
		data, e := source(m.Commit)
		if e != nil {
			return e
		}
		assets["syncthing-file-archiver-"+tag+"-source.zip"] = data
		if c, err := cleanCommit(); err != nil || c != m.Commit {
			return errors.New("source changed during release build")
		}
	}
	for name, data := range assets {
		m.Packages[name] = bundle.Sum(data)
	}
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	assets["manifest.json"] = append(b, '\n')
	var sums bytes.Buffer
	for _, name := range slices.Sorted(maps.Keys(assets)) {
		fmt.Fprintf(&sums, "%s  %s\n", bundle.Sum(assets[name]), name)
	}
	assets["SHA256SUMS"] = sums.Bytes()
	if !preview {
		existing, e := os.ReadDir(out)
		if e != nil && !errors.Is(e, os.ErrNotExist) {
			return e
		}
		for _, file := range existing {
			old, ok := assets[file.Name()]
			if !ok || !file.Type().IsRegular() {
				return fmt.Errorf("unexpected output entry %s", file.Name())
			}
			data, err := os.ReadFile(filepath.Join(out, file.Name()))
			if err != nil || !bytes.Equal(data, old) {
				return fmt.Errorf("refusing to overwrite a different release at %s", out)
			}
		}
	}
	if err = os.MkdirAll(out, 0755); err != nil {
		return err
	}
	for name, data := range assets {
		path := filepath.Join(out, name)
		if err = localfile.Write(path, data); err != nil {
			return err
		}
		if err = os.Chmod(path, 0644); err != nil {
			return err
		}
	}
	fmt.Println("Output", out)
	return nil
}
func cleanCommit() (string, error) {
	status, err := exec.Command("git", "status", "--porcelain", "--untracked-files=normal").Output()
	if err != nil || len(status) != 0 {
		return "", errors.New("a clean Git checkout is required for releases, use -preview for development")
	}
	raw, e := exec.Command("git", "rev-parse", "HEAD").Output()
	sha := strings.TrimSpace(string(raw))
	if e != nil || !regexp.MustCompile(`^[a-f0-9]{40,64}$`).MatchString(sha) {
		return "", errors.New("no valid source commit")
	}
	return sha, nil
}

func source(commit string) ([]byte, error) {
	raw, err := exec.Command("git", "archive", "--format=tar", commit).Output()
	if err != nil {
		return nil, err
	}
	files, err := bundle.Read("source.tar", raw)
	if err != nil {
		return nil, err
	}
	for path := range files {
		if sensitive.MatchString(path) {
			return nil, fmt.Errorf("private or generated file in source snapshot %q", path)
		}
	}
	return files.Encode("syncthing-file-archiver-"+tag, ".zip")
}

var sensitive = regexp.MustCompile(`(?i)^(releases|tools/go)(/|$)|(^|/)(state|drop|archive|spool|receipts|build|backups|vendor|\.git)(/|$)|\.(exe|key|pem|log(\.1)?|pkt|pfx|zip|bundle)$|(^|/)((profile|session|pair)\.json|config\.xml|\.env|\.stignore)$`)

func assemble(t target, files bundle.Files, scratch, commit string) (string, []byte, string, error) {
	goos, arch, _ := strings.Cut(t.platform, "-")
	exe, ext, start, script := t.role, ".tar.gz", "start.sh", "deploy/linux/start.sh"
	if goos == "windows" {
		exe += ".exe"
		ext = ".zip"
		start = "Start.cmd"
		script = "deploy/windows/Start.cmd"
	}
	root := "sfa-" + t.role + "-" + t.platform
	program := filepath.Join(scratch, root+"-"+exe)
	goexe := filepath.Join(runtime.GOROOT(), "bin", "go")
	if runtime.GOOS == "windows" {
		goexe += ".exe"
	}
	cmd := exec.Command(goexe, "build", "-trimpath", "-buildvcs=false", "-ldflags", "-s -w -X syncthing-file-archiver/internal/app.Commit="+commit, "-o", program, "./cmd/"+t.role)
	cmd.Env = append(os.Environ(), "GOOS="+goos, "GOARCH="+arch, "GOAMD64=v1", "GOARM64=v8.0", "CGO_ENABLED=0", "GOTOOLCHAIN=local", "GOPROXY=off", "GOWORK=off", "GOFLAGS=", "GOENV=off")
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return "", nil, "", err
	}
	data, err := os.ReadFile(program)
	if err != nil {
		return "", nil, "", err
	}
	files[exe] = bundle.Entry{Data: data, Executable: true}
	for dest, src := range map[string]string{
		start: script, "README.md": "docs/" + t.role + "/" + t.platform + "/README.md",
		"LICENSE": "LICENSE", "THIRD_PARTY_NOTICES.md": "THIRD_PARTY_NOTICES.md",
		"licenses/go-LICENSE.txt": "third_party/go/LICENSE.txt",
		"licenses/syncthing.json": "internal/upstream/syncthing.json",
		"TROUBLESHOOTING.md":      "docs/TROUBLESHOOTING.md",
		"VERSION":                 "VERSION",
	} {
		b, e := os.ReadFile(filepath.FromSlash(src))
		if e != nil {
			return "", nil, "", e
		}
		b = bytes.ReplaceAll(b, []byte("\r\n"), []byte("\n"))
		if dest == "Start.cmd" {
			b = bytes.ReplaceAll(b, []byte("\n"), []byte("\r\n"))
		}
		files[dest] = bundle.Entry{Data: b, Executable: dest == "start.sh"}
	}
	raw, err := files.Encode(root, ext)
	return root + "-" + tag + ext, raw, bundle.Sum(data), err
}

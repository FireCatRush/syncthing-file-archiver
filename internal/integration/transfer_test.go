package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"syncthing-file-archiver/internal/app"
	"syncthing-file-archiver/internal/bundle"
)

type instance struct {
	t              *testing.T
	dir, exe, role string
	child          *exec.Cmd
	done           chan error
}

func install(t *testing.T, role string, files bundle.Files) *instance {
	t.Helper()
	return installInto(t, filepath.Join(t.TempDir(), "测试 "+role), role, files)
}

func installInto(t *testing.T, dir, role string, files bundle.Files) *instance {
	t.Helper()
	executable := role
	if runtime.GOOS == "windows" {
		executable += ".exe"
	}
	for name, entry := range files {
		_, path, ok := strings.Cut(name, "/")
		if !ok || !filepath.IsLocal(filepath.FromSlash(path)) {
			t.Fatal("invalid path", name)
		}
		mode := os.FileMode(0600)
		if entry.Executable {
			mode = 0700
		}
		write(t, filepath.Join(dir, filepath.FromSlash(path)), entry.Data, mode)
	}
	if runtime.GOOS == "linux" && role == "server" {
		// No Linux server is distributed. Exercise the same shared Go core
		// in a disposable native harness with the official Linux transport.
		if harness := os.Getenv("SFA_TEST_SERVER"); harness != "" {
			write(t, filepath.Join(dir, role), read(t, harness), 0700)
		} else {
			cmd := exec.Command("go", "build", "-trimpath", "-o", filepath.Join(dir, role), "./cmd/server")
			cmd.Dir = "../.."
			if b, e := cmd.CombinedOutput(); e != nil {
				t.Fatalf("build native harness: %v %s", e, b)
			}
		}
	}
	i := &instance{t: t, dir: dir, exe: filepath.Join(dir, executable), role: role}
	t.Cleanup(i.stop)
	return i
}

// Optional local ARM64 execution on a Linux x64 test host. Use a dedicated,
// trusted tools directory. Both the client and its official Syncthing child
// run via PRoot/QEMU. No binfmt registration or elevated access is needed.
func (i *instance) command(ctx context.Context, exe string, args ...string) *exec.Cmd {
	tools := os.Getenv("SFA_ARM_TOOLS")
	if i.role != "client" || tools == "" {
		return exec.CommandContext(ctx, exe, args...)
	}
	cmd := exec.CommandContext(ctx, filepath.Join(tools, "usr/bin/proot"), append([]string{"-q", filepath.Join(tools, "usr/bin/qemu-aarch64-static"), exe}, args...)...)
	// Keep the emulated process independent of host tooling, credentials
	// and shell environment. PRoot traces every nested exec.
	cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + i.dir, "PWD=" + i.dir, "LC_ALL=C.UTF-8", "TMPDIR=/tmp", "GOMAXPROCS=2",
		"LD_LIBRARY_PATH=" + filepath.Join(tools, "usr/lib/x86_64-linux-gnu")}
	cmd.Dir = i.dir
	return cmd
}

func (i *instance) run(args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 135*time.Second)
	defer cancel()
	cmd := i.command(ctx, i.exe, args...)
	b, e := cmd.CombinedOutput()
	return strings.TrimSpace(string(b)), e
}
func (i *instance) cli(args ...string) string {
	i.t.Helper()
	out, e := i.run(args...)
	if e != nil {
		op := "launch"
		if len(args) > 0 {
			op = args[0]
		}
		i.t.Fatalf("%s %s failed: %v", i.role, op, e)
	}
	return out
}

var localHTTP = &http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{Proxy: nil}}

func (i *instance) status() (app.Snapshot, bool) {
	var result app.Snapshot
	var s struct{ URL, Token string }
	b, e := os.ReadFile(filepath.Join(i.dir, "state", "session.json"))
	if e != nil || json.Unmarshal(b, &s) != nil || !strings.HasPrefix(s.URL, "http://127.0.0.1:") {
		return result, false
	}
	req, e := http.NewRequest("GET", s.URL+"/api/status", nil)
	if e != nil {
		return result, false
	}
	req.Header.Set("Authorization", "Bearer "+s.Token)
	resp, e := localHTTP.Do(req)
	if e != nil {
		return result, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 || json.NewDecoder(resp.Body).Decode(&result) != nil {
		return result, false
	}
	return result, true
}
func (i *instance) until(label string, fn func(app.Snapshot) bool) app.Snapshot {
	i.t.Helper()
	deadline := time.Now().Add(70 * time.Second)
	var last app.Snapshot
	for time.Now().Before(deadline) {
		select {
		case e := <-i.done:
			i.child = nil
			i.t.Fatalf("%s unexpectedly exited during %s: %v", i.role, label, e)
		default:
		}
		v, ok := i.status()
		if ok {
			last = v
			if fn(v) {
				return v
			}
		}
		time.Sleep(300 * time.Millisecond)
	}
	stages := make([]string, 0, len(last.Activity))
	for _, v := range last.Activity {
		stages = append(stages, v.Stage)
	}
	i.t.Fatalf("%s timeout: %s (engine %s, error=%t, stages %v)", i.role, label, last.Engine, last.Error != "", stages)
	return last
}
func (i *instance) start(args ...string) app.Snapshot {
	i.t.Helper()
	exe := i.exe
	if i.role == "client" && runtime.GOOS == "linux" {
		exe = filepath.Join(i.dir, "start.sh")
	}
	cmd := i.command(context.Background(), exe, append([]string{"--headless"}, args...)...)
	// Headless startup prints a pairing invitation. Leave the subprocess
	// output disconnected from CI logs and retain only the exit status.
	if e := cmd.Start(); e != nil {
		i.t.Fatal(e)
	}
	i.child = cmd
	done := make(chan error, 1)
	i.done = done
	go func() { done <- cmd.Wait() }()
	return i.until("startup", func(v app.Snapshot) bool { return v.Engine == "ready" })
}
func (i *instance) stop() {
	if i.child == nil {
		return
	}
	_, _ = i.run("stop")
	select {
	case e := <-i.done:
		if e != nil {
			i.t.Error(e)
		}
	case <-time.After(20 * time.Second):
		_ = i.child.Process.Kill()
		<-i.done
		i.t.Error("shutdown timed out")
	}
	i.child = nil
}
func exists(path string) bool { _, e := os.Stat(path); return e == nil }
func contains(v app.Snapshot, stage, file string) bool {
	for _, e := range v.Activity {
		if e.Stage == stage && e.File == file {
			return true
		}
	}
	return false
}

func verifyEngineBudget(t *testing.T, dir string, count, maxFolders, incoming int) {
	t.Helper()
	var cfg struct {
		Folders []struct {
			Scan    int  `xml:"rescanIntervalS,attr"`
			Watch   bool `xml:"fsWatcherEnabled,attr"`
			Hashers int  `xml:"hashers"`
			Copiers int  `xml:"copiers"`
		} `xml:"folder"`
		Concurrency int `xml:"options>maxFolderConcurrency"`
		Incoming    int `xml:"options>maxConcurrentIncomingRequestKiB"`
	}
	if err := xml.Unmarshal(read(t, filepath.Join(dir, "state", "syncthing", "config.xml")), &cfg); err != nil {
		t.Fatal(err)
	}
	if len(cfg.Folders) != count || cfg.Concurrency != maxFolders || cfg.Incoming != incoming {
		t.Fatal("unexpected engine limits", len(cfg.Folders), cfg.Concurrency, cfg.Incoming)
	}
	for _, f := range cfg.Folders {
		if f.Scan != 120 || !f.Watch || f.Hashers != 1 || f.Copiers != 1 {
			t.Fatal("unexpected scanner budget", f)
		}
	}
}

func TestDelivery(t *testing.T) {
	packageDir(t)
	listener, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	addr := listener.Addr().String()
	listener.Close()
	clients := nativeFiles(t, "client")
	servers := clients
	if tools := os.Getenv("SFA_ARM_TOOLS"); tools != "" {
		if runtime.GOOS != "linux" || runtime.GOARCH != "amd64" || !filepath.IsAbs(tools) {
			t.Fatal("emulation requires Linux x64 and an absolute SFA_ARM_TOOLS path")
		}
		for _, name := range []string{"proot", "qemu-aarch64-static"} {
			if !exists(filepath.Join(tools, "usr/bin", name)) {
				t.Fatal("emulator missing", name)
			}
		}
		t.Log("Testing the ARM64 client package on a Linux x64 host via PRoot and QEMU")
		clients = unpack(t, filename("client", "linux-arm64"))
	}
	if runtime.GOOS == "windows" {
		servers = nativeFiles(t, "server")
	}
	s, a, b := install(t, "server", servers), install(t, "client", clients), install(t, "client", clients)
	invite := s.start("--mode", "direct", "--address", addr).Invite
	x := a.start("--invite", invite)
	custom := t.TempDir()
	y := b.start("--invite", invite, "--source", custom)
	if x.ID == y.ID || x.Invite != "" || x.Cleanup || y.Cleanup {
		t.Fatal("unexpected initial client profile")
	}
	if out, e := a.run("cleanup", "on", "--confirm", "DELETE"); e == nil {
		t.Fatal("cleanup before receipt", out)
	}
	s.cli("add", x.ID, "站点-A")
	if out := a.cli("probe", "--wait"); !strings.Contains(out, "ACK → KEEP") {
		t.Fatal("probe did not confirm retention", out)
	}
	first := a.until("probe ACK", func(v app.Snapshot) bool { return v.HasReceipt })
	probe := ""
	for _, item := range first.Activity {
		if item.Stage == "ACK" {
			probe = item.File
			break
		}
	}
	if probe == "" || !exists(filepath.Join(x.Path, probe)) {
		t.Fatal("probe not retained")
	}
	if _, e := s.run("add", y.ID, "站点-a"); e == nil {
		t.Fatal("duplicate folder accepted")
	}
	s.cli("add", y.ID, "站点-B")
	s.until("both online", func(v app.Snapshot) bool {
		return len(v.Devices) == 2 && v.Devices[0].Connected && v.Devices[1].Connected && v.Devices[1].Progress != nil
	})
	if out, e := a.run("cleanup", "on", "--confirm", "YES"); e == nil {
		t.Fatal("bad confirmation accepted", out)
	}
	a.cli("cleanup", "on", "--confirm", "DELETE")
	if out := a.cli("probe", "--wait"); !strings.Contains(out, "ACK → DELETED") || strings.Contains(out, probe) {
		t.Fatal("probe did not confirm deletion for the correct file", out)
	}
	s.cli("pause", x.ID)
	s.until("paused", func(v app.Snapshot) bool {
		return v.Devices[0].Paused && !v.Devices[0].Connected && v.Devices[1].Connected
	})
	file := "子目录/result.bin"
	ax, by := filepath.Join(x.Path, file), filepath.Join(custom, file)
	body := bytes.Repeat([]byte("synthetic\n"), 100000)
	write(t, ax, body, 0600)
	write(t, by, []byte("second"), 0600)
	write(t, filepath.Join(custom, "incomplete.part"), []byte("draft"), 0600)
	write(t, filepath.Join(b.dir, "outside.txt"), []byte("private"), 0600)
	a.until("offline request", func(v app.Snapshot) bool { return contains(v, "QUEUED", file) })
	b.until("other device ACK", func(v app.Snapshot) bool { return contains(v, "ACK", file) })
	serverA := filepath.Join(s.dir, "Archive", "站点-A")
	serverB := filepath.Join(s.dir, "Archive", "站点-B")
	if !exists(ax) || exists(filepath.Join(serverA, file)) || !exists(by) || string(read(t, filepath.Join(serverB, file))) != "second" {
		t.Fatal("isolation failed")
	}
	if e = filepath.WalkDir(filepath.Join(a.dir, "state", "channels"), func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if !d.IsDir() && (info.Size() > 4096 || strings.HasSuffix(path, ".pkt")) {
			return fmt.Errorf("unexpected client copy %s", d.Name())
		}
		return nil
	}); e != nil {
		t.Fatal(e)
	}
	s.stop()
	a.stop()
	a.start()
	if !exists(ax) {
		t.Fatal("offline source removed")
	}
	after := s.start()
	if after.Invite != invite || len(after.Devices) != 2 || !after.Devices[0].Paused {
		t.Fatal("lost identity or pause state")
	}
	s.cli("resume", x.ID)
	a.until("safe cleanup", func(v app.Snapshot) bool { return contains(v, "DELETED", file) && !exists(ax) })
	if !bytes.Equal(read(t, filepath.Join(serverA, file)), body) || !exists(filepath.Join(x.Path, probe)) {
		t.Fatal("archive mismatch or unintended cleanup")
	}
	a.cli("cleanup", "off")
	var current app.Snapshot
	if e = json.Unmarshal([]byte(a.cli("status", "--json")), &current); e != nil || current.Cleanup {
		t.Fatal("failed to disable cleanup", e)
	}
	if exists(filepath.Join(serverB, "incomplete.part")) || exists(filepath.Join(serverB, "outside.txt")) {
		t.Fatal("source scope not respected")
	}
	var mirrored string
	roots, e := os.ReadDir(filepath.Join(s.dir, "state", "channels"))
	if e != nil {
		t.Fatal(e)
	}
	for _, root := range roots {
		data := filepath.Join(s.dir, "state", "channels", root.Name(), "incoming")
		if exists(filepath.Join(data, "incomplete.part")) || exists(filepath.Join(data, "outside.txt")) {
			t.Fatal("ignored data transmitted")
		}
		if exists(filepath.Join(data, probe)) {
			mirrored = filepath.Join(data, file)
		}
	}
	if mirrored == "" {
		t.Fatal("missing mirror")
	}
	s.until("mirror deletion", func(v app.Snapshot) bool { return !exists(mirrored) })
	if !bytes.Equal(read(t, filepath.Join(serverA, file)), body) {
		t.Fatal("propagated delete damaged archive")
	}
	verifyEngineBudget(t, a.dir, 3, 2, 32<<10)
	verifyEngineBudget(t, s.dir, 6, 4, 64<<10)
	// Neither a zero-byte file nor finalizing a temporary name increases the
	// number of bytes under Drop. Neither path calls probe or an explicit rescan.
	if err := os.Rename(filepath.Join(custom, "incomplete.part"), filepath.Join(custom, "finished.txt")); err != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(custom, "empty.bin"), nil, 0600)
	b.until("same-byte-count deliveries", func(v app.Snapshot) bool {
		return contains(v, "KEEP", "empty.bin") && contains(v, "KEEP", "finished.txt")
	})
	for name, want := range map[string]string{"empty.bin": "", "finished.txt": "draft"} {
		if string(read(t, filepath.Join(serverB, name))) != want || string(read(t, filepath.Join(custom, name))) != want {
			t.Fatal("idle delivery damaged content", name)
		}
	}
}

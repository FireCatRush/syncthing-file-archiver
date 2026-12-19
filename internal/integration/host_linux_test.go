package integration

import (
	"bytes"
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"syncthing-file-archiver/internal/app"
)

// The default test suite is unprivileged. Only the dedicated, opt-in step
// on an ephemeral GitHub-hosted runner may install an actual system unit.
func TestHostedLinuxService(t *testing.T) {
	if os.Getenv("SFA_TEST_HOST_SERVICES") != "1" || os.Getenv("GITHUB_ACTIONS") != "true" ||
		os.Getenv("RUNNER_ENVIRONMENT") != "github-hosted" || os.Getenv("RUNNER_OS") != "Linux" ||
		os.Getenv("CI") != "true" || os.Getenv("RUNNER_ARCH") != "X64" || os.Getenv("SFA_ARM_TOOLS") != "" ||
		!regexp.MustCompile("^[0-9]+$").MatchString(os.Getenv("GITHUB_RUN_ID")) || !filepath.IsAbs(os.Getenv("RUNNER_TEMP")) {
		t.Skip("only enabled on an isolated GitHub-hosted Linux runner")
	}
	if os.Geteuid() == 0 || !exists("/run/systemd/system") || exec.Command("/usr/bin/sudo", "-n", "/usr/bin/true").Run() != nil {
		t.Fatal("hosted Linux test requires systemd and noninteractive service administration")
	}
	const unit = "sfa-client.service"
	const path = "/etc/systemd/system/" + unit
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatal("will not touch a pre-existing unit")
	}
	state, err := exec.Command("/usr/bin/systemctl", "show", unit, "-p", "LoadState", "--value").Output()
	if err != nil || strings.TrimSpace(string(state)) != "not-found" {
		t.Fatalf("unexpected initial unit state %q, %v", state, err)
	}
	files := nativeFiles(t, "client")
	s, c := install(t, "server", files), install(t, "client", files)
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := listener.Addr().String()
	listener.Close()
	invite := s.start("--mode", "direct", "--address", addr).Invite
	c.cli("setup", "--invite", invite)
	id := c.cli("id")
	s.cli("add", id, "hosted-site")
	// Only the exact unit produced by this temporary client is ours.
	rendered := c.cli("service", "print")
	owned := func() bool {
		st, e := os.Lstat(path)
		if e != nil || !st.Mode().IsRegular() {
			return false
		}
		b, e := os.ReadFile(path)
		return e == nil && strings.TrimSpace(string(b)) == rendered && strings.Contains(rendered, c.dir)
	}
	t.Cleanup(func() {
		if owned() {
			if _, err := c.run("service", "uninstall"); err != nil {
				t.Errorf("temporary service cleanup: %v", err)
			}
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Second)
	defer cancel()
	script := exec.CommandContext(ctx, filepath.Join(c.dir, "install.sh"))
	// Do not echo generated device identifiers in the public workflow.
	var stderr bytes.Buffer
	script.Stderr = &stderr
	if err := script.Run(); err != nil {
		t.Fatalf("system service install: %v %s", err, stderr.String())
	}
	if !owned() {
		t.Fatal("installed unit did not match its verified source")
	}
	check := func() app.Snapshot {
		v := c.until("systemd client", func(v app.Snapshot) bool { return v.Engine == "ready" && len(v.Devices) == 1 && v.Devices[0].Connected })
		show := c.cli("service", "status")
		if v.Runtime != "systemd" || v.ID != id || v.PID <= 0 || !strings.Contains(show, "MainPID="+strconv.Itoa(v.PID)) || !strings.Contains(show, "UnitFileState=enabled") {
			t.Fatal("runtime, PID, identity or startup setting mismatch")
		}
		return v
	}
	first := check()
	// Exercise the documented optional budget only on this newly installed
	// disposable unit. Inspect the actual cgroup, not just systemd's reply.
	if exists("/sys/fs/cgroup/cgroup.controllers") {
		update := func(cpu, memory string) {
			t.Helper()
			if !owned() {
				t.Fatal("unit changed during resource test")
			}
			out, err := exec.CommandContext(ctx, "/usr/bin/sudo", "-n", "/usr/bin/systemctl", "--runtime", "set-property", unit, "CPUQuota="+cpu, "MemoryHigh="+memory).CombinedOutput()
			if err != nil {
				t.Fatalf("runtime resource limits: %v %.190s", err, out)
			}
		}
		update("50%", "192M")
		obj, err := exec.CommandContext(ctx, "/usr/bin/systemctl", "show", unit, "-p", "ControlGroup", "--value").Output()
		cg := strings.TrimSpace(string(obj))
		if err != nil || cg != "/system.slice/"+unit {
			t.Fatal("unexpected service cgroup")
		}
		dir := filepath.Join("/sys/fs/cgroup", cg)
		cpu := strings.Fields(string(read(t, filepath.Join(dir, "cpu.max"))))
		if len(cpu) != 2 {
			t.Fatal("missing CPU controller")
		}
		quota, qerr := strconv.ParseInt(cpu[0], 10, 64)
		period, perr := strconv.ParseInt(cpu[1], 10, 64)
		if qerr != nil || perr != nil || quota <= 0 || quota*2 != period ||
			strings.TrimSpace(string(read(t, filepath.Join(dir, "memory.high")))) != "201326592" {
			t.Fatal("unexpected cgroup quota or memory threshold")
		}
		t.Log("checked cgroup v2 CPUQuota=50% MemoryHigh=192M")
		if out := c.cli("probe", "--wait"); !strings.Contains(out, "ACK → KEEP") {
			t.Fatal("missing receipt with runtime limits")
		}
		update("", "infinity")
	}
	if out := c.cli("probe", "--wait"); !strings.Contains(out, "ACK → KEEP") {
		t.Fatal("missing receipt")
	}
	probe := c.until("preserved source", func(v app.Snapshot) bool { return len(v.Probes) > 0 && v.Probes[0].Stage == "KEEP" }).Probes[0].File
	c.cli("service", "restart")
	if check().PID == first.PID {
		t.Fatal("expected a new process")
	}
	c.cli("service", "stop")
	if _, ok := c.status(); ok {
		t.Fatal("process still responding after stop")
	}
	if _, err := c.run("service", "install", "--user"); err == nil {
		t.Fatal("second scope accepted")
	}
	c.cli("service", "start")
	check()
	c.cli("service", "uninstall")
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatal("unit left installed")
	}
	if _, ok := c.status(); ok || c.cli("id") != id {
		t.Fatal("uninstall did not preserve paired offline identity")
	}
	if !bytes.Equal(read(t, filepath.Join(first.Path, probe)), read(t, filepath.Join(s.dir, "Archive", "hosted-site", probe))) {
		t.Fatal("source or archive changed during service cycle")
	}
}

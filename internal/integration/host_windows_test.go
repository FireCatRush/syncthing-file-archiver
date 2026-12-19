package integration

import (
	"bytes"
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"syncthing-file-archiver/internal/app"
	"syncthing-file-archiver/internal/bundle"
	"syncthing-file-archiver/internal/transport"
)

// This test must never manage services on development or self-hosted machines.
// Only an explicitly opted-in, disposable Microsoft-hosted Windows job may run it.
func TestHostedWindowsService(t *testing.T) {
	runID, err := strconv.ParseUint(os.Getenv("GITHUB_RUN_ID"), 10, 64)
	if os.Getenv("SFA_TEST_HOST_SERVICES") != "1" || os.Getenv("CI") != "true" ||
		os.Getenv("GITHUB_ACTIONS") != "true" || os.Getenv("RUNNER_ENVIRONMENT") != "github-hosted" ||
		os.Getenv("RUNNER_OS") != "Windows" || os.Getenv("RUNNER_ARCH") != "X64" ||
		err != nil || runID == 0 || os.Getenv("RUNNER_TEMP") == "" {
		t.Skip("service installation requires an opted-in GitHub-hosted Windows runner")
	}
	if os.Getenv("SFA_RELEASE_DIR") == "" || os.Getenv("SFA_ARM_TOOLS") != "" {
		t.Fatal("expected native Windows release packages")
	}
	packageDir(t)
	// Avoid private profile ancestors that are inaccessible from session 0.
	root, err := filepath.EvalSymlinks(os.Getenv("RUNNER_TEMP"))
	if err != nil || !filepath.IsAbs(root) || len(filepath.VolumeName(root)) != 2 || root == filepath.Dir(root) {
		t.Fatal("expected an isolated local runner temporary directory")
	}
	t.Setenv("TEMP", root)
	t.Setenv("TMP", root)
	t.Setenv("GOTMPDIR", root)
	s := newHostedService(t, root, "server", "Archive")
	c := newHostedService(t, root, "client", "Drop")

	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := listener.Addr().String()
	listener.Close()
	s.command("setup", "--mode", "direct", "--address", addr)
	server := s.installStart()
	c.command("setup", "--invite", server.Invite)
	client := c.installStart()
	s.command("add", client.ID, "hosted")
	files := []string{"before-restart.txt", "after-restart.txt"}
	for n, file := range files {
		if n == 1 {
			s.restart(server)
			c.restart(client)
		}
		write(t, filepath.Join(c.dir, "Drop", file), []byte("loopback "+file), 0600)
		deadline := time.Now().Add(80 * time.Second)
		for {
			v, ok := c.status()
			if ok && contains(v, "ACK", file) && contains(v, "KEEP", file) {
				break
			}
			if time.Now().After(deadline) {
				t.Fatal("timed out waiting for service archive receipt and source retention")
			}
			time.Sleep(300 * time.Millisecond)
		}
	}
	c.stopAndUninstall()
	s.stopAndUninstall()
	for _, file := range files {
		for _, dir := range []string{filepath.Join(c.dir, "Drop"), filepath.Join(s.dir, "Archive", "hosted")} {
			if string(read(t, filepath.Join(dir, file))) != "loopback "+file {
				t.Fatal("uninstall did not preserve original and archived content")
			}
		}
	}
}

type hostedService struct {
	*instance
	account, sid, data string
	removed            bool
}

const noHostedService = "此目录未安装 Windows 服务"

func newHostedService(t *testing.T, root, role, data string) *hostedService {
	t.Helper()
	// Create a fresh, protected package root with the same native ACL as
	// private state. No permission changes on the runner's parent folder.
	parent := t.TempDir()
	t.Chdir(parent)
	if err := transport.MakeState(); err != nil {
		t.Fatal("cannot create private temporary folder", err)
	}
	folder := filepath.Join(parent, "测试 "+role)
	if err := os.Rename(filepath.Join(parent, "state"), folder); err != nil {
		t.Fatal(err)
	}
	i := installInto(t, folder, role, nativeFiles(t, role))
	dir, err := filepath.EvalSymlinks(i.dir)
	if err != nil {
		t.Fatal("temporary installation unavailable")
	}
	rel, err := filepath.Rel(root, dir)
	if err != nil || !filepath.IsLocal(rel) || rel == "." || !strings.HasPrefix(rel, t.Name()) {
		t.Fatal("refusing service actions outside this test's temporary directory")
	}
	hash := bundle.Sum([]byte(strings.ToUpper(filepath.Join(dir, "SFA.exe"))))
	h := &hostedService{instance: i, account: `NT SERVICE\SFA-` + role + "-" + hash[:16], data: data}
	if h.command("service", "status") != noHostedService {
		t.Fatal("refusing to use an existing service")
	}
	return h
}

// Avoid printing setup arguments, invitations, device IDs, paths or raw child
// output to the public CI log, including on failure.
func (h *hostedService) command(args ...string) string {
	h.t.Helper()
	out, err := h.run(args...)
	if err != nil {
		op := args[0]
		if op == "service" {
			op += " " + args[1]
		}
		if args[0] == "service" {
			out = strings.ReplaceAll(out, h.dir, "[instance]")
			h.t.Fatalf("%s %s failed: %v %.320s", h.role, op, err, out)
		}
		h.t.Fatalf("%s %s failed: %v", h.role, op, err)
	}
	return out
}

func (h *hostedService) installStart() app.Snapshot {
	h.t.Helper()
	// Registered before installation in case the CLI exits partway through.
	// Cleanup checks both our exact account and the CLI's own binary-path guard.
	h.t.Cleanup(h.cleanup)
	h.command("service", "install")
	h.expectStatus("已停止")
	sid, _, _, err := syscall.LookupSID("", h.account)
	if err != nil {
		h.t.Fatal("missing dedicated service account")
	}
	h.sid, err = sid.String()
	if err != nil || !strings.HasPrefix(h.sid, "S-1-5-80-") {
		h.t.Fatal("expected the service virtual account SID")
	}
	h.verifyAccess(true)
	h.command("service", "start")
	return h.running()
}

func (h *hostedService) expectStatus(expected string) {
	h.t.Helper()
	out := h.command("service", "status")
	if !strings.Contains(out, expected) || !strings.HasSuffix(out, h.account) {
		h.t.Fatalf("%s unexpected service state or account, expected %s", h.role, expected)
	}
}

func (h *hostedService) running() app.Snapshot {
	h.t.Helper()
	h.expectStatus("运行中")
	v, ok := h.status()
	if !ok || v.Runtime != "service" || v.Engine != "ready" || v.ID == "" || v.Cleanup {
		h.t.Fatalf("%s service did not become ready with retention enabled", h.role)
	}
	return v
}

func (h *hostedService) restart(before app.Snapshot) {
	h.t.Helper()
	h.command("service", "restart")
	after := h.running()
	if after.ID != before.ID || !after.StartedAt.After(before.StartedAt) || len(after.Devices) != 1 {
		h.t.Fatalf("%s service restart lost identity or pairing", h.role)
	}
}

func (h *hostedService) stopAndUninstall() {
	h.t.Helper()
	state := filepath.Join(h.dir, "state")
	saved := map[string][]byte{}
	for _, name := range []string{"profile.json", "syncthing/cert.pem", "syncthing/key.pem"} {
		saved[name] = read(h.t, filepath.Join(state, name))
	}
	h.command("service", "stop")
	h.expectStatus("已停止")
	if _, ok := h.status(); ok || exists(filepath.Join(state, "session.json")) {
		h.t.Fatal("service stop left a live session")
	}
	h.command("service", "uninstall")
	if h.command("service", "status") != noHostedService {
		h.t.Fatal("service registration survived uninstall")
	}
	h.removed = true
	h.verifyAccess(false)
	for name, original := range saved {
		if len(original) == 0 || !bytes.Equal(original, read(h.t, filepath.Join(state, name))) {
			h.t.Fatal("service uninstall changed identity or configuration")
		}
	}
}

// Never accept a name or action target from the environment or child output.
// All commands use this package's own CLI, which also verifies SCM ownership.
func (h *hostedService) cleanup() {
	if h.removed {
		return
	}
	for attempt := 0; attempt < 3; attempt++ {
		status, err := h.run("service", "status")
		if err == nil && status == noHostedService {
			return
		}
		if err == nil && strings.HasSuffix(status, h.account) {
			_, _ = h.run("service", "stop")
			_, _ = h.run("service", "uninstall")
		}
		time.Sleep(time.Second)
	}
	if out, err := h.run("service", "status"); err != nil || out != noHostedService {
		h.t.Errorf("%s disposable service cleanup could not be verified", h.role)
	}
}

func (h *hostedService) acl(script string, installed bool) {
	h.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	ps := filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
	cmd := exec.CommandContext(ctx, ps, "-NoProfile", "-NonInteractive", "-Command", "$ErrorActionPreference = 'Stop'\ntry {\n"+script+"\n} catch { [Console]::Error.WriteLine($_.Exception.GetType().Name + ' at line ' + $_.InvocationInfo.ScriptLineNumber); exit 1 }")
	cmd.Dir = h.dir
	cmd.Env = append(os.Environ(), "SFA_HOST_DIR="+h.dir, "SFA_HOST_ACL_SID="+h.sid, "SFA_HOST_DATA="+h.data, "SFA_HOST_INSTALLED="+strconv.FormatBool(installed))
	if log, err := cmd.CombinedOutput(); err != nil {
		h.t.Fatalf("%s service ACL verification failed (installed=%t): %v %.100s", h.role, installed, err, log)
	}
}

// Inspect numeric SIDs so removal can be checked after the service account
// stops resolving. Also cover an existing private key below two directories.
func (h *hostedService) verifyAccess(installed bool) {
	h.t.Helper()
	h.acl(`
function Assert-ServiceGrant([string]$target, [int]$expected) {
    # Do not depend on module discovery when launched from PowerShell Core.
    $path = [IO.Path]::GetFullPath([IO.Path]::Combine($env:SFA_HOST_DIR, $target))
    if ([IO.Directory]::Exists($path)) {
        $acl = [IO.Directory]::GetAccessControl($path)
    } else {
        $acl = [IO.File]::GetAccessControl($path)
    }
    $rules = $acl.GetAccessRules($true, $true, [Security.Principal.SecurityIdentifier])
    $mask = 0
    foreach ($rule in $rules) {
        if ($rule.IdentityReference.Value -eq $env:SFA_HOST_ACL_SID) {
            if ($rule.AccessControlType -ne 'Allow') { throw 'Unexpected deny rule' }
            $mask = $mask -bor [int]$rule.FileSystemRights
        }
    }
    if ($env:SFA_HOST_INSTALLED -eq 'false') { $expected = 0 }
    if ($mask -ne $expected) { throw 'Unexpected service rights' }
}
Assert-ServiceGrant '.' 0x1200a9
Assert-ServiceGrant 'SFA.exe' 0x1200a9
Assert-ServiceGrant 'vendor\syncthing.exe' 0x1200a9
Assert-ServiceGrant 'state' 0x1301bf
Assert-ServiceGrant 'state\syncthing\key.pem' 0x1301bf
Assert-ServiceGrant $env:SFA_HOST_DATA 0x1301bf
`, installed)
}

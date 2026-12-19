package systemd

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"syncthing-file-archiver/internal/app"
)

func TestLateDataDisk(t *testing.T) {
	m := manager{uid: 1001, root: "/opt/sfa"}
	data, err := m.render("/mnt/instruments/archive")
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(data, []byte("RequiresMountsFor=\"/opt/sfa\"\n")) ||
		bytes.Contains(data, []byte("/mnt/instruments")) {
		t.Fatal("late data disk would block diagnostics and ownership retries")
	}
}

func TestStoppedUnitStillOwnsDirectory(t *testing.T) {
	for _, user := range []bool{false, true} {
		m := manager{uid: 1001, root: t.TempDir(), user: user, units: t.TempDir()}
		if err := m.checkUnused(); err != nil {
			t.Fatal(err)
		}
		data, err := m.render("/mnt/source")
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(m.file(), data, 0600); err != nil {
			t.Fatal(err)
		}
		// No user bus or live process is required to spot the conflict.
		err = m.checkUnused()
		if err == nil || !strings.Contains(err.Error(), "uninstall"+m.flag()) ||
			strings.Contains(err.Error(), "uninstall --user") != user {
			t.Fatalf("wrong guidance for %v: %v", user, err)
		}
		m.uid++
		if err := m.checkUnused(); err == nil {
			t.Fatal("same executable would be started by two managers")
		}
		m.root = t.TempDir()
		if err := m.checkUnused(); err != nil {
			t.Fatalf("different installation in other scope: %v", err)
		}
	}
}

func TestSerializeAcrossScopes(t *testing.T) {
	m := manager{uid: 1001, root: t.TempDir()}
	other := manager{uid: m.uid, user: true, root: m.root}
	lock, err := m.lock()
	if err != nil {
		t.Fatal(err)
	}
	if second, err := other.lock(); err == nil {
		second.Close()
		t.Fatal("parallel management would race")
	}
	if err = lock.Close(); err != nil {
		t.Fatal(err)
	}
	second, err := other.lock()
	if err != nil {
		t.Fatal(err)
	}
	second.Close()
}

// No call to sudo or systemctl. Test the same staging and publishing commands
// using only the current user's files under t.TempDir().
func TestPublishWithoutOverwriting(t *testing.T) {
	for _, bin := range []string{"mktemp", "tee", "chmod", "ln", "unlink"} {
		if _, err := os.Stat("/usr/bin/" + bin); err != nil {
			t.Skip(err)
		}
	}
	dir := t.TempDir()
	dest := filepath.Join(dir, name)
	data := []byte("# example unit\n")
	foreign := []byte("installed by another process while awaiting sudo")
	if err := publishSystem(dir, data, exec.Command); err != nil {
		t.Fatal(err)
	}
	if err := publishSystem(dir, foreign, exec.Command); err == nil {
		t.Fatal("replaced existing unit")
	}
	got, err := os.ReadFile(dest)
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("published unit %q: %v", got, err)
	}
	if err := os.Remove(dest); err != nil {
		t.Fatal(err)
	}
	racingInstall := func(program string, args ...string) *exec.Cmd {
		if filepath.Base(program) == "ln" {
			if err := os.WriteFile(dest, foreign, 0600); err != nil {
				t.Fatal(err)
			}
		}
		return exec.Command(program, args...)
	}
	if err := publishSystem(dir, data, racingInstall); err == nil {
		t.Fatal("overwrote unit that appeared during installation")
	}
	got, err = os.ReadFile(dest)
	if err != nil || !bytes.Equal(got, foreign) {
		t.Fatalf("foreign unit %q: %v", got, err)
	}
	if err := os.Remove(dest); err != nil {
		t.Fatal(err)
	}
	// A late symlink to a directory must not get a file inside it.
	target := t.TempDir()
	if err := os.Symlink(target, dest); err != nil {
		t.Fatal(err)
	}
	if err := publishSystem(dir, data, exec.Command); err == nil {
		t.Fatal("followed symlink while publishing")
	}
	if entries, err := os.ReadDir(target); err != nil || len(entries) != 0 {
		t.Fatalf("wrote into linked directory: %v %v", entries, err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 1 || entries[0].Name() != name {
		t.Fatalf("leaked staging unit: %v %v", entries, err)
	}
}

func TestRemoveOnlyInspectedFile(t *testing.T) {
	m := manager{root: t.TempDir(), units: t.TempDir(), uid: 1001, user: true}
	data, err := m.render("/mnt/source")
	if err != nil {
		t.Fatal(err)
	}
	if err := m.writeFile(data); err != nil {
		t.Fatal(err)
	}
	edited := append(bytes.Clone(data), []byte("# changed\n")...)
	if err := os.WriteFile(m.file(), edited, 0600); err != nil {
		t.Fatal(err)
	}
	if err := m.removeFile(data); err == nil {
		t.Fatal("removed unit that changed while stopping")
	}
	if current, err := m.current(); err != nil || !bytes.Equal(current, edited) {
		t.Fatalf("changed unit gone: %v", err)
	}
	if err := m.removeFile(edited); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(m.file()); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
}

func TestReadyOnlyForOwnMainProcess(t *testing.T) {
	m := manager{uid: 1001, root: t.TempDir(), units: filepath.Join(t.TempDir(), "user=测试 100%")}
	s, err := parseState("ActiveState=active\nFragmentPath=" + m.file() + "\nMainPID=321\nLoadState=loaded\n")
	if err != nil || m.matches(s) != nil {
		t.Fatalf("loaded state %+v: %v", s, err)
	}
	ok := app.Snapshot{PID: 321, Runtime: "systemd", Engine: "ready"}
	if err = s.checkInstance(ok); err != nil {
		t.Fatal(err)
	}
	for _, wrong := range []app.Snapshot{
		{PID: 322, Runtime: "systemd", Engine: "ready"},
		{PID: 321, Runtime: "foreground", Engine: "ready"},
		{PID: 321, Runtime: "systemd", Engine: "error"},
		{Runtime: "systemd", Engine: "ready"},
	} {
		if err := s.checkInstance(wrong); err == nil {
			t.Fatalf("accepted unrelated process %+v", wrong)
		}
	}
	s.fragment = filepath.Join(t.TempDir(), name)
	if err := m.matches(s); err == nil {
		t.Fatal("accepted unrelated unit")
	}
	s.active = "inactive"
	if err := s.checkInstance(ok); err == nil {
		t.Fatal("inactive unit reported ready")
	}
	s.pid = 0
	s.active = "active"
	ok.PID = 0
	if err := s.checkInstance(ok); err == nil {
		t.Fatal("zero PID reported ready")
	}
	for _, broken := range []string{"", "ActiveState=active\n", "LoadState=loaded\nActiveState=active\nMainPID=-1\n"} {
		if _, err := parseState(broken); err == nil {
			t.Fatalf("invalid state %q", broken)
		}
	}
}

func TestScopeCommands(t *testing.T) {
	for _, user := range []bool{false, true} {
		m := manager{user: user}
		for _, mutation := range []bool{false, true} {
			cmd := m.systemctl(mutation, "show", name)
			if (filepath.Base(cmd.Path) == "sudo") != (mutation && !user) {
				t.Fatal("unexpected elevation", cmd.Args)
			}
			if strings.Contains(strings.Join(cmd.Args, " "), "--user") != user {
				t.Fatal("wrong scope", cmd.Args)
			}
		}
	}
}

// The copied script only sees our stub. Neither setup nor any real service
// action runs. Read-only preflight checks still use the host's systemctl.
func TestInstallScript(t *testing.T) {
	raw, err := os.ReadFile("../../deploy/linux/install.sh")
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(t.TempDir(), "站点 2")
	if err = os.MkdirAll(filepath.Join(root, "vendor"), 0700); err != nil {
		t.Fatal(err)
	}
	args := filepath.Join(root, "args")
	script := filepath.Join(root, "install.sh")
	stub := []byte("#!/bin/sh\nprintf '<%s>\\n' \"$@\" >>args\n")
	for path, content := range map[string][]byte{script: raw, filepath.Join(root, "client"): stub, filepath.Join(root, "vendor", "syncthing"): stub} {
		if err = os.WriteFile(path, content, 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, a := range [][]string{{"--source"}, {"--source", "relative"}, {"--user", "--user"}, {"--user", "--bad"}} {
		if err := exec.Command(script, a...).Run(); err == nil {
			t.Fatalf("accepted bad arguments %q", a)
		}
	}
	if _, err := os.Stat(args); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("called client on invalid arguments", err)
	}
	if os.Geteuid() == 0 || exec.Command(control, "--user", "show", "-p", "Version", "--value").Run() != nil {
		t.Skip("also run under an unprivileged systemd user session to check valid arguments")
	}
	source := "/data/相机 A 100% $X"
	if b, err := exec.Command(script, "--source", source, "--user").CombinedOutput(); err != nil {
		t.Fatalf("script failed: %v %s", err, b)
	}
	want := "<setup>\n<--source>\n<" + source + ">\n<service>\n<install>\n<--user>\n"
	if got, err := os.ReadFile(args); err != nil || string(got) != want {
		t.Fatalf("installer arguments: %q %v", got, err)
	}
	if err := os.Mkdir(filepath.Join(root, "state"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "state", "profile.json"), []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := exec.Command(script, "--user", "--source", source).Run(); err == nil {
		t.Fatal("existing pairing accepted a replacement path")
	}
	if got, err := os.ReadFile(args); err != nil || string(got) != want {
		t.Fatalf("changed existing installation: %q %v", got, err)
	}
}

func TestUnknownServiceIsNotAvailable(t *testing.T) {
	empty, err := parseState("MainPID=0\nLoadState=not-found\nActiveState=inactive\nFragmentPath=\n")
	if err != nil || !empty.absent() {
		t.Fatal(empty, err)
	}
	for _, present := range []unitState{
		{load: "loaded", active: "inactive"}, {load: "not-found", active: "failed"},
		{load: "not-found", active: "inactive", pid: 1}, {load: "not-found", active: "inactive", fragment: "/etc/sfa"},
	} {
		if present.absent() {
			t.Fatalf("would install over %+v", present)
		}
	}
	if !strings.Contains(empty.summary(false), "系统服务 · 已停止") || !strings.Contains(empty.summary(true), "用户服务 · 已停止") {
		t.Fatal("ambiguous service status")
	}
}

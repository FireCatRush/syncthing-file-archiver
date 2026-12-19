package systemd

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestUnits(t *testing.T) {
	// Use shell-sensitive characters to exercise the systemd syntax. No
	// service is installed, enabled or started by these tests.
	root := filepath.Join(t.TempDir(), "站点 100% $1")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "client"), []byte("#!/bin/sh\nexit 0\n"), 0700); err != nil {
		t.Fatal(err)
	}
	source := filepath.Join(root, "Drop")
	for _, user := range []bool{false, true} {
		m := manager{uid: 1000, user: user, root: root, units: t.TempDir()}
		b, err := m.render(source)
		if err != nil {
			t.Fatal(err)
		}
		s := string(b)
		for _, want := range []string{"RequiresMountsFor=", "100%%", "ExecStart=:", "service run", "UMask=0077", "Restart=on-failure", "NoNewPrivileges=yes", "KillMode=mixed", "StandardOutput=null"} {
			if !strings.Contains(s, want) {
				t.Fatal(want, s)
			}
		}
		if strings.Contains(s, "User=1000") == user || strings.Contains(s, "WantedBy=default.target") != user {
			t.Fatal("wrong service context")
		}
		if err := os.WriteFile(m.file(), b, 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := m.current(); err != nil {
			t.Fatal(err)
		}
		if check, err := exec.LookPath("systemd-analyze"); err == nil {
			c := exec.Command(check, "verify", "--man=no", "--generators=no", m.file())
			c.Env = append(os.Environ(), "SYSTEMD_UNIT_PATH=/usr/lib/systemd/system:/lib/systemd/system")
			if output, err := c.CombinedOutput(); err != nil || strings.Contains(string(output), "sfa-client.service:") {
				t.Fatalf("verify: %v %s", err, output)
			}
		}
		m.root += "-other"
		if _, err := m.current(); err == nil {
			t.Fatal("a different installation would control this service")
		}
	}
}

func TestRejectUnsafeUnit(t *testing.T) {
	for _, root := range []string{"", "/", "relative", "/tmp/a\nUser=root", "/tmp/test\r\n[Unit]", "/tmp/with/../trick"} {
		m := manager{root: root, uid: 1001}
		if _, err := m.render("/files"); err == nil {
			t.Fatalf("accepted %q", root)
		}
	}
	m := manager{root: "/opt/sfa", uid: 0}
	if _, err := m.render("/files"); err == nil {
		t.Fatal("root service")
	}
	m.uid = 1234
	if _, err := m.render("/data/x\n[Service]"); err == nil {
		t.Fatal("accepted additional directive")
	}
}

func TestNoClobber(t *testing.T) {
	m := manager{uid: 1001, root: t.TempDir(), units: t.TempDir(), user: true}
	if b, err := m.current(); err != nil || b != nil {
		t.Fatal(err)
	}
	if err := m.writeFile([]byte("other service")); err != nil {
		t.Fatal(err)
	}
	if err := m.writeFile([]byte("replacement")); err == nil {
		t.Fatal("clobbered")
	}
	if _, err := m.current(); err == nil {
		t.Fatal("accepted foreign unit")
	}
	data, err := os.ReadFile(m.file())
	if err != nil || string(data) != "other service" {
		t.Fatal(err)
	}
	other := manager{uid: m.uid, root: m.root, units: t.TempDir(), user: true}
	if err := os.Symlink(m.file(), other.file()); err != nil {
		t.Fatal(err)
	}
	if _, err := other.current(); err == nil {
		t.Fatal("followed symlink")
	}
}

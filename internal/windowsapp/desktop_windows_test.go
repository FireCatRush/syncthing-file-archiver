package windowsapp

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"syncthing-file-archiver/internal/app"
	"syncthing-file-archiver/internal/profile"
)

func writeStub(t *testing.T, name string, b []byte) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(name), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, b, 0600); err != nil {
		t.Fatal(err)
	}
}

func TestRoleAndStartupCommands(t *testing.T) {
	root := filepath.Join(t.TempDir(), "独立 测试")
	writeStub(t, filepath.Join(root, "SFA.exe"), nil)
	if _, err := locate(root); err == nil {
		t.Fatal("missing role accepted")
	}
	writeStub(t, filepath.Join(root, "server.exe"), nil)
	i, err := locate(root)
	if err != nil || i.role != profile.Server {
		t.Fatal(i, err)
	}
	command, err := i.loginCommand()
	if err != nil || command != `"`+i.exe+`" --login` || i.command() != `"`+i.exe+`" --service` {
		t.Fatal(command, i.command(), err)
	}
	if i.account() != `NT SERVICE\`+i.name || !strings.HasPrefix(i.name, "SFA-server-") {
		t.Fatal(i.name, i.account())
	}
	// Query only; no login item or service is ever registered in this test.
	if installed, err := i.registered(); err != nil || installed {
		t.Fatal(installed, err)
	}
	if on, err := i.loginEnabled(); err != nil || on {
		t.Fatal(on, err)
	}
	h, first, err := i.singleton("test")
	if err != nil || !first {
		t.Fatal(first, err)
	}
	defer syscall.CloseHandle(h)
	other, first, err := i.singleton("test")
	if err != nil || first {
		t.Fatal(first, err)
	}
	defer syscall.CloseHandle(other)
	writeStub(t, filepath.Join(root, "client.exe"), nil)
	if _, err := locate(root); err == nil {
		t.Fatal("ambiguous role accepted")
	}
	for _, bad := range []string{`\\server\share\SFA.exe`, `\\?\C:\app\SFA.exe`, `a.exe`, `C:\app\SFA.exe:stream`, `C:\app"x\bad.exe`, "C:\\app\nSFA.exe", "C:\\" + strings.Repeat("场", 252) + ".exe"} {
		i.exe = bad
		if _, err := i.loginCommand(); err == nil {
			t.Fatalf("unexpected login path %q", bad)
		}
	}
}

func TestForegroundGuard(t *testing.T) {
	for _, role := range []profile.Role{profile.Client, profile.Server} {
		// The go test process has no SFA.exe. An unregistered CLI-only
		// directory must still work. This does a read-only SCM query.
		if err := CheckForeground(role); err != nil {
			t.Fatal(err)
		}
		if err := checkService(role, func() (bool, error) { return true, nil }); err == nil ||
			!strings.Contains(err.Error(), string(role)+".exe service start") {
			t.Fatal("registered service must reserve this directory", role, err)
		}
		if err := checkService(role, func() (bool, error) { return false, syscall.ERROR_ACCESS_DENIED }); !errors.Is(err, syscall.ERROR_ACCESS_DENIED) {
			t.Fatal("SCM access error must fail closed", err)
		}
	}
}

func TestWatchHandoff(t *testing.T) {
	i := installationFor(t.TempDir(), profile.Server)
	old, first, err := i.singleton("watch")
	if err != nil || !first {
		t.Fatal(first, err)
	}
	defer func() {
		if old != 0 {
			syscall.CloseHandle(old)
		}
	}()
	// Concurrent launches must not displace a live owner or retry forever.
	if h, err := i.claimWatch(func() bool { return true }, time.Now()); err != nil || h != 0 {
		t.Fatal("live worker was not reused", h, err)
	}
	if h, err := i.claimWatch(func() bool { return false }, time.Now()); err == nil || h != 0 {
		t.Fatal("stale supervisor incorrectly reported success", h, err)
	}
	// Reproduce the exact interleaving: the user restarts while the
	// stopping worker has released its lock but the old watch still lives.
	h, err := i.claimWatch(func() bool {
		if old == 0 {
			t.Fatal("watch retained a duplicate handle")
		}
		syscall.CloseHandle(old)
		old = 0
		return false
	}, time.Now().Add(3*time.Second))
	if err != nil || h == 0 {
		t.Fatal("new watch failed to take ownership after stop", h, err)
	}
	defer syscall.CloseHandle(h)
}

func TestLoginBeforeDataVolume(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	missing := filepath.Join(t.TempDir(), "not-mounted")
	for _, role := range []profile.Role{profile.Server, profile.Client} {
		i := installation{dir: root, role: role}
		p := profile.Profile{Version: 3, Role: role, Self: "BBBBBBB-BBBBBBN-BBBBBBB-BBBBBBN-BBBBBBB-BBBBBBN-BBBBBBB-BBBBBAO", Mode: "relay"}
		if role == profile.Client {
			p.Devices = []profile.Device{{ID: "CCCCCCC-CCCCCC2-CCCCCCC-CCCCCC2-CCCCCCC-CCCCCC2-CCCCCCC-CCCCCA4", Name: "服务端"}}
			p.Source = missing
		} else {
			p.Archive, p.ArchiveBound, p.Version = missing, true, profile.BoundArchiveVersion
		}
		b, _ := json.Marshal(p)
		writeStub(t, profile.Config, b)
		if err := i.configured(); err != nil {
			t.Fatalf("login should start %s to wait for its volume: %v", role, err)
		}
		if err := p.Validate(); err == nil {
			t.Fatal("missing volume accepted for live I/O")
		}
		if _, err := os.Stat(missing); !os.IsNotExist(err) {
			t.Fatal("missing path recreated")
		}
		writeStub(t, profile.Config, []byte("{}"))
		if err := i.configured(); err == nil {
			t.Fatal("bad login profile accepted")
		}
	}
}

func TestTrayStatusAndNativeLayouts(t *testing.T) {
	layouts := map[string][2]uintptr{
		"NOTIFYICONDATAW":          {unsafe.Sizeof(notification{}), 976},
		"WNDCLASSEXW":              {unsafe.Sizeof(windowClass{}), 80},
		"MSG":                      {unsafe.Sizeof(windowMessage{}), 48},
		"QUERY_SERVICE_CONFIGW":    {unsafe.Sizeof(serviceConfig{}), 64},
		"SERVICE_STATUS":           {unsafe.Sizeof(serviceStatus{}), 28},
		"SERVICE_FAILURE_ACTIONSW": {unsafe.Sizeof(recovery{}), 40},
		"EXPLICIT_ACCESS_W":        {unsafe.Sizeof(explicitAccess{}), 48},
	}
	for name, pair := range layouts {
		if pair[0] != pair[1] {
			t.Fatal(name, pair)
		}
	}
	private := "SENSITIVE"
	s := app.Snapshot{Runtime: "desktop", Engine: "ready", ID: private,
		Devices: []app.DeviceState{{Connected: true, Pending: 2}, {Device: profile.Device{Paused: true}, Pending: 16}}}
	want := func(tone int, part string) {
		t.Helper()
		v := describe(s, nil)
		if !v.active || v.tone != tone || !strings.Contains(v.message, part) || strings.Contains(v.message, private) {
			t.Fatal(v.message, v.tone)
		}
	}
	want(good, "1/1 · 待确认 2")
	s.Devices[0].Last = &app.Activity{}
	for _, stage := range []string{"RETRY", "MISSING", "HOLD"} {
		s.Devices[0].Last.Stage = stage
		want(problem, "出现问题")
	}
	s.Devices[0].Last.Stage = "KEEP"
	want(good, "1/1")
	s.Devices[1].Paused = false
	want(waiting, "1/2")
	s.Devices[0].Error = private
	want(problem, "出现问题")
	s.Devices = nil
	s.DiskWarning = private
	want(problem, "磁盘")
	s.Engine = "setup"
	want(waiting, "首次配置")
	if describe(s, errors.New("offline")).active {
		t.Fatal("offline appears active")
	}
	for i := 0; i < 4; i++ {
		h, err := newIcon(i)
		if err != nil {
			t.Fatal(err)
		}
		if ok, _, e := user.NewProc("DestroyIcon").Call(h); ok == 0 {
			t.Fatal(e)
		}
	}
	tr := &tray{installation: installation{role: profile.Client}, info: describe(s, nil)}
	n := tr.notification()
	if !strings.Contains(syscall.UTF16ToString(n.Tip[:]), "首次配置") {
		t.Fatal("tooltip missing setup")
	}
}

type failedProcess int

func (e failedProcess) Error() string { return "worker failure" }
func (e failedProcess) ExitCode() int { return int(e) }

func TestSupervisorStopsRetriesAndResetsBudget(t *testing.T) {
	for _, tc := range []struct {
		name  string
		exits []int
		wait  time.Duration
		fail  bool
	}{
		{"manual-stop", []int{0}, 0, false},
		{"configuration-failure", []int{workerError}, 0, true},
		{"abrupt-exit", []int{1, 0}, 3 * time.Second, false},
		{"bounded", []int{1, 1, 1, 1}, 43 * time.Second, true},
		{"new-budget", []int{1, 1, 1, -1, 0}, 46 * time.Second, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var now time.Time
			sequence := append([]int(nil), tc.exits...)
			var slept time.Duration
			err := supervise(func() error {
				if len(sequence) == 0 {
					t.Fatal("unexpected extra restart")
				}
				v := sequence[0]
				sequence = sequence[1:]
				if v == 0 {
					return nil
				}
				if v < 0 {
					now = now.Add(4 * time.Minute)
					v = 1
				}
				return failedProcess(v)
			}, func() time.Time { return now }, func(d time.Duration) { slept += d; now = now.Add(d) })
			if slept != tc.wait || len(sequence) != 0 || (err != nil) != tc.fail {
				t.Fatal(slept, sequence, err)
			}
		})
	}
}

func TestPrivatePermissionsAndCustomDataScope(t *testing.T) {
	users := principals{operator: "installing-user", service: "dedicated-service"}
	if users.allowed("everyone", readExecute, 0, true) || users.allowed("anyone", modify, 0, false) ||
		users.allowed("anonymous", 0x40000000, 0, false) || !users.allowed("anyone", readExecute, 0, false) ||
		!users.allowed(users.operator, modify, 0, true) || !users.allowed(users.service, modify, 0, true) {
		t.Fatal("incorrect permission policy")
	}
	for _, role := range []profile.Role{profile.Client, profile.Server} {
		i := installation{dir: t.TempDir(), role: role}
		conf := profile.Profile{Role: role}
		folder := "Archive"
		if role == profile.Client {
			folder = "Drop"
			conf.Source = filepath.Join(i.dir, folder)
		}
		for _, custom := range []bool{false, true} {
			if custom {
				if role == profile.Client {
					conf.Source = t.TempDir()
				} else {
					conf.Archive = t.TempDir()
				}
			}
			b, _ := json.Marshal(conf)
			writeStub(t, filepath.Join(i.dir, profile.Config), b)
			targets, err := i.targets(true)
			if err != nil {
				t.Fatal(err)
			}
			found := false
			for _, target := range targets {
				if !filepath.IsLocal(target.name) {
					t.Fatal("external grant", target.name)
				}
				if target.name == folder {
					found = true
				}
				if target.mask == modify && target.name != folder && target.name != "state" {
					t.Fatal("writable binary path", target.name)
				}
			}
			if found == custom {
				t.Fatal("default folder grant", role, custom, found)
			}
		}
	}
}

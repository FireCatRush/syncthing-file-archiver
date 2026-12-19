package windowsapp

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"syncthing-file-archiver/internal/transport"
)

// Exercise the real dispatcher state machine without installing a service.
func TestLifecycle(t *testing.T) {
	for _, kind := range []string{"scm-stop", "app-stop", "startup-failure", "runtime-failure", "report-error"} {
		t.Run(kind, func(t *testing.T) {
			parent, stop := context.WithTimeout(context.Background(), 3*time.Second)
			defer stop()
			var states []uint32
			var last serviceStatus
			runningSeen := make(chan struct{})
			finished := make(chan struct{})
			failure := errors.New("synthetic failure")
			report := func(s serviceStatus) error {
				states = append(states, s.State)
				last = s
				if s.Kind != ownProcess {
					t.Error("wrong process type", s)
				}
				if s.State == running {
					if s.Accept != acceptStop|acceptShutdown {
						t.Error("wrong controls", s)
					}
					close(runningSeen)
					if kind == "scm-stop" {
						stop()
					}
					if kind == "report-error" {
						return failure
					}
				} else if s.Accept != 0 {
					t.Error("accepted a control in a pending state", s)
				}
				if s.State == stopped {
					select {
					case <-finished:
					default:
						t.Error("reported stopped before worker shutdown")
					}
				}
				return nil
			}
			run := func(ctx context.Context) error {
				defer close(finished)
				switch kind {
				case "startup-failure":
					return failure
				case "scm-stop", "report-error":
					<-ctx.Done()
					return nil
				default:
					select {
					case <-runningSeen:
					case <-ctx.Done():
						return ctx.Err()
					}
					if kind == "runtime-failure" {
						return failure
					}
					return nil
				}
			}
			err := lifecycle(parent, report, run, func() bool { return kind != "startup-failure" })
			expect := []uint32{starting, running, stopped}
			if kind == "startup-failure" {
				expect = []uint32{starting, stopped}
			}
			if kind == "report-error" || kind == "scm-stop" {
				expect = []uint32{starting, running, stopping, stopped}
			}
			if !slices.Equal(states, expect) {
				t.Fatal("status order", states, expect)
			}
			abnormal := kind != "scm-stop" && kind != "app-stop"
			if abnormal != errors.Is(err, failure) || abnormal != (last.ExitCode != 0) {
				t.Fatal("service recovery signal", err, last)
			}
		})
	}
}

func TestServiceConfigPointers(t *testing.T) {
	var buf [16]uint64
	p := (*uint16)(unsafe.Pointer(&buf[1]))
	copy(unsafe.Slice(p, 60), syscall.StringToUTF16("本机服务"))
	if configString(buf[:], p) != "本机服务" || configString(buf[:], wide("out")) != "" || configString(buf[:], nil) != "" {
		t.Fatal("bad service configuration parsing")
	}
}

// The synthetic SID S-1-0-0 belongs to nobody. Only change an isolated empty
// test folder, never a real account or a machine-level service / login key.
func TestIsolatedACL(t *testing.T) {
	user, err := syscall.OpenCurrentProcessToken()
	if err != nil {
		t.Fatal(err)
	}
	defer user.Close()
	u, err := user.GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	own, err := u.User.Sid.String()
	if err != nil {
		t.Fatal(err)
	}
	nobody, err := syscall.StringToSid("S-1-0-0")
	if err != nil {
		t.Fatal(err)
	}
	p := principals{operator: own, service: "S-1-0-0", serviceSID: nobody}
	// The system temp directory may be shared with other test accounts.
	// Supply a private ACL at creation and never edit any parent directory.
	root := t.TempDir()
	t.Chdir(root)
	if err := transport.MakeState(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "state")
	privateFile := filepath.Join(path, "nested", "credentials.test")
	writeStub(t, privateFile, []byte("test"))
	checkChild := func(assigned bool) {
		t.Helper()
		var c accessChange
		defer c.close()
		if err := c.prepare(privateFile, permission{"credentials.test", modify, false, true}, p, true); err != nil {
			t.Fatal("state child should inherit private access", err)
		}
		want := uint16(3)
		if assigned {
			want++
		}
		if c.before.Count != want {
			t.Fatalf("existing credential inherited %d entries, want %d", c.before.Count, want)
		}
	}
	checkChild(false)
	target := permission{".", modify, true, true}
	for _, tc := range []struct{ install, expectChange bool }{{true, true}, {true, false}, {false, true}, {false, false}} {
		if err := transport.MakeState(); err != nil {
			t.Fatal(err)
		}
		func() {
			var c accessChange
			defer c.close()
			if err := c.prepare(path, target, p, tc.install); err != nil {
				t.Fatal(err)
			}
			if (c.after != nil) != tc.expectChange {
				t.Fatal("unexpected change", tc)
			}
			if c.after != nil {
				if err := c.apply(c.after); err != nil {
					t.Fatal(err)
				}
			}
		}()
		// The identity exists before service installation. Granting access
		// to its parent has to reach existing keys and be reversible.
		checkChild(tc.install)
	}
	file := filepath.Join(path, "stub.bin")
	writeStub(t, file, []byte("test"))
	if err := os.Link(file, filepath.Join(path, "second.bin")); err != nil {
		t.Fatal(err)
	}
	var c accessChange
	defer c.close()
	if err := c.prepare(file, permission{"stub.bin", readExecute, false, false}, p, true); err == nil {
		t.Fatal("hard linked binary accepted for ACL edit")
	}
}

package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"syncthing-file-archiver/internal/profile"
	"syncthing-file-archiver/internal/transfer"
	"syncthing-file-archiver/internal/transport"
)

func TestDisableIntentPrecedesOperationLock(t *testing.T) {
	// Model a reconnect holding op while authenticated management requests arrive.
	a := &App{ctx: t.Context(), p: clientProfile(t.TempDir())}
	a.op.Lock()
	done := make(chan error, 2)
	for range 2 {
		go func() {
			_, err := a.act(Action{Kind: "cleanup"})
			done <- err
		}()
	}
	deadline := time.Now().Add(3 * time.Second)
	for a.disablingCleanup.Load() != 2 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	paused := a.cleanupPaused() && a.disablingCleanup.Load() == 2
	a.op.Unlock()
	for range 2 {
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	}
	if !paused || a.cleanupPaused() {
		t.Fatal("a delayed disable did not veto removal or a completed one leaked its pause")
	}
}

func TestDisableCleanupCommitFailureDoesNotResumeDeletion(t *testing.T) {
	t.Chdir(t.TempDir())
	p := clientProfile(makeDir(t, filepath.Join(t.TempDir(), "output")))
	p.Epoch = transfer.Token()
	if err := prepare(p, true); err != nil {
		t.Fatal(err)
	}
	if err := p.Save(); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(profile.Config, profile.Config+".bak"); err != nil {
		t.Fatal(err)
	}
	makeDir(t, profile.Config) // occupy the destination without requiring special privileges
	a := &App{ctx: context.Background(), p: p, workers: map[string]*worker{}}
	a.refresh(p)
	defer a.stopWorkers()
	if _, err := a.act(Action{Kind: "cleanup"}); err == nil {
		t.Fatal("false success")
	}
	for _, cmd := range []Action{{Kind: "reconnect"}, {Kind: "cleanup", Enable: true, Confirm: "DELETE"}} {
		if _, err := a.act(cmd); err == nil {
			t.Fatal("restarted with unsaved policy", cmd.Kind)
		}
	}
	a.retryAt = time.Time{}
	a.ensure()
	if len(a.workers) != 0 || a.engine != nil || !a.cleanupBlocked || !a.Snapshot().CleanupBlocked || a.Snapshot().Engine != "error" {
		t.Fatal("old policy restored after failed save")
	}
	if err := os.Remove(profile.Config); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(profile.Config+".bak", profile.Config); err != nil {
		t.Fatal(err)
	}
	// Retries must be able to revoke cleanup even if the source is absent.
	if err := os.Rename(p.Source, p.Source+".absent"); err != nil {
		t.Fatal(err)
	}
	a.retryAt = time.Time{}
	a.ensure()
	now, err := profile.ReadConfigured(profile.Client)
	if err != nil || now.Epoch != "" || a.cleanupBlocked || a.Snapshot().Cleanup || a.Snapshot().CleanupBlocked || len(a.workers) != 0 {
		t.Fatal("failed to revoke after recovery", err)
	}
}

func TestEnableReportsSavedPolicyIfTransportFails(t *testing.T) {
	t.Chdir(t.TempDir())
	p := clientProfile(makeDir(t, filepath.Join(t.TempDir(), "data")))
	if err := prepare(p, true); err != nil {
		t.Fatal(err)
	}
	if err := p.Save(); err != nil {
		t.Fatal(err)
	}
	// No upstream binary here. Keep the management gate closed so that
	// this setup failure cannot process even the temporary test directory.
	a := &App{ctx: t.Context(), identity: &transport.Identity{}, p: p, workers: map[string]*worker{}, managementReady: make(chan struct{})}
	defer a.stopWorkers()
	a.refresh(p)
	a.view.HasReceipt = true
	_, err := a.act(Action{Kind: "cleanup", Enable: true, Confirm: "DELETE"})
	if err == nil || !strings.Contains(err.Error(), "自动清理已开启并保存") || !strings.Contains(err.Error(), "cleanup off") {
		t.Fatal("silent persistence after a failed transport start", err)
	}
	saved, e := profile.ReadConfigured(profile.Client)
	if e != nil || saved.Epoch == "" || !a.Snapshot().Cleanup {
		t.Fatal("message differs from persisted policy", e)
	}
}

func TestForegroundGuardRunsOnlyForNewForegroundProcess(t *testing.T) {
	t.Chdir(t.TempDir())
	denied := errors.New("managed by host")
	cnt := 0
	guard := func() error { cnt++; return denied }
	if err := RunCLIWithGuard(profile.Client, []string{"--headless"}, guard); !errors.Is(err, denied) {
		t.Fatal(err)
	}
	if err := RunCLIWithGuard(profile.Client, []string{"version"}, guard); err != nil || cnt != 1 {
		t.Fatal("guard intercepted read-only command", err)
	}
	if _, err := os.Stat("state/syncthing"); !os.IsNotExist(err) {
		t.Fatal("created new identity")
	}
}

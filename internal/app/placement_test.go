package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"syncthing-file-archiver/internal/profile"
)

func TestNestedInstallationFailsBeforeWritingState(t *testing.T) {
	for _, marker := range []string{".stignore", ".stfolder", archiveMarker, "state/profile.json", "state/session.json", "state/active.lock"} {
		t.Run(marker, func(t *testing.T) {
			base := t.TempDir()
			t.Chdir(makeDir(t, filepath.Join(base, "站点", "portable")))
			path := filepath.Join(base, marker)
			makeDir(t, filepath.Dir(path))
			if err := os.WriteFile(path, nil, 0600); err != nil {
				t.Fatal(err)
			}
			for _, role := range []profile.Role{profile.Server, profile.Client} {
				if err := RunCLI(role, []string{"id"}); !errors.Is(err, errOverlap) {
					t.Fatalf("nested %s: %v", role, err)
				}
			}
			if _, err := os.Stat("state"); !os.IsNotExist(err) {
				t.Fatal("created state inside another installation or share")
			}
			makeDir(t, "Archive")
			if err := checkSeparation(serverProfile(""), false); !errors.Is(err, errOverlap) {
				t.Fatalf("ancestor missed after reaching installation: %v", err)
			}
		})
	}
}

func TestLegacyArchiveBoundOnce(t *testing.T) {
	t.Chdir(t.TempDir())
	makeDir(t, "state")
	makeDir(t, "Archive")
	original := filepath.Join("Archive", "existing.txt")
	if err := os.WriteFile(original, []byte("saved"), 0600); err != nil {
		t.Fatal(err)
	}
	legacy := profile.Profile{Version: 3, Self: rootID, Role: profile.Server, Mode: "relay"}
	if err := legacy.Save(); err != nil {
		t.Fatal(err)
	}
	a := &App{p: legacy}
	if err := a.prepareSaved(); err != nil {
		t.Fatal(err)
	}
	p, err := profile.ReadConfigured(profile.Server)
	if err != nil || !a.p.ArchiveBound || !p.ArchiveBound || p.Version != profile.BoundArchiveVersion || p.Version == 3 {
		t.Fatal("archive must stay bound after restart", p.Version, err)
	}
	data, err := os.ReadFile(original)
	if err != nil || string(data) != "saved" {
		t.Fatal("existing archive lost", err)
	}
	if err := os.Rename("Archive", "original-disk"); err != nil {
		t.Fatal(err)
	}
	makeDir(t, "Archive")
	a = &App{p: p, ctx: context.Background()}
	a.ensure()
	if a.Snapshot().Engine != "error" || len(a.workers) != 0 {
		t.Fatal("accepted replacement disk")
	}
	if _, err := os.Stat(filepath.Join("Archive", archiveMarker)); !os.IsNotExist(err) {
		t.Fatal("created marker on replacement disk")
	}
}

func TestLegacyBindingFailureStopsWorkers(t *testing.T) {
	t.Chdir(t.TempDir())
	makeDir(t, profile.Config) // An occupied directory prevents atomic commit.
	makeDir(t, "Archive")
	a := &App{ctx: context.Background(), p: profile.Profile{Version: 3, Self: rootID, Role: profile.Server, Mode: "relay"}}
	a.ensure()
	if a.p.ArchiveBound || a.Snapshot().Engine != "error" || len(a.workers) != 0 {
		t.Fatal("worker started without a saved binding")
	}
}

func TestReconnectReleasesWorkersEvenWhenMountMissing(t *testing.T) {
	t.Chdir(t.TempDir())
	p := serverProfile("")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { <-ctx.Done(); close(done) }()
	defer cancel()
	a := &App{ctx: context.Background(), p: p, workers: map[string]*worker{"old": {cancel: cancel, done: done}}}
	_, err := a.act(Action{Kind: "reconnect"})
	if err == nil || len(a.workers) != 0 || a.Snapshot().Engine != "error" || a.retryAt.IsZero() {
		t.Fatal("workers or stale handles not retired", err)
	}
}

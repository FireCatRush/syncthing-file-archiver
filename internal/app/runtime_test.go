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
)

const (
	rootID = "BBBBBBB-BBBBBBN-BBBBBBB-BBBBBBN-BBBBBBB-BBBBBBN-BBBBBBB-BBBBBAO"
	edgeID = "CCCCCCC-CCCCCC2-CCCCCCC-CCCCCC2-CCCCCCC-CCCCCC2-CCCCCCC-CCCCCA4"
)

func TestRelayHintUsesPeerStateWithoutExposingIdentity(t *testing.T) {
	now := time.Now()
	snap := Snapshot{Engine: "ready", Mode: "relay", Role: profile.Client}
	peer := DeviceState{Device: profile.Device{ID: edgeID, Name: "private-name"}}
	check := func(want string, reconnect bool) {
		t.Helper()
		hint := snap.waitingHint(peer, now)
		if !strings.Contains(hint, want) || (want == "" && hint != "") ||
			strings.Contains(hint, "reconnect") != reconnect ||
			strings.Contains(hint, peer.ID) || strings.Contains(hint, peer.Name) {
			t.Fatalf("unexpected hint: %q", hint)
		}
	}
	check("等待本机加入", false)
	snap.Relay = true
	check("等待对端", false)
	peer.OfflineSince = now.Add(-3*time.Minute + time.Second)
	check("等待对端", false)
	peer.OfflineSince = now.Add(-3 * time.Minute)
	check("待确认的原件会保留", true)
	snap.Role = profile.Server
	check("「reconnect」", true)
	peer.Paused = true
	check("", false)
	peer.Paused, peer.Connected, snap.Relay = false, true, false
	check("", false)
	peer.Connected, snap.Relay, snap.Error = false, true, "private-name"
	check("配对和网络", false)
	snap.Mode, snap.Error = "direct", ""
	check("配对和网络", false)
}

func serverProfile(path string) profile.Profile {
	return profile.Profile{Version: profile.BoundArchiveVersion, Self: rootID, Role: profile.Server, Mode: "relay", Archive: path, ArchiveBound: true}
}
func clientProfile(path string) profile.Profile {
	return profile.Profile{Version: 3, Self: edgeID, Role: profile.Client, Mode: "relay", Source: path, Devices: []profile.Device{{ID: rootID, Name: "服务端"}}}
}
func makeDir(t *testing.T, path string) string {
	t.Helper()
	if err := os.MkdirAll(path, 0700); err != nil {
		t.Fatal(err)
	}
	p, err := filepath.EvalSymlinks(path)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestDefaultDirectoriesReachOwnInstallation(t *testing.T) {
	t.Chdir(t.TempDir())
	p := serverProfile("")
	if err := prepare(p, true); err != nil {
		t.Fatal(err)
	}
	if err := p.Save(); err != nil {
		t.Fatal(err)
	}
	if err := prepare(p, false); err != nil {
		t.Fatal(err)
	}
	drop, err := profile.SourceDir("")
	if err != nil {
		t.Fatal(err)
	}
	c := clientProfile(drop)
	if err = prepare(c, true); err != nil {
		t.Fatal(err)
	}
	if err = prepare(c, false); err != nil {
		t.Fatal(err)
	}
}

func TestSeparateDataRoots(t *testing.T) {
	t.Chdir(t.TempDir())
	shared := makeDir(t, t.TempDir())
	archive := makeDir(t, filepath.Join(shared, "独立归档"))
	p := serverProfile(archive)
	if err := prepare(p, true); err != nil {
		t.Fatal(err)
	}
	child := makeDir(t, filepath.Join(archive, "站点"))
	for _, path := range []string{archive, child, shared} {
		if err := prepare(clientProfile(path), true); !errors.Is(err, errOverlap) {
			t.Errorf("accepted overlap %s: %v", path, err)
		}
		if _, err := os.Stat(filepath.Join(path, ".stignore")); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("claimed archive as sender")
		}
	}
	drop := makeDir(t, t.TempDir())
	if err := prepare(clientProfile(drop), true); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{drop, makeDir(t, filepath.Join(drop, "归档"))} {
		if err := prepare(serverProfile(path), true); !errors.Is(err, errOverlap) {
			t.Fatal(path, err)
		}
	}
	other := makeDir(t, filepath.Join(shared, "another", "state"))
	if err := os.WriteFile(filepath.Join(other, "profile.json"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := prepare(clientProfile(other), true); !errors.Is(err, errOverlap) {
		t.Fatal(err)
	}
}

func TestArchiveIdentityMissingVolumeAndOccupiedRoot(t *testing.T) {
	t.Chdir(t.TempDir())
	path := makeDir(t, filepath.Join(t.TempDir(), "disk"))
	p := serverProfile(path)
	name := filepath.Join(path, "existing")
	if err := os.WriteFile(name, []byte("retained"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := prepare(p, true); err == nil {
		t.Fatal("adopted populated user directory")
	}
	if err := os.Remove(name); err != nil {
		t.Fatal(err)
	}
	if err := prepare(p, true); err != nil {
		t.Fatal(err)
	}
	if err := p.Save(); err != nil {
		t.Fatal(err)
	}
	other := p
	other.Self = edgeID
	if err := prepare(other, true); err == nil {
		t.Fatal("adopted another identity")
	}
	if err := os.Rename(path, path+".absent"); err != nil {
		t.Fatal(err)
	}
	loaded, err := profile.Load(profile.Server, rootID)
	if err != nil {
		t.Fatal(err)
	}
	if err := prepare(loaded, false); err == nil {
		t.Fatal("missing archive accepted")
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("recreated missing mount")
	}
	makeDir(t, path)
	if err := prepare(loaded, false); err == nil {
		t.Fatal("adopted a different empty volume")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path+".absent", path); err != nil {
		t.Fatal(err)
	}
	if err := prepare(loaded, false); err != nil {
		t.Fatal(err)
	}
}

func TestUnattendedStopAndStatus(t *testing.T) {
	t.Chdir(t.TempDir())
	if err := RunManaged(context.Background(), profile.Client, "systemd"); err == nil || !strings.Contains(err.Error(), "配对") {
		t.Fatal(err)
	}
	if _, err := os.Stat("state/syncthing"); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("created a new identity during boot")
	}
	a := &App{}
	p := clientProfile(t.TempDir())
	a.refresh(p)
	a.pending(rootID, 2)
	first := a.Snapshot().Devices[0].PendingSince
	a.pending(rootID, 3)
	if first.IsZero() || !first.Equal(a.Snapshot().Devices[0].PendingSince) {
		t.Fatal("unstable pending interval")
	}
	a.pending(rootID, 0)
	if !a.Snapshot().Devices[0].PendingSince.IsZero() {
		t.Fatal("stale pending interval")
	}
	var d DeviceState
	now := time.Now()
	d.observeConnection(now)
	d.observeConnection(now.Add(time.Minute))
	if d.OfflineSince != now {
		t.Fatal(d)
	}
	d.Paused = true
	d.observeConnection(now)
	if !d.OfflineSince.IsZero() {
		t.Fatal("paused reported offline")
	}
	for _, free := range []uint64{1, 200 << 20, 300 << 20} {
		if diskNotice(free, 10<<30, nil) == "" {
			t.Fatal("low space not reported")
		}
	}
	if diskNotice(3<<30, 10<<30, nil) != "" || diskNotice(0, 0, os.ErrPermission) == "" {
		t.Fatal("unexpected warning")
	}
	a.record(Activity{Event: transfer.Event{Time: now, Stage: "ACK", File: "test.txt"}, Device: "服务端"})
	for range 40 {
		a.record(Activity{Event: transfer.Event{Time: now, Stage: "QUEUED"}, Device: "服务端"})
	}
	a.refresh(p)
	if a.Snapshot().Devices[0].LastSuccess.File != "test.txt" {
		t.Fatal("lost last ACK after dashboard rolled over")
	}
}

func TestDisableCleanupWhileDataVolumeIsMissing(t *testing.T) {
	t.Chdir(t.TempDir())
	p := clientProfile(makeDir(t, filepath.Join(t.TempDir(), "drop")))
	p.Epoch = transfer.Token()
	if err := prepare(p, true); err != nil {
		t.Fatal(err)
	}
	if err := p.Save(); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(p.Source, p.Source+".absent"); err != nil {
		t.Fatal(err)
	}
	a := &App{ctx: context.Background(), p: p}
	if _, err := a.act(Action{Kind: "cleanup"}); err != nil {
		t.Fatal(err)
	}
	q, err := profile.Load(profile.Client, edgeID)
	if err != nil || q.Epoch != "" || a.Snapshot().Cleanup {
		t.Fatal("cleanup remained enabled", err)
	}
	if a.Snapshot().Engine != "error" {
		t.Error("disk unavailable must remain visible")
	}
}

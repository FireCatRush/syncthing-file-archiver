package app

import (
	"strconv"
	"testing"
	"time"

	"syncthing-file-archiver/internal/profile"
	"syncthing-file-archiver/internal/transfer"
	"syncthing-file-archiver/internal/transport"
)

func TestSamplingBudget(t *testing.T) {
	now := time.Now()
	for _, n := range []int{1, 10, 50} {
		v := Snapshot{Engine: "ready", Devices: make([]DeviceState, n)}
		for i := range v.Devices {
			v.Devices[i].Connected = true
		}
		if got := samplePeriod(&v, now); got != 30*time.Second {
			t.Fatal("idle", n, got)
		}
		d := &v.Devices[n-1]
		d.Pending = 1
		if samplePeriod(&v, now) != 2*time.Second {
			t.Fatal("pending", n)
		}
		d.Pending = 0
		d.State = "syncing"
		if samplePeriod(&v, now) != activePeriod {
			t.Fatal("syncing", n)
		}
		d.State = "idle"
		d.Connected = false
		d.OfflineSince = now.Add(-time.Second)
		if samplePeriod(&v, now) != activePeriod {
			t.Fatal("just disconnected", n)
		}
		d.OfflineSince = now.Add(-time.Hour)
		d.Pending = 10
		if samplePeriod(&v, now) != idlePeriod {
			t.Fatal("waiting for offline peer triggered busy polling")
		}
		v.DiskWarning = "check disk"
		if samplePeriod(&v, now) != 10*time.Second {
			t.Fatal("warning")
		}
		v.Engine = "error"
		if samplePeriod(&v, now) != activePeriod {
			t.Fatal("engine fault")
		}
	}
}

func TestDirectionalWakeAndCoalescing(t *testing.T) {
	for _, role := range []profile.Role{profile.Server, profile.Client} {
		a := App{resample: make(chan struct{}, 1), workers: map[string]*worker{}}
		for i := range 50 {
			key := strconv.Itoa(i)
			a.workers[key] = &worker{link: profile.Link{Key: key}, notify: make(chan struct{}, 1)}
		}
		a.indexFolders(role)
		for _, tc := range []struct {
			kind           string
			changed, wakes bool
		}{
			{"data", true, true}, {"requests", true, role == profile.Server}, {"receipts", true, role == profile.Client}, {"data", false, false},
		} {
			for _, w := range a.workers {
				w.dirty = false
			}
			changed := a.workers["42"]
			ch := transport.Changes{Folders: map[string]bool{changed.link.Folder(tc.kind): tc.changed}}
			for range 10000 {
				a.requestSample()
				a.route(ch)
			}
			for id, w := range a.workers {
				if w.dirty != (id == "42") || (len(w.notify) > 0) != (id == "42" && tc.wakes) {
					t.Fatal(role, id, tc)
				}
				if len(w.notify) > 0 {
					<-w.notify
				}
			}
			if len(a.resample) != 1 {
				t.Fatal("missed batch")
			}
			<-a.resample
		}
		a.route(transport.Changes{All: true})
		for _, w := range a.workers {
			if len(w.notify) != 1 || !w.dirty {
				t.Fatal("missed recovery")
			}
		}
	}
}

func TestIdlePeersSkipActiveSampling(t *testing.T) {
	now := time.Now()
	online := transport.Connection{Connected: true}
	idle := DeviceState{Connected: true, State: "idle", sampledAt: now}
	if needsDetails(&idle, online, false, now.Add(2*time.Second)) || !needsDetails(&idle, online, true, now) || !needsDetails(&idle, online, false, now.Add(30*time.Second)) || !needsDetails(&idle, transport.Connection{}, false, now) {
		t.Fatal("stable peer should wait for an event, disconnect, or the safety interval")
	}
	idle.Pending = 1
	idle.PendingSince = now.Add(-time.Hour)
	if needsDetails(&idle, online, false, now) {
		t.Fatal("stale backlog should not keep polling at full rate")
	}
	idle.Progress = &transport.Progress{NeedBytes: 1024}
	if !needsDetails(&idle, online, false, now) {
		t.Fatal("active request should be sampled")
	}
}

func TestRecoveryBackoff(t *testing.T) {
	if reconcileDelay(0, false, 0) != 3*time.Minute {
		t.Fatal("idle reconciliation")
	}
	for i, want := range []int{2, 2, 4, 8, 16, 30, 30} {
		if got := reconcileDelay(1, true, i); got != time.Duration(want)*time.Second {
			t.Fatal(i, got)
		}
	}
	for i, want := range []int{12, 24, 48, 60, 60} {
		if got := reconcileDelay(1, false, i); got != time.Duration(want)*time.Second {
			t.Fatal(i, got)
		}
	}
}

func TestBoundedActivityHistory(t *testing.T) {
	a := new(App)
	for i := range 32 {
		a.record(Activity{Event: transfer.Event{File: strconv.Itoa(i)}})
	}
	snap := a.Snapshot()
	for i := 32; i < 80; i++ {
		a.record(Activity{Event: transfer.Event{File: strconv.Itoa(i)}})
	}
	if len(a.view.Activity) != 32 || a.view.Activity[0].File != "79" || a.view.Activity[31].File != "48" || snap.Activity[0].File != "31" {
		t.Fatal("lost history order or changed an older snapshot")
	}
}

func BenchmarkRecentActivity(b *testing.B) {
	a := new(App)
	v := Activity{Event: transfer.Event{Stage: "QUEUED", File: "test.txt"}}
	for range 32 {
		a.record(v)
	}
	b.ReportAllocs()
	for b.Loop() {
		a.record(v)
	}
}

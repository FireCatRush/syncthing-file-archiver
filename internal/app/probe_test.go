package app

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"syncthing-file-archiver/internal/localfile"
	"syncthing-file-archiver/internal/profile"
	"syncthing-file-archiver/internal/transfer"
	"syncthing-file-archiver/internal/transport"
)

func TestProbeTracksOwnReceiptPastActivityWindow(t *testing.T) {
	const file = "SFA-test-1234567890ab.txt"
	a := &App{}
	a.trackProbe(file)
	before := a.Snapshot()
	emit := func(name, stage, id, detail string) {
		a.record(Activity{Event: transfer.Event{Stage: stage, File: name, ID: id, Detail: detail}})
	}
	emit(file, "QUEUED", "original", "")
	emit(file, "ACK", "replacement", "")
	emit(file, "DELETED", "replacement", "")
	emit("other", "ACK", "original", "")
	emit(file, "RETRY", "", "busy")
	if p := a.Snapshot().Probes[0]; p.Stage != "RETRY" || p.Receipt {
		t.Fatal("unrelated receipt or retry marked success", p)
	}
	emit(file, "ACK", "original", "")
	if msg, err := a.Snapshot().Probes[0].outcome(); err != nil || msg != "" {
		t.Fatal("declared success before final decision")
	}
	emit(file, "KEEP", "original", "保留原件")
	for range 40 {
		emit("other", "QUEUED", "other", "")
	}
	if msg, err := a.Snapshot().Probes[0].outcome(); err != nil || !strings.Contains(msg, "ACK → KEEP") {
		t.Fatal(msg, err)
	}
	if before.Probes[0].Stage != "" {
		t.Fatal("mutated an earlier snapshot")
	}
	for i := range 12 {
		a.trackProbe(fmt.Sprint(i))
	}
	if len(a.Snapshot().Probes) != 8 {
		t.Fatal("unbounded probe history")
	}
}

func TestProbeAndDoctorWarnings(t *testing.T) {
	for _, v := range []struct {
		stage, detail                    string
		receipt, review, failed, success bool
	}{
		{"KEEP", "原件内容与本次归档不同", true, true, true, false},
		{"KEEP", "保留原件", true, false, false, true},
		{"DELETED", "", true, false, false, true},
		{"DELETED", "", false, false, true, false},
		{"HOLD", "", false, true, true, false},
		{"MISSING", "", false, true, true, false},
		{"RETRY", "", false, true, false, false},
		{"QUEUED", "", false, false, false, false},
	} {
		p := ProbeProgress{ID: "id", File: "file", Stage: v.stage, Receipt: v.receipt, Detail: v.detail}
		out, err := p.outcome()
		e := &Activity{Event: transfer.Event{Stage: v.stage, Detail: v.detail}}
		if (out != "") != v.success || (err != nil) != v.failed || e.NeedsReview() != v.review {
			t.Error(v, out, err)
		}
	}
}

func TestRetainedReceiptsNotReplayedOnRestart(t *testing.T) {
	t.Chdir(t.TempDir())
	makeDir(t, "state")
	lastTime := time.Now().UTC().Add(-24 * time.Hour)
	d := profile.Device{ID: rootID, Name: "服务端"}
	var first, second []byte
	for i := range 27 {
		for _, stage := range []string{"ACK", "KEEP"} {
			b, err := json.Marshal(Activity{Device: d.Name, Event: transfer.Event{Time: lastTime, Stage: stage, ID: fmt.Sprint(i), File: "file"}})
			if err != nil {
				t.Fatal(err)
			}
			if i < 12 {
				first = append(first, append(b, '\n')...)
			} else {
				second = append(second, append(b, '\n')...)
			}
		}
	}
	for path, data := range map[string][]byte{"state/activity.log.1": first, "state/activity.log": second} {
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	a := &App{}
	a.history()
	a.refresh(clientProfile(t.TempDir()))
	j, err := localfile.OpenLog("state/activity.log", 4<<20)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	a.journal = j
	for i := range 27 {
		for _, stage := range []string{"ACK", "KEEP"} {
			a.event(d, transfer.Event{Time: time.Now(), Stage: stage, ID: fmt.Sprint(i), File: "file"})
		}
	}
	if !a.Snapshot().Devices[0].LastSuccess.Time.Equal(lastTime) {
		t.Fatal("offline replay claimed a new receipt")
	}
	if st, err := os.Stat("state/activity.log"); err != nil || st.Size() != int64(len(second)) {
		t.Fatal("rewrote retained history")
	}
}

func TestStopWaitsForLockAndSession(t *testing.T) {
	t.Chdir(t.TempDir())
	makeDir(t, "state")
	lock, err := transport.Acquire()
	if err != nil {
		t.Fatal(err)
	}
	if err := waitStopped(0); err == nil {
		t.Error("reported stopped during teardown")
	}
	if err := lock.Close(); err != nil {
		t.Fatal(err)
	}
	if err := waitStopped(0); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sessionPath, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := waitStopped(0); err == nil {
		t.Fatal("premature stop with live session")
	}
}

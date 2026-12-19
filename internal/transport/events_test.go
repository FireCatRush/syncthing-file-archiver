package transport

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"syncthing-file-archiver/internal/profile"
)

func TestEventBatchSelectsOnlyRelevantFolders(t *testing.T) {
	var events []stEvent
	for i := range 1000 {
		events = append(events, stEvent{ID: int64(i + 1), Type: "FolderSummary"})
	}
	last, ch := collectChanges(0, events)
	if last != 1000 || ch.All || ch.Status || len(ch.Folders) > 0 {
		t.Fatal("unrelated events caused a scan", ch)
	}
	last, ch = collectChanges(last, []stEvent{
		{ID: 1000, Type: "ItemFinished"},
		{ID: 1001, Type: "LocalIndexUpdated", Data: json.RawMessage(`{"folder":"sfa3-x-data"}`)},
		{ID: 1002, Type: "ItemFinished", Data: json.RawMessage(`{"folder":"sfa3-x-data"}`)},
		{ID: 1003, Type: "ItemFinished", Data: json.RawMessage(`{"folder":"foreign"}`)},
		{ID: 1004, Type: "DeviceConnected"},
	})
	if last != 1004 || ch.All || !ch.Status || len(ch.Folders) != 1 || !ch.Folders["sfa3-x-data"] {
		t.Fatal("wrong worker selection", last, ch)
	}
	for _, event := range []stEvent{{ID: 1006, Type: "DeviceDisconnected"}, {ID: 1005, Type: "LocalIndexUpdated", Data: json.RawMessage(`{}`)}, {ID: 1005, Type: "ItemFinished", Data: json.RawMessage(`null`)}} {
		if _, got := collectChanges(last, []stEvent{event}); !got.All {
			t.Fatal("lost/malformed input did not trigger recovery", event)
		}
	}
}

func TestWatchLongPollWithCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	blocked := make(chan struct{}, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if r.URL.Path != "/rest/events" || q.Get("limit") != "512" || q.Get("events") != watchedEvents || r.Header.Get("X-API-Key") != "example" {
			t.Error("unexpected event subscription")
		}
		switch q.Get("since") {
		case "0":
			if q.Get("timeout") != "1" {
				t.Error("first poll should bridge startup quickly")
			}
			_, _ = w.Write([]byte(`[{"id":1,"type":"DeviceConnected"},{"id":2,"type":"LocalIndexUpdated","data":{"folder":"sfa3-a-data"}}]`))
		case "2":
			if q.Get("timeout") != "30" {
				t.Error("idle poll stopped waiting")
			}
			select {
			case blocked <- struct{}{}:
			default:
			}
			<-r.Context().Done()
		default:
			t.Error("did not continue after last ID")
			http.Error(w, "bad cursor", 400)
		}
	}))
	defer server.Close()
	c := &Engine{URL: server.URL, key: "example", http: client()}
	result := make(chan Changes, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		c.Watch(ctx, func(ch Changes) {
			select {
			case result <- ch:
			default:
				t.Error("unexpected repeated wakeup")
			}
		})
	}()
	select {
	case <-blocked:
	case <-time.After(5 * time.Second):
		cancel()
		t.Fatal("did not long-poll after event batch")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("watch did not exit on cancellation")
	}
	select {
	case got := <-result:
		if !got.Status || !got.All || !got.Folders["sfa3-a-data"] {
			t.Fatal(got)
		}
	default:
		t.Fatal("missing wakeup")
	}
	if c.http.Timeout != 7*time.Second {
		t.Fatal("ordinary request timeout was extended")
	}
}

func TestResourceBudgets(t *testing.T) {
	for _, tt := range []struct {
		role         profile.Role
		folders, kib int
	}{{profile.Server, 4, 64 << 10}, {profile.Client, 2, 32 << 10}} {
		p := sample()
		p.Role = tt.role
		p.Devices = p.Devices[:1]
		p.Source = t.TempDir()
		b, err := configuration(p, gui{})
		if err != nil {
			t.Fatal(err)
		}
		var cfg xmlConfig
		if err := xml.Unmarshal(b, &cfg); err != nil {
			t.Fatal(err)
		}
		if cfg.Options.ConcurrentFolders != tt.folders || cfg.Options.IncomingKiB != tt.kib || len(cfg.Folders) != 3 {
			t.Fatal(p.Role, cfg.Options)
		}
		for _, f := range cfg.Folders {
			if !f.Watch || f.Scan != 120 || f.Hashers != 1 || f.Copiers != 1 {
				t.Fatal(f)
			}
		}
	}
	if strings.Contains(watchedEvents, "FolderSummary") {
		t.Fatal("do not wake every summary tick")
	}
}

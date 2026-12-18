package transport

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"syncthing-file-archiver/internal/profile"
)

func sample() profile.Profile {
	return profile.Profile{Version: 3, Role: profile.Server, Self: "BBBBBBB-BBBBBBN-BBBBBBB-BBBBBBN-BBBBBBB-BBBBBBN-BBBBBBB-BBBBBAO", Mode: "relay",
		Devices: []profile.Device{{ID: "CCCCCCC-CCCCCC2-CCCCCCC-CCCCCC2-CCCCCCC-CCCCCC2-CCCCCCC-CCCCCA4", Name: "East"}, {ID: "DDDDDDD-DDDDDDH-DDDDDDD-DDDDDDH-DDDDDDD-DDDDDDH-DDDDDDD-DDDDDAK", Name: "West", Paused: true}}}
}
func TestOnlyIntendedShares(t *testing.T) {
	p := sample()
	b, e := configuration(p, gui{Enabled: true, Address: "127.0.0.1:20477"})
	if e != nil {
		t.Fatal(e)
	}
	var cfg xmlConfig
	if e = xml.Unmarshal(b, &cfg); e != nil {
		t.Fatal(e)
	}
	if cfg.Options.NAT || cfg.Options.Local || !cfg.Options.Global || !cfg.Options.Relays ||
		!strings.HasPrefix(cfg.Options.Listen, "dynamic+https://relays.syncthing.net/") ||
		cfg.Options.Report != -1 || cfg.Options.Crash || cfg.Options.Browser {
		t.Fatal(cfg.Options)
	}
	if len(cfg.Folders) != 6 || len(cfg.Devices) != 3 || !cfg.Devices[2].Paused {
		t.Fatal("bad topology")
	}
	for i, f := range cfg.Folders {
		if len(f.Devices) != 2 || f.Devices[0].ID != p.Self || f.Devices[1].ID != p.Devices[i/3].ID {
			t.Error(f.ID)
		}
		if (i%3 == 2) != (f.Type == "sendonly") || !f.Watch || strings.Contains(f.Path, "Archive") {
			t.Error(f.Type, f.Path)
		}
	}
	p.Mode, p.Address = "direct", "127.0.0.1:22000"
	b, _ = configuration(p, gui{})
	if e = xml.Unmarshal(b, &cfg); e != nil {
		t.Fatal(e)
	}
	if cfg.Options.Global || cfg.Options.Relays || cfg.Options.Local || cfg.Options.NAT || cfg.Options.Listen != "tcp://"+p.Address {
		t.Fatal("direct mode network scope", cfg.Options)
	}
	p.Self, p.Devices[0].ID = p.Devices[0].ID, p.Self
	p.Role = profile.Client
	p.Devices = p.Devices[:1]
	p.Source = t.TempDir()
	ds, fs := topology(p)
	if ds[1].Addresses[0] != "tcp://"+p.Address || fs[0].Path != p.Source || fs[0].Type != "sendonly" || fs[1].Type != "sendonly" || fs[2].Type != "receiveonly" || fs[0].ID != cfg.Folders[0].ID {
		t.Fatal(fs)
	}
}
func TestApplyUsesRESTDefaults(t *testing.T) {
	received := make(chan map[string]any, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/rest/config" || r.Header.Get("X-API-Key") != "example" {
			http.Error(w, "forbidden", 403)
			return
		}
		switch r.Method {
		case "GET":
			_, _ = w.Write([]byte(`{"defaults":{"device":{"compression":"metadata"},"folder":{"maxConflicts":5}},"gui":{"enabled":true}}`))
		case "PUT":
			var cfg map[string]any
			if err := json.NewDecoder(r.Body).Decode(&cfg); err != nil {
				t.Error(err)
			}
			received <- cfg
		default:
			t.Error(r.Method)
		}
	}))
	defer server.Close()
	c := &Engine{URL: server.URL, key: "example", http: client()}
	if err := c.Apply(context.Background(), sample()); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-received:
		fs := got["folders"].([]any)
		if len(fs) != 6 || fs[0].(map[string]any)["maxConflicts"] != float64(5) || got["gui"] == nil {
			t.Fatal(got)
		}
	default:
		t.Fatal("no configuration request")
	}
}
func TestAPIRedirectIsRejected(t *testing.T) {
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { t.Error("leaked API call") }))
	defer target.Close()
	origin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.Redirect(w, r, target.URL, 302) }))
	defer origin.Close()
	c := &Engine{URL: origin.URL, key: "example", http: client()}
	if _, err := c.Status(context.Background()); err == nil {
		t.Fatal("redirect succeeded")
	}
}

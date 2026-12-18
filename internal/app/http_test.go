package app

import (
	"context"
	"net/http/httptest"
	"strings"
	"testing"

	"syncthing-file-archiver/internal/profile"
	"syncthing-file-archiver/internal/transport"
)

func TestLocalUI(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := &App{ctx: ctx, cancel: cancel, engine: &transport.Engine{Password: "private-password"}}
	a.view = Snapshot{Role: profile.Client, ID: "private-device-id"}
	s := session{URL: "http://127.0.0.1:3333", Token: "local-session-secret"}
	handler := a.handler(s)
	for _, tt := range []struct {
		desc, path, method, host, origin, token, body string
		want                                          int
	}{
		{"landing", "/", "GET", "", "", "", "", 200},
		{"assets", "/app.js", "GET", "", "", "", "", 200},
		{"no session", "/api/status", "GET", "", "", "", "", 401},
		{"wrong token", "/api/status", "GET", "", "", "Bearer wrong", "", 401},
		{"status", "/api/status", "GET", "", "", "Bearer " + s.Token, "", 200},
		{"foreign host", "/api/status", "GET", "external.test:3333", "", "Bearer " + s.Token, "", 403},
		{"foreign origin", "/api/action", "POST", "", "http://localhost:3344", "Bearer " + s.Token, `{"kind":"stop"}`, 403},
		{"unidentified action", "/api/action", "POST", "", "", "", `{"kind":"stop"}`, 401},
		{"invalid action", "/api/action", "POST", "", "", "Bearer " + s.Token, `{"kind":"stop","extra":1}`, 400},
		{"command over GET", "/api/action", "GET", "", "", "Bearer " + s.Token, "", 404},
		{"private file", "/state/session.json", "GET", "", "", "Bearer " + s.Token, "", 404},
		{"oversize", "/api/action", "POST", "", "", "Bearer " + s.Token, strings.Repeat(" ", 17000) + `{"kind":"stop"}`, 400},
	} {
		t.Run(tt.desc, func(t *testing.T) {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(tt.method, s.URL+tt.path, strings.NewReader(tt.body))
			if tt.host != "" {
				req.Host = tt.host
			}
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Authorization", tt.token)
			req.Header.Set("Origin", tt.origin)
			handler.ServeHTTP(rec, req)
			if rec.Code != tt.want {
				t.Fatalf("got %d, want %d", rec.Code, tt.want)
			}
			if rec.Header().Get("Cache-Control") != "no-store" || rec.Header().Get("Content-Security-Policy") == "" {
				t.Fatal("missing response protections")
			}
			b := rec.Body.String()
			if strings.Contains(b, s.Token) || strings.Contains(b, a.engine.Password) || strings.Contains(b, a.view.ID) != (tt.desc == "status") {
				t.Error("unexpected private data")
			}
			if ctx.Err() != nil {
				t.Fatal("unauthorised action stopped the application")
			}
		})
	}
}
func TestActivationRequiresBothChecks(t *testing.T) {
	a := &App{ctx: context.Background(), p: profile.Profile{Role: profile.Client, Mode: "relay"}}
	cmd := Action{Kind: "cleanup", Enable: true, Confirm: "DELETE"}
	if _, err := a.act(cmd); err == nil || !strings.Contains(err.Error(), "回执") {
		t.Fatal(err)
	}
	a.view.HasReceipt = true
	cmd.Confirm = "yes"
	if _, err := a.act(cmd); err == nil || !strings.Contains(err.Error(), "DELETE") {
		t.Fatal(err)
	}
	if a.p.Epoch != "" {
		t.Fatal("cleanup activated")
	}
}

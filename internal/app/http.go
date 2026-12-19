package app

import (
	"bytes"
	"context"
	"crypto/subtle"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"syncthing-file-archiver/internal/localfile"
	"syncthing-file-archiver/internal/transfer"
	"time"
)

// Keep the runtime bundle independent of ignored files in the web directory.
//
//go:embed web/index.html web/app.js web/app.css web/mark.svg
var assets embed.FS

const sessionPath = "state/session.json"

type session struct {
	URL   string `json:"url"`
	Token string `json:"token"`
}

func (s session) link() string { return s.URL + "/#" + s.Token }

func readSession() (session, error) {
	var s session
	b, err := os.ReadFile(sessionPath)
	offline := errors.New("当前未运行，请先启动程序")
	if err != nil || json.Unmarshal(b, &s) != nil {
		return session{}, offline
	}
	u, err := url.Parse(s.URL)
	if err != nil || u.Hostname() != "127.0.0.1" || u.Port() == "" || s.URL != "http://"+u.Host || len(s.Token) != 32 {
		return session{}, offline
	}
	return s, nil
}

func reply(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
func (a *App) handler(s session) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'none'; script-src 'self'; style-src 'self'; connect-src 'self'; img-src 'self' data:; base-uri 'none'; form-action 'none'; frame-ancestors 'none'")
		h.Set("Cache-Control", "no-store")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		origin := r.Header.Get("Origin")
		if "http://"+r.Host != s.URL || origin != "" && origin != s.URL {
			http.Error(w, "Forbidden", 403)
			return
		}
		if r.Method == http.MethodGet {
			static := map[string]string{"/": "index.html", "/app.js": "app.js", "/app.css": "app.css", "/mark.svg": "mark.svg"}
			if name := static[r.URL.Path]; name != "" {
				b, err := assets.ReadFile("web/" + name)
				if err != nil {
					http.NotFound(w, r)
					return
				}
				h.Set("Content-Type", map[string]string{"index.html": "text/html; charset=utf-8", "app.js": "text/javascript; charset=utf-8", "app.css": "text/css; charset=utf-8", "mark.svg": "image/svg+xml"}[name])
				_, _ = w.Write(b)
				return
			}
		}
		if subtle.ConstantTimeCompare([]byte(r.Header.Get("Authorization")), []byte("Bearer "+s.Token)) != 1 {
			reply(w, 401, message("会话已失效，请重新打开启动程序"))
			return
		}
		if r.URL.Path == "/api/status" && r.Method == "GET" {
			reply(w, 200, a.Snapshot())
			return
		}
		if r.URL.Path != "/api/action" || r.Method != "POST" {
			http.NotFound(w, r)
			return
		}
		typ, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))
		if typ != "application/json" {
			reply(w, 415, message("仅接受 JSON 格式"))
			return
		}
		var cmd Action
		d := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16384))
		d.DisallowUnknownFields()
		if d.Decode(&cmd) != nil || d.Decode(new(any)) != io.EOF {
			reply(w, 400, message("请求格式不正确"))
			return
		}
		if cmd.Kind == "stop" {
			if a.Snapshot().Runtime == "service" {
				reply(w, http.StatusForbidden, message("由 Windows 服务管理器托管，请通过服务管理器或 service stop 停止"))
				return
			}
			reply(w, 200, message("已请求安全停止"))
			a.cancel()
			return
		}
		res, err := a.act(cmd)
		if err != nil {
			reply(w, 400, message(err.Error()))
			return
		}
		reply(w, 200, res)
	})
}

func (a *App) serve() (session, func(), error) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return session{}, nil, err
	}
	s := session{URL: "http://" + listener.Addr().String(), Token: transfer.Token()}
	b, _ := json.Marshal(s)
	if err = localfile.Write(sessionPath, b); err != nil {
		listener.Close()
		return session{}, nil, err
	}
	srv := http.Server{Handler: a.handler(s), ReadTimeout: 10 * time.Second, ReadHeaderTimeout: 5 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 16384}
	a.serveErr = make(chan error, 1)
	go func() {
		if err := srv.Serve(listener); err != nil && !errors.Is(err, http.ErrServerClosed) {
			a.serveErr <- fmt.Errorf("本机管理接口已停止：%w", err)
			a.cancel()
		}
	}()
	return s, func() {
		_ = os.Remove(sessionPath)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	}, nil
}

// The CLI uses the same local authenticated actions as the browser. No
// credentials are sent to a system HTTP proxy or to redirected endpoints.
func (s session) request(cmd *Action, target any) error {
	timeout := 60 * time.Second
	if cmd == nil {
		timeout = 3 * time.Second
	}
	return s.requestTimeout(cmd, target, timeout)
}
func (s session) requestTimeout(cmd *Action, target any, timeout time.Duration) error {
	var body io.Reader
	method, path := "GET", "/api/status"
	if cmd != nil {
		b, err := json.Marshal(cmd)
		if err != nil {
			return err
		}
		method, path, body = "POST", "/api/action", bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, s.URL+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+s.Token)
	req.Header.Set("Content-Type", "application/json")
	client := http.Client{Timeout: timeout, Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := client.Do(req)
	if err != nil {
		return errors.New("无法连接本机程序，请查看后台服务状态或重新打开应用")
	}
	defer resp.Body.Close()
	dec := json.NewDecoder(io.LimitReader(resp.Body, 8<<20))
	if resp.StatusCode != 200 {
		var v Result
		if dec.Decode(&v) == nil && v.Message != "" {
			return errors.New(v.Message)
		}
		return fmt.Errorf("本机服务返回 %s", strings.TrimSpace(resp.Status))
	}
	return dec.Decode(target)
}

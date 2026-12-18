package transport

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"strings"
	"time"

	"syncthing-file-archiver/internal/profile"
)

// All calls are loopback only, with proxy and redirects disabled. The REST
// key never travels to the custom browser UI or into a command-line argument.
func client() *http.Client {
	return &http.Client{
		Timeout:       7 * time.Second,
		Transport:     &http.Transport{Proxy: nil, MaxIdleConnsPerHost: 6, IdleConnTimeout: 30 * time.Second},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}
func (c *Engine) request(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.URL+path, body)
	if err != nil {
		return err
	}
	req.Header.Set("X-API-Key", c.key)
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("本机 Syncthing API 暂不可用：%w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("Syncthing %s 返回 %d，请查 state/transport.log", req.URL.Path, resp.StatusCode)
	}
	if out == nil {
		_, err = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<20))
		return err
	}
	return json.NewDecoder(io.LimitReader(resp.Body, 16<<20)).Decode(out)
}
func (c *Engine) get(ctx context.Context, path string, out any) error {
	return c.request(ctx, http.MethodGet, path, nil, out)
}

func mergeDefaults[T any](defaults map[string]any, kind string, rows []T) ([]map[string]any, error) {
	sample, ok := defaults[kind].(map[string]any)
	if !ok {
		return nil, fmt.Errorf("Syncthing 缺少 %s 默认配置", kind)
	}
	data, err := json.Marshal(rows)
	if err != nil {
		return nil, err
	}
	var values []map[string]any
	if err = json.Unmarshal(data, &values); err != nil {
		return nil, err
	}
	for i, fields := range values {
		row := maps.Clone(sample)
		maps.Copy(row, fields)
		values[i] = row
	}
	return values, nil
}

type Connection struct {
	Connected bool   `json:"connected"`
	Type      string `json:"type"`
}
type System struct {
	MyID      string `json:"myID"`
	Listeners map[string]struct {
		WAN   []string `json:"wanAddresses"`
		Error string   `json:"error"`
	} `json:"connectionServiceStatus"`
	Discovery map[string]struct {
		Error string `json:"error"`
	} `json:"discoveryStatus"`
}

func (c *Engine) Status(ctx context.Context) (System, error) {
	var status System
	err := c.get(ctx, "/rest/system/status", &status)
	return status, err
}
func (c *Engine) Connections(ctx context.Context) (map[string]Connection, error) {
	var data struct {
		Connections map[string]Connection `json:"connections"`
	}
	err := c.get(ctx, "/rest/system/connections", &data)
	return data.Connections, err
}

type Progress struct {
	Completion  float64 `json:"completion"`
	NeedBytes   int64   `json:"needBytes"`
	NeedItems   int     `json:"needItems"`
	GlobalBytes int64   `json:"globalBytes"`
	RemoteState string  `json:"remoteState"`
}

func (c *Engine) Completion(ctx context.Context, l profile.Link, role profile.Role) (Progress, error) {
	var v Progress
	query := url.Values{"folder": {l.Folder("data")}}
	if role == profile.Client {
		query.Set("device", l.ID)
	}
	err := c.get(ctx, "/rest/db/completion?"+query.Encode(), &v)
	return v, err
}

type FolderStatus struct {
	State      string `json:"state"`
	Errors     int    `json:"errors"`
	PullErrors int    `json:"pullErrors"`
	Invalid    string `json:"invalid"`
}

func (c *Engine) FolderStatus(ctx context.Context, folder string) (FolderStatus, error) {
	var v FolderStatus
	err := c.get(ctx, "/rest/db/status?folder="+url.QueryEscape(folder), &v)
	return v, err
}
func (c *Engine) Rescan(ctx context.Context, folder string) error {
	return c.request(ctx, http.MethodPost, "/rest/db/scan?folder="+url.QueryEscape(folder), nil, nil)
}

type stEvent struct {
	ID   int64           `json:"id"`
	Type string          `json:"type"`
	Data json.RawMessage `json:"data"`
}

// Watch coalesces Syncthing's local index notifications. A periodic pass
// recovers missed events or overflows without building another network watcher.
func (c *Engine) Watch(ctx context.Context, wake func(string)) {
	var last int64
	for ctx.Err() == nil {
		var events []stEvent
		path := fmt.Sprintf("/rest/events?since=%d&timeout=3&limit=512", last)
		if err := c.get(ctx, path, &events); err != nil {
			if errors.Is(err, context.Canceled) {
				return
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(2 * time.Second):
			}
			continue
		}
		dirty := map[string]bool{}
		for _, event := range events {
			if last > 0 && event.ID > last+1 {
				dirty[""] = true
			}
			last = event.ID
			switch event.Type {
			case "LocalIndexUpdated", "FolderSummary", "ItemFinished", "StateChanged":
				var d struct {
					Folder string `json:"folder"`
					To     string `json:"to"`
				}
				if json.Unmarshal(event.Data, &d) == nil && strings.HasPrefix(d.Folder, "sfa3-") &&
					(event.Type != "StateChanged" || d.To == "idle") {
					dirty[d.Folder] = true
				}
			}
		}
		for folder := range dirty {
			wake(folder)
		}
	}
}

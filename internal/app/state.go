// Package app provides one local owner for the dashboard, CLI, child process
// and per-device archive workers. Browser and CLI share the same actions.
package app

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"time"

	"syncthing-file-archiver/internal/profile"
	"syncthing-file-archiver/internal/transfer"
	"syncthing-file-archiver/internal/transport"
	"syncthing-file-archiver/internal/upstream"
)

type Activity struct {
	transfer.Event
	Device string `json:"device"`
}
type DeviceState struct {
	profile.Device
	sampledAt    time.Time           // local sampling cadence, not part of the API
	Path         string              `json:"path"`
	Connected    bool                `json:"connected"`
	Connection   string              `json:"connection"`
	Progress     *transport.Progress `json:"progress,omitempty"`
	Pending      int                 `json:"pending"`
	State        string              `json:"state"`
	Error        string              `json:"error,omitempty"`
	Last         *Activity           `json:"last,omitempty"`
	LastSuccess  *Activity           `json:"lastSuccess,omitempty"`
	OfflineSince time.Time           `json:"offlineSince,omitzero"`
	PendingSince time.Time           `json:"pendingSince,omitzero"`
}
type Snapshot struct {
	PID            int             `json:"pid"`
	Version        string          `json:"version"`
	Runtime        string          `json:"runtime"`
	Platform       string          `json:"platform"`
	StartedAt      time.Time       `json:"startedAt"`
	DiskWarning    string          `json:"diskWarning,omitempty"`
	Syncthing      string          `json:"syncthing"`
	Role           profile.Role    `json:"role"`
	ID             string          `json:"id"`
	Mode           string          `json:"mode"`
	Address        string          `json:"address"`
	Invite         string          `json:"invite"`
	Path           string          `json:"path"`
	Engine         string          `json:"engine"`
	Error          string          `json:"error,omitempty"`
	Relay          bool            `json:"relay"`
	CleanupBlocked bool            `json:"cleanupBlocked,omitempty"`
	Cleanup        bool            `json:"cleanup"`
	HasReceipt     bool            `json:"hasReceipt"`
	Free           uint64          `json:"free"`
	Total          uint64          `json:"total"`
	Devices        []DeviceState   `json:"devices"`
	Probes         []ProbeProgress `json:"probes,omitempty"`
	Activity       []Activity      `json:"activity"`
}

func (a *App) Snapshot() Snapshot {
	a.mu.RLock()
	defer a.mu.RUnlock()
	v := a.view
	v.PID = os.Getpid()
	v.Devices = append([]DeviceState{}, v.Devices...)
	v.Activity = append([]Activity{}, v.Activity...)
	v.Probes = append([]ProbeProgress(nil), v.Probes...)
	return v
}
func (a *App) refresh(p profile.Profile) {
	a.mu.Lock()
	defer a.mu.Unlock()
	v := &a.view
	v.Version = Version
	v.Syncthing = upstream.Locked.Version
	v.ID = p.Self
	v.Role = p.Role
	v.Mode = p.Mode
	v.Address = p.Address
	v.Invite = p.Invitation()
	v.Cleanup = p.Epoch != ""
	v.CleanupBlocked = false
	v.Path = folderFor(p)
	prev := map[string]DeviceState{}
	for _, d := range v.Devices {
		prev[d.ID] = d
	}
	v.Devices = []DeviceState{}
	for _, l := range p.Links() {
		d := prev[l.ID]
		d.Device = l.Device
		d.Path = l.Path
		if d.Paused {
			d.Connected = false
			d.Progress = nil
			d.OfflineSince = time.Time{}
			d.Error = ""
			d.State = "paused"
		}
		if a.lastSuccess != nil {
			d.LastSuccess = a.lastSuccess[l.Name]
		}
		for j := range v.Activity {
			if v.Activity[j].Device == l.Name {
				last := v.Activity[j]
				d.Last = &last
				break
			}
		}
		v.Devices = append(v.Devices, d)
	}
}
func (a *App) phase(state, msg string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.view.Engine != state || a.view.Error != msg {
		if msg != "" {
			fmt.Println("提示", msg)
		}
	}
	a.view.Engine = state
	a.view.Error = msg
	if state != "ready" {
		a.view.Relay = false
		for i := range a.view.Devices {
			a.view.Devices[i].Connected = false
			a.view.Devices[i].Progress = nil
			a.view.Devices[i].observeConnection(time.Now())
		}
	}
}
func (a *App) pending(id string, n int) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for i, d := range a.view.Devices {
		if d.ID == id {
			peer := &a.view.Devices[i]
			if n == 0 {
				peer.PendingSince = time.Time{}
			} else if peer.PendingSince.IsZero() {
				peer.PendingSince = time.Now()
			}
			peer.Pending = n
		}
	}
}
func (a *App) event(d profile.Device, e transfer.Event) {
	item := Activity{e, d.Name}
	a.mu.Lock()
	defer a.mu.Unlock()
	if item.ID != "" {
		if item.Stage == "ACK" || item.Stage == "KEEP" {
			if _, seen := a.kept[item.ID]; seen {
				return
			}
		}
		for _, previous := range a.view.Activity {
			if previous.Stage == item.Stage && previous.ID == item.ID && previous.Device == d.Name {
				return
			}
		}
	}
	a.record(item)
	for i, entry := range a.view.Devices {
		if entry.ID == d.ID {
			a.view.Devices[i].Last = &item
			a.view.Devices[i].LastSuccess = a.lastSuccess[d.Name]
		}
	}
	data, _ := json.Marshal(item)
	if _, err := a.journal.Write(append(data, '\n')); err != nil {
		fmt.Println("日志写入失败", err)
	}
	fmt.Printf("%s %-9s [%s] %q %s\n", e.Time.Format("15:04:05"), e.Stage, d.Name, e.File, e.Detail)
}
func (a *App) record(item Activity) {
	for i := range a.view.Probes {
		a.view.Probes[i].observe(item.Event)
	}
	// Reopening a worker rechecks old receipts. Rebuild the recent retained
	// ID set from both logs, rather than just the visible dashboard rows.
	// This index affects presentation only. It never authorizes deletion.
	if item.Stage == "KEEP" && item.ID != "" {
		if a.kept == nil {
			a.kept = make(map[string]struct{})
		}
		if _, exists := a.kept[item.ID]; !exists {
			const limit = 32768
			if len(a.keptOrder) >= limit {
				delete(a.kept, a.keptOrder[0])
				a.keptOrder = a.keptOrder[1:]
			}
			a.kept[item.ID] = struct{}{}
			a.keptOrder = append(a.keptOrder, item.ID)
		}
	}
	if item.Stage == "ARCHIVED" || item.Stage == "ACK" {
		if a.lastSuccess == nil {
			a.lastSuccess = make(map[string]*Activity)
		}
		a.lastSuccess[item.Device] = &item
	}
	if item.Stage == "ACK" {
		a.view.HasReceipt = true
	}
	if len(a.view.Activity) < 32 {
		a.view.Activity = append(a.view.Activity, Activity{})
	}
	copy(a.view.Activity[1:], a.view.Activity)
	a.view.Activity[0] = item
}
func (a *App) history() {
	for _, file := range []string{"state/activity.log.1", "state/activity.log"} {
		a.readHistory(file)
	}
}
func (a *App) readHistory(path string) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		var e Activity
		if json.Unmarshal(scanner.Bytes(), &e) == nil && e.Stage != "" {
			a.record(e)
		}
	}
}
func printStatus(v Snapshot) {
	mode := v.Mode
	if mode == "" {
		mode = "待配对"
	}
	fmt.Printf("SFA %s · %s · %s\n设备 ID  %s\n目录  %s\n", v.Version, v.Role, mode, v.ID, v.Path)
	if v.Invite != "" {
		fmt.Println("发给客户端 ", v.Invite)
	}
	fmt.Println("本机状态 ", map[string]string{"setup": "等待设置", "starting": "启动中", "ready": "运行中", "error": "异常"}[v.Engine])
	if v.Role == profile.Client {
		if v.CleanupBlocked {
			fmt.Println("清理  本次已暂停，关闭设置尚未写入磁盘。重启前请重试 cleanup off")
		} else if v.Cleanup {
			fmt.Println("清理  已开启，仅本次开启后登记并收到有效回执的原件会被删除")
		} else {
			fmt.Println("清理  关闭，保留原件")
		}
	}
	fmt.Println("运行方式 ", map[string]string{"desktop": "用户后台", "systemd": "systemd 服务", "service": "Windows 系统服务", "foreground": "前台"}[v.Runtime])
	if !v.StartedAt.IsZero() {
		fmt.Println("本次启动 ", v.StartedAt.Local().Format(time.DateTime))
	}
	if v.DiskWarning != "" {
		fmt.Println("磁盘提醒 ", v.DiskWarning)
	}
	if v.Error != "" {
		fmt.Println("提示 ", v.Error)
	}
	if v.Relay {
		fmt.Println("本机已加入公共中继，以下为各设备的实际连接状态")
	}
	for _, d := range v.Devices {
		label := "等待连接"
		if d.Connected {
			label = "已连接 " + d.Connection
		}
		if d.Paused {
			label = "已暂停"
		}
		fmt.Printf("%s  %s  待确认 %d", d.Name, label, d.Pending)
		if d.Progress != nil && d.Connected {
			fmt.Printf("  同步 %.1f%%", d.Progress.Completion)
		}
		if d.LastSuccess != nil {
			fmt.Printf("  最近%s %s", map[bool]string{true: "归档", false: "回执"}[v.Role == profile.Server], d.LastSuccess.Time.Local().Format(time.DateTime))
		}
		if d.Error != "" {
			fmt.Printf("  %s", d.Error)
		} else if v.Mode == "relay" && v.Engine == "ready" && v.Error == "" && !d.Connected && !d.Paused {
			fmt.Printf("  %s", v.waitingHint(d, time.Now()))
		}
		fmt.Println()
	}
	if v.Total > 0 {
		fmt.Printf("磁盘可用 %.1f GiB\n", float64(v.Free)/(1<<30))
	}
	for _, e := range v.Activity[:min(4, len(v.Activity))] {
		fmt.Printf("%s %s [%s] %q", e.Time.Local().Format(time.DateTime), e.Stage, e.Device, e.File)
		if v.Role == profile.Client && e.Stage == "RETRY" && e.Detail != "" {
			fmt.Printf("  %q", e.Detail)
		}
		fmt.Println()
	}
}

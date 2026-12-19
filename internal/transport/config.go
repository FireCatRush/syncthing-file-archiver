package transport

import (
	"context"
	"encoding/xml"
	"fmt"
	"net/http"
	"syncthing-file-archiver/internal/profile"
)

// The bootstrap file prevents even a first-run default folder, public GUI,
// NAT mapping or unwanted global discovery. Subsequent device changes are
// applied through one official REST configuration transaction.
type stDevice struct {
	ID        string   `xml:"id,attr" json:"deviceID"`
	Name      string   `xml:"name,attr" json:"name"`
	Addresses []string `xml:"address" json:"addresses"`
	Paused    bool     `xml:"paused" json:"paused"`
}
type member struct {
	ID string `xml:"id,attr" json:"deviceID"`
}
type stFolder struct {
	ID          string   `xml:"id,attr" json:"id"`
	Type        string   `xml:"type,attr" json:"type"`
	Label       string   `xml:"label,attr" json:"label"`
	Path        string   `xml:"path,attr" json:"path"`
	Scan        int      `xml:"rescanIntervalS,attr" json:"rescanIntervalS"`
	Watch       bool     `xml:"fsWatcherEnabled,attr" json:"fsWatcherEnabled"`
	Delay       int      `xml:"fsWatcherDelayS,attr" json:"fsWatcherDelayS"`
	IgnorePerms bool     `xml:"ignorePerms,attr" json:"ignorePerms"`
	Hashers     int      `xml:"hashers" json:"hashers"`
	Copiers     int      `xml:"copiers" json:"copiers"`
	Devices     []member `xml:"device" json:"devices"`
}
type options struct {
	Listen            string `xml:"listenAddress"`
	Local             bool   `xml:"localAnnounceEnabled"`
	Global            bool   `xml:"globalAnnounceEnabled"`
	Relays            bool   `xml:"relaysEnabled"`
	NAT               bool   `xml:"natEnabled"`
	AnnounceLAN       bool   `xml:"announceLANAddresses"`
	Crash             bool   `xml:"crashReportingEnabled"`
	Upgrade           int    `xml:"autoUpgradeIntervalH"`
	Report            int    `xml:"urAccepted"`
	Browser           bool   `xml:"startBrowser"`
	Reconnect         int    `xml:"reconnectionIntervalS"`
	STUN              int    `xml:"stunKeepaliveStartS"`
	ConcurrentFolders int    `xml:"maxFolderConcurrency"`
	IncomingKiB       int    `xml:"maxConcurrentIncomingRequestKiB"`
}
type gui struct {
	Enabled  bool   `xml:"enabled,attr"`
	Address  string `xml:"address"`
	User     string `xml:"user"`
	Password string `xml:"password"`
	APIKey   string `xml:"apikey"`
}
type xmlConfig struct {
	XMLName xml.Name   `xml:"configuration"`
	Version int        `xml:"version,attr"`
	Folders []stFolder `xml:"folder"`
	Devices []stDevice `xml:"device"`
	GUI     gui        `xml:"gui"`
	Options options    `xml:"options"`
}

func topology(p profile.Profile) ([]stDevice, []stFolder) {
	devices := []stDevice{{p.Self, string(p.Role), []string{"dynamic"}, false}}
	folders := []stFolder{}
	for _, l := range p.Links() {
		peer := "dynamic"
		if p.Role == profile.Client && p.Mode == "direct" {
			peer = "tcp://" + p.Address
		}
		devices = append(devices, stDevice{l.ID, l.Name, []string{peer}, l.Paused})
		for _, kind := range []string{"data", "requests", "receipts"} {
			mode := "receiveonly"
			if (p.Role == profile.Client) != (kind == "receipts") {
				mode = "sendonly"
			}
			folders = append(folders, stFolder{ID: l.Folder(kind), Type: mode, Label: l.Name + " / " + kind, Path: l.FolderPath(kind),
				Scan: 120, Watch: true, Delay: 1, IgnorePerms: true,
				Hashers: 1, Copiers: 1, Devices: []member{{p.Self}, {l.ID}}})
		}
	}
	return devices, folders
}

func configuration(p profile.Profile, g gui) ([]byte, error) {
	devices, folders := topology(p)
	relay := p.Mode == "relay"
	opts := options{Global: relay, Relays: relay, Report: -1, Reconnect: 5, Listen: "tcp://127.0.0.1:0"}
	// Limit work in flight. These are per-engine request budgets, not
	// reservations or process memory limits. Leave two folders able to
	// progress concurrently so small receipt files can travel alongside data.
	opts.ConcurrentFolders, opts.IncomingKiB = 2, 32*1024
	if p.Role == profile.Server {
		opts.ConcurrentFolders, opts.IncomingKiB = 4, 64*1024
	}
	if relay {
		opts.Listen = "dynamic+https://relays.syncthing.net/endpoint"
	} else if p.Role == profile.Server {
		opts.Listen = "tcp://" + p.Address
	}
	c := xmlConfig{Version: 52, Folders: folders, Devices: devices, GUI: g, Options: opts}
	return xml.MarshalIndent(c, "", "    ")
}

// Apply reads Syncthing's own defaults so new rows receive the correct
// version-specific defaults. Unmanaged devices cannot join the archive.
func (c *Engine) Apply(ctx context.Context, p profile.Profile) error {
	var cfg map[string]any
	if err := c.get(ctx, "/rest/config", &cfg); err != nil {
		return err
	}
	defaults, ok := cfg["defaults"].(map[string]any)
	if !ok {
		return fmt.Errorf("Syncthing 配置缺少 defaults")
	}
	devices, folders := topology(p)
	ds, err := mergeDefaults(defaults, "device", devices)
	if err != nil {
		return err
	}
	fs, err := mergeDefaults(defaults, "folder", folders)
	if err != nil {
		return err
	}
	cfg["devices"], cfg["folders"] = ds, fs
	return c.request(ctx, http.MethodPut, "/rest/config", cfg, nil)
}

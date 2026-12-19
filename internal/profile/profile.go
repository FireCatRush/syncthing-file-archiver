// Package profile owns the user-facing settings, pairing format, and mapping
// of each device to its own three Syncthing folders.
package profile

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"

	"syncthing-file-archiver/internal/localfile"
)

type Role string

const (
	Server Role = "server"
	Client Role = "client"
)
const Config = "state/profile.json"

// Earlier readers ignore unknown fields. They must reject a bound archive
// instead of silently sending acknowledgements from their default Archive.
// The on-wire invitation and folder protocol remain SFA3.
const BoundArchiveVersion = 4

type Device struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Paused bool   `json:"paused,omitempty"`
}
type Profile struct {
	Version      int      `json:"version"`
	Role         Role     `json:"role"`
	Self         string   `json:"self"`
	Mode         string   `json:"mode"`
	Address      string   `json:"address,omitempty"`
	Source       string   `json:"source,omitempty"`
	Archive      string   `json:"archive,omitempty"`
	ArchiveBound bool     `json:"archiveBound,omitempty"`
	Devices      []Device `json:"devices"`
	Epoch        string   `json:"cleanupEpoch,omitempty"`
}
type Link struct {
	Device
	Key, Path, Dir, Payload string
}

func (l Link) Folder(kind string) string { return "sfa3-" + l.Key + "-" + kind }
func (l Link) FolderPath(kind string) string {
	if kind == "data" {
		return l.Payload
	}
	return filepath.Join(l.Dir, kind)
}

func (p Profile) Links() []Link {
	var out []Link
	for _, d := range p.Devices {
		server, client := p.Self, d.ID
		if p.Role == Client {
			server, client = client, server
		}
		hash := sha256.Sum256([]byte(server + "/" + client))
		key := hex.EncodeToString(hash[:16])
		dir, _ := filepath.Abs(filepath.Join("state", "channels", key))
		path, _ := filepath.Abs(filepath.Join(p.ArchiveRoot(), d.Name))
		payload := filepath.Join(dir, "incoming")
		if p.Role == Client {
			path = p.Source
			payload = path
		}
		out = append(out, Link{d, key, path, dir, payload})
	}
	return out
}

// The invitation carries only public routing details. The server still has
// to authorise a specific client ID before it can participate.
func (p Profile) Invitation() string {
	if p.Role != Server || p.Mode == "" {
		return ""
	}
	dest := "relay"
	if p.Mode == "direct" {
		dest = p.Address
	}
	return "SFA3/" + dest + "/" + p.Self
}
func ParseInvitation(inv string) (mode, addr, id string, err error) {
	parts := strings.Split(strings.TrimSpace(inv), "/")
	if len(parts) != 3 || parts[0] != "SFA3" {
		err = errors.New("请粘贴服务端复制的完整 SFA3 配对信息")
		return
	}
	if parts[1] == "relay" {
		mode = "relay"
	} else {
		mode = "direct"
		addr = parts[1]
		if !ValidAddress(addr) {
			err = errors.New("邀请中的内网地址无效")
			return
		}
	}
	id, err = NormalizeID(parts[2])
	return
}

// Validate the four base32 check characters from the Syncthing device ID
// format before persisting anything. Final authentication is done by Syncthing.
func NormalizeID(input string) (string, error) {
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567"
	var groups []string
	id := strings.ToUpper(strings.Join(strings.Fields(strings.ReplaceAll(input, "-", "")), ""))
	bad := errors.New("设备 ID 不完整或校验失败，请从对端重新复制完整 ID")
	if len(id) != 56 || id[54] != 'A' && id[54] != 'Q' {
		return "", bad
	}
	for i := 0; i < 56; i += 14 {
		sum := 0
		for j := 0; j < 13; j++ {
			k := strings.IndexByte(alphabet, id[i+j])
			if k < 0 {
				return "", bad
			}
			v := k * (1 + j%2)
			sum += v%32 + v/32
		}
		if alphabet[(32-sum%32)%32] != id[i+13] {
			return "", bad
		}
		groups = append(groups, id[i:i+7], id[i+7:i+14])
	}
	if id == strings.Repeat("A", 56) || id == strings.Repeat("7", 56) {
		return "", bad
	}
	return strings.Join(groups, "-"), nil
}

func ValidAddress(s string) bool {
	addr, err := netip.ParseAddrPort(s)
	if err != nil || addr.Port() == 0 || !addr.Addr().Is4() || addr.String() != s {
		return false
	}
	return addr.Addr().IsPrivate() || addr.Addr().IsLoopback()
}

var safeName = regexp.MustCompile(`^[\p{L}\p{N}_-]{1,40}$`)
var reserved = regexp.MustCompile(`(?i)^(CON|NUL|AUX|PRN|COM[0-9¹²³]|LPT[0-9¹²³])$`)
var epochFormat = regexp.MustCompile(`^[a-f0-9]{32}$`)

// Validate also checks live paths. A structurally valid saved profile may
// be loaded before its data disk is available so the dashboard can report
// the failure and retry without adopting a different directory.
func (p Profile) Validate() error {
	if err := p.validateStored(); err != nil {
		return err
	}
	if p.Role == Client {
		dir, err := SourceDir(p.Source)
		if err != nil {
			return err
		}
		if dir != p.Source {
			return errors.New("采集目录指向已改变，请先检查")
		}
	} else if p.Archive != "" {
		dir, err := ArchiveDir(p.Archive)
		if err != nil {
			return err
		}
		if dir != p.Archive {
			return errors.New("归档目录指向已改变，请先确认磁盘挂载")
		}
	}
	return nil
}
func (p Profile) validateStored() error {
	version := 3
	if p.Role == Server && p.ArchiveBound {
		version = BoundArchiveVersion
	}
	if p.Version != version || (p.Role != Client && p.Role != Server) {
		return errors.New("不支持的版本或角色")
	}
	if id, e := NormalizeID(p.Self); e != nil || id != p.Self {
		return errors.New("本机设备 ID 无效")
	}
	if !(p.Mode == "relay" && p.Address == "" || p.Mode == "direct" && ValidAddress(p.Address)) {
		return errors.New("请选公共中继，或填写有效的内网 IPv4 和端口")
	}
	if p.Role == Client {
		if len(p.Devices) != 1 || !filepath.IsAbs(p.Source) || p.Devices[0].Paused || p.Archive != "" || p.ArchiveBound {
			return errors.New("客户端必须配对一个服务端并选择发送目录")
		}
		if p.Epoch != "" && !epochFormat.MatchString(p.Epoch) {
			return errors.New("清理设置无效，已拒绝启动")
		}
	} else if p.Source != "" || p.Epoch != "" || p.Archive != "" && (!filepath.IsAbs(p.Archive) || !p.ArchiveBound) {
		return errors.New("服务端归档设置无效")
	}
	names := make(map[string]bool)
	ids := map[string]bool{p.Self: true}
	for _, d := range p.Devices {
		id, e := NormalizeID(d.ID)
		if e != nil || id != d.ID {
			return errors.New("请核对对端设备 ID")
		}
		if ids[id] {
			return errors.New("请勿添加本机或重复设备")
		}
		ids[id] = true
		if !safeName.MatchString(d.Name) || reserved.MatchString(d.Name) {
			return errors.New("名称请用 1 到 40 个汉字、字母、数字、下划线或连字符，避开系统保留名")
		}
		key := strings.ToUpper(d.Name)
		if names[key] {
			return errors.New("设备名称已使用，请换一个名称以隔离归档")
		}
		names[key] = true
	}
	return nil
}

func contains(parent, child string) bool {
	rel, err := filepath.Rel(parent, child)
	return err == nil && (rel == "." || filepath.IsLocal(rel))
}

// Empty input is the managed Drop. Custom sources must be dedicated,
// existing folders outside the installation.
func SourceDir(input string) (string, error) {
	base, err := installationRoot()
	if err != nil {
		return "", err
	}
	def := filepath.Join(base, "Drop")
	if input == "" {
		input = def
	}
	if !filepath.IsAbs(input) {
		return "", errors.New("自定义目录需要完整绝对路径")
	}
	if filepath.Clean(input) == def {
		st, e := os.Lstat(def)
		if errors.Is(e, os.ErrNotExist) {
			return def, nil
		}
		if e != nil || !st.IsDir() {
			return "", errors.New("Drop 已被替换或不是普通文件夹")
		}
		return def, nil
	}
	dir, err := filepath.EvalSymlinks(input)
	if err != nil {
		return "", errors.New("找不到采集目录，请检查路径与权限")
	}
	st, e := os.Stat(dir)
	home, _ := os.UserHomeDir()
	if e != nil || !st.IsDir() || contains(base, dir) || contains(dir, base) || filepath.Dir(dir) == dir ||
		strings.EqualFold(dir, home) || runtime.GOOS == "windows" && strings.HasPrefix(dir, `\\`) {
		return "", errors.New("请指定独立的本地成品目录，或留空使用 Drop")
	}
	return dir, nil
}
func Load(role Role, self string) (Profile, error) {
	p := Profile{Version: 3, Role: role, Self: self}
	stored, err := ReadConfigured(role)
	if errors.Is(err, os.ErrNotExist) {
		return p, nil
	}
	if err != nil {
		return p, err
	}
	if stored.Self != self {
		return p, errors.New("设备身份与此目录的配置不符，请恢复原配置和密钥")
	}
	return stored, nil
}

// ReadConfigured does not create or modify files. The live worker additionally
// authenticates the local device ID and validates all directories.
func ReadConfigured(role Role) (Profile, error) {
	var stored Profile
	data, err := os.ReadFile(Config)
	if err != nil {
		return stored, err
	}
	if err = json.Unmarshal(data, &stored); err != nil {
		return stored, fmt.Errorf("配置文件损坏：%w", err)
	}
	if stored.Role != role {
		return stored, errors.New("当前应用与目录的角色不符，请检查安装位置")
	}
	return stored, stored.validateStored()
}
func (p Profile) Save() error {
	if err := p.Validate(); err != nil {
		return err
	}
	return p.saveStored()
}

// SaveCleanupOff permits disabling cleanup even while the original volume
// is disconnected. No worker may start before the full checks pass.
func (p Profile) SaveCleanupOff() error {
	if p.Role != Client || p.Epoch != "" {
		return errors.New("只能关闭客户端清理")
	}
	if err := p.validateStored(); err != nil {
		return err
	}
	return p.saveStored()
}
func (p Profile) saveStored() error {
	b, e := json.MarshalIndent(p, "", "  ")
	if e != nil {
		return e
	}
	return localfile.Write(Config, b)
}

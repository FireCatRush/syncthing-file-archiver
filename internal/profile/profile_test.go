package profile

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const (
	serverID = "BBBBBBB-BBBBBBN-BBBBBBB-BBBBBBN-BBBBBBB-BBBBBBN-BBBBBBB-BBBBBAO"
	firstID  = "CCCCCCC-CCCCCC2-CCCCCCC-CCCCCC2-CCCCCCC-CCCCCC2-CCCCCCC-CCCCCA4"
	secondID = "DDDDDDD-DDDDDDH-DDDDDDD-DDDDDDH-DDDDDDD-DDDDDDH-DDDDDDD-DDDDDAK"
)

func TestPairing(t *testing.T) {
	for _, dest := range []string{"relay", "10.1.2.3:22000", "127.0.0.1:23456"} {
		mode, addr, id, e := ParseInvitation(" SFA3/" + dest + "/" + strings.ToLower(serverID) + "\n")
		if e != nil || id != serverID {
			t.Fatal(id, e)
		}
		p := Profile{Version: 3, Self: id, Role: Server, Mode: mode, Address: addr}
		if e = p.Validate(); e != nil || p.Invitation() != "SFA3/"+dest+"/"+id {
			t.Fatal(p, e)
		}
	}
	for _, addr := range []string{"relay/extra", "192.0.2.1:99", "example.com:22", "0.0.0.0:1", "127.0.0.1:0", "10.0.1.2:65536", "localhost:1", "admin@10.0.0.1:12", ""} {
		if _, _, _, e := ParseInvitation("SFA3/" + addr + "/" + serverID); e == nil {
			t.Error(addr)
		}
	}
	for _, id := range []string{"", strings.Repeat("A", 56), "A" + serverID[1:], serverID[:55], serverID[:len(serverID)-2] + "BN"} {
		if _, e := NormalizeID(id); e == nil {
			t.Error("invalid ID accepted", id)
		}
	}
}
func TestIsolatedDevices(t *testing.T) {
	t.Chdir(t.TempDir())
	src, e := SourceDir("")
	if e != nil {
		t.Fatal(e)
	}
	p := Profile{Version: 3, Self: serverID, Role: Server, Mode: "relay", Devices: []Device{{firstID, "站点-A", false}, {secondID, "站点-B", false}}}
	if e := p.Validate(); e != nil {
		t.Fatal(e)
	}
	x := p.Links()
	if x[0].Key == x[1].Key || x[0].Path == x[1].Path || contains(x[0].Dir, x[0].Path) {
		t.Fatal("shared channel or archive")
	}
	c := Profile{Version: 3, Self: firstID, Role: Client, Source: src, Mode: "relay", Devices: []Device{{serverID, "服务端", false}}}
	if e := c.Validate(); e != nil {
		t.Fatal(e)
	}
	if c.Links()[0].Folder("data") != x[0].Folder("data") || c.Links()[0].Payload != src {
		t.Fatal("mismatched channel")
	}
	for _, bad := range []Device{{firstID, "站点-B", false}, {serverID, "站点-C", false}, {secondID, "站点-a", false}, {secondID, "NUL", false}, {secondID, "..", false}, {secondID, "A/B", false}} {
		p.Devices[1] = bad
		if e := p.Validate(); e == nil {
			t.Errorf("bad device %+v", bad)
		}
	}
}

func TestDedicatedSourceAndPersistence(t *testing.T) {
	t.Chdir(t.TempDir())
	base, _ := filepath.Abs(".")
	if e := os.Mkdir("state", 0700); e != nil {
		t.Fatal(e)
	}
	for _, dir := range []string{"relative", base, filepath.Dir(base), filepath.Join(base, "state"), filepath.Join(base, "unknown")} {
		if _, err := SourceDir(dir); err == nil {
			t.Errorf("unsafe folder: %q", dir)
		}
	}
	src, e := SourceDir(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	p := Profile{Version: 3, Self: firstID, Role: Client, Source: src, Mode: "relay", Devices: []Device{{serverID, "服务端", false}}}
	if e := p.Save(); e != nil {
		t.Fatal(e)
	}
	q, e := Load(Client, firstID)
	if e != nil || q.Source != p.Source || q.Epoch != "" {
		t.Fatal(e, q)
	}
	if _, e := Load(Server, firstID); e == nil {
		t.Fatal("wrong role accepted")
	}
	if _, e := Load(Client, secondID); e == nil {
		t.Fatal("replacement identity accepted")
	}
}

package winresource

import (
	"bytes"
	"debug/pe"
	"testing"
)

func TestBuild(t *testing.T) {
	for _, bad := range []string{"", "1.2", "-1.0.0", "1.2.3+dev", "1.2.3-rc.", "1.2.3-rc.65536", "1.2.99999"} {
		if _, err := Build(bad); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
	const version = "3.0.0-rc.3"
	a, err := Build(version)
	if err != nil {
		t.Fatal(err)
	}
	b, err := Build("v" + version)
	if err != nil || !bytes.Equal(a, b) {
		t.Fatal("non-reproducible resource", err)
	}
	f, err := pe.NewFile(bytes.NewReader(a))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	s := f.Section(".rsrc")
	if f.Machine != pe.IMAGE_FILE_MACHINE_AMD64 || len(f.Sections) != 1 || s == nil || s.Characteristics&(pe.IMAGE_SCN_MEM_EXECUTE|pe.IMAGE_SCN_MEM_WRITE) != 0 || len(s.Relocs) != 11 || f.TimeDateStamp != 0 {
		t.Fatal("incorrect resource-only COFF layout")
	}
	data, err := s.Data()
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range s.Relocs {
		if r.Type != 3 || r.SymbolTableIndex != 0 {
			t.Fatal("unexpected target", r)
		}
		p := r.VirtualAddress
		offset, n := le.Uint32(data[p:]), le.Uint32(data[p+4:])
		if offset%4 != 0 || offset+n > uint32(len(data)) || n == 0 {
			t.Fatal("invalid resource bounds", offset, n)
		}
	}
	if !bytes.Contains(data, utf("Syncthing File Archiver")) || !bytes.Contains(data, utf(version)) {
		t.Fatal("missing metadata")
	}
	for _, tc := range []struct {
		v         string
		lo, flags uint32
	}{{"3.2.4", 0x40000, 0}, {"3.2.4-rc.5", 0x40005, 2}} {
		info, err := versionInfo(tc.v)
		if err != nil {
			t.Fatal(err)
		}
		start := bytes.Index(info, []byte{0xbd, 0x04, 0xef, 0xfe})
		if start < 0 || le.Uint32(info[start+8:]) != 0x30002 || le.Uint32(info[start+12:]) != tc.lo || le.Uint32(info[start+28:]) != tc.flags {
			t.Fatal("invalid version", tc.v)
		}
	}
}

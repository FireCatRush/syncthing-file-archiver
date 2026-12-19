package app

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestWindowsInstallationAliases(t *testing.T) {
	path := makeDir(t, filepath.Join(t.TempDir(), "Portable Archive Test"))
	t.Chdir(path)
	p := serverProfile("")
	if err := prepare(p, true); err != nil {
		t.Fatal(err)
	}
	if err := p.Save(); err != nil {
		t.Fatal(err)
	}
	pn, err := syscall.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	var buf [32768]uint16
	n, err := syscall.GetShortPathName(pn, &buf[0], uint32(len(buf)))
	if err != nil || n >= uint32(len(buf)) {
		t.Fatalf("short path: %v", err)
	}
	for _, alias := range []string{strings.ToUpper(path), syscall.UTF16ToString(buf[:n])} {
		if _, err := os.Stat(alias); err != nil {
			t.Log("case sensitive directory")
			continue
		}
		p.Archive = filepath.Join(alias, "Archive")
		if err := checkSeparation(p, false); err != nil {
			t.Errorf("self mistaken for another installation: %v", err)
		}
	}
}

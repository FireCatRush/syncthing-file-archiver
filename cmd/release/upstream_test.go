package main

import (
	"os"
	"syncthing-file-archiver/internal/upstream"
	"testing"
)

func TestOfficial(t *testing.T) {
	if _, e := os.Stat("../../build/upstream"); e != nil {
		t.Skip("download the verified upstream cache first")
	}
	for platform, asset := range upstream.Locked.Platforms {
		t.Run(platform, func(t *testing.T) {
			if _, err := os.Stat("../../build/upstream/" + asset.Filename); os.IsNotExist(err) {
				t.Skip("asset not in this checkout")
			}
			files, e := official("../../build/upstream", true, platform)
			if e != nil || len(files) != 5 {
				t.Fatal(e, len(files))
			}
		})
	}
}
func TestRejectBadCache(t *testing.T) {
	dir := t.TempDir()
	platform := "linux-arm64"
	path := dir + "/" + upstream.Locked.Platforms[platform].Filename
	if e := os.WriteFile(path, []byte("bad"), 0600); e != nil {
		t.Fatal(e)
	}
	if _, e := official(dir, true, platform); e == nil {
		t.Error("corrupt download trusted")
	}
}

// The root releases directory contains binaries. The documentation with the
// same directory name is intentionally part of a checkout and source package.
func TestSourceInventory(t *testing.T) {
	for _, path := range []string{
		"docs/releases/" + tag + ".md", ".github/workflows/release.yml",
		"internal/bundle/archive.go", "docs/legacy/v2/config.example.json",
		"scripts/ux/package-lock.json", "scripts/measure-linux.sh", "docs/images/client.png",
	} {
		if sensitive.MatchString(path) {
			t.Error("unexpected exclusion", path)
		}
	}
	for _, path := range []string{
		"releases/v1/secret", "test/state/a", "ops/Archive/result", "backup/session.json",
		"test/transport.log.1", "ops/key.pem", "bin/app.exe", "client/.stignore",
		"data/.sfa-archive", "data/.sfa-hold-abcdef", "state/syncthing/config.xml",
		".env", ".env.local", "sample/.env.deployment", "credentials/PRIVATE.P12",
		"client/.sfa-hold-abc/record", "old/.monitorpilot-hold-a/photo.png",
		"test/.stversions/example.txt", "data/.writing-abcd", "output/data.part",
		"dist/manifest.json", "scripts/ux/node_modules/test/source.js", "data/config.json",
		"unpacked/credentials.pfx", "private.tar.gz", "snapshot.tgz",
	} {
		if !sensitive.MatchString(path) {
			t.Error("sensitive source not rejected", path)
		}
	}
}

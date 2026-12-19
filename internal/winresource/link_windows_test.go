package winresource

import (
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"unsafe"
)

// Link a throwaway, no-op program offline. Ask Windows to read its version
// metadata and rasterize the icon, without executing it or showing a window.
func TestNativeResources(t *testing.T) {
	raw, err := Build("3.0.0-rc.3")
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	for name, data := range map[string][]byte{
		"go.mod":                 []byte("module example.invalid/sfa-resource-test\n\ngo 1.27\n"),
		"main.go":                []byte("package main\nfunc main(){}\n"),
		"app_windows_amd64.syso": raw,
	} {
		if err := os.WriteFile(filepath.Join(root, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	cmd := exec.Command("go", "build", "-trimpath", "-buildvcs=false", "-ldflags", "-s -w -H=windowsgui", "-o", "sample.exe", ".")
	cmd.Dir = root
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0", "GOWORK=off", "GOPROXY=off", "GOFLAGS=", "GOENV=off", "GOTOOLCHAIN=local")
	if b, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("%v %s", err, b)
	}
	name, err := syscall.UTF16PtrFromString(filepath.Join(root, "sample.exe"))
	if err != nil {
		t.Fatal(err)
	}
	system := filepath.Join(os.Getenv("SystemRoot"), "System32")
	versionDLL := syscall.NewLazyDLL(filepath.Join(system, "version.dll"))
	var unused uint32
	n, _, e := versionDLL.NewProc("GetFileVersionInfoSizeW").Call(uintptr(unsafe.Pointer(name)), uintptr(unsafe.Pointer(&unused)))
	if n == 0 {
		t.Fatal("version size", e)
	}
	data := make([]byte, n)
	ok, _, e := versionDLL.NewProc("GetFileVersionInfoW").Call(uintptr(unsafe.Pointer(name)), 0, n, uintptr(unsafe.Pointer(&data[0])))
	if ok == 0 {
		t.Fatal("version data", e)
	}
	for field, want := range map[string]string{"FileVersion": "3.0.0-rc.3", "FileDescription": "SFA 文件回传与归档", "ProductName": "Syncthing File Archiver"} {
		key, _ := syscall.UTF16PtrFromString(`\StringFileInfo\080404B0\` + field)
		var p *uint16
		var size uint32
		ok, _, e := versionDLL.NewProc("VerQueryValueW").Call(uintptr(unsafe.Pointer(&data[0])), uintptr(unsafe.Pointer(key)), uintptr(unsafe.Pointer(&p)), uintptr(unsafe.Pointer(&size)))
		if ok == 0 || p == nil || syscall.UTF16ToString(unsafe.Slice(p, size)) != want {
			t.Fatal("bad metadata", field, e)
		}
	}
	var large, small uintptr
	shell := syscall.NewLazyDLL(filepath.Join(system, "shell32.dll"))
	count, _, e := shell.NewProc("ExtractIconExW").Call(uintptr(unsafe.Pointer(name)), 0, uintptr(unsafe.Pointer(&large)), uintptr(unsafe.Pointer(&small)), 1)
	destroy := syscall.NewLazyDLL(filepath.Join(system, "user32.dll")).NewProc("DestroyIcon")
	if large != 0 {
		defer destroy.Call(large)
	}
	if small != 0 {
		defer destroy.Call(small)
	}
	if count == 0 || small == 0 || large == 0 {
		t.Fatal("missing icon", e)
	}
}

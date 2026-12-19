package integration

import (
	"bytes"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"syncthing-file-archiver/internal/app"
)

// Explicit local lab on Linux x64. Only fill a tiny RAM volume inside a
// private mount namespace, never the host or a caller-supplied directory.
func TestFullArchiveRecovery(t *testing.T) {
	if os.Getenv("SFA_TEST_LIMITED_DISK") != "1" || os.Getenv("SFA_ARM_TOOLS") != "" {
		t.Skip("opt in with SFA_TEST_LIMITED_DISK=1 on Linux x64 with user namespaces")
	}
	if os.Geteuid() == 0 {
		t.Fatal("run the isolated test as an ordinary user")
	}
	ns, err := os.Readlink("/proc/self/ns/mnt")
	if err != nil {
		t.Fatal(err)
	}
	if parent := os.Getenv("SFA_PARENT_MOUNT_NS"); parent == "" {
		exe, err := os.Executable()
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("unshare", "--user", "--map-current-user", "--keep-caps", "--mount", "--propagation", "private", "--", exe, "-test.v", "-test.run=^TestFullArchiveRecovery$", "-test.timeout=4m")
		cmd.Env = append(os.Environ(), "SFA_PARENT_MOUNT_NS="+ns)
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		if err = cmd.Run(); err != nil {
			t.Fatal("isolated volume test failed", err)
		}
		return
	} else if parent == ns {
		t.Fatal("not in an isolated mount namespace")
	}
	const limit = 16 << 20
	disk := t.TempDir()
	if err := syscall.Mount("tmpfs", disk, "tmpfs", syscall.MS_NODEV|syscall.MS_NOEXEC|syscall.MS_NOSUID, "size=16m,mode=0700"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := syscall.Unmount(disk, 0); err != nil {
			t.Error(err)
		}
	})
	var fs syscall.Statfs_t
	if err := syscall.Statfs(disk, &fs); err != nil || fs.Type != 0x01021994 || fs.Blocks*uint64(fs.Bsize) != limit {
		t.Fatal("refusing to fill an unverified volume")
	}
	archive := filepath.Join(disk, "archive")
	if err = os.Mkdir(archive, 0700); err != nil {
		t.Fatal(err)
	}
	files := nativeFiles(t, "client")
	s, c := install(t, "server", files), install(t, "client", files)
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	listener.Close()
	server := s.start("--mode", "direct", "--address", address, "--archive", archive)
	client := c.start("--invite", server.Invite)
	s.cli("add", client.ID, "bounded-disk")
	if value := c.cli("probe", "--wait"); !strings.Contains(value, "ACK → KEEP") {
		t.Fatal("baseline probe failed")
	}
	c.cli("cleanup", "on", "--confirm", "DELETE")

	pressure := filepath.Join(disk, "pressure")
	f, err := os.OpenFile(pressure, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.Write(make([]byte, limit))
	closeErr := f.Close()
	if !errors.Is(err, syscall.ENOSPC) || closeErr != nil || syscall.Statfs(disk, &fs) != nil || fs.Bavail != 0 {
		t.Fatal("RAM volume did not reach the expected limit", err, closeErr)
	}
	const name = "full-volume.txt"
	payload := bytes.Repeat([]byte("temporary sample\n"), 4096)
	source := filepath.Join(client.Path, name)
	dst := filepath.Join(archive, "bounded-disk", name)
	write(t, source, payload, 0600)
	s.until("real ENOSPC and paused receipt", func(v app.Snapshot) bool {
		return v.Free == 0 && v.DiskWarning != "" && contains(v, "RETRY", name)
	})
	// Stay at zero bytes free across several worker retries and a restart.
	s.stop()
	s.start()
	s.until("disk warning after restart", func(v app.Snapshot) bool { return v.Free == 0 && v.Total > 0 && v.DiskWarning != "" })
	for range 10 {
		v, ok := c.status()
		if !ok || !v.Cleanup || contains(v, "ACK", name) || exists(dst) || !bytes.Equal(payload, read(t, source)) {
			t.Fatal("acknowledged or removed an unarchived file")
		}
		time.Sleep(time.Second)
	}
	t.Log("No ACK or deletion at zero free bytes, including receiver restart")
	if err := os.Remove(pressure); err != nil {
		t.Fatal(err)
	}
	c.until("recovery without manual reconnect", func(v app.Snapshot) bool {
		return contains(v, "ACK", name) && contains(v, "DELETED", name) && !exists(source)
	})
	if !bytes.Equal(payload, read(t, dst)) {
		t.Fatal("archive content mismatch")
	}
	t.Log("Recovery issued matching ACK and cleaned only the confirmed sample")
}

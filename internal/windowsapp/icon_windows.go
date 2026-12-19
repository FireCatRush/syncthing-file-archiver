package windowsapp

import (
	"syscall"
	"unsafe"

	"syncthing-file-archiver/internal/winresource"
)

// NOTIFYICONDATAW; Windows x64. Size and offsets are asserted in tests.
type notification struct {
	Size               uint32
	Window             uintptr
	ID, Flags, Message uint32
	Icon               uintptr
	Tip                [128]uint16
	State, StateMask   uint32
	Info               [256]uint16
	Version            uint32
	Title              [64]uint16
	InfoFlags          uint32
	GUID               [16]byte
	BalloonIcon        uintptr
}

var shellNotify = shell.NewProc("Shell_NotifyIconW")

func notifyIcon(operation uintptr, v *notification) bool {
	ok, _, _ := shellNotify.Call(operation, uintptr(unsafe.Pointer(v)))
	return ok != 0
}

func (t *tray) notification() notification {
	v := notification{Window: t.window, ID: 1, Flags: 0x87, Message: wmTray, Icon: t.icons[t.info.tone]}
	v.Size = uint32(unsafe.Sizeof(v))
	copy(v.Tip[:127], syscall.StringToUTF16(caption(t.role)+"\n"+t.info.message))
	return v
}
func (t *tray) update() {
	v := t.notification()
	if t.installed {
		if t.notify(1, &v) { // NIM_MODIFY
			return
		}
		t.installed = false
	}
	if t.notify(0, &v) { // NIM_ADD
		v.Version = 4
		t.notify(4, &v) // NIM_SETVERSION
		t.installed = true
	}
}
func (t *tray) remove() {
	if !t.installed {
		return
	}
	v := t.notification()
	t.notify(2, &v) // NIM_DELETE
	t.installed = false
}

// Draw the inbox mark used on the management page. The tooltip conveys
// status in text as well as color. Keep an AND mask for older shells.
func newIcon(tone int) (uintptr, error) {
	colors := [4]uint32{0x62706f, 0x086651, 0x996009, 0xaf382a}
	b := winresource.NotificationIcon(colors[tone])
	h, _, e := user.NewProc("CreateIconFromResourceEx").Call(uintptr(unsafe.Pointer(&b[0])), uintptr(len(b)), 1, 0x30000, 32, 32, 0)
	if h == 0 {
		return 0, e
	}
	return h, nil
}

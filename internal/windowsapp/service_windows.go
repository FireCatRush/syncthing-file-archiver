package windowsapp

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"syncthing-file-archiver/internal/app"
	"syncthing-file-archiver/internal/profile"
	"syncthing-file-archiver/internal/transport"
	"syncthing-file-archiver/internal/upstream"
)

const (
	managerConnect = 1
	managerCreate  = 2
	queryConfig    = 1
	changeConfig   = 2
	queryStatus    = 4
	startService   = 16
	stopService    = 32
	deleteService  = 0x10000
	notInstalled   = syscall.Errno(1060)
)

type scHandle uintptr

func (h scHandle) close() { advapi.NewProc("CloseServiceHandle").Call(uintptr(h)) }

func manager(access uintptr) (scHandle, error) {
	h, _, err := advapi.NewProc("OpenSCManagerW").Call(0, 0, access)
	if h == 0 {
		return 0, err
	}
	return scHandle(h), nil
}
func (i installation) service(access uintptr) (scHandle, error) {
	m, err := manager(managerConnect)
	if err != nil {
		return 0, err
	}
	defer m.close()
	h, _, err := advapi.NewProc("OpenServiceW").Call(uintptr(m), uintptr(unsafe.Pointer(wide(i.name))), access)
	if h == 0 {
		return 0, err
	}
	return scHandle(h), nil
}
func (i installation) registered() (bool, error) {
	h, err := i.service(queryStatus)
	if errors.Is(err, notInstalled) {
		return false, nil
	}
	if err != nil {
		return false, fmt.Errorf("无法查询 Windows 服务状态：%w", err)
	}
	h.close()
	return true, nil
}
func (h scHandle) status() (serviceStatus, error) {
	var s serviceStatus
	ok, _, e := advapi.NewProc("QueryServiceStatus").Call(uintptr(h), uintptr(unsafe.Pointer(&s)))
	if ok == 0 {
		return s, e
	}
	return s, nil
}

func (i installation) account() string { return `NT SERVICE\` + i.name }
func (i installation) command() string { return `"` + i.exe + `" --service` }

type serviceConfig struct {
	Type, Start, Error             uint32
	Binary, Group                  *uint16
	Tag                            uint32
	Dependencies, Account, Display *uint16
}

// QueryServiceConfigW stores strings and the header together in one buffer,
// documented as at most 8 KiB. Don't walk past the backing allocation.
func configString(buf []uint64, p *uint16) string {
	if p == nil || len(buf) == 0 {
		return ""
	}
	off := uintptr(unsafe.Pointer(p)) - uintptr(unsafe.Pointer(&buf[0]))
	n := uintptr(len(buf)) * 8
	if off >= n || off%2 != 0 {
		return ""
	}
	return syscall.UTF16ToString(unsafe.Slice(p, (n-off)/2))
}

func (i installation) owns(h scHandle) error {
	var buf [1024]uint64
	var n uint32
	ok, _, e := advapi.NewProc("QueryServiceConfigW").Call(uintptr(h), uintptr(unsafe.Pointer(&buf[0])), unsafe.Sizeof(buf), uintptr(unsafe.Pointer(&n)))
	if ok == 0 {
		return e
	}
	c := (*serviceConfig)(unsafe.Pointer(&buf[0]))
	if c.Type != ownProcess || !strings.EqualFold(configString(buf[:], c.Binary), i.command()) ||
		!strings.EqualFold(configString(buf[:], c.Account), i.account()) {
		return errors.New("同名 Windows 服务的程序或账号与本目录不匹配，已拒绝操作")
	}
	runtime.KeepAlive(&buf)
	return nil
}

func (h scHandle) remove() error {
	ok, _, e := advapi.NewProc("DeleteService").Call(uintptr(h))
	if ok == 0 {
		return e
	}
	return nil
}

type recoveryAction struct{ Kind, Delay uint32 }
type recovery struct {
	Reset           uint32
	Reboot, Command *uint16
	Count           uint32
	Actions         *recoveryAction
}

func (h scHandle) configure() error {
	// Require only traversal rights. In particular a virtual service account
	// must not retain the default service impersonation privilege.
	priv := append(syscall.StringToUTF16("SeChangeNotifyPrivilege"), 0)
	privileges := &priv[0]
	text := wide("管理本目录的 Syncthing 文件归档、传输和回执。停止后保留未确认文件。")
	actions := [...]recoveryAction{{1, 5000}, {1, 15000}, {1, 60000}, {0, 0}}
	recovery := recovery{Reset: 600, Count: uint32(len(actions)), Actions: &actions[0]}
	yes := uint32(1)
	for _, c := range []struct {
		id    uintptr
		value unsafe.Pointer
	}{
		{6, unsafe.Pointer(&privileges)}, // SERVICE_CONFIG_REQUIRED_PRIVILEGES_INFO
		{1, unsafe.Pointer(&text)},       // SERVICE_CONFIG_DESCRIPTION
		{2, unsafe.Pointer(&recovery)},   // SERVICE_CONFIG_FAILURE_ACTIONS
		{4, unsafe.Pointer(&yes)},        // also recover explicit error exits
	} {
		ok, _, e := advapi.NewProc("ChangeServiceConfig2W").Call(uintptr(h), c.id, uintptr(c.value))
		if ok == 0 {
			return fmt.Errorf("配置 Windows 服务选项 %d 失败：%w", c.id, e)
		}
	}
	return nil
}

// Install disabled, then enable delayed automatic startup only after the
// account has been restricted and every package ACL has been validated.
func (h scHandle) autoStart() error {
	const unchanged = 0xffffffff
	ok, _, err := advapi.NewProc("ChangeServiceConfigW").Call(uintptr(h), unchanged, 2, unchanged, 0, 0, 0, 0, 0, 0, 0)
	if ok == 0 {
		return err
	}
	delay := uint32(1)
	ok, _, err = advapi.NewProc("ChangeServiceConfig2W").Call(uintptr(h), 3, uintptr(unsafe.Pointer(&delay)))
	if ok == 0 {
		return err
	}
	return nil
}

func (i installation) install() (result error) {
	m, err := manager(managerConnect | managerCreate)
	if err != nil {
		return err
	}
	defer m.close()
	saved, err := profile.ReadConfigured(i.role)
	if err != nil {
		return fmt.Errorf("请先完成目录配置和配对：%w", err)
	}
	if err = saved.Validate(); err != nil {
		return err
	}
	if enabled, e := i.loginEnabled(); e != nil {
		return e
	} else if enabled {
		return errors.New("请先在托盘取消「登录 Windows 后启动」，再切换至系统服务")
	}
	if _, err = upstream.Verify(); err != nil {
		return err
	}
	for _, name := range []string{"cert.pem", "key.pem"} {
		if st, e := os.Lstat(filepath.Join("state", "syncthing", name)); e != nil || !st.Mode().IsRegular() {
			return errors.New("设备身份缺失，请先核对本目录的配置和配对")
		}
	}
	if err = i.checkInstall(); err != nil {
		return err
	}
	lock, err := transport.Acquire()
	if err != nil {
		return fmt.Errorf("安装前请先停止本目录的后台程序：%w", err)
	}
	defer lock.Close()
	const rights = queryStatus | changeConfig | startService | deleteService
	display := caption(i.role) + " (" + i.name + ")"
	h, _, err := advapi.NewProc("CreateServiceW").Call(uintptr(m), uintptr(unsafe.Pointer(wide(i.name))), uintptr(unsafe.Pointer(wide(display))), rights,
		ownProcess, 4, 1, uintptr(unsafe.Pointer(wide(i.command()))), 0, 0, 0, uintptr(unsafe.Pointer(wide(i.account()))), 0)
	if h == 0 {
		return err
	}
	svc := scHandle(h)
	defer svc.close()
	defer func() {
		if result != nil {
			result = errors.Join(result, svc.remove())
		}
	}()
	if err = svc.configure(); err != nil {
		return err
	}
	// An exclusively opened active.lock cannot inherit a new directory
	// ACL. The service registration now excludes user-mode launches.
	if err = lock.Close(); err != nil {
		return err
	}
	if err = i.permissions(true, svc.autoStart); err != nil {
		return err
	}
	fmt.Printf("已注册延迟自动启动服务 %s，尚未启动。\n", i.name)
	fmt.Printf("服务账号 %s。若使用自定义数据目录，请先单独授予此账号所需权限。\n", i.account())
	fmt.Printf("运行 .\\%s.exe service start 启动，随后双击 SFA.exe 打开面板。\n", i.role)
	return nil
}

func (i installation) manage(kind string) error {
	if kind == "install" {
		return i.install()
	}
	access := uintptr(queryConfig | queryStatus)
	switch kind {
	case "start":
		access |= startService
	case "stop":
		access |= stopService
	case "restart":
		access |= startService | stopService
	case "uninstall":
		access |= deleteService
	case "status":
	default:
		return errors.New("无法识别的服务命令")
	}
	svc, err := i.service(access)
	if errors.Is(err, notInstalled) {
		if kind == "status" || kind == "uninstall" {
			fmt.Println("此目录未安装 Windows 服务")
			return nil
		}
		return errors.New("此目录未安装 Windows 服务，请先执行 service install")
	}
	if err != nil {
		return err
	}
	defer svc.close()
	if err = i.owns(svc); err != nil {
		return err
	}
	s, err := svc.status()
	if err != nil {
		return err
	}
	switch kind {
	case "status":
		state := map[uint32]string{stopped: "已停止", starting: "启动中", stopping: "停止中", running: "运行中"}[s.State]
		fmt.Printf("%s  %s  系统退出码 %d\n服务账号  %s\n", i.name, state, s.ExitCode, i.account())
		return nil
	case "uninstall":
		if s.State != stopped {
			return errors.New("请先执行 service stop，确认停止后再卸载")
		}
		if err = i.permissions(false, svc.remove); err != nil {
			return err
		}
		fmt.Println("已移除 Windows 服务注册，保留程序、配置和所有数据")
		return nil
	case "restart":
		// Open the same service once with both rights, so a caller without
		// start access cannot inadvertently stop it during a restart.
		if err := svc.operate("stop", s); err != nil {
			return err
		}
		s, err = svc.status()
		if err != nil {
			return err
		}
		kind = "start"
	}
	if err := svc.operate(kind, s); err != nil {
		return fmt.Errorf("服务账号 %s：%w", i.account(), err)
	}
	if kind == "start" {
		state, err := app.LocalStatus(i.role)
		if err != nil || state.Runtime != "service" || state.Engine != "ready" {
			return fmt.Errorf("Windows 服务已启动，但传输尚未就绪。请执行 .\\%s.exe status 检查权限、配置和磁盘挂载", i.role)
		}
		fmt.Println("Windows 服务已启动，本机传输引擎已就绪")
	}
	return nil
}

func (svc scHandle) operate(kind string, s serviceStatus) error {
	switch kind {
	case "start":
		if s.State == running {
			return nil
		}
		if s.State == stopping {
			return errors.New("后台正在停止，请稍后再启动")
		}
		if s.State != starting {
			ok, _, e := advapi.NewProc("StartServiceW").Call(uintptr(svc), 0, 0)
			if ok == 0 {
				return fmt.Errorf("启动失败，请检查服务账号对安装目录和数据目录的权限：%w", e)
			}
		}
	case "stop":
		if s.State == stopped {
			fmt.Println("Windows 服务已停止")
			return nil
		}
		if s.State != stopping {
			ok, _, e := advapi.NewProc("ControlService").Call(uintptr(svc), ctrlStop, uintptr(unsafe.Pointer(&s)))
			if ok == 0 {
				return e
			}
		}
	}
	deadline := time.Now().Add(90 * time.Second)
	for time.Now().Before(deadline) {
		s, e := svc.status()
		if e != nil {
			return e
		}
		if kind == "start" && s.State == running {
			return nil
		}
		if s.State == stopped {
			if kind == "stop" {
				fmt.Println("Windows 服务已停止")
				return nil
			}
			return fmt.Errorf("服务启动未成功，系统退出码 %d。请检查设备配置、磁盘挂载与目录权限", s.ExitCode)
		}
		time.Sleep(250 * time.Millisecond)
	}
	return errors.New("等待 Windows 服务超时，请通过 service status 核对状态")
}

// ServiceCommand is also the CLI used by administrators who want boot-time
// startup without an interactive session. It never requests elevation itself.
func ServiceCommand(role profile.Role, args []string) error {
	if len(args) == 0 || len(args) == 1 && (args[0] == "help" || args[0] == "--help" || args[0] == "-h") {
		fmt.Printf("%s service install | start | status | stop | restart | uninstall\n", role)
		fmt.Println("默认无需管理员。双击 SFA.exe，在托盘右键选择「登录 Windows 后启动」。")
		fmt.Println("无人登录运行需同一部署账号在独立目录中先以普通权限配置，停机后再以管理员权限安装。")
		fmt.Println("安装时只授权专用服务账号访问程序、state 和默认数据目录。")
		fmt.Println("自定义数据目录须另行授权。卸载前先停止服务，程序、配置和文件均保留。")
		return nil
	}
	if len(args) != 1 {
		return errors.New("请执行 service help 查看命令")
	}
	i, err := current()
	if err != nil {
		return err
	}
	if role != i.role {
		return errors.New("角色与当前安装目录不符")
	}
	if err = os.Chdir(i.dir); err != nil {
		return err
	}
	err = i.manage(args[0])
	if errors.Is(err, syscall.ERROR_ACCESS_DENIED) {
		return fmt.Errorf("缺少系统服务管理权限，请联系管理员。普通用户可选托盘登录启动：%w", err)
	}
	return err
}

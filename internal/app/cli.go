package app

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"runtime"
	"strings"
	"syscall"
	"time"

	"syncthing-file-archiver/internal/localfile"
	"syncthing-file-archiver/internal/profile"
	"syncthing-file-archiver/internal/transport"
	"syncthing-file-archiver/internal/upstream"
)

func usage(role profile.Role) {
	fmt.Printf("Syncthing File Archiver %s · Syncthing %s\n", Version, upstream.Locked.Version)
	if role == profile.Client {
		fmt.Println(`client [--invite 配对信息] [--source 成品目录绝对路径] [--headless]
client setup [--invite 配对信息] [--source 成品目录绝对路径]    只配置，不启动
client probe [--wait]                发送无业务数据的样例，可等待本份回执和原件结果
client cleanup on --confirm DELETE   允许永久删除开启后登记的原件，含目录中尚未登记的成品
client cleanup off                    保留原件`)
	} else {
		fmt.Println(`server [--mode relay | --mode direct --address 内网IPv4:端口] [--archive 归档目录绝对路径] [--headless]
server setup --mode relay            只配置，不启动
server add 设备ID 名称
server pause 设备ID
server resume 设备ID`)
	}
	fmt.Printf("%s id | status [--json] | doctor | logs | reconnect | stop | version\n%[1]s service help  查看后台服务命令\n", role)
}

func RunCLI(role profile.Role, args []string) error {
	return RunCLIWithGuard(role, args, nil)
}

// RunCLIWithGuard checks host ownership only for a new foreground owner.
// Read-only commands and reopening an existing session stay available.
func RunCLIWithGuard(role profile.Role, args []string, guard func() error) error {
	return runWithContext(context.Background(), role, args, "foreground", guard)
}

// RunManaged serves one instance in the managed process. The launcher
// selects the instance directory before calling it. A duplicate must fail:
// supervisors must never report success for someone else's foreground job.
func RunManaged(ctx context.Context, role profile.Role, mode string) error {
	switch mode {
	case "desktop", "service", "systemd":
		return runWithContext(ctx, role, []string{"--headless"}, mode, nil)
	default:
		return errors.New("未知的后台启动方式")
	}
}

func runWithContext(parent context.Context, role profile.Role, args []string, mode string, guard func() error) error {
	idOnly, setupOnly := false, false
	if len(args) > 0 {
		switch args[0] {
		case "help", "-h", "--help":
			usage(role)
			return nil
		case "version", "--version":
			fmt.Printf("Syncthing File Archiver %s %s (%s) · Syncthing %s\n", role, Version, Commit, upstream.Locked.Version)
			return nil
		case "doctor", "logs":
			if len(args) != 1 {
				return errors.New("此命令无需参数")
			}
			if args[0] == "doctor" {
				return doctor(role)
			}
			return recentLog()
		case "id":
			if len(args) != 1 {
				return errors.New("id 无需参数")
			}
			idOnly = true
			args = nil
		case "start", "setup":
			setupOnly = args[0] == "setup"
			args = args[1:]
		default:
			if !strings.HasPrefix(args[0], "-") {
				return control(role, args)
			}
		}
	}
	flags := flag.NewFlagSet(string(role), flag.ContinueOnError)
	headless := flags.Bool("headless", runtime.GOOS != "windows", "不自动打开浏览器")
	var initial Action
	if role == profile.Server {
		flags.StringVar(&initial.Archive, "archive", "", "已有专用归档目录的绝对路径")
		flags.StringVar(&initial.Mode, "mode", "", "relay 或 direct")
		flags.StringVar(&initial.Address, "address", "", "本机内网 IPv4:端口")
	} else {
		flags.StringVar(&initial.Invite, "invite", "", "服务端配对信息")
		flags.StringVar(&initial.Source, "source", "", "成品目录绝对路径，默认使用 Drop")
	}
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		usage(role)
		return errors.New("无法识别附加参数")
	}
	if setupOnly {
		*headless = true
	}
	if err := checkInstallation(); err != nil {
		return fmt.Errorf("请将程序解压到独立的本地目录，避免同步私有状态：%w", err)
	}
	if err := transport.MakeState(); err != nil {
		return err
	}
	lock, err := transport.Acquire()
	if err != nil {
		if mode != "foreground" || setupOnly {
			return fmt.Errorf("此目录已有实例或无法独占，请先查看 %s status，停止后再交接：%w", role, err)
		}
		s, e := readSession()
		var snap Snapshot
		if e != nil || s.request(nil, &snap) != nil || snap.Role != role {
			return fmt.Errorf("此目录正在启动或无法独占，请稍后重试：%w", err)
		}
		if idOnly {
			fmt.Println(snap.ID)
			return nil
		}
		if initial != (Action{}) {
			return errors.New("实例已运行，未修改已有配置，请执行 status")
		}
		if !*headless {
			return openPanel(s)
		}
		printStatus(snap)
		return nil
	}
	defer lock.Close()
	if guard != nil && !idOnly && !setupOnly {
		if err = guard(); err != nil {
			return err
		}
	}
	ctx, cancel := signal.NotifyContext(parent, os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if mode == "systemd" || mode == "service" {
		if _, err := os.Stat(profile.Config); err != nil {
			return fmt.Errorf("无人值守启动需要先完成配对，请先运行 %s setup：%w", role, err)
		}
	}
	identity, err := transport.Initialize(ctx)
	if err != nil {
		return err
	}
	if idOnly {
		fmt.Println(identity.ID)
		return nil
	}
	p, err := profile.Load(role, identity.ID)
	if err != nil {
		return err
	}
	if p.Mode != "" && initial != (Action{}) {
		if role == profile.Server {
			if p.Mode != initial.Mode || p.Address != initial.Address || initial.Archive != "" && initial.Archive != p.Archive {
				return errors.New("此目录已配置，不能用启动参数替换服务端地址")
			}
		} else {
			mode, addr, id, err := profile.ParseInvitation(initial.Invite)
			if err != nil || p.Mode != mode || p.Address != addr || p.Devices[0].ID != id || initial.Source != "" && initial.Source != p.Source {
				return errors.New("此目录已配对，不能用启动参数更换设备或成品目录")
			}
		}
		initial = Action{}
	}
	if p.Mode == "" {
		if role == profile.Client {
			if initial.Invite == "" && *headless && (runtime.GOOS != "windows" || setupOnly) {
				fmt.Printf("本机 ID  %s\n粘贴服务端 SFA3 配对信息并回车。relay 会使用公共发现与加密中继，请先确认网络许可。\n> ", p.Self)
				input := bufio.NewReader(os.Stdin)
				line, e := input.ReadString('\n')
				if e != nil && line == "" {
					return errors.New("首次启动请使用 --invite 指定服务端配对信息")
				}
				initial.Invite = strings.TrimSpace(line)
			}
			if initial.Invite != "" {
				initial.Kind = "join"
			} else if *headless && (runtime.GOOS != "windows" || setupOnly) || initial.Source != "" {
				return errors.New("请指定 --invite 完成首次配对")
			}
		} else if initial.Mode != "" {
			initial.Kind = "configure"
		} else if *headless && (runtime.GOOS != "windows" || setupOnly) || initial.Address != "" || initial.Archive != "" {
			return errors.New("首次启动请指定 --mode relay 或 --mode direct --address 本机内网IPv4:端口")
		}
	}
	a := &App{ctx: ctx, cancel: cancel, identity: identity, p: p, workers: map[string]*worker{}, setupOnly: setupOnly, resample: make(chan struct{}, 1)}
	a.view.Runtime = mode
	a.view.Platform = runtime.GOOS
	a.view.StartedAt = time.Now()
	if setupOnly {
		if initial.Kind != "" {
			if _, err = a.act(initial); err != nil {
				return err
			}
		} else if err = a.prepareSaved(); err != nil {
			return err
		}
		fmt.Println("配置已保存，尚未启动传输。")
		fmt.Println("本机设备 ID ", a.p.Self)
		if role == profile.Server {
			fmt.Println("配对信息 ", a.p.Invitation())
		} else {
			fmt.Println("请将上面的设备 ID 交给服务端核对并添加。")
		}
		fmt.Println("数据目录 ", folderFor(a.p))
		return nil
	}
	if a.journal, err = localfile.OpenLog("state/activity.log", 4<<20); err != nil {
		return err
	}
	if a.translog, err = localfile.OpenLog("state/transport.log", 8<<20); err != nil {
		a.journal.Close()
		return err
	}
	defer a.close()
	a.managementReady = make(chan struct{})
	a.history()
	a.refresh(p)
	a.phase("setup", "")
	if initial.Kind != "" {
		if _, err = a.act(initial); err != nil && a.p.Mode == "" {
			return err
		}
	} else if p.Mode != "" {
		a.op.Lock()
		a.ensure()
		a.op.Unlock()
	}
	s, shutdown, err := a.serve()
	if err != nil {
		return err
	}
	defer shutdown()
	close(a.managementReady)
	if mode == "foreground" {
		printStatus(a.Snapshot())
		fmt.Println("当前在前台运行，关闭此终端会停止传输。按 Ctrl+C 安全停止。")
	}
	if !*headless {
		if err = openPanel(s); err != nil {
			fmt.Fprintln(os.Stderr, err)
		}
	}
	done := make(chan struct{})
	go func() { defer close(done); a.monitor() }()
	<-ctx.Done()
	<-done
	select {
	case err := <-a.serveErr:
		return err
	default:
		return nil
	}
}

func openPanel(s session) error {
	if err := transport.OpenLocal(s.link()); err != nil {
		fmt.Println("请在本机浏览器打开以下私密链接，切勿分享")
		fmt.Println(s.link())
		return err
	}
	fmt.Println("管理页已打开，关闭网页不会停止传输。")
	return nil
}

func control(role profile.Role, args []string) error {
	var cmd Action
	kind := args[0]
	switch {
	case kind == "status" && (len(args) == 1 || len(args) == 2 && args[1] == "--json"):
	case kind == "probe" && role == profile.Client && (len(args) == 1 || len(args) == 2 && args[1] == "--wait"):
		cmd.Kind = kind
	case len(args) == 1 && (kind == "stop" || kind == "reconnect"):
		cmd.Kind = kind
	case kind == "add" && role == profile.Server && len(args) == 3:
		cmd = Action{Kind: kind, ID: args[1], Name: args[2]}
	case (kind == "pause" || kind == "resume") && role == profile.Server && len(args) == 2:
		cmd = Action{Kind: kind, ID: args[1]}
	case kind == "cleanup" && role == profile.Client && len(args) == 2 && args[1] == "off":
		cmd.Kind = kind
	case kind == "cleanup" && role == profile.Client && len(args) == 4 && args[1] == "on" && args[2] == "--confirm":
		cmd = Action{Kind: kind, Enable: true, Confirm: args[3]}
	default:
		usage(role)
		return errors.New("请检查命令与参数")
	}
	s, err := readSession()
	if err != nil {
		return err
	}
	var v Snapshot
	if err = s.request(nil, &v); err != nil {
		return err
	}
	if v.Role != role {
		return errors.New("角色与当前实例不一致")
	}
	if kind == "status" {
		if len(args) == 2 {
			return json.NewEncoder(os.Stdout).Encode(v)
		}
		printStatus(v)
		return nil
	}
	var result Result
	if err = s.request(&cmd, &result); err != nil {
		return err
	}
	fmt.Println(result.Message)
	if kind == "probe" && len(args) == 2 {
		return s.waitProbe(result.File, 2*time.Minute)
	}
	if kind == "stop" {
		return waitStopped(45 * time.Second)
	}
	return nil
}

// The local HTTP endpoint exits before workers and the child process. Wait
// for the exclusive lock as well so the next launch can take ownership.
func waitStopped(timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for {
		if _, err := os.Stat(sessionPath); os.IsNotExist(err) {
			if lock, err := transport.Acquire(); err == nil {
				return lock.Close()
			}
		}
		if time.Now().After(deadline) {
			return errors.New("仍在停止或有另一实例占用，请稍后核对状态，暂勿替换程序")
		}
		time.Sleep(80 * time.Millisecond)
	}
}

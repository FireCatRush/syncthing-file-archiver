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
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"syncthing-file-archiver/internal/localfile"
	"syncthing-file-archiver/internal/profile"
	"syncthing-file-archiver/internal/transport"
	"syncthing-file-archiver/internal/upstream"
)

func Run(role profile.Role) {
	path, err := os.Executable()
	if err == nil {
		err = os.Chdir(filepath.Dir(path))
	}
	if err == nil {
		err = run(role, os.Args[1:])
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "未完成", err)
		os.Exit(1)
	}
}

func usage(role profile.Role) {
	fmt.Printf("Syncthing File Archiver %s · Syncthing %s\n", Version, upstream.Locked.Version)
	if role == profile.Client {
		fmt.Println(`client [--invite 配对信息] [--source 成品目录绝对路径] [--headless]
client probe                         写入一个无业务数据的测试文件
client cleanup on --confirm DELETE   收到首个回执后开启清理
client cleanup off                    保留原件`)
	} else {
		fmt.Println(`server [--mode relay | --mode direct --address 内网IPv4:端口] [--headless]
server add 设备ID 名称
server pause 设备ID
server resume 设备ID`)
	}
	fmt.Printf("%s id | status [--json] | reconnect | stop | version\n", role)
}

func run(role profile.Role, args []string) error {
	idOnly := false
	if len(args) > 0 {
		switch args[0] {
		case "help", "-h", "--help":
			usage(role)
			return nil
		case "version", "--version":
			fmt.Printf("Syncthing File Archiver %s %s (%s) · Syncthing %s\n", role, Version, Commit, upstream.Locked.Version)
			return nil
		case "id":
			if len(args) != 1 {
				return errors.New("id 无需参数")
			}
			idOnly = true
			args = nil
		case "start":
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
	if err := directory("state"); err != nil {
		return err
	}
	lock, err := transport.Acquire()
	if err != nil {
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
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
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
			if p.Mode != initial.Mode || p.Address != initial.Address {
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
			if initial.Invite == "" && *headless && runtime.GOOS != "windows" {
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
			} else if *headless && runtime.GOOS != "windows" || initial.Source != "" {
				return errors.New("请指定 --invite 完成首次配对")
			}
		} else if initial.Mode != "" {
			initial.Kind = "configure"
		} else if *headless && runtime.GOOS != "windows" || initial.Address != "" {
			return errors.New("首次启动请指定 --mode relay 或 --mode direct --address 本机内网IPv4:端口")
		}
	}
	a := &App{ctx: ctx, cancel: cancel, identity: identity, p: p, workers: map[string]*worker{}}
	if a.journal, err = localfile.OpenLog("state/activity.log", 4<<20); err != nil {
		return err
	}
	if a.translog, err = localfile.OpenLog("state/transport.log", 8<<20); err != nil {
		a.journal.Close()
		return err
	}
	defer a.close()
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
	printStatus(a.Snapshot())
	fmt.Println("请保留此窗口。按 Ctrl+C 安全停止。")
	if !*headless {
		if err = openPanel(s); err != nil {
			fmt.Fprintln(os.Stderr, err)
		}
	}
	done := make(chan struct{})
	go func() { defer close(done); a.monitor() }()
	<-ctx.Done()
	<-done
	return nil
}

func openPanel(s session) error {
	if err := transport.OpenLocal(s.link()); err != nil {
		fmt.Println("请在本机浏览器打开以下私密链接，切勿分享")
		fmt.Println(s.link())
		return err
	}
	fmt.Println("管理页已打开。关闭网页后，可重新双击启动程序打开。")
	return nil
}

func control(role profile.Role, args []string) error {
	var cmd Action
	kind := args[0]
	switch {
	case kind == "status" && (len(args) == 1 || len(args) == 2 && args[1] == "--json"):
	case len(args) == 1 && (kind == "stop" || kind == "reconnect" || kind == "probe" && role == profile.Client):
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
	if kind == "stop" {
		for range 100 {
			if _, err = os.Stat(sessionPath); os.IsNotExist(err) {
				break
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	return nil
}

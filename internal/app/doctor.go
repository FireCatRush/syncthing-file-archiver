package app

import (
	"errors"
	"fmt"
	"os"
	"runtime"
	"strings"
	"time"

	"syncthing-file-archiver/internal/profile"
	"syncthing-file-archiver/internal/transfer"
	"syncthing-file-archiver/internal/transport"
	"syncthing-file-archiver/internal/upstream"
)

// doctor deliberately does not initialize an identity, start Syncthing,
// contact the peer, or include IDs, tokens, file names or passwords.
func doctor(role profile.Role) error {
	fmt.Printf("SFA %s · %s · %s/%s\n", Version, role, runtime.GOOS, runtime.GOARCH)
	if _, err := upstream.Verify(); err != nil {
		return errors.New("Syncthing 缺失、不可读或校验失败，请完整解压对应平台压缩包")
	}
	fmt.Println("[通过] 原版 Syncthing", upstream.Locked.Version)
	p, err := profile.ReadConfigured(role)
	if err != nil {
		return errors.New("没有可用的本机配对配置。首次使用请完成设置，已配对时请检查原 state 目录")
	}
	for _, key := range []string{"state/syncthing/cert.pem", "state/syncthing/key.pem"} {
		if st, err := os.Lstat(key); err != nil || !st.Mode().IsRegular() || st.Size() == 0 {
			return errors.New("设备身份文件缺失，请从原备份恢复，切勿使用其他设备的状态目录")
		}
	}
	fmt.Println("[通过] 配置与身份文件存在")
	if err = p.Validate(); err != nil {
		return errors.New("数据目录不可用或路径有变化。请检查挂载与目录权限")
	}
	if err = checkSeparation(p, false); err != nil {
		return errors.New("数据目录存在冲突或无法检查，请核对目录是否重叠")
	}
	if role == profile.Server {
		err = verifyArchive(p)
	} else {
		err = transfer.PrepareDrop(p.Source, p.Self, false)
	}
	if err != nil {
		return errors.New("数据目录的归属校验失败，请恢复原数据盘与原标记文件")
	}
	fmt.Println("[通过] 本地数据目录和归属标记")
	var problems []error
	for _, path := range []string{"state", folderFor(p)} {
		free, total, e := transport.Disk(path)
		if msg := diskNotice(free, total, e); msg != "" {
			problems = append(problems, errors.New(msg))
		}
	}
	if len(problems) == 0 {
		fmt.Println("[通过] 本地工作区和数据盘可用空间")
	}
	snap, err := LocalStatus(role)
	if err != nil {
		problems = append(problems, errors.New("本机程序尚未运行或无法连接，请检查后台服务"))
	} else {
		fmt.Printf("运行方式 %s · 传输引擎 %s\n", snap.Runtime, snap.Engine)
		if snap.Engine != "ready" || snap.Error != "" {
			problems = append(problems, errors.New("传输引擎有告警，请在本机查看 status"))
		}
		if len(snap.Devices) == 0 {
			problems = append(problems, errors.New("尚未添加现场设备"))
		}
		fmt.Println("下方按设备列表顺序编号，可用 status 在本机核对名称")
		for i, d := range snap.Devices {
			switch {
			case d.Paused:
				fmt.Printf("设备 %d 已暂停\n", i+1)
			case !d.Connected:
				problems = append(problems, fmt.Errorf("设备 %d 未连接，%s", i+1, snap.waitingHint(d, time.Now())))
			case d.Last.NeedsReview():
				problems = append(problems, fmt.Errorf("设备 %d 最近一条记录需要核对（%s），请在本机查看 logs", i+1, d.Last.Stage))
			case d.Error != "":
				problems = append(problems, fmt.Errorf("设备 %d 同步异常，请检查目录和磁盘", i+1))
			default:
				route := ""
				if strings.HasPrefix(strings.ToLower(d.Connection), "relay-") {
					route = " · 中继"
				}
				fmt.Printf("设备 %d 已连通%s · 本机待确认 %d\n", i+1, route, d.Pending)
			}
		}
	}
	return errors.Join(problems...)
}

// Only reveal connection state here. A relay listener can be ready before
// the peers meet, and a peer session can outlive the local listener.
func (v Snapshot) waitingHint(d DeviceState, now time.Time) string {
	switch {
	case d.Paused || d.Connected:
		return ""
	case v.Mode != "relay" || v.Engine != "ready" || v.Error != "":
		return "请核对配对和网络"
	case !v.Relay:
		return "等待本机加入公共中继，请检查出站网络"
	case d.OfflineSince.IsZero() || now.Sub(d.OfflineSince) < 3*time.Minute:
		return "本机已加入公共中继，等待对端上线。请核对两端设备 ID 和暂停状态"
	default:
		command := "./client reconnect"
		if v.Role == profile.Server {
			command = "reconnect"
		} else if runtime.GOOS == "windows" {
			command = ".\\client.exe reconnect"
		}
		return "本机已加入公共中继。请核对两端设备 ID 和暂停状态，两端均已加入中继时可在客户端执行一次「" + command + "」。待确认的原件会保留"
	}
}

// NeedsReview keeps diagnostics and tray status consistent, including a
// valid receipt whose local file was changed or missing during recheck.
func (item *Activity) NeedsReview() bool {
	if item == nil {
		return false
	}
	switch item.Stage {
	case "MISSING", "HOLD", "RETRY":
		return true
	case "KEEP":
		return item.Detail != "" && item.Detail != "保留原件"
	default:
		return false
	}
}

func recentLog() error {
	a := &App{}
	a.history()
	items := a.Snapshot().Activity
	if len(items) == 0 {
		fmt.Println("本机暂无传输记录")
		return nil
	}
	for i := len(items) - 1; i >= 0; i-- {
		e := items[i]
		fmt.Printf("%s %-9s [%s] %q %q\n", e.Time.Local().Format(time.DateTime), e.Stage, e.Device, e.File, e.Detail)
	}
	return nil
}

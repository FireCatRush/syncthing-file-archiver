package app

import (
	"errors"
	"fmt"
	"runtime"
	"time"

	"syncthing-file-archiver/internal/transfer"
)

// Only probes created through the local authenticated API are tracked.
// Keep a bounded window independent of the 32-row dashboard so a data burst
// cannot make a waiting operator mistake another delivery for this one.
type ProbeProgress struct {
	File    string `json:"file"`
	ID      string `json:"id,omitempty"`
	Stage   string `json:"stage,omitempty"`
	Detail  string `json:"detail,omitempty"`
	Receipt bool   `json:"receipt"`
}

func (a *App) trackProbe(file string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	list := a.view.Probes
	a.view.Probes = append([]ProbeProgress{{File: file}}, list[:min(len(list), 7)]...)
}

func (p *ProbeProgress) observe(e transfer.Event) {
	if p.File != e.File || p.File == "" || p.Stage == "DELETED" || p.Stage == "KEEP" || p.Stage == "MISSING" || p.Stage == "HOLD" {
		return
	}
	// Latch the first request. A replacement carrying the same name cannot
	// complete the old test. A retry may have no delivery ID.
	if e.ID != "" {
		if p.ID != "" && p.ID != e.ID {
			return
		}
		p.ID = e.ID
	}
	if e.Stage == "ACK" && e.ID != "" {
		p.Receipt = true
	}
	p.Stage, p.Detail = e.Stage, e.Detail
}

func (p ProbeProgress) outcome() (string, error) {
	switch p.Stage {
	case "MISSING", "HOLD":
		return "", fmt.Errorf("测试文件需人工核对，%s。请检查原件与服务端归档", p.Detail)
	case "KEEP", "DELETED":
		if !p.Receipt || p.ID == "" {
			return "", errors.New("未能匹配同一份测试文件的归档回执，请查看本机日志")
		}
		if p.Stage == "DELETED" {
			return "ACK → DELETED  已收到归档回执，本机已删除测试原件", nil
		}
		if p.Detail != "保留原件" {
			return "", fmt.Errorf("ACK → KEEP  已收到回执，原件状态需核对，%s", p.Detail)
		}
		return "ACK → KEEP  已收到归档回执，本次保留测试原件", nil
	}
	return "", nil
}

func (s session) waitProbe(file string, timeout time.Duration) error {
	if file == "" {
		return errors.New("当前运行版本无法跟踪本次试传，请检查客户端版本和日志")
	}
	client := "./client"
	if runtime.GOOS == "windows" {
		client = ".\\client.exe"
	}
	deadline := time.Now().Add(timeout)
	last := ""
	for {
		left := time.Until(deadline)
		if left <= 0 {
			return fmt.Errorf("尚未确认 %s，后台会继续处理。请用 %s status 和 %s logs 核对同名记录，无需重复发送", file, client, client)
		}
		var v Snapshot
		if err := s.requestTimeout(nil, &v, min(left, 3*time.Second)); err != nil {
			return fmt.Errorf("等待 %s 时连接中断，请在 %s logs 核对该文件：%w", file, client, err)
		}
		found := false
		for _, p := range v.Probes {
			if p.File != file {
				continue
			}
			found = true
			text, err := p.outcome()
			if err != nil {
				return err
			}
			if text != "" {
				fmt.Printf("%s  %q\n", text, file)
				return nil
			}
			if p.Stage != last && (p.Stage == "QUEUED" || p.Stage == "RETRY") {
				fmt.Printf("%s  %s\n", p.Stage, p.Detail)
			}
			last = p.Stage
			break
		}
		if !found {
			return fmt.Errorf("当前试传列表中未找到 %s，结果未确认。请用 %s logs 核对同名记录", file, client)
		}
		time.Sleep(min(500*time.Millisecond, time.Until(deadline)))
	}
}

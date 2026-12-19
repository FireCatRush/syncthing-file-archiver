// Package transport runs an isolated, original Syncthing executable and
// delegates sync configuration, events and status to the official REST API.
package transport

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"syncthing-file-archiver/internal/localfile"
	"syncthing-file-archiver/internal/profile"
	"syncthing-file-archiver/internal/upstream"
)

type Identity struct {
	ID                               string
	executable, home, hash, password string
}
type Engine struct {
	URL      string
	Password string
	key      string
	cmd      *exec.Cmd
	http     *http.Client
	done     chan struct{}
	err      error
}

func randomSecret() string { var b [24]byte; rand.Read(b[:]); return hex.EncodeToString(b[:]) }
func (i *Identity) command(ctx context.Context, mode string, args ...string) *exec.Cmd {
	c := exec.CommandContext(ctx, i.executable, append([]string{mode, "--home=" + i.home}, args...)...)
	prepareCommand(c)
	// A user's existing Syncthing environment must not override this profile,
	// its GUI listener, API key, database, logging or discovery settings.
	for _, s := range os.Environ() {
		key := strings.ToUpper(strings.SplitN(s, "=", 2)[0])
		if strings.HasPrefix(key, "ST") && key != "SYSTEMROOT" {
			continue
		}
		c.Env = append(c.Env, s)
	}
	c.Env = append(c.Env, "STNODEFAULTFOLDER=1", "STMONITORED=yes", "STNORESTART=yes", "STNOUPGRADE=yes")
	return c
}
func Initialize(ctx context.Context) (*Identity, error) {
	var err error
	i := &Identity{password: randomSecret()[:24]}
	i.executable, err = upstream.Verify()
	if err != nil {
		return nil, err
	}
	i.home, err = filepath.Abs("state/syncthing")
	if err != nil {
		return nil, err
	}
	if _, e := os.Lstat("state/pair.json"); !errors.Is(e, os.ErrNotExist) {
		return nil, errors.New("检测到旧版状态，请把 V3 解压到新目录，旧版完成回执后再迁移")
	}
	if _, e := os.Stat(profile.Config); e == nil {
		for _, file := range []string{"cert.pem", "key.pem"} {
			if _, err = os.Stat(filepath.Join(i.home, file)); err != nil {
				return nil, errors.New("设备身份文件缺失，请从备份恢复原 state 目录")
			}
		}
	}
	cmd := i.command(ctx, "generate", "--no-port-probing", "--gui-user=sfa", "--gui-password=-")
	cmd.Stdin = strings.NewReader(i.password + "\n")
	if e := cmd.Run(); e != nil {
		return nil, fmt.Errorf("无法初始化 Syncthing 身份，请检查权限和磁盘空间：%w", e)
	}
	b, err := os.ReadFile(filepath.Join(i.home, "config.xml"))
	if err != nil {
		return nil, err
	}
	var gen struct {
		GUI gui `xml:"gui"`
	}
	if err = xml.Unmarshal(b, &gen); err != nil || len(gen.GUI.Password) != 60 || !strings.HasPrefix(gen.GUI.Password, "$2") {
		return nil, errors.New("无法初始化受保护的官方管理页面")
	}
	i.hash = gen.GUI.Password
	output, err := i.command(ctx, "device-id").Output()
	if err != nil {
		return nil, fmt.Errorf("无法获得设备 ID：%w", err)
	}
	i.ID, err = profile.NormalizeID(string(bytes.TrimSpace(output)))
	if err != nil {
		return nil, err
	}
	return i, nil
}
func (i *Identity) Start(ctx context.Context, p profile.Profile, log io.Writer) (*Engine, error) {
	if err := p.Validate(); err != nil {
		return nil, err
	}
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	address := listener.Addr().String()
	listener.Close()
	engine := &Engine{URL: "http://" + address, Password: i.password, key: randomSecret(), http: client(), done: make(chan struct{})}
	config, err := configuration(p, gui{true, address, "sfa", i.hash, engine.key})
	if err != nil {
		return nil, err
	}
	if err = localfile.Write(filepath.Join(i.home, "config.xml"), config); err != nil {
		return nil, err
	}
	cmd := i.command(context.Background(), "serve", "--no-browser", "--no-restart", "--no-upgrade", "--no-port-probing", "--log-file=-")
	engine.cmd = cmd
	cmd.Stderr = log
	cmd.Stdout = log
	if err = setupChild(cmd); err != nil {
		return nil, err
	}
	if err = cmd.Start(); err != nil {
		return nil, err
	}
	if err = attachChild(cmd); err != nil {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
		return nil, fmt.Errorf("无法监护 Syncthing 子进程：%w", err)
	}
	go func() { engine.err = cmd.Wait(); close(engine.done) }()
	ready, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	for {
		select {
		case <-engine.done:
			return nil, fmt.Errorf("Syncthing 提前退出，请查看 state/transport.log (%v)", engine.err)
		case <-ready.Done():
			engine.Stop()
			return nil, errors.New("Syncthing 启动超时，请查看 state/transport.log")
		case <-time.After(220 * time.Millisecond):
			status, e := engine.Status(ready)
			if e == nil && status.MyID == i.ID {
				return engine, nil
			}
		}
	}
}
func (c *Engine) Exited() bool {
	select {
	case <-c.done:
		return true
	default:
		return false
	}
}
func (c *Engine) Stop() {
	defer c.http.CloseIdleConnections()
	if c.Exited() {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	_ = c.request(ctx, http.MethodPost, "/rest/system/shutdown", nil, nil)
	select {
	case <-c.done:
	case <-time.After(6 * time.Second):
		_ = c.cmd.Process.Kill()
		<-c.done
	}
}

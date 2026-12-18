// MonitorPilot is a standalone, one-to-one transfer pilot. Its Syncthing
// profile, state and keys are private to the directory of this executable.
package main

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"encoding/xml"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"syscall"
	"time"
)

const windows = runtime.GOOS == "windows"

var peerRE = regexp.MustCompile("^[A-Z2-7]{7}(-[A-Z2-7]{7}){7}$")
var input = bufio.NewReader(os.Stdin)

type Settings struct{ Peer, Mode, Source, Listen, Target string }

func fail(err error) {
	if err != nil {
		log.Fatal(err)
	}
}
func prompt(s string) string {
	fmt.Print(s)
	line, e := input.ReadString('\n')
	if e != nil && len(line) == 0 {
		log.Fatal("未输入，退出。")
	}
	return strings.TrimSpace(line)
}
func escape(s string) string { var b bytes.Buffer; xml.EscapeText(&b, []byte(s)); return b.String() }
func mkdir(dir string)       { fail(os.MkdirAll(dir, 0700)) }
func digest(r io.Reader) (string, error) {
	h := sha256.New()
	_, e := io.Copy(h, r)
	return fmt.Sprintf("%x", h.Sum(nil)), e
}
func absolute(s string) string { a, e := filepath.Abs(s); fail(e); return a }
func inDir(parent, child string) bool {
	r, e := filepath.Rel(parent, child)
	return e == nil && (r == "." || filepath.IsLocal(r))
}
func validEndpoint(s string) bool {
	a, e := net.ResolveTCPAddr("tcp4", s)
	return e == nil && a.Port > 0 && (a.IP.IsPrivate() || a.IP.IsLoopback()) && a.String() == s
}
func pair(self string, o Settings) Settings {
	b, e := os.ReadFile("state/pair.json")
	if e == nil {
		var saved Settings
		fail(json.Unmarshal(b, &saved))
		if (o.Peer != "" && o.Peer != saved.Peer) || (o.Source != "" && o.Source != saved.Source) || (o.Mode != "" && o.Mode != saved.Mode) || (o.Listen != "" && o.Listen != saved.Listen) || (o.Target != "" && o.Target != saved.Target) {
			log.Fatal("本目录已绑定。切换设备或数据源请用全新解压目录。")
		}
		o = saved
	} else if !errors.Is(e, os.ErrNotExist) {
		fail(e)
	}
	if o.Peer == "" {
		o.Peer = strings.ToUpper(prompt("输入另一端的设备 ID："))
	}
	if o.Peer == self || !peerRE.MatchString(o.Peer) {
		log.Fatal("设备 ID 格式不对或与本机相同")
	}
	if !windows {
		if o.Source == "" {
			mkdir("Drop")
			o.Source = absolute("Drop")
		}
		o.Source, e = filepath.EvalSymlinks(o.Source)
		fail(e)
		st, e := os.Stat(o.Source)
		fail(e)
		base := absolute(".")
		if !st.IsDir() || !filepath.IsAbs(o.Source) || inDir(o.Source, base) || (inDir(base, o.Source) && o.Source != absolute("Drop")) {
			log.Fatal("请选择独立的绝对目录，或使用默认的 Drop。")
		}
		fmt.Println("采集目录：", o.Source)
	}
	if o.Mode == "" {
		o.Mode = prompt("公司批准使用公共发现及加密中继后输入 relay。内网或 VPN 输入 direct。其他输入退出：")
	}
	switch o.Mode {
	case "relay":
		o.Listen = "dynamic+https://relays.syncthing.net/endpoint"
		o.Target = "dynamic"
	case "direct":
		if o.Listen == "" {
			o.Listen = prompt("本机内网 IPv4:端口（例如 192.168.1.10:24080）：")
		}
		if o.Target == "" {
			o.Target = prompt("对端内网 IPv4:端口：")
		}
		if !validEndpoint(o.Listen) || !validEndpoint(o.Target) {
			log.Fatal("需要内网或回环 IPv4:端口")
		}
	default:
		log.Fatal("未选择联网方式，没有启动传输。")
	}
	return o
}
func config(self string, o Settings) string {
	listen, target := o.Listen, o.Target
	online := o.Mode == "relay"
	if !online {
		listen = "tcp://" + listen
		target = "tcp://" + target
	}
	data, ack := "sendonly", "receiveonly"
	if windows {
		data, ack = ack, data
	}
	folder := func(name, mode string) string {
		return fmt.Sprintf("<folder id=\"pilot-%s-v1\" label=\"%s\" path=\"%s\" type=\"%s\" rescanIntervalS=\"15\" fsWatcherEnabled=\"true\" fsWatcherDelayS=\"1\" ignorePerms=\"true\"><device id=\"%s\"/><device id=\"%s\"/><minDiskFree unit=\"%%\">1</minDiskFree></folder>", name, name, escape(absolute("state/"+name)), mode, self, o.Peer)
	}
	return fmt.Sprintf("<configuration version=\"52\">\n%s\n%s\n<device id=\"%s\" name=\"local\"><address>dynamic</address></device>\n<device id=\"%s\" name=\"partner\"><address>%s</address></device>\n<gui enabled=\"false\"><address>127.0.0.1:8384</address></gui>\n<options><listenAddress>%s</listenAddress><localAnnounceEnabled>false</localAnnounceEnabled><globalAnnounceEnabled>%t</globalAnnounceEnabled><relaysEnabled>%t</relaysEnabled><natEnabled>false</natEnabled><announceLANAddresses>false</announceLANAddresses><crashReportingEnabled>false</crashReportingEnabled><autoUpgradeIntervalH>0</autoUpgradeIntervalH><urAccepted>-1</urAccepted><startBrowser>false</startBrowser><reconnectionIntervalS>5</reconnectionIntervalS><stunKeepaliveStartS>0</stunKeepaliveStartS></options></configuration>\n", folder("spool", data), folder("receipts", ack), self, o.Peer, escape(target), escape(listen), online, online)
}
func main() {
	var o Settings
	flag.StringVar(&o.Source, "source", "", "Linux source directory")
	flag.StringVar(&o.Peer, "peer", "", "paired Syncthing device ID")
	flag.StringVar(&o.Mode, "mode", "", "direct or relay")
	flag.StringVar(&o.Listen, "listen", "", "direct local private IPv4:port")
	flag.StringVar(&o.Target, "target", "", "direct peer private IPv4:port")
	idOnly := flag.Bool("id", false, "generate and show local device ID without connecting")
	stop := flag.Bool("stop", false, "stop the running copy in this directory")
	flag.Parse()
	if flag.NArg() != 0 {
		log.Fatal("请使用 -source /path/to/folder 指定目录")
	}
	if o.Source != "" {
		o.Source = absolute(o.Source)
	}
	exe, e := os.Executable()
	fail(e)
	fail(os.Chdir(filepath.Dir(exe)))
	if *stop {
		fail(os.WriteFile("state/STOP", []byte("stop"), 0600))
		return
	}
	mkdir("state")
	if !*idOnly {
		journal, e := os.OpenFile("state/activity.log", os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
		fail(e)
		defer journal.Close()
		log.SetOutput(io.MultiWriter(os.Stdout, journal))
	}
	st := absolute("vendor/syncthing")
	if windows {
		st += ".exe"
	}
	binary, e := os.Open(st)
	fail(e)
	sum, e := digest(binary)
	binary.Close()
	fail(e)
	if sum != stHash {
		log.Fatal("Syncthing 校验失败，请重新解压官方原始文件。")
	}
	home := absolute("state/syncthing")
	if _, e := os.Stat(filepath.Join(home, "cert.pem")); errors.Is(e, os.ErrNotExist) {
		cmd := exec.Command(st, "generate", "--no-port-probing", "--home="+home)
		if b, e := cmd.CombinedOutput(); e != nil {
			log.Fatalf("初始化失败 %v %s", e, b)
		}
	}
	cmd := exec.Command(st, "device-id", "--home="+home)
	raw, e := cmd.Output()
	fail(e)
	self := strings.TrimSpace(string(raw))
	if !peerRE.MatchString(self) {
		log.Fatal("无法获取设备 ID ", self)
	}
	if *idOnly {
		fmt.Println(self)
		return
	}
	fmt.Println("本机设备 ID（只交换这一行，不复制 state）：\n" + self)
	if windows {
		fmt.Println("归档目录：", absolute("Archive"))
		mkdir("Archive")
	}
	o = pair(self, o)
	cleanup := false
	if !windows {
		cleanup, e = deleteSetting("config.json")
		fail(e)
		if cleanup {
			log.Printf("删除模式已开启：归档确认后逐个删除本次投递的源文件。目录 %q", o.Source)
		} else {
			log.Print("保留模式：只清理已确认的队列副本，保留全部源文件。")
		}
	}
	for _, name := range []string{"spool", "receipts", "work", "sent"} {
		mkdir("state/" + name)
	}
	guard, e := acquire()
	fail(e)
	defer guard.Close()
	b, e := json.MarshalIndent(o, "", "  ")
	fail(e)
	if _, e := os.Stat("state/pair.json"); errors.Is(e, os.ErrNotExist) {
		fail(atomicWrite("state/pair.json", b))
	}
	fail(atomicWrite(filepath.Join(home, "config.xml"), []byte(config(self, o))))
	os.Remove("state/STOP")
	stlog, e := os.OpenFile("state/transport.log", os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	fail(e)
	defer stlog.Close()
	c := exec.Command(st, "serve", "--home="+home, "--no-browser", "--no-restart", "--no-upgrade", "--no-port-probing", "--log-file=-")
	c.Env = append(os.Environ(), "STMONITORED=yes", "STNORESTART=yes")
	c.Stdout = io.MultiWriter(stlog, os.Stdout)
	c.Stderr = c.Stdout
	setupChild(c)
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	fail(c.Start())
	finish := make(chan error, 1)
	go func() { finish <- c.Wait() }()
	log.Printf("传输已启动 mode=%s，按 Ctrl+C 停止", o.Mode)
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	scan := newScanner(o.Source, cleanup)
	for {
		select {
		case e := <-finish:
			log.Printf("传输进程退出 %v，请查看 state/transport.log", e)
			return
		case <-signals:
			goto shutdown
		case <-tick.C:
			if _, e := os.Stat("state/STOP"); e == nil {
				os.Remove("state/STOP")
				goto shutdown
			}
			if windows {
				receive()
			} else {
				scan.tick()
			}
		}
	}
shutdown:
	if windows {
		c.Process.Kill()
	} else {
		c.Process.Signal(os.Interrupt)
	}
	select {
	case <-finish:
	case <-time.After(10 * time.Second):
		c.Process.Kill()
		<-finish
	}
	log.Print("已停止。未确认的文件将在下次继续。")
}

package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
)

const serviceID = "HuiLiuRelay"
const serviceTitle = "汇流视频中继"
const serviceExe = "启动汇流.exe"

func serviceRoot() string {
	dir, e := windows.KnownFolderPath(windows.FOLDERID_ProgramFiles, 0)
	if e != nil || !filepath.IsAbs(dir) {
		return ""
	}
	return filepath.Join(dir, serviceID)
}
func readKey() (string, error) {
	root := serviceRoot()
	if root == "" {
		return "", errors.New("无法定位程序目录")
	}
	b, e := os.ReadFile(filepath.Join(root, "access.key"))
	if e != nil {
		return "", e
	}
	key := strings.TrimSpace(string(b))
	if _, e = hex.DecodeString(key); e != nil || len(key) != 48 {
		return "", errors.New("管理授权文件无效")
	}
	return key, nil
}
func initService() error {
	key, err := readKey()
	if err != nil {
		return err
	}
	serviceKey = key
	serviceFolder = filepath.Join(serviceRoot(), "data")
	return nil
}

type relayService struct{}

func (relayService) Execute(_ []string, r <-chan svc.ChangeRequest, change chan<- svc.Status) (bool, uint32) {
	change <- svc.Status{State: svc.StartPending, WaitHint: 12000}
	if initService() != nil {
		return false, 5
	}
	fail := func(msg string) (bool, uint32) { guardLog(serviceFolder, msg); return false, 1064 }
	if err := setupJob(); err != nil {
		return fail("开机服务无法建立进程保护")
	}
	if err := setGuardPause(serviceFolder, false); err != nil {
		return fail("开机服务无法读取维护状态")
	}
	exe := filepath.Join(serviceRoot(), "app", "HuiLiuWorker.exe")
	g := &supervisor{dir: serviceFolder, exe: exe, port: consolePort, find: findRelay, probe: probeRelay}
	if !g.valid() {
		return fail("启动失败，程序或服务配置不可读，已保留配置")
	}
	g.launch = func() error {
		cmd := exec.Command(exe, "--service-manager")
		cmd.Dir = filepath.Dir(exe)
		guardStart(cmd)
		if err := cmd.Start(); err != nil {
			return err
		}
		go cmd.Wait()
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	g.note("开机服务启动，独立守护已启用")
	go func() { defer close(done); g.watch(ctx) }()
	status := svc.Status{State: svc.Running, Accepts: svc.AcceptStop | svc.AcceptShutdown}
	change <- status
	for {
		select {
		case <-done:
			return fail("守护意外退出")
		case req, ok := <-r:
			if !ok || req.Cmd == svc.Stop || req.Cmd == svc.Shutdown {
				change <- svc.Status{State: svc.StopPending, WaitHint: 10000}
				cancel()
				select {
				case <-done:
				case <-time.After(7 * time.Second):
				}
				// Exiting this SCM supervisor closes its job, including this installation's children only.
				return false, 0
			}
			if req.Cmd == svc.Interrogate {
				change <- status
			}
		}
	}
}

// Only an interactive operator with access.key can open the service console.
// The desktop client obtains an ephemeral ticket, never the persistent key.
func serviceCommand(args []string) (bool, int) {
	mode := ""
	if len(args) > 0 {
		mode = args[0]
	}
	if isGuard() && mode == "--desktop-entry" && len(args) == 1 {
		return true, desktopEntry()
	}
	if isGuard() {
		if handled, result := fireCommand(mode, args); handled {
			return true, result
		}
	}
	if mode == "--selftest" {
		return false, 0
	}
	if isGuard() && mode == "--service" {
		if svc.Run(serviceID, relayService{}) != nil {
			return true, 1
		}
		return true, 0
	}
	if !isGuard() && mode == "--service-manager" {
		h, e := syscall.GetCurrentProcess()
		if e != nil {
			return true, 2
		}
		own, err := guardOwnerOf(h)
		if err != nil || own.session != 0 || initService() != nil {
			return true, 2
		}
		return false, 0
	}
	if !isGuard() && (mode == "--install-service" || mode == "--remove-service" || mode == "--seed-service") {
		var err error
		switch mode {
		case "--seed-service":
			err = seedService()
		case "--install-service":
			if len(args) != 2 {
				return true, 2
			}
			err = installService(args[1])
		case "--remove-service":
			err = uninstallService()
		}
		if err != nil {
			fmt.Fprintln(os.Stderr, "汇流：", err)
			return true, 1
		}
		return true, 0
	}
	key, e := readKey()
	if errors.Is(e, os.ErrNotExist) {
		return false, 0
	}
	if mode == "--no-browser" {
		return true, 0
	}
	if mode != "" {
		return true, 2
	}
	if e != nil {
		winMessage("开机服务管理权限不足。请使用安装时的 Windows 账户，或由管理员打开。", 0x30)
		return true, 2
	}
	if !waitConsole(key, 7*time.Second) {
		winMessage("开机服务尚未就绪。请在 Windows「服务」中检查汇流视频中继，或让管理员查看服务日志。", 0x30)
		return true, 2
	}
	launchPage(consoleURL + "/")
	return true, 0
}
func waitConsole(key string, limit time.Duration) bool {
	deadline := time.Now().Add(limit)
	for {
		if validConsole(key) {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(400 * time.Millisecond)
	}
}
func localClient() *http.Client {
	return &http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}
func validConsole(key string) bool {
	req, _ := http.NewRequest("GET", consoleURL+"/", nil)
	challenge := signed(key, "probe:/")
	req.Header.Set("X-HL-Probe", challenge)
	r, err := localClient().Do(req)
	if err != nil {
		return false
	}
	defer r.Body.Close()
	return r.StatusCode == 200 && matches(proof(key, "ready:"+challenge), r.Header.Get("X-HL-Ready"))
}
func seedService() error {
	key, err := readKey()
	if err != nil {
		return errors.New("无法打开服务管理授权，请使用安装时的账户")
	}
	if !waitConsole(key, 15*time.Second) {
		return errors.New("服务未就绪，未传入任何配置")
	}
	local := os.Getenv("LOCALAPPDATA")
	if local == "" {
		return errors.New("无法读取本账户的配置目录")
	}
	dir := filepath.Join(local, "HuiliuPortable")
	for _, filename := range []string{profileName, "channels.dat"} {
		p := filepath.Join(dir, filename)
		fi, e := os.Lstat(p)
		if os.IsNotExist(e) {
			continue
		}
		if e != nil || !fi.Mode().IsRegular() || isCaptionLink(fi) {
			return errors.New("旧配置无法读取，请在管理页配置通道")
		}
		c, e := loadConfig(p)
		if e != nil {
			return errors.New("旧配置与当前账户不匹配，请在管理页配置通道")
		}
		b, e := wrapSeed(key, c)
		if e != nil {
			return errors.New("无法准备配置")
		}
		resp, e := localClient().Post(consoleURL+"/_import", "application/octet-stream", bytes.NewReader(b))
		if e != nil {
			return errors.New("配置导入未确认，请核对管理页")
		}
		resp.Body.Close()
		if resp.StatusCode == 409 {
			fmt.Println("已保留原开机服务配置。")
			return nil
		}
		if resp.StatusCode != 204 {
			return errors.New("导入失败，桌面版原文件已保留")
		}
		fmt.Printf("已从当前 Windows 账户导入 %d 路通道。桌面版原文件已保留。\n", len(c.Channels))
		return nil
	}
	fmt.Println("未检测到当前账户的桌面版配置，请在管理页核对通道。")
	return nil
}

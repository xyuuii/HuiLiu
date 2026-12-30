package main

import (
	"context"
	"crypto/subtle"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

//go:embed index.html
var html string

const consolePort = 18687

func (a *app) state() any {
	guard := guardStatus(a.folder, time.Now())
	a.Lock()
	defer a.Unlock()
	list := a.cfg.public()
	st := make(map[string]status)
	for _, c := range list.Channels {
		v, ok := a.states[c.ID]
		if !ok {
			v = idle("启动中")
		}
		if !c.Enabled {
			v = idle("已停用")
		}
		st[c.ID] = v
	}
	return struct {
		Config
		Firewall  firewallStatus    `json:"firewall"`
		Service   bool              `json:"service"`
		Status    map[string]status `json:"status"`
		Hosts     []string          `json:"hosts"`
		FF        bool              `json:"ffmpeg"`
		Engine    string            `json:"engine"`
		Events    []string          `json:"events"`
		LoopAgeMs int64             `json:"loopAgeMs"`
		Guard     guardSnapshot     `json:"guard"`
	}{list, a.firewall.status, serviceKey != "", st, hosts(), a.ff != "", a.engine, append([]string{}, a.events...), a.loopAge(), guard}
}
func (a *app) apply(action string, b []byte) error {
	a.Lock()
	defer a.Unlock()
	next := a.cfg.clone()
	var in Channel
	if err := json.Unmarshal(b, &in); err != nil {
		return errors.New("无法解析表单，请检查数字格式")
	}
	i := next.index(in.ID)
	msg := ""
	switch action {
	case "settings":
		var s Settings
		if json.Unmarshal(b, &s) != nil {
			return errors.New("请检查网络设置")
		}
		if err := s.setRecorder(next.Settings); err != nil {
			return err
		}
		if err := s.validate(); err != nil {
			return err
		}
		if s == next.Settings {
			if a.firewall.status.State == "error" {
				a.queueFirewallLocked(false, false)
			}
			return nil
		}
		if s.Port != next.Port {
			addr := "127.0.0.1"
			if s.NVR != "" {
				addr = "0.0.0.0"
			}
			l, err := net.Listen("tcp4", net.JoinHostPort(addr, strconv.Itoa(s.Port)))
			if err != nil {
				return errors.New("RTSP 端口已占用或无权监听，已保留原设置")
			}
			l.Close()
		}
		next.Settings = s
		msg = "已保存录像机接入设置"
	case "save":
		in.Name = strings.TrimSpace(in.Name)
		var prev Channel
		if i >= 0 {
			prev = next.Channels[i]
		}
		if err := in.setSource(prev); err != nil {
			return err
		}
		in.Dest = strings.TrimSpace(in.Dest)
		in.Title = strings.TrimSpace(in.Title)
		in.DataFile = strings.Trim(strings.TrimSpace(in.DataFile), "\"")
		in.Detect, in.Recover, in.Seconds = false, false, 0
		in.SourceSaved = false
		in.DestSaved = false
		if i >= 0 && in.Dest == "" {
			in.Dest = prev.Dest
		}
		if in.Target != "rtmp" {
			in.Dest = ""
		}
		if in.needsFF() && a.ff == "" {
			return errors.New("未找到 FFmpeg，请先选择原画转发")
		}
		if i < 0 {
			next.Channels = append(next.Channels, in)
		} else {
			next.Channels[i] = in
		}
		msg = in.ID + " · 配置已保存"
	case "toggle", "restart", "delete":
		if i < 0 {
			return errors.New("找不到此通道，请刷新页面")
		}
		switch action {
		case "toggle":
			next.Channels[i].Enabled = in.Enabled
			msg = in.ID + " · 已停用"
			if in.Enabled {
				msg = in.ID + " · 正在启用"
			}
		case "restart":
			if !next.Channels[i].Enabled {
				return errors.New("请先启用通道")
			}
			msg = in.ID + " · 手动重连"
		case "delete":
			next.Channels = append(next.Channels[:i], next.Channels[i+1:]...)
			msg = in.ID + " · 已移除"
		}
	default:
		return errors.New("操作无效")
	}
	if err := next.validate(); err != nil {
		return err
	}
	if action != "restart" {
		if persist(a.cfgFile, next) != nil {
			return errors.New("配置未保存，原配置保持不变。请检查当前账户和目录权限")
		}
	} else {
		a.revisions[in.ID]++
	}
	if action == "delete" || action == "save" {
		delete(a.states, in.ID)
	}
	if action == "settings" {
		clear(a.states)
	}
	scopeChanged := scopeFor(next.Settings) != scopeFor(a.cfg.Settings)
	a.cfg = next
	if scopeChanged || action == "settings" && a.firewall.status.State == "error" {
		a.queueFirewallLocked(false, false)
	}
	a.logLocked(msg)
	select {
	case a.wake <- struct{}{}:
	default:
	}
	return nil
}
func (a *app) takeShot(ctx context.Context, body []byte) ([]byte, error) {
	var item struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(body, &item) != nil {
		return nil, errors.New("请选择通道")
	}
	a.Lock()
	i := a.cfg.index(item.ID)
	if i < 0 || !a.cfg.Channels[i].Enabled || !a.states[item.ID].Up || a.ff == "" {
		a.Unlock()
		return nil, errors.New("请等输入连接成功，并确认 FFmpeg 可用")
	}
	raw := localURL(a.cfg.Port, a.cfg.Channels[i].raw())
	a.Unlock()
	select {
	case a.shots <- struct{}{}:
		defer func() { <-a.shots }()
	default:
		return nil, errors.New("正在抓图，请稍后重试")
	}
	img, err := snapshot(ctx, a.ff, raw)
	if err != nil {
		return nil, errors.New("抓图超时或解码失败，请检查上游视频")
	}
	return img, nil
}
func (a *app) handler(host string) http.Handler {
	page := strings.ReplaceAll(html, "__TOKEN__", a.token)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'unsafe-inline'; style-src 'unsafe-inline'; img-src 'self' data: blob:; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'")
		if r.Host != host || r.Header.Get("Sec-Fetch-Site") == "cross-site" {
			http.Error(w, "local only", 403)
			return
		}
		if r.URL.Path == "/" && r.Method == "GET" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			io.WriteString(w, page)
			return
		}
		if !strings.HasPrefix(r.URL.Path, "/api/") || r.Method != "POST" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		fail := func(code int, msg string) { w.WriteHeader(code); json.NewEncoder(w).Encode(generic{"error": msg}) }
		if r.Header.Get("Origin") != "http://"+host || subtle.ConstantTimeCompare([]byte(r.Header.Get("X-Token")), []byte(a.token)) != 1 || !strings.HasPrefix(r.Header.Get("Content-Type"), "application/json") {
			fail(403, "本次会话已结束，请刷新页面")
			return
		}
		body, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 32768))
		if err != nil {
			fail(400, "请求过大")
			return
		}
		action := strings.TrimPrefix(r.URL.Path, "/api/")
		switch action {
		case "firewall":
			if err := a.retryFirewall(body); err != nil {
				fail(400, err.Error())
				return
			}
		case "logs":
			result, err := a.journalPage(body)
			if err != nil {
				fail(400, err.Error())
				return
			}
			json.NewEncoder(w).Encode(result)
			return
		case "snapshot":
			buf, err := a.takeShot(r.Context(), body)
			if err != nil {
				fail(400, err.Error())
				return
			}
			w.Header().Set("Content-Type", "image/jpeg")
			w.Write(buf)
			return
		case "state":
		case "guard":
			if err := a.controlGuard(body); err != nil {
				fail(400, err.Error())
				return
			}
		default:
			if err := a.apply(action, body); err != nil {
				fail(400, err.Error())
				return
			}
		}
		json.NewEncoder(w).Encode(a.state())
	})
}
func run() error {
	exe, err := os.Executable()
	if err != nil {
		return errors.New("Cannot find program folder")
	}
	root := filepath.Dir(exe)
	extension := ".exe"
	port := consolePort
	if runtime.GOOS == "darwin" {
		extension = ""
		if value, e := strconv.Atoi(os.Getenv("RELAY_TEST_PORT")); e == nil && value > 1024 && value < 65536 {
			port = value
		}
	}
	host := "127.0.0.1:" + strconv.Itoa(port)
	page := "http://" + host + "/"
	folder := filepath.Join(root, "data")
	if runtime.GOOS == "windows" {
		local := os.Getenv("LOCALAPPDATA")
		if local == "" && serviceKey == "" {
			return errors.New("LOCALAPPDATA is unavailable")
		}
		folder = filepath.Join(local, "HuiliuPortable")
	}
	if serviceKey != "" {
		folder = serviceFolder
	}
	if os.MkdirAll(folder, 0700) != nil {
		return errors.New("Cannot create local data folder")
	}
	if err := importLegacy(folder); err != nil {
		return errors.New("Cannot import old profile. Original file preserved.")
	}
	cfgFile := filepath.Join(folder, profileName)
	cfg, err := loadConfig(cfgFile)
	if err != nil {
		return errors.New("Cannot open saved profile using this account. Original file preserved.")
	}
	bin := filepath.Join(root, "bin")
	ff := filepath.Join(bin, "ffmpeg"+extension)
	if _, err := os.Stat(ff); err != nil {
		ff = ""
	}
	mtx := filepath.Join(bin, "mediamtx"+extension)
	if _, err := os.Stat(mtx); err != nil {
		return errors.New("Missing bin/mediamtx. Extract the entire ZIP first.")
	}
	l, err := net.Listen("tcp4", host)
	if err != nil {
		client := &http.Client{Timeout: time.Second, Transport: &http.Transport{}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
		if res, e := client.Get(page); e == nil {
			defer res.Body.Close()
			buf, _ := io.ReadAll(io.LimitReader(res.Body, 2500))
			if strings.Contains(string(buf), "汇流") {
				if len(os.Args) == 1 || os.Args[1] == "--managed" {
					launchPage(page)
				}
				return nil
			}
		}
		return errors.New("Local UI port is busy")
	}
	defer l.Close()
	fmt.Println("HuiLiu | RTSP + FFmpeg      " + page)
	fmt.Println("Keep this console open. Ctrl+C stops this relay.")
	if len(os.Args) == 1 || os.Args[1] == "--managed" {
		launchPage(page)
	}
	if err = setupJob(); err != nil {
		return errors.New("Could not initialize Windows child process supervision")
	}
	a := &app{cfg: cfg, cfgFile: cfgFile, folder: folder, mtx: mtx, ff: ff, engine: "等待启动", token: nonce(), states: map[string]status{}, revisions: map[string]int{}, wake: make(chan struct{}, 1), shots: make(chan struct{}, 1)}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	a.initJournal()
	defer a.closeJournal()
	a.startFirewall(ctx)
	a.heartbeat()
	var wg sync.WaitGroup
	wg.Add(1)
	go func() { defer wg.Done(); a.manage(ctx) }()
	select {
	case a.wake <- struct{}{}:
	default:
	}
	srv := http.Server{Handler: a.serviceAccess(a.handler(host), host, serviceKey), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 10 * time.Second, WriteTimeout: 20 * time.Second, IdleTimeout: 45 * time.Second}
	go func() { <-ctx.Done(); srv.Close() }()
	err = srv.Serve(l)
	cancel()
	wg.Wait()
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
func main() {
	if done, exit := serviceCommand(os.Args[1:]); done {
		os.Exit(exit)
	}
	if isGuard() {
		code := guardCLI(os.Args[1:])
		if code != 0 && len(os.Args) == 1 {
			launchError(code)
		}
		os.Exit(code)
	}
	if len(os.Args) == 2 && os.Args[1] == "--selftest" {
		fmt.Println("汇流 · 本机自检  |  不读取已保存的通道，不连接外部设备")
		if err := checkLocal(); err != nil {
			fmt.Println("自检未通过：", err)
			os.Exit(1)
		}
		fmt.Println("本机自检通过。真实摄像头和录像机需单独验证。")
		return
	}
	if runtime.GOOS == "windows" && len(os.Args) == 1 {
		openGuard()
		return
	}
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		if runtime.GOOS == "windows" {
			time.Sleep(10 * time.Second)
		}
		os.Exit(1)
	}
}

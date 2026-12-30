package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type status struct {
	Input   string `json:"input"`
	Output  string `json:"output"`
	Video   string `json:"video"`
	Caption string `json:"caption"`
	Warning string `json:"warning"`
	Up      bool   `json:"up"`
	Ready   bool   `json:"ready"`
}
type app struct {
	firewall firewallController
	journal  *eventJournal
	loopTime atomic.Pointer[time.Time]
	sync.Mutex
	cfg                                     Config
	cfgFile, folder, mtx, ff, engine, token string
	events                                  []string
	states                                  map[string]status
	revisions                               map[string]int
	wake                                    chan struct{}
	shots                                   chan struct{}
}

func (a *app) logLocked(line string) {
	a.recordLog(line)
	a.events = append([]string{time.Now().Format("15:04:05") + "  " + line}, a.events...)
	if len(a.events) > 75 {
		a.events = a.events[:75]
	}
}
func (a *app) log(line string) { a.Lock(); defer a.Unlock(); a.logLocked(line) }
func (a *app) setEngine(s string) {
	a.Lock()
	defer a.Unlock()
	if a.engine != s {
		a.logLocked("MediaMTX · " + s)
	}
	a.engine = s
}

type engine struct {
	media               *mediaJournal
	settings            Settings
	endpoint, pass, pub string
	cmd                 *exec.Cmd
	died                chan struct{}
	http                *http.Client
	folder              string
}
type generic = map[string]any

func freePort() (int, error) {
	l, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		return 0, e
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}
func baseConfig(s Settings, api int) generic {
	bind := "127.0.0.1"
	recorder := privateRecorder(s.NVR) && s.checkAuth() == nil
	if recorder {
		bind = "0.0.0.0"
	}
	users := []generic{
		{"user": "adminrelay", "pass": nonce(), "ips": []string{"127.0.0.1"}, "permissions": []generic{{"action": "api"}}},
		{"user": "any", "ips": []string{"127.0.0.1"}, "permissions": []generic{{"action": "read"}}},
		{"user": "relaypub", "pass": nonce(), "ips": []string{"127.0.0.1"}, "permissions": []generic{{"action": "publish"}}},
	}
	if recorder {
		reader := generic{"user": "any", "ips": []string{s.NVR}, "permissions": []generic{{"action": "read", "path": "~" + mountPattern}}}
		if s.NVRAuth {
			reader["user"] = s.NVRUser
			reader["pass"] = nonce()
		}
		users = append(users, reader)
	}
	cfg := generic{"logLevel": "warn", "api": true, "apiAddress": fmt.Sprintf("127.0.0.1:%d", api),
		"rtspAddress": fmt.Sprintf("%s:%d", bind, s.Port), "rtspTransports": []string{"tcp"},
		"moq": false, "webrtc": false, "rtmp": false, "hls": false, "srt": false, "authInternalUsers": users, "paths": generic{}}
	if recorder && s.NVRAuth {
		cfg["rtspAuthMethods"] = []string{"digest", "basic"}
	}
	if s.Port == 554 && recorder {
		cfg["rtspTransports"] = []string{"tcp", "udp"}
		cfg["rtpAddress"] = "0.0.0.0:30006"
		cfg["rtcpAddress"] = "0.0.0.0:30007"
	}
	return cfg
}
func (e *engine) call(method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, _ := json.Marshal(in)
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, e.endpoint+path, body)
	if err != nil {
		return err
	}
	req.SetBasicAuth("adminrelay", e.pass)
	req.Header.Set("Content-Type", "application/json")
	res, err := e.http.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	if res.StatusCode/100 != 2 {
		return fmt.Errorf("api %d", res.StatusCode)
	}
	if out != nil {
		return json.NewDecoder(io.LimitReader(res.Body, 4<<20)).Decode(out)
	}
	io.Copy(io.Discard, res.Body)
	return nil
}
func (e *engine) close() {
	if e.cmd != nil {
		e.cmd.Process.Kill()
		<-e.died
	}
	e.http.CloseIdleConnections()
	os.Remove(filepath.Join(e.folder, "server.yml"))
}
func (a *app) start(s Settings) (*engine, error) {
	if err := s.checkAuth(); err != nil {
		return nil, err
	}
	port, err := freePort()
	if err != nil {
		return nil, err
	}
	cfg := baseConfig(s, port)
	var media *mediaJournal
	if a.journal != nil {
		media = newMediaJournal(a.journal, s.NVR)
		cfg["logLevel"] = "info"
		cfg["logStructured"] = true
		cfg["logDestinations"] = []string{"stdout"}
	}
	key := nonce()
	pub := nonce()
	b, _ := json.Marshal(cfg)
	file := filepath.Join(a.folder, "server.yml")
	if err = os.WriteFile(file, b, 0600); err != nil {
		return nil, err
	}
	cmd := exec.Command(a.mtx, file)
	cmd.Dir = a.folder
	prepCmd(cmd)
	if media != nil {
		cmd.Stdout = media
		cmd.Stderr = media
	}
	for _, v := range os.Environ() {
		if !strings.HasPrefix(strings.ToUpper(v), "MTX_") && !strings.HasPrefix(strings.ToUpper(v), "RTSP_") {
			cmd.Env = append(cmd.Env, v)
		}
	}
	cmd.Env = append(cmd.Env, "MTX_AUTHINTERNALUSERS_0_PASS="+key, "MTX_AUTHINTERNALUSERS_2_PASS="+pub)
	// Keep real credentials out of server.yml, arguments and logs.
	if s.NVRAuth {
		cmd.Env = append(cmd.Env, "MTX_AUTHINTERNALUSERS_3_PASS="+s.NVRPassword)
	}
	if err = cmd.Start(); err != nil {
		return nil, err
	}
	e := &engine{media: media, settings: s, endpoint: fmt.Sprintf("http://127.0.0.1:%d/v3/", port), pass: key, pub: pub, cmd: cmd, died: make(chan struct{}), folder: a.folder, http: &http.Client{Timeout: 1800 * time.Millisecond, Transport: &http.Transport{MaxIdleConnsPerHost: 3}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	go func() { cmd.Wait(); close(e.died) }()
	for n := 0; n < 40; n++ {
		select {
		case <-e.died:
			e.close()
			return nil, errors.New("启动失败，请检查 RTSP 端口或程序文件")
		case <-time.After(time.Millisecond * 125):
		}
		if e.call("GET", "paths/list", nil, nil) == nil {
			return e, nil
		}
	}
	e.close()
	return nil, errors.New("本机控制接口未就绪")
}

type pathInfo struct {
	Name                     string
	Online, Available, Ready bool
	BytesReceived            uint64
	ReaderCount              int
	Readers                  []json.RawMessage
	Source                   *struct{ LastError string }
}

// A static source can be online while its upstream is unavailable.
func (p pathInfo) up() bool { return p.Available || p.Ready }
func (p pathInfo) reason() string {
	if p.Source == nil || p.Source.LastError == "" {
		return ""
	}
	s := strings.ToLower(p.Source.LastError)
	switch {
	case strings.Contains(s, "401") || strings.Contains(s, "403"):
		return "上游拒绝访问，请核对账号和权限"
	case strings.Contains(s, "404"):
		return "上游找不到该通道，请核对路径"
	case strings.Contains(s, "timeout"):
		return "拉流超时，正在重试"
	case strings.Contains(s, "461"):
		return "源设备不支持此传输方式，可尝试自动"
	default:
		return "连接中断，正在重试"
	}
}

type worker struct {
	c         Channel
	rev       int
	stop      context.CancelFunc
	wg        sync.WaitGroup
	video     atomic.Value
	progress  atomic.Bool
	fail      atomic.Bool
	caption   string
	lastReset time.Time
	since     time.Time
}

func (w *worker) spawn(ctx context.Context, fn func(context.Context)) {
	w.wg.Add(1)
	go func() { defer w.wg.Done(); fn(ctx) }()
}
func (w *worker) shutdown(e *engine) {
	w.stop()
	w.wg.Wait()
	defer e.media.route(w.c, true)
	e.call("DELETE", "config/paths/delete/"+w.c.raw(), nil, nil)
	if w.c.Mode != "copy" && w.c.Target == "rtsp" {
		e.call("DELETE", "config/paths/delete/"+w.c.mount(), nil, nil)
	}
	if w.c.Mode == "overlay" {
		cleanCaption(e.folder, w.c.ID)
	}
}
func cleanCaption(folder, id string) {
	dir := filepath.Join(folder, id)
	for _, name := range []string{"title.txt", "live.txt"} {
		os.Remove(filepath.Join(dir, name))
	}
	os.Remove(dir)
}
func startChannel(parent context.Context, a *app, e *engine, c Channel, rev int) (*worker, error) {
	if c.needsFF() && a.ff == "" {
		return nil, errors.New("缺少 FFmpeg，请检查 bin 文件夹")
	}
	dir := filepath.Join(a.folder, c.ID)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, errors.New("无法创建通道目录")
	}
	ctx, cancel := context.WithCancel(parent)
	w := &worker{c: c, rev: rev, stop: cancel, since: time.Now()}
	w.video.Store("off")
	if c.Mode == "overlay" {
		label, err := syncCaption(c, dir, time.Now())
		if err != nil {
			cancel()
			return nil, errors.New("无法准备叠字缓存")
		}
		w.caption = label
	}
	if c.Mode != "copy" && c.Target == "rtsp" {
		if e.call("POST", "config/paths/replace/"+c.mount(), generic{"source": "publisher", "overridePublisher": false}, nil) != nil {
			cancel()
			return nil, errors.New("无法注册输出路径")
		}
	}
	e.media.route(c, false)
	if e.call("POST", "config/paths/replace/"+c.raw(), generic{"source": c.Source, "rtspTransport": c.Transport, "sourceOnDemand": false}, nil) != nil {
		w.shutdown(e)
		return nil, errors.New("无法注册视频源，请检查 RTSP 地址格式")
	}
	input := localURL(e.settings.Port, c.raw())
	if c.shared() {
		w.video.Store("checking")
	}
	if c.Mode != "copy" {
		dest := c.Dest
		if c.Target == "rtsp" {
			dest = fmt.Sprintf("rtsp://relaypub:%s@127.0.0.1:%d/%s", e.pub, e.settings.Port, c.mount())
		}
		args := relayArgs(c, input, dest)
		w.spawn(ctx, func(ctx context.Context) { w.publish(ctx, dir, a.ff, args) })
	}
	if c.Detect && !c.shared() {
		w.video.Store("checking")
		w.spawn(ctx, func(ctx context.Context) {
			watchVideo(ctx, a.ff, input, c.Seconds, func(s string) { w.video.Store(s) })
		})
	}
	return w, nil
}
func (w *worker) publish(ctx context.Context, dir, ff string, args []string) {
	for ctx.Err() == nil {
		w.publishOnce(ctx, dir, ff, args)
		w.progress.Store(false)
		if ctx.Err() != nil {
			return
		}
		w.fail.Store(true)
		if w.c.shared() {
			w.video.Store("error")
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(5 * time.Second):
		}
	}
}

// The independent detection output is raw grayscale on stdout. The main
// stream travels over RTSP or RTMP. Only progress counters are read from stderr.
type monitorWriter struct {
	worker *worker
	data   [grayFrameSize]byte
	used   int
	det    blackDetector
}

func (m *monitorWriter) Write(buf []byte) (int, error) {
	n := len(buf)
	for len(buf) > 0 {
		k := copy(m.data[m.used:], buf)
		m.used += k
		buf = buf[k:]
		if m.used == len(m.data) {
			m.worker.video.Store(m.det.sample(time.Now(), blackFrame(m.data[:])))
			m.used = 0
		}
	}
	return n, nil
}
func (w *worker) publishOnce(parent context.Context, dir, ff string, args []string) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	cmd := exec.CommandContext(ctx, ff, args...)
	cmd.Dir = dir
	prepCmd(cmd)
	var r io.ReadCloser
	var err error
	if w.c.shared() {
		w.video.Store("checking")
		stream := &monitorWriter{worker: w, det: blackDetector{threshold: time.Duration(w.c.Seconds) * time.Second, state: "checking"}}
		cmd.Stdout = stream
		r, err = cmd.StderrPipe()
	} else {
		r, err = cmd.StdoutPipe()
	}
	if err != nil || cmd.Start() != nil {
		return
	}
	timeout := time.AfterFunc(30*time.Second, cancel)
	defer timeout.Stop()
	sc := bufio.NewScanner(r)
	var last int64
	for sc.Scan() {
		if v, ok := strings.CutPrefix(sc.Text(), "frame="); ok {
			count, _ := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
			if count > last {
				last = count
				w.progress.Store(true)
				w.fail.Store(false)
				timeout.Reset(20 * time.Second)
			}
		}
	}
	cancel()
	cmd.Wait()
}
func (a *app) update(id string, st status) {
	a.Lock()
	defer a.Unlock()
	prev, existed := a.states[id]
	if !existed || prev.Up != st.Up {
		if existed && prev.Up && !st.Up {
			a.logLocked(id + " · 摄像头连接中断，正在重试")
		} else if existed && !prev.Up && st.Up && prev.Input == "断流重试" {
			a.logLocked(id + " · 摄像头已重新连接，画面恢复")
		} else {
			a.logLocked(id + " · " + st.Input)
		}
	}
	if prev.Video != st.Video {
		switch st.Video {
		case "black":
			a.logLocked(id + " · 检测到连续黑屏")
		case "ok":
			if prev.Video == "black" || prev.Video == "no_frames" || prev.Video == "error" {
				a.logLocked(id + " · 原画已恢复")
			}
		case "no_frames":
			a.logLocked(id + " · 超时未解码出画面")
		}
	}
	if prev.Warning != st.Warning && st.Warning != "" {
		a.logLocked(id + " · " + st.Warning)
	}
	if prev.Ready != st.Ready || prev.Output != st.Output {
		a.logLocked(id + " · " + st.Output)
	}
	if prev.Caption != st.Caption && st.Caption != "" && !strings.Contains(st.Caption, "更新") {
		a.logLocked(id + " · " + st.Caption)
	}
	a.states[id] = st
}
func idle(label string) status { return status{Input: label, Output: "未输出", Video: "off"} }
func (a *app) manage(ctx context.Context) {
	var e *engine
	jobs := map[string]*worker{}
	retry := map[string]time.Time{}
	lastRecovery := map[string]time.Time{}
	clean := func() {
		for _, w := range jobs {
			w.stop()
		}
		for _, w := range jobs {
			w.wg.Wait()
			if w.c.Mode == "overlay" {
				cleanCaption(a.folder, w.c.ID)
			}
		}
		if e != nil {
			e.close()
			e = nil
		}
		clear(jobs)
		clear(retry)
		a.Lock()
		clear(a.states)
		a.Unlock()
	}
	defer clean()
	tick := time.NewTicker(2 * time.Second)
	defer tick.Stop()
	var next time.Time
	var misses int
	for {
		select {
		case <-ctx.Done():
			return
		case <-a.wake:
			next = time.Time{}
		case <-tick.C:
		}
		a.heartbeat()
		a.Lock()
		cfg := a.cfg.clone()
		waitRule := a.firewall.status.State == "checking" && cfg.NVR != ""
		rev := make(map[string]int)
		active := 0
		for _, c := range cfg.Channels {
			rev[c.ID] = a.revisions[c.ID]
			if c.Enabled {
				active++
			}
		}
		a.Unlock()
		if e != nil && (e.settings != cfg.Settings || active == 0) {
			clean()
		}
		if active == 0 {
			a.setEngine("等待启动")
			continue
		}
		if e == nil {
			if waitRule {
				a.setEngine("正在核对防火墙")
				continue
			}
			if time.Now().Before(next) {
				continue
			}
			a.setEngine("正在启动")
			var err error
			e, err = a.start(cfg.Settings)
			if err != nil {
				a.setEngine("启动失败，检查端口和程序文件 · 10 秒后重试")
				next = time.Now().Add(10 * time.Second)
				continue
			}
			misses = 0
			a.setEngine("运行中")
		}
		select {
		case <-e.died:
			clean()
			a.setEngine("服务已退出，正在重启")
			continue
		default:
		}
		for id, w := range jobs {
			a.heartbeat()
			i := cfg.index(id)
			if i < 0 || w.c != cfg.Channels[i] || rev[id] != w.rev {
				w.shutdown(e)
				delete(jobs, id)
				delete(retry, id)
				delete(lastRecovery, id)
				a.Lock()
				delete(a.states, id)
				a.Unlock()
			}
		}
		for _, c := range cfg.Channels {
			if !c.Enabled || jobs[c.ID] != nil || time.Now().Before(retry[c.ID]) {
				continue
			}
			a.heartbeat()
			w, err := startChannel(ctx, a, e, c, rev[c.ID])
			if err != nil {
				st := idle("配置失败")
				st.Warning = err.Error()
				a.update(c.ID, st)
				retry[c.ID] = time.Now().Add(10 * time.Second)
				continue
			}
			jobs[c.ID] = w
		}
		var data struct{ Items []pathInfo }
		if e.call("GET", "paths/list?itemsPerPage=1000", nil, &data) != nil {
			misses++
			a.setEngine("控制接口暂不可用")
			if misses >= 3 {
				clean()
			}
			continue
		}
		misses = 0
		a.setEngine("运行中")
		stats := make(map[string]pathInfo)
		for _, p := range data.Items {
			stats[p.Name] = p
		}
		for id, w := range jobs {
			a.heartbeat()
			c := w.c
			src := stats[c.raw()]
			st := status{Up: src.up(), Video: w.video.Load().(string), Input: "连接中", Output: "等待视频源"}
			if st.Up {
				st.Input = "已连接"
				if c.Target == "rtsp" {
					st.Ready = stats[c.mount()].up()
					if st.Ready {
						st.Output = "RTSP 已就绪"
						if count := max(stats[c.mount()].ReaderCount, len(stats[c.mount()].Readers)); count > 0 {
							st.Output = fmt.Sprintf("已连接 %d 个读者", count)
						}
					} else {
						st.Output = "正在处理"
					}
				} else {
					st.Ready = w.progress.Load()
					if st.Ready {
						st.Output = "RTMP 推流中"
					} else {
						st.Output = "等待推流"
					}
				}
				if !st.Ready && w.fail.Load() {
					st.Warning = "FFmpeg 输出失败，正在重试。请核对目标地址和编码"
				}
			} else {
				st.Warning = src.reason()
				if time.Since(w.since) > 10*time.Second || st.Warning != "" {
					st.Input = "断流重试"
				}
				if c.Detect {
					st.Video = "checking"
				}
			}
			if c.Mode == "overlay" {
				caption, err := syncCaption(c, filepath.Join(a.folder, id), time.Now())
				if err != nil {
					caption = "叠字缓存写入失败"
					w.shutdown(e)
					delete(jobs, id)
					st.Ready = false
					st.Output = "叠字异常，已暂停"
					st.Warning = caption
				}
				st.Caption = caption
			}
			a.update(id, st)
			if st.Video == "black" && c.Recover && time.Since(lastRecovery[id]) >= 5*time.Minute && jobs[id] != nil {
				a.log(id + " · 黑屏触发单路重连，5 分钟内不重复")
				lastRecovery[id] = time.Now()
				w.shutdown(e)
				delete(jobs, id)
			}
		}
	}
}

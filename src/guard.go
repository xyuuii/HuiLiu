package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const (
	guardInterval = 5 * time.Second
	guardHung     = 30 * time.Second
	guardGrace    = 90 * time.Second
	guardCooldown = 5 * time.Minute
	guardStable   = 10 * time.Second
)

type guardPolicy struct {
	pid                                        int
	seen, failed, uncertain, notBefore, stable time.Time
	confirmed                                  bool
	misses                                     int
	starts                                     []time.Time
	fault                                      string
	hasRun                                     bool
}

func (p *guardPolicy) resetChecks() {
	p.misses = 0
	p.failed = time.Time{}
	p.stable = time.Time{}
}
func (p *guardPolicy) stalled(pid int, alive bool, t time.Time) bool {
	if p.pid != pid {
		p.pid = pid
		p.seen = t
		p.confirmed = false
		p.resetChecks()
	}
	if alive {
		p.confirmed = true
		p.misses = 0
		p.failed = time.Time{}
		return false
	}
	p.stable = time.Time{}
	if p.misses == 0 {
		p.failed = t
	}
	p.misses++
	return p.misses >= 5 && t.Sub(p.failed) >= guardHung && (p.confirmed || t.Sub(p.seen) >= guardGrace)
}
func (p *guardPolicy) allowed(t time.Time) bool {
	for len(p.starts) > 0 && t.Sub(p.starts[0]) >= guardCooldown {
		p.starts = p.starts[1:]
	}
	return !t.Before(p.notBefore) && len(p.starts) < 3
}
func (p *guardPolicy) attempt(t time.Time) {
	p.starts = append(p.starts, t)
	p.notBefore = t.Add(time.Duration(1<<(len(p.starts)-1)) * guardInterval)
}

type supervisor struct {
	dir, exe string
	port     int
	policy   guardPolicy
	status   guardSnapshot
	launch   func() error
	find     func(string, int) (relayProcess, error)
	probe    func(context.Context, int) probeResult
	required bool
}

func (g *supervisor) note(message string) {
	g.status.Last = time.Now().Format("15:04:05") + " " + message
	guardLog(g.dir, message)
}
func (g *supervisor) fault(reason string, t time.Time) {
	if g.policy.fault != "" {
		return
	}
	g.policy.fault = reason
	g.policy.stable = time.Time{}
	g.note(reason)
}
func (g *supervisor) healthy(r probeResult, t time.Time) {
	p := &g.policy
	g.status.State = "守护中 · " + r.Reason
	if p.fault == "" {
		return
	}
	if !r.Healthy || r.Active <= 0 || r.Ready != r.Active {
		p.stable = time.Time{}
		if r.Active == 0 {
			p.fault = ""
		}
		return
	}
	if p.stable.IsZero() {
		p.stable = t
		return
	}
	if t.Sub(p.stable) < guardStable {
		return
	}
	g.note("主程序及启用通道恢复就绪")
	p.fault = ""
	p.stable = time.Time{}
}
func (g *supervisor) valid() bool {
	info, e := os.Lstat(g.exe)
	if e != nil || !info.Mode().IsRegular() || isCaptionLink(info) {
		return false
	}
	path := filepath.Join(g.dir, profileName)
	if _, err := os.Stat(path); err == nil {
		g.required = true
	} else if g.required || !os.IsNotExist(err) {
		return false
	}
	_, err := loadConfig(path)
	return err == nil
}
func (g *supervisor) step(ctx context.Context, t time.Time) {
	s, p := &g.status, &g.policy
	prev := s.State
	defer func() {
		if s.State != prev {
			guardLog(g.dir, s.State)
		}
	}()
	s.Active, s.Ready, s.Manager, s.Live = 0, 0, 0, false
	s.Paused = guardPaused(g.dir)
	if s.Paused {
		// Keep the previous backoff, but never reconnect during maintenance.
		p.pid = 0
		p.fault = ""
		p.hasRun = false
		p.resetChecks()
		p.uncertain = time.Time{}
		s.State = "已暂停自动重启"
		return
	}
	proc, err := g.find(g.exe, g.port)
	if proc != nil {
		defer proc.Close()
	}
	if err != nil {
		p.resetChecks()
		if p.uncertain.IsZero() {
			p.uncertain = t
		}
		if t.Sub(p.uncertain) >= guardHung {
			g.fault("无法确认主程序身份", t)
		}
		s.State = "进程或管理端口归属不明，未操作"
		return
	}
	p.uncertain = time.Time{}
	if proc != nil {
		s.Manager = proc.PID()
		p.hasRun = true
		r := g.probe(ctx, g.port)
		s.Ready, s.Active, s.Live = r.Ready, r.Active, r.Alive
		hung := p.stalled(proc.PID(), r.Alive, t)
		if r.Alive {
			if r.Active > 0 {
				g.required = true
			}
			g.healthy(r, t)
			return
		}
		s.State = "等待管理器响应"
		if !hung {
			return
		}
		if !p.allowed(t) {
			g.fault("主程序持续无响应", t)
			s.State = "正在限制重启频率"
			return
		}
		if !g.valid() {
			s.State = "程序或配置不可用，已保留当前进程"
			g.fault("主程序持续无响应", t)
			return
		}
		// A final independent probe and pause check close the gap between a
		// transient timeout and recovery. Kill() revalidates the held process.
		if ctx.Err() != nil || guardPaused(g.dir) {
			return
		}
		if r2 := g.probe(ctx, g.port); r2.Alive {
			p.stalled(proc.PID(), true, t)
			s.State = "管理器重新响应"
			return
		}
		if ctx.Err() != nil || guardPaused(g.dir) {
			return
		}
		g.fault("主程序持续无响应", t)
		if proc.Kill() != nil {
			s.State = "未终止进程，等待重新核验"
			p.notBefore = t.Add(15 * time.Second)
			return
		}
		s.State = "已结束无响应的汇流，等待释放端口"
		p.pid = 0
		p.resetChecks()
		return
	}
	p.pid = 0
	p.resetChecks()
	if p.hasRun {
		g.fault("主程序已退出", t)
	}
	if !p.allowed(t) {
		s.State = "正在限制重启频率"
		return
	}
	if !g.valid() {
		s.State = "无法读取程序或配置，保留原文件"
		g.fault("主程序启动失败", t)
		return
	}
	// Probe again after reading the protected profile. A user or a second
	// launcher might already have started the manager.
	other, e := g.find(g.exe, g.port)
	if other != nil {
		other.Close()
	}
	if e != nil || other != nil || ctx.Err() != nil || guardPaused(g.dir) {
		s.State = "等待复核进程"
		return
	}
	isRestart := p.hasRun || p.fault != ""
	if isRestart {
		p.attempt(t)
	}
	if g.launch() != nil {
		if !isRestart {
			p.attempt(t)
		}
		s.State = "启动失败，稍后重试"
		g.fault("主程序启动失败", t)
		return
	}
	if isRestart {
		s.Restarts++
		g.note("已重新启动汇流，等待通道就绪")
	} else {
		g.note("已启动汇流")
	}
	p.hasRun = true
	s.State = "启动中"
}
func (g *supervisor) watch(ctx context.Context) {
	s := &g.status
	s.Online = true
	s.Guard = os.Getpid()
	defer func() {
		s.Online = false
		s.State = "守护已退出"
		s.write(g.dir, time.Now())
		guardLog(g.dir, s.State)
	}()

	tick := time.NewTicker(guardInterval)
	defer tick.Stop()
	for ctx.Err() == nil {
		g.step(ctx, time.Now())
		if s.write(g.dir, time.Now()) != nil {
			fmt.Println("无法保存守护状态，请检查磁盘空间")
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}

var role = "manager"

func isGuard() bool {
	if runtime.GOOS == "windows" {
		return role == "guard"
	}
	exe, err := os.Executable()
	if err != nil {
		return false
	}
	return strings.EqualFold(strings.TrimSuffix(filepath.Base(exe), filepath.Ext(exe)), "HuiLiuGuard")
}
func guardCLI(args []string) int {
	self, err := os.Executable()
	if err != nil {
		return 2
	}
	root := filepath.Dir(self)
	dir, exe, port := filepath.Join(root, "data"), filepath.Join(root, "relay"), consolePort
	if runtime.GOOS == "windows" {
		local := os.Getenv("LOCALAPPDATA")
		if local == "" {
			return 2
		}
		dir = filepath.Join(local, "HuiliuPortable")
		root = filepath.Join(root, "app")
		exe = filepath.Join(root, "HuiLiu.exe")
	} else {
		// Local isolation harness only. No default listener or remote configuration.
		n, e := strconv.Atoi(os.Getenv("RELAY_TEST_PORT"))
		if e != nil || n < 1025 || n > 65535 {
			return 2
		}
		port = n
	}
	if os.MkdirAll(dir, 0700) != nil || len(args) > 1 {
		return 2
	}
	mode := ""
	if len(args) != 0 {
		mode = args[0]
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	switch mode {
	case "--pause", "--resume":
		if setGuardPause(dir, mode == "--pause") != nil {
			return 2
		}
		fmt.Println("Guard paused:", guardPaused(dir))
		if mode == "--pause" || guardStatus(dir, time.Now()).Online {
			return 0
		}
		mode = "--no-browser"
	case "--status":
		s := guardStatus(dir, time.Now())
		json.NewEncoder(os.Stdout).Encode(s)
		if !s.Online {
			return 1
		}
		return 0
	case "--check", "--adopt":
		p, e := findRelay(exe, port)
		if p != nil {
			defer p.Close()
		}
		if e != nil || p == nil {
			fmt.Println("No unambiguous relay process")
			return 3
		}
		r := probeRelay(ctx, port)
		fmt.Printf("HuiLiu pid=%d alive=%t active=%d ready=%d paused=%t\n", p.PID(), r.Alive, r.Active, r.Ready, guardPaused(dir))
		if !r.Alive || !r.Healthy || guardPaused(dir) {
			return 4
		}
		if mode == "--check" {
			return 0
		}
		p.Close()
	case "", "--no-browser":
	default:
		return 2
	}
	if mode == "" {
		for _, path := range []string{exe, filepath.Join(root, "bin", "mediamtx.exe"), filepath.Join(root, "bin", "ffmpeg.exe")} {
			if runtime.GOOS == "windows" {
				if fi, err := os.Stat(path); err != nil || !fi.Mode().IsRegular() {
					return 6
				}
			}
		}
		if guardPaused(dir) && !guardStatus(dir, time.Now()).Online {
			if !confirmResume() {
				return 0
			}
			if setGuardPause(dir, false) != nil {
				return 2
			}
		}
	}
	release, e := lockGuard(root)
	if e != nil {
		if guardStatus(dir, time.Now()).Online {
			if mode == "" {
				proc, err := findRelay(exe, port)
				if proc != nil {
					proc.Close()
				}
				if err != nil {
					return 5
				}
				if proc == nil && guardPaused(dir) {
					if confirmResume() {
						if setGuardPause(dir, false) != nil {
							return 2
						}
						waitForManager(exe, port)
					}
					return 0
				}
			}
			fmt.Println("Guard already running")
			if mode == "" {
				launchPage("http://127.0.0.1:" + strconv.Itoa(port) + "/")
			}
			return 0
		}
		return 5
	}
	defer release()
	if err := importLegacy(dir); err != nil {
		return 7
	}
	g := &supervisor{dir: dir, exe: exe, port: port, find: findRelay, probe: probeRelay}
	_, err = os.Stat(filepath.Join(dir, profileName))
	g.required = err == nil
	open := mode == ""
	if mode == "--adopt" {
		g.policy.hasRun = true
		g.required = true
	}
	if open {
		cur, err := findRelay(exe, port)
		if err != nil {
			return 5
		}
		if cur == nil && !g.valid() {
			return 7
		}
		if cur != nil {
			cur.Close()
			launchPage("http://127.0.0.1:" + strconv.Itoa(port) + "/")
			open = false
		}
	}
	g.launch = func() error {
		flags := []string{"--no-browser"}
		if open {
			flags = []string{"--managed"}
		}
		cmd := exec.Command(exe, flags...)
		cmd.Dir = root
		guardStart(cmd)
		if err := cmd.Start(); err != nil {
			return err
		}
		go cmd.Wait()
		open = false
		return nil
	}
	fmt.Println("HuiLiuGuard | Ctrl+C stops supervision only. Management: http://127.0.0.1:" + strconv.Itoa(port) + "/")
	g.note("独立守护已启动")
	g.watch(ctx)
	return 0
}

func waitForManager(exe string, port int) {
	for i := 0; i < 30; i++ {
		time.Sleep(500 * time.Millisecond)
		p, err := findRelay(exe, port)
		if p != nil {
			p.Close()
			if err == nil && probeRelay(context.Background(), port).Alive {
				launchPage("http://127.0.0.1:" + strconv.Itoa(port) + "/")
				return
			}
		}
	}
	launchError(8)
}

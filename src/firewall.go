package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"runtime"
	"slices"
	"strconv"
	"time"
)

type firewallStatus struct {
	State     string `json:"state"`
	Message   string `json:"message"`
	AutoBlock bool   `json:"autoBlock,omitempty"`
}
type inbound struct {
	host, remote string
	port         int
}

func scopeFor(s Settings) inbound {
	if s.NVR == "" {
		return inbound{}
	}
	return inbound{s.Host, s.NVR, s.Port}
}
func (r inbound) allowed() bool {
	return privateRecorder(r.host) && privateRecorder(r.remote) && r.host != r.remote && validRTSPPort(r.port)
}
func (r inbound) live() bool {
	h := hosts()
	return r.allowed() && slices.Contains(h, r.host) && !slices.Contains(h, r.remote)
}
func (r inbound) args(resolve bool) []string {
	if r == (inbound{}) {
		return []string{"clear"}
	}
	op := "allow"
	if resolve {
		op = "resolve"
	}
	return []string{op, r.host, r.remote, strconv.Itoa(r.port)}
}
func decodeScope(v []string) (inbound, bool, error) {
	if len(v) == 1 && v[0] == "clear" {
		return inbound{}, false, nil
	}
	if len(v) == 4 && (v[0] == "allow" || v[0] == "resolve") {
		port, e := strconv.Atoi(v[3])
		rule := inbound{v[1], v[2], port}
		if e == nil && strconv.Itoa(port) == v[3] && rule.allowed() {
			return rule, v[0] == "resolve", nil
		}
	}
	return inbound{}, false, errors.New("防火墙请求无效")
}

const (
	fwOK           = 0
	fwFailed       = 20
	fwDenied       = 21
	fwBusy         = 22
	fwOffline      = 23
	fwBlocked      = 24
	fwPolicy       = 25
	fwConflict     = 26
	fwAutoBlock    = 27
	fwMissing      = 28
	fwNotInstalled = 29
	fwProgram      = 30
	fwDisabled     = 31
	fwCheckFailed  = 32
)

func resultFirewall(r inbound, code int) firewallStatus {
	if code == fwOK {
		if r.remote == "" {
			return firewallStatus{State: "idle", Message: "本目录无汇流放行规则"}
		}
		return firewallStatus{State: "ok", Message: fmt.Sprintf("已为录像机 %s 放行本机 %s 的 TCP %d", r.remote, r.host, r.port)}
	}
	msg := map[int]string{
		fwDenied:       "未获得 Windows 管理员授权，请重试",
		fwBusy:         "配置超时或正在被占用，请重试",
		fwOffline:      "电脑 IP 暂不可用，请检查网卡或重新选择电脑 IP",
		fwBlocked:      "存在其他入站阻止规则，请联系网管核对",
		fwPolicy:       "Windows 策略限制本机放行规则，请联系网管",
		fwConflict:     "检测到冲突规则，已保留其他设置，请联系网管",
		fwAutoBlock:    "Windows 曾自动阻止本目录的媒体程序",
		fwNotInstalled: "无法启动开机服务的防火墙组件，请检查服务安装",
		fwProgram:      "媒体程序路径或校验不符，请重新解压完整软件包",
		fwDisabled:     "当前网络未启用 Windows 防火墙，无法确认放行状态",
		fwCheckFailed:  "无法核验防火墙状态，请使用连接检查工具",
	}[code]
	if msg == "" {
		msg = "防火墙配置失败，请重试或使用连接检查工具"
	}
	if r.remote == "" {
		msg = "旧规则清理未确认。" + msg
	}
	return firewallStatus{State: "error", Message: msg, AutoBlock: code == fwAutoBlock && r.remote != ""}
}

// All state and requests are guarded by app.Mutex. The OS operation runs on
// one separate worker, never while holding that mutex or delaying heartbeats.
type firewallController struct {
	status   firewallStatus
	wake     chan struct{}
	rev      uint64
	resolve  bool
	startup  bool
	syncRule func(context.Context, inbound, bool, bool) int
}

func (a *app) queueFirewallLocked(startup, resolve bool) {
	f := &a.firewall
	if f.wake == nil {
		return
	}
	f.rev++
	f.resolve = resolve
	f.startup = startup
	f.status = firewallStatus{State: "checking", Message: "正在核对 Windows 防火墙"}
	if a.cfg.NVR == "" {
		f.status.Message = "正在核对并清理旧规则"
	}
	select {
	case f.wake <- struct{}{}:
	default:
	}
}
func (a *app) startFirewall(ctx context.Context) {
	f := &a.firewall
	if runtime.GOOS != "windows" {
		f.status = firewallStatus{State: "unsupported", Message: "仅 Windows 版支持自动配置"}
		return
	}
	f.wake = make(chan struct{}, 1)
	f.syncRule = platformFirewall
	f.status = firewallStatus{State: "idle", Message: "仅本机取流"}
	if _, err := os.Stat(a.cfgFile); a.cfg.NVR != "" || err == nil {
		a.queueFirewallLocked(true, false)
	}
	go a.runFirewall(ctx)
}
func (a *app) retryFirewall(body []byte) error {
	var in struct {
		Resolve bool `json:"resolveAutoBlock"`
	}
	if json.Unmarshal(body, &in) != nil {
		return errors.New("请刷新防火墙状态")
	}
	a.Lock()
	defer a.Unlock()
	if a.firewall.wake == nil {
		return errors.New("当前系统不支持 Windows 防火墙设置")
	}
	if a.firewall.status.State == "checking" {
		return nil
	}
	if in.Resolve && (!a.firewall.status.AutoBlock || a.cfg.NVR == "") {
		return errors.New("阻止规则状态已变化，请先重新检查")
	}
	a.queueFirewallLocked(false, in.Resolve)
	return nil
}
func (a *app) runFirewall(ctx context.Context) {
	f := &a.firewall
	var backoff <-chan time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-f.wake:
		case <-backoff:
			a.Lock()
			if f.status.State == "error" {
				a.queueFirewallLocked(true, false)
			}
			a.Unlock()
			backoff = nil
			continue
		}
		backoff = nil
		a.Lock()
		rev, r, resolve, startup := f.rev, scopeFor(a.cfg.Settings), f.resolve, f.startup
		a.Unlock()
		code := f.syncRule(ctx, r, resolve, startup)
		if ctx.Err() != nil {
			return
		}
		a.Lock()
		if f.rev == rev {
			f.status = resultFirewall(r, code)
			prefix := "防火墙 · "
			if f.status.State == "error" {
				prefix = "防火墙配置失败 · "
			}
			a.logLocked(prefix + f.status.Message)
			if code == fwOffline || (serviceKey != "" && (code == fwBusy || code == fwFailed || code == fwNotInstalled)) {
				backoff = time.After(time.Minute)
			}
			select {
			case a.wake <- struct{}{}:
			default:
			}
		}
		a.Unlock()
	}
}

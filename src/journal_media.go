package main

import (
	"bytes"
	"encoding/json"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"sync"
	"time"
)

// Decode JSON directly from MediaMTX's pipe. No raw server line, RTSP URL,
// credentials, arbitrary path or remote error text is written to the journal.
type mediaJournal struct {
	j        *eventJournal
	nvr      string
	buf      []byte
	skip     bool
	routesMu sync.RWMutex
	paths    map[string]journalRoute
	sessions map[string]journalPeer
	clients  map[string]*journalPeer
	retry    map[string]time.Time
}
type journalPeer struct {
	ip, addr, id string
	read, failed bool
}
type journalRoute struct{ id, ip string }

func newMediaJournal(j *eventJournal, nvr string) *mediaJournal {
	return &mediaJournal{j: j, nvr: nvr, paths: make(map[string]journalRoute), sessions: make(map[string]journalPeer), clients: make(map[string]*journalPeer), retry: make(map[string]time.Time)}
}

func journalIP(c Channel) string {
	ip := c.CameraIP
	if ip == "" {
		if u, err := url.Parse(c.Source); err == nil {
			ip = u.Hostname()
		}
	}
	if a, err := netip.ParseAddr(ip); err == nil {
		return a.WithZone("").String()
	}
	return ""
}

// Store only the trusted channel id and host IP for matching log lines.
func (m *mediaJournal) route(c Channel, remove bool) {
	if m == nil {
		return
	}
	r := journalRoute{c.ID, journalIP(c)}
	m.routesMu.Lock()
	defer m.routesMu.Unlock()
	for _, path := range []string{c.raw(), c.mount()} {
		if remove {
			if m.paths[path].id == c.ID {
				delete(m.paths, path)
			}
		} else {
			m.paths[path] = r
		}
	}
}
func (m *mediaJournal) lookup(path string) journalRoute {
	m.routesMu.RLock()
	defer m.routesMu.RUnlock()
	return m.paths[path]
}

// Stdout and stderr share this writer. os/exec serializes writes to it.
// An oversized or malformed line is discarded without closing the child pipe.
func (m *mediaJournal) Write(data []byte) (int, error) {
	n := len(data)
	for len(data) > 0 {
		end := bytes.IndexByte(data, '\n')
		part := data
		if end >= 0 {
			part = data[:end]
		}
		if len(m.buf)+len(part) > 16384 {
			m.skip = true
		}
		if !m.skip {
			m.buf = append(m.buf, part...)
		}
		if end < 0 {
			break
		}
		if !m.skip {
			var item struct{ Level, Message string }
			if json.Unmarshal(m.buf, &item) == nil {
				m.parse(item.Level, item.Message)
			}
		}
		m.buf = m.buf[:0]
		m.skip = false
		data = data[end+1:]
	}
	return n, nil
}

func (m *mediaJournal) throttled(key string, window time.Duration) bool {
	now := time.Now()
	if last := m.retry[key]; now.Sub(last) < window {
		return true
	}
	if len(m.retry) >= 1024 {
		clear(m.retry)
	}
	m.retry[key] = now
	return false
}

func cameraFailure(reason string) string {
	s := strings.ToLower(reason)
	switch {
	case strings.Contains(s, "status code: 401"):
		return "摄像头认证失败（401），请检查摄像头用户名和密码，正在重试"
	case strings.Contains(s, "status code: 403"):
		return "摄像头拒绝访问（403），请检查账号预览权限，正在重试"
	case strings.Contains(s, "status code: 404"):
		return "摄像头找不到码流（404），请核对品牌、通道和取流路径，正在重试"
	case strings.Contains(s, "status code: 400"):
		return "摄像头拒绝请求（400），请核对取流路径和通道，正在重试"
	case strings.Contains(s, "unauthorized"), strings.Contains(s, "authenticat"), strings.Contains(s, "forbidden"):
		return "摄像头认证失败，请核对用户名、密码和预览权限，正在重试"
	case strings.Contains(s, "status code: 461"), strings.Contains(s, "unsupported transport"):
		return "摄像头不支持当前传输方式，请尝试自动模式，正在重试"
	case strings.Contains(s, "connection refused"), strings.Contains(s, "actively refused"):
		return "摄像头连接被拒绝，请核对 RTSP 端口及服务，正在重试"
	case strings.Contains(s, "timeout"), strings.Contains(s, "timed out"), strings.Contains(s, "did not properly respond"):
		return "摄像头连接超时，请检查网络及设备供电，正在重试"
	case strings.Contains(s, "network is unreachable"), strings.Contains(s, "no route to host"), strings.Contains(s, "unreachable"):
		return "到摄像头的网络不可达，请检查网卡和路由，正在重试"
	case strings.Contains(s, "eof"), strings.Contains(s, "reset by peer"), strings.Contains(s, "forcibly closed"):
		return "摄像头连接中断，正在重试"
	case strings.Contains(s, "no such host"):
		return "摄像头域名解析失败，正在重试"
	default:
		return "摄像头取流失败，请核对地址、设备及网络，正在重试"
	}
}

var (
	sourcePattern  = regexp.MustCompile("^\\[path ([a-zA-Z0-9_/-]+)\\] \\[RTSP source\\] (.*)$")
	connPattern    = regexp.MustCompile("^\\[RTSP\\] \\[conn ([0-9.:]+)\\] (.*)$")
	sessionPattern = regexp.MustCompile("^\\[RTSP\\] \\[session ([0-9a-f-]{1,40})\\] (.*)$")
	readPattern    = regexp.MustCompile("^is reading from path '([a-z0-9_/]+)'")
)

func externalClient(addr string) string {
	peer, e := netip.ParseAddrPort(addr)
	if e != nil || peer.Addr().IsLoopback() || !peer.Addr().Is4() {
		return ""
	}
	return peer.Addr().String()
}

func (m *mediaJournal) parse(level, line string) {
	if strings.HasPrefix(line, "[path ") {
		if level != "ERR" && level != "WAR" {
			return
		}
		if f := sourcePattern.FindStringSubmatch(line); f != nil {
			r := m.lookup(f[1])
			if r.id == "" {
				return
			}
			if level == "WAR" {
				if !m.throttled("warning/"+r.id, time.Minute) {
					m.j.add("camera", "warn", r.id, r.ip, "摄像头传输出现警告，请核对网络和画面稳定性")
				}
				return
			}
			why := cameraFailure(f[2])
			if !m.throttled("camera/"+r.id+why, time.Minute) {
				m.j.add("camera", "error", r.id, r.ip, why)
			}
		}
		return
	}
	if !strings.HasPrefix(line, "[RTSP]") {
		return
	}
	if f := connPattern.FindStringSubmatch(line); f != nil {
		m.connection(f[1], f[2])
	} else if f := sessionPattern.FindStringSubmatch(line); f != nil {
		m.session(f[1], f[2])
	}
}

func (m *mediaJournal) connection(addr, detail string) {
	ip := externalClient(addr)
	if ip == "" {
		return
	}
	p := m.clients[addr]
	switch {
	case detail == "opened":
		if len(m.clients) >= 1024 {
			clear(m.clients)
		}
		m.clients[addr] = &journalPeer{ip: ip, addr: addr}
		if ip != m.nvr {
			if !m.throttled("other/"+ip, time.Minute) {
				m.j.add("recorder", "warn", "", ip, "收到未授权 IP 的连接，请核对目标录像机 IP")
			}
		} else if !m.throttled("arrive/"+ip, 2*time.Second) {
			m.j.add("recorder", "info", "", ip, "收到录像机连接请求")
		}
	case strings.Contains(detail, "failed to authenticate"):
		if p != nil {
			p.failed = true
		}
		if ip == m.nvr && !m.throttled("auth/"+ip, 10*time.Second) {
			m.j.add("recorder", "error", "", ip, "录像机取流认证失败，请核对取流账号、密码和权限")
		}
		if strings.HasPrefix(detail, "closed:") {
			delete(m.clients, addr)
		}
	case strings.HasPrefix(detail, "closed:"):
		delete(m.clients, addr)
		if p != nil && (p.failed || p.read) || ip != m.nvr {
			return
		}
		s := strings.ToLower(detail)
		msg := "连接已断开，尚未开始取流，请核对账号、路径和协议"
		switch {
		case strings.Contains(s, "is not configured"), strings.Contains(s, "invalid path"):
			msg = "录像机请求的路径未配置，请重新复制取流地址"
		case strings.Contains(s, "no stream"), strings.Contains(s, "no one is publishing"):
			msg = "录像机请求的画面尚未就绪，请检查摄像头输入"
		case strings.Contains(s, "timeout"):
			msg = "录像机连接超时，未开始取流"
		case strings.Contains(s, "unsupported transport"), strings.Contains(s, "invalid transport"):
			msg = "录像机传输方式不匹配，建议选择 TCP"
		}
		if !m.throttled("close/"+ip+msg, 10*time.Second) {
			m.j.add("recorder", "warn", "", ip, msg)
		}
	}
}

func (m *mediaJournal) session(session, detail string) {
	if addr, ok := strings.CutPrefix(detail, "created by "); ok {
		ip := externalClient(addr)
		if ip == "" {
			return
		}
		if len(m.sessions) >= 1024 {
			clear(m.sessions)
		}
		m.sessions[session] = journalPeer{addr: addr, ip: ip}
		return
	}
	p, ok := m.sessions[session]
	if !ok {
		return
	}
	if f := readPattern.FindStringSubmatch(detail); f != nil {
		p.id = m.lookup(f[1]).id
		p.read = true
		m.sessions[session] = p
		if c := m.clients[p.addr]; c != nil {
			c.read = true
		}
		msg := "录像机已开始取流"
		if strings.Contains(detail, "with TCP,") {
			msg += "（TCP）"
		} else if strings.Contains(detail, "with UDP,") {
			msg += "（UDP）"
		}
		m.j.add("recorder", "info", p.id, p.ip, msg)
	} else if strings.HasPrefix(detail, "destroyed:") {
		delete(m.sessions, session)
		if !p.read {
			return
		}
		l, msg := "info", "录像机已断开取流"
		switch {
		case strings.Contains(detail, "timeout"):
			l, msg = "warn", "录像机取流超时，连接已断开"
		case strings.Contains(detail, "terminated"):
			l, msg = "warn", "取流会话已终止，请检查上游画面和通道状态"
		}
		m.j.add("recorder", l, p.id, p.ip, msg)
	} else if p.read && strings.Contains(detail, "reader is too slow") && !m.throttled("slow/"+p.ip+p.id, time.Minute) {
		m.j.add("recorder", "warn", p.id, p.ip, "取流客户端接收过慢，画面可能丢帧")
	}
}

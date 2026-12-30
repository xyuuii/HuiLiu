package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Alive is a management-process check. Only Healthy may clear a stream outage.
// Never log the management page, response, token, channel IDs or API errors.
type probeResult struct {
	Alive   bool
	Healthy bool
	Active  int
	Ready   int
	Reason  string
}

const (
	guardProbeTimeout = 3 * time.Second
	guardPageLimit    = 256 << 10
	guardStateLimit   = 2 << 20
)

var guardTokenPattern = regexp.MustCompile(`\bconst\s+token\s*=\s*'([0-9a-f]{48})'\s*;`)

func probeRelay(ctx context.Context, port int) probeResult {
	// A fresh transport keeps probes independent of HTTP_PROXY, default
	// client cookies, external redirects and old sessions after a restart.
	tr := &http.Transport{MaxResponseHeaderBytes: 16 << 10, DisableCompression: true}
	defer tr.CloseIdleConnections()
	return probeRelayWith(ctx, port, tr)
}

func probeRelayWith(parent context.Context, port int, tr http.RoundTripper) probeResult {
	if port < 1 || port > 65535 || tr == nil {
		return probeResult{Reason: "管理端口无效"}
	}
	ctx, cancel := context.WithTimeout(parent, guardProbeTimeout)
	defer cancel()
	base := "http://127.0.0.1:" + strconv.Itoa(port)
	client := &http.Client{
		Transport:     tr,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	read := func(path, token string, limit int64) ([]byte, bool) {
		method := http.MethodGet
		var body io.Reader
		if path == "/api/state" {
			method = http.MethodPost
			body = strings.NewReader("{}")
		}
		req, err := http.NewRequestWithContext(ctx, method, base+path, body)
		if err != nil || ctx.Err() != nil {
			return nil, false
		}
		if serviceKey != "" {
			req.Header.Set("X-HL-Probe", signed(serviceKey, "probe:"+path))
		}
		if token != "" {
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("Origin", base)
			req.Header.Set("X-Token", token)
		}
		resp, err := client.Do(req)
		if err != nil {
			return nil, false
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK || resp.ContentLength > limit {
			return nil, false
		}
		data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
		return data, err == nil && int64(len(data)) <= limit && ctx.Err() == nil
	}
	page, ok := read("/", "", guardPageLimit)
	if !ok {
		return probeResult{Reason: "管理页不可用"}
	}
	match := guardTokenPattern.FindSubmatch(page)
	if match == nil {
		return probeResult{Reason: "管理页格式异常"}
	}
	data, ok := read("/api/state", string(match[1]), guardStateLimit)
	if !ok {
		return probeResult{Reason: "管理接口不可用"}
	}
	return guardEvaluate(data)
}

type guardProbeSnapshot struct {
	LoopAgeMs json.RawMessage `json:"loopAgeMs"`
	Engine    string          `json:"engine"`
	Channels  []struct {
		ID      string `json:"id"`
		Enabled bool   `json:"enabled"`
		Target  string `json:"target"`
		Mode    string `json:"mode"`
		Detect  bool   `json:"detect"`
	} `json:"channels"`
	Status map[string]struct {
		Up     bool   `json:"up"`
		Ready  bool   `json:"ready"`
		Video  string `json:"video"`
		Output string `json:"output"`
	} `json:"status"`
}

func guardEvaluate(data []byte) probeResult {
	var state guardProbeSnapshot
	if json.Unmarshal(data, &state) != nil || state.Channels == nil || state.Status == nil {
		return probeResult{Reason: "管理接口数据异常"}
	}
	var result probeResult
	for _, channel := range state.Channels {
		if channel.Enabled {
			result.Active++
		}
	}
	// 1.3 omits the heartbeat. A malformed or null heartbeat is not the
	// same as a valid elapsed time of zero.
	if len(state.LoopAgeMs) > 0 {
		var age *int64
		if json.Unmarshal(state.LoopAgeMs, &age) != nil || age == nil || *age < 0 || *age > 45000 {
			result.Reason = "管理循环无进展"
			return result
		}
	}
	result.Alive = true
	if result.Active == 0 {
		result.Reason = "未启用通道"
		return result
	}
	if state.Engine != "运行中" {
		result.Reason = "媒体服务未就绪"
		return result
	}
	for _, c := range state.Channels {
		if !c.Enabled {
			continue
		}
		s := state.Status[c.ID]
		switch {
		case !s.Up || !s.Ready:
			result.Reason = "通道未就绪"
		case s.Video != "ok" && (c.Detect || s.Video != "" && s.Video != "off"):
			result.Reason = "画面检测未通过"
		case c.Target == "rtsp" && !guardHasReader(s.Output, c.Mode == "copy" && c.Detect):
			result.Reason = "等待读者连接"
		case c.Target != "rtsp" && c.Target != "rtmp":
			result.Reason = "输出方式未知"
		default:
			result.Ready++
		}
	}
	if result.Active == result.Ready {
		result.Healthy = true
		result.Reason = "运行正常"
	}
	return result
}

func guardHasReader(output string, internalDetector bool) bool {
	s, ok := strings.CutPrefix(output, "已连接 ")
	if !ok {
		return false
	}
	s, ok = strings.CutSuffix(s, " 个读者")
	if !ok {
		return false
	}
	n, err := strconv.ParseUint(s, 10, 32)
	// In passthrough mode the local detector also reads the public path.
	if internalDetector {
		return err == nil && n >= 2
	}
	return err == nil && n >= 1
}

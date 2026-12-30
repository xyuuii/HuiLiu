package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Run the real HTTP client against an in-memory handler, without opening
// sockets or reaching any local or remote installation.
type fakeGuardService func(http.ResponseWriter, *http.Request)

func (f fakeGuardService) RoundTrip(r *http.Request) (*http.Response, error) {
	w := httptest.NewRecorder()
	f(w, r)
	return w.Result(), nil
}

const (
	probeFakeBase    = "http://127.0.0.1:18687"
	probeLegacyState = `{"engine":"运行中","nvr":"192.168.1.7","channels":[
		{"id":"live","enabled":true,"mode":"overlay","target":"rtsp","detect":true},
		{"id":"off","enabled":false,"mode":"overlay","target":"rtsp","detect":true}],
		"status":{"live":{"up":true,"ready":true,"video":"ok","output":"已连接 1 个读者"}}}`
)

// Deterministic, synthetic 48-hex fixture for the in-memory handler only.
var (
	probeFakeToken = strings.Repeat("abcdef0123456789", 3)
	probeFakePage  = "<script>const token='" + probeFakeToken + "';</script>"
)

func guardFakeState(t *testing.T, state string) probeResult {
	t.Helper()
	count := 0
	var deadline time.Time
	res := probeRelayWith(t.Context(), 18687, fakeGuardService(func(w http.ResponseWriter, r *http.Request) {
		count++
		d, ok := r.Context().Deadline()
		if !ok || time.Until(d) > guardProbeTimeout {
			t.Fatal("missing shared timeout")
		}
		switch count {
		case 1:
			deadline = d
			if r.Method != "GET" || r.URL.String() != probeFakeBase+"/" || r.Header.Get("X-Token") != "" {
				t.Fatal("unexpected management page request")
			}
			io.WriteString(w, probeFakePage)
		case 2:
			body, err := io.ReadAll(r.Body)
			if err != nil || string(body) != "{}" || !d.Equal(deadline) || r.Method != "POST" ||
				r.URL.String() != probeFakeBase+"/api/state" || r.Header.Get("Origin") != probeFakeBase ||
				r.Header.Get("X-Token") != probeFakeToken || r.Header.Get("Content-Type") != "application/json" {
				t.Fatal("unexpected state request")
			}
			io.WriteString(w, state)
		default:
			t.Fatal("unexpected extra request")
		}
	}))
	if count != 2 || res.Reason == "" || strings.Contains(res.Reason, probeFakeToken) {
		t.Fatal("unexpected calls or unsafe reason")
	}
	return res
}

func TestGuardProbeVersions(t *testing.T) {
	for _, age := range []string{"", "0", "45000", "45001", "-1", "null", `"bad"`} {
		state := probeLegacyState
		if age != "" {
			state = `{"loopAgeMs":` + age + `,` + state[1:]
		}
		r := guardFakeState(t, state)
		want := age == "" || age == "0" || age == "45000"
		if r.Alive != want || r.Healthy != want || r.Active != 1 || (r.Ready == 1) != want {
			t.Errorf("heartbeat %q: %+v", age, r)
		}
	}
}

func TestGuardProbeStreamFailureIsNotHung(t *testing.T) {
	for _, tc := range []struct{ old, new string }{
		{"运行中", "启动失败，检查端口和程序文件 · 10 秒后重试"},
		{"运行中", "控制接口暂不可用"},
		{`"up":true`, `"up":false`},
		{`"ready":true`, `"ready":false`},
		{`"ok"`, `"black"`}, {`"ok"`, `"checking"`}, {`"ok"`, `"no_frames"`}, {`"ok"`, `"error"`},
		{"已连接 1 个读者", "RTSP 已就绪"}, {"已连接 1 个读者", "已连接 0 个读者"},
		{"已连接 1 个读者", "已连接 0 个读者 " + probeFakeToken}, {"overlay", "copy"},
	} {
		r := guardFakeState(t, strings.Replace(probeLegacyState, tc.old, tc.new, 1))
		if !r.Alive || r.Healthy || r.Active != 1 || r.Ready != 0 {
			t.Errorf("%q -> %q: %+v", tc.old, tc.new, r)
		}
	}
	r := guardFakeState(t, strings.Replace(probeLegacyState, `"enabled":false`, `"enabled":true`, 1))
	if !r.Alive || r.Healthy || r.Active != 2 || r.Ready != 1 {
		t.Errorf("partial availability: %+v", r)
	}
	r = guardFakeState(t, `{"loopAgeMs":10,"engine":"等待启动","channels":[],"status":{}}`)
	if !r.Alive || r.Healthy || r.Active != 0 || r.Ready != 0 {
		t.Errorf("idle: %+v", r)
	}
}

func TestGuardProbeModes(t *testing.T) {
	for _, state := range []string{
		strings.NewReplacer("overlay", "copy", "已连接 1 个读者", "已连接 2 个读者").Replace(probeLegacyState),
		strings.NewReplacer(`"detect":true`, `"detect":false`, `"ok"`, `"off"`).Replace(probeLegacyState),
		strings.NewReplacer("rtsp", "rtmp", "已连接 1 个读者", "RTMP 推流中").Replace(probeLegacyState),
	} {
		r := guardFakeState(t, state)
		if !r.Alive || !r.Healthy || r.Active != 1 || r.Ready != 1 {
			t.Errorf("unexpected mode result %+v", r)
		}
	}
}

func TestGuardProbeUntrustedResponses(t *testing.T) {
	for _, tc := range []struct {
		badPage  bool
		body     string
		redirect bool
	}{
		{true, probeFakePage, true}, {false, probeLegacyState, true},
		{true, "invalid page " + probeFakeToken, false},
		{true, probeFakePage + strings.Repeat(" ", guardPageLimit), false},
		{false, probeLegacyState + strings.Repeat(" ", guardStateLimit), false},
		{false, probeFakeToken, false}, {false, "{}", false},
	} {
		count := 0
		r := probeRelayWith(t.Context(), 18687, fakeGuardService(func(w http.ResponseWriter, req *http.Request) {
			count++
			if count == 1 && !tc.badPage {
				io.WriteString(w, probeFakePage)
				return
			}
			if tc.redirect {
				http.Redirect(w, req, "http://example.invalid/not-allowed", 307)
				return
			}
			io.WriteString(w, tc.body)
		}))
		if r.Alive || r.Healthy || strings.Contains(r.Reason, probeFakeToken) || count > 2 || (tc.badPage && count != 1) {
			t.Fatal("unsafe probe result")
		}
	}
}

func TestGuardProbeHungAPI(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	calls := 0
	r := probeRelayWith(ctx, 18687, fakeGuardService(func(w http.ResponseWriter, req *http.Request) {
		calls++
		if calls == 1 {
			io.WriteString(w, probeFakePage)
			return
		}
		<-req.Context().Done()
		io.WriteString(w, probeLegacyState)
	}))
	if calls != 2 || r.Alive || r.Healthy {
		t.Fatalf("timed out status accepted: %+v", r)
	}
}

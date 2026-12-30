package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type dummyProcess struct{ pid, kills int }

func (p *dummyProcess) PID() int             { return p.pid }
func (p *dummyProcess) Alive() (bool, error) { return true, nil }
func (p *dummyProcess) Kill() error          { p.kills++; return nil }
func (p *dummyProcess) Close()               {}
func fakeGuard(t *testing.T) (*supervisor, *dummyProcess) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "manager")
	if err := os.WriteFile(path, []byte("fixture"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := persist(filepath.Join(dir, profileName), Config{Settings: Settings{Port: 18554, Host: "127.0.0.1"}, Channels: []Channel{}}); err != nil {
		t.Fatal(err)
	}
	p := &dummyProcess{pid: 423}
	return &supervisor{dir: dir, exe: path, find: func(string, int) (relayProcess, error) { return p, nil }, probe: func(context.Context, int) probeResult { return probeResult{Alive: true, Active: 1} }, launch: func() error { t.Fatal("unwanted start"); return nil }}, p
}
func TestGuardNoRestartOnStreamOutage(t *testing.T) {
	g, p := fakeGuard(t)
	now := time.Now()
	for i := 0; i < 50; i++ {
		g.step(t.Context(), now.Add(time.Duration(i)*guardInterval))
	}
	if p.kills != 0 || g.policy.fault != "" {
		t.Fatal("interference")
	}
}
func TestGuardHangAndRecovery(t *testing.T) {
	g, p := fakeGuard(t)
	now := time.Now()
	step := func(i int) { g.step(t.Context(), now.Add(time.Duration(i)*guardInterval)) }
	step(0)
	g.probe = func(context.Context, int) probeResult { return probeResult{} }
	for i := 1; i < 7; i++ {
		step(i)
	}
	if p.kills != 0 {
		t.Fatal("killed too early")
	}
	step(7)
	if p.kills != 1 || g.policy.fault != "主程序持续无响应" {
		t.Fatal("missed hang")
	}
	p.pid++
	g.probe = func(context.Context, int) probeResult {
		return probeResult{Alive: true, Active: 1, Healthy: true, Ready: 1}
	}
	step(8)
	step(9)
	if g.policy.fault == "" {
		t.Fatal("early recovery")
	}
	step(10)
	if g.policy.fault != "" {
		t.Fatal("no recovery")
	}
}
func TestGuardColdStartGracePIDAndRescue(t *testing.T) {
	g, p := fakeGuard(t)
	now := time.Now()
	n := 0
	g.probe = func(context.Context, int) probeResult { n++; return probeResult{Alive: n == 20} }
	for i := 0; i <= 18; i++ {
		g.step(t.Context(), now.Add(time.Duration(i)*guardInterval))
	}
	if n != 20 || p.kills != 0 || g.policy.fault != "" {
		t.Fatal("missed last chance probe")
	}
	p.pid++
	for i := 19; i < 35; i++ {
		g.step(t.Context(), now.Add(time.Duration(i)*guardInterval))
	}
	if p.kills > 0 {
		t.Fatal("failed to reset grace for new process")
	}
}
func TestGuardCooldownRetry(t *testing.T) {
	g, _ := fakeGuard(t)
	now := time.Now()
	n := 0
	g.policy.hasRun = true
	g.find = func(string, int) (relayProcess, error) { return nil, nil }
	g.launch = func() error { n++; return nil }
	for i := 0; i < 60; i++ {
		g.step(t.Context(), now.Add(time.Duration(i)*guardInterval))
	}
	if n != 3 || g.policy.fault == "" {
		t.Fatal(n, g.policy.fault)
	}
	g.step(t.Context(), now.Add(guardCooldown))
	if n != 4 {
		t.Fatal("stuck after cooldown")
	}
}
func TestGuardAmbiguousAndBadProfile(t *testing.T) {
	g, p := fakeGuard(t)
	now := time.Now()
	f := g.find
	g.find = func(string, int) (relayProcess, error) { return nil, errors.New("ambiguous") }
	for i := 0; i < 30; i++ {
		g.step(t.Context(), now.Add(time.Duration(i)*guardInterval))
	}
	if g.policy.fault == "" || p.kills != 0 {
		t.Fatal("conflict")
	}
	g.find = f
	g.probe = func(context.Context, int) probeResult { return probeResult{} }
	if os.WriteFile(filepath.Join(g.dir, profileName), []byte("bad"), 0600) != nil {
		t.Fatal("fixture")
	}
	for i := 30; i < 65; i++ {
		g.step(t.Context(), now.Add(time.Duration(i)*guardInterval))
	}
	if p.kills != 0 {
		t.Fatal("killed without readable backup")
	}
}
func TestGuardUserPause(t *testing.T) {
	a := testApp(t)
	a.heartbeat()
	now := time.Now()
	if a.controlGuard([]byte(`{"paused":true}`)) == nil {
		t.Fatal("no guard")
	}
	s := guardSnapshot{Online: true, Guard: 5, State: "ok"}
	if err := s.write(a.folder, now); err != nil {
		t.Fatal(err)
	}
	if guardStatus(a.folder, now.Add(26*time.Second)).Online {
		t.Fatal("stale state")
	}
	h := a.handler("127.0.0.1:18687")
	for _, v := range []struct {
		body string
		code int
		on   bool
	}{{"{}", 400, false}, {`{"paused":true}`, 200, true}, {`{"paused":false}`, 200, false}} {
		r := httptest.NewRequest("POST", "http://127.0.0.1:18687/api/guard", strings.NewReader(v.body))
		r.Header.Set("X-Token", a.token)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", "http://127.0.0.1:18687")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != v.code || guardPaused(a.folder) != v.on {
			t.Fatal("guard flag")
		}
		if w.Code == 200 {
			var res struct{ Guard guardSnapshot }
			if json.Unmarshal(w.Body.Bytes(), &res) != nil || !res.Guard.Online || res.Guard.Paused != v.on {
				t.Fatal("guard display")
			}
		}
	}
}
func TestGuardPauseDuringCheck(t *testing.T) {
	g, p := fakeGuard(t)
	now := time.Now()
	g.step(t.Context(), now)
	checks := 0
	g.probe = func(context.Context, int) probeResult {
		checks++
		if checks == 8 {
			setGuardPause(g.dir, true)
		}
		return probeResult{}
	}
	for i := 1; i <= 10; i++ {
		g.step(t.Context(), now.Add(time.Duration(i)*guardInterval))
	}
	if !g.status.Paused || p.kills != 0 || g.policy.fault != "" {
		t.Fatal("ignored pause")
	}
}
func TestGuardLoopBeatIsIndependentOfPolling(t *testing.T) {
	a := testApp(t)
	when := time.Now().Add(-time.Minute)
	a.loopTime.Store(&when)
	data, _ := json.Marshal(a.state())
	if guardEvaluate(data).Alive {
		t.Fatal("HTTP refreshed heartbeat")
	}
	a.cfg.Channels = []Channel{}
	a.heartbeat()
	data, _ = json.Marshal(a.state())
	if !guardEvaluate(data).Alive {
		t.Fatal("fresh loop marked down")
	}
}

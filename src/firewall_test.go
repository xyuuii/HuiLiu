package main

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestFirewallScope(t *testing.T) {
	for _, a := range [][]string{
		{}, {"clear", "more"}, {"resolve", "172.17.1.1", "172.17.1.1", "554"},
		{"allow", "192.168.1.2", "192.168.1.0/24", "554"},
		{"allow", "192.168.1.2", "*", "554"}, {"allow", "192.168.1.2", "10.2.3.4", "05319"},
		{"allow", "192.168.1.2", "8.8.8.8", "18554"}, {"allow", "0.0.0.0", "10.0.0.1", "18554"},
		{"allow", "192.168.1.2", "10.2.3.4", "80"}, {"allow", "192.168.1.2", "10.2.3.4", "18687"},
		{"allow", "192.168.1.2", "10.2.3.4", "99999"}, {"allow", "192.168.1.2", "10.2.3.4", "554,1935"},
		{"allow", "192.168.1.2", "10.2.3.4", "554", "cmd.exe"}, {"reload", "192.168.1.2", "10.2.3.4", "554"},
	} {
		if _, _, err := decodeScope(a); err == nil {
			t.Fatalf("accepted %q", a)
		}
	}
	for _, a := range [][]string{{"clear"}, {"allow", "192.168.1.2", "10.2.3.4", "554"}, {"resolve", "192.168.1.2", "10.2.3.4", "18554"}} {
		r, resolve, e := decodeScope(a)
		if e != nil || !slices.Equal(r.args(resolve), a) {
			t.Fatal("invalid roundtrip", a)
		}
	}
}
func TestFirewallLatestSettingsWin(t *testing.T) {
	a := testApp(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	seen := make(chan inbound, 4)
	resume := make(chan int, 4)
	a.firewall.wake = make(chan struct{}, 1)
	a.firewall.syncRule = func(_ context.Context, r inbound, _ bool, _ bool) int {
		seen <- r
		select {
		case code := <-resume:
			return code
		case <-ctx.Done():
			return fwFailed
		}
	}
	go a.runFirewall(ctx)
	queue := func(remote string, port int) {
		a.Lock()
		defer a.Unlock()
		a.cfg.Settings = Settings{NVR: remote, Host: "192.168.1.9", Port: port, NVRPassword: "demoPrivate"}
		a.queueFirewallLocked(false, false)
	}
	wait := func() inbound {
		select {
		case r := <-seen:
			return r
		case <-time.After(time.Second):
			t.Fatal("worker stuck")
			return inbound{}
		}
	}
	queue("192.168.1.10", 18554)
	r := wait()
	if r.remote != "192.168.1.10" || r.port != 18554 {
		t.Fatal(r)
	}
	queue("192.168.1.11", 18555)
	queue("192.168.1.12", 19554)
	resume <- fwOK
	r = wait()
	if r.remote != "192.168.1.12" || r.port != 19554 {
		t.Fatal("stale rule")
	}
	b, _ := json.Marshal(a.state())
	if !strings.Contains(string(b), "checking") || strings.Contains(string(b), "demoPrivate") {
		t.Fatal("wrong state")
	}
	resume <- fwAutoBlock
	<-a.wake
	if err := a.retryFirewall([]byte("{\"resolveAutoBlock\":true}")); err != nil {
		t.Fatal(err)
	}
	if wait() != r {
		t.Fatal("scope moved")
	}
	resume <- fwOK
	<-a.wake
	if err := a.retryFirewall([]byte("{\"resolveAutoBlock\":true}")); err == nil {
		t.Fatal("confirmed stale conflict")
	}
	queue("", 19554)
	if wait() != (inbound{}) {
		t.Fatal("not clearing")
	}
	resume <- fwOK
	<-a.wake
	a.Lock()
	defer a.Unlock()
	if a.firewall.status.State != "idle" {
		t.Fatal(a.firewall.status)
	}
}
func TestFirewallStateErrors(t *testing.T) {
	r := inbound{"192.168.2.1", "192.168.2.2", 554}
	for _, code := range []int{fwConflict, fwNotInstalled, fwDenied, fwBusy, fwDisabled, fwCheckFailed, fwPolicy, fwBlocked, fwOffline, fwProgram, fwAutoBlock, fwFailed, 100} {
		s := resultFirewall(r, code)
		if s.State != "error" || s.AutoBlock != (code == fwAutoBlock) || s.Message == "" {
			t.Fatal("failure mislabeled")
		}
	}
}

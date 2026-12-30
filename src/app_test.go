package main

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func testApp(t *testing.T) *app {
	t.Helper()
	p := t.TempDir()
	return &app{cfg: Config{Settings: Settings{Port: 18554, Host: "127.0.0.1"}}, cfgFile: filepath.Join(p, "channels.dat"), folder: p, states: map[string]status{}, revisions: map[string]int{}, wake: make(chan struct{}, 1), token: nonce(), ff: "local"}
}
func TestConsoleAndPersistence(t *testing.T) {
	a := testApp(t)
	host := "127.0.0.1:18687"
	h := a.handler(host)
	call := func(action, host, origin, token string, body any, code int) string {
		t.Helper()
		b, _ := json.Marshal(body)
		req := httptest.NewRequest("POST", "http://"+host+"/api/"+action, bytes.NewReader(b))
		req.Header.Set("Origin", "http://"+origin)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("X-Token", token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != code || strings.Contains(w.Body.String(), "dontshow") {
			t.Fatalf("unexpected status or secret leak in %s %d", action, w.Code)
		}
		return w.Body.String()
	}
	for _, params := range [][3]string{{host, host, "bad"}, {"bogus", host, a.token}, {host, "bogus", a.token}} {
		call("state", params[0], params[1], params[2], nil, 403)
	}
	do := func(action string, b any, code int) string { return call(action, host, host, a.token, b, code) }
	c := Channel{ID: "river", Name: "测试", Source: "rtsp://demo:dontshow@127.0.0.1:19400/test", Transport: "tcp", Mode: "h264", Target: "rtmp", Dest: "rtmp://127.0.0.1/live/dontshow", Size: "1280x720", FPS: 30, Bitrate: 2500, Audio: "silence", Detect: true, Seconds: 10}
	out := do("save", c, 200)
	if !strings.Contains(out, "\"sourceSaved\":true") || !strings.Contains(out, "\"destSaved\":true") {
		t.Fatal("missing status")
	}
	c.Name = "重命名"
	c.Source = ""
	c.Dest = ""
	do("save", c, 200)
	do("toggle", generic{"id": "river", "enabled": true}, 200)
	do("restart", generic{"id": "river"}, 200)
	d, err := loadConfig(a.cfgFile)
	if err != nil || len(d.Channels) != 1 || !d.Channels[0].Enabled || !strings.Contains(d.Channels[0].Source, "dontshow") || !strings.Contains(d.Channels[0].Dest, "dontshow") {
		t.Fatal("load failed")
	}
	x := d.Channels[0]
	x.ID = "duplicate"
	do("save", x, 400)
	x.Source = "file:///abc"
	do("save", x, 400)
	do("settings", Settings{Port: 18687}, 400)
	do("settings", Settings{Port: 18554, NVR: "0.0.0.0"}, 400)
	do("settings", Settings{Port: 18554, NVR: "192.168.0.0/16"}, 400)
	do("delete", generic{"id": "river"}, 200)
	d, err = loadConfig(a.cfgFile)
	if err != nil || len(d.Channels) != 0 {
		t.Fatal("delete not persisted")
	}
}
func TestOutputIsolation(t *testing.T) {
	s := Settings{Port: 18554}
	cfg := baseConfig(s, 19972)
	if cfg["rtspAddress"] != "127.0.0.1:18554" {
		t.Fatal("unsafe initial bind")
	}
	s.NVR = "192.168.222.7"
	cfg = baseConfig(s, 19972)
	list := cfg["authInternalUsers"].([]generic)
	if len(list) != 4 || list[3]["ips"].([]string)[0] != s.NVR || list[3]["permissions"].([]generic)[0]["action"] != "read" {
		t.Fatal("permissions")
	}
	file := filepath.Join(t.TempDir(), "test.yml")
	body, _ := json.Marshal(cfg)
	if err := os.WriteFile(file, body, 0600); err != nil {
		t.Fatal(err)
	}
	if binary := os.Getenv("RELAY_TEST_MTX"); binary != "" {
		cmd := exec.Command(binary, "--validate-conf="+file)
		cmd.Env = append(os.Environ(), "MTX_AUTHINTERNALUSERS_0_PASS="+nonce(), "MTX_AUTHINTERNALUSERS_2_PASS="+nonce())
		if p, e := cmd.CombinedOutput(); e != nil {
			t.Fatalf("invalid config %s", p)
		}
	}
}
func TestBadInputs(t *testing.T) {
	for _, v := range []string{"http://localhost", "rtsp://", "rtsp://a:b@host:99890/foo", "rtsp://camera/a b", "rtsp://cam#key", "rtsp://cam/\n"} {
		if endpoint(v, "rtsp") {
			t.Error("bad URL accepted")
		}
	}
	for _, v := range []string{"rtsp://user:pw%23@127.0.0.1:554/stream?c=1&t=0", "rtsps://example.net/live"} {
		if !endpoint(v, "rtsp") {
			t.Error("good URL rejected")
		}
	}
	for _, id := range []string{"raw-abc", "../etc", "foo/bar", "all_others", "", "a.b", "con", "com1"} {
		if (Channel{ID: id, Name: "a", Source: "rtsp://test/s", Mode: "copy", Transport: "tcp", Target: "rtsp"}).validate() == nil {
			t.Error(id)
		}
	}
}

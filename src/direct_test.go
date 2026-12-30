package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"testing"
)

func directCamera(id, path string) Channel {
	return Channel{ID: id, Name: "模拟", Path: path, Source: "rtsp://example.invalid/cam", Transport: "tcp", Target: "rtsp", Mode: "copy"}
}

func TestDirectPorts(t *testing.T) {
	for _, port := range []int{0, 443, 553, 554, 555, 1023, 1024, 18554, consolePort, 65535, 65536} {
		a := testApp(t)
		a.cfg.Port = port
		want := slices.Contains([]int{554, 1024, 18554, 65535}, port)
		if (a.cfg.Settings.validate() == nil) != want {
			t.Errorf("settings port %d", port)
		}
		if err := persist(a.cfgFile, a.cfg); err != nil {
			t.Fatal(err)
		}
		cfg, err := loadConfig(a.cfgFile)
		if (err == nil) != want || (want && cfg.Port != port) {
			t.Errorf("config port %d", port)
		}
	}
	c := directCamera("test", "stream/live")
	cfg := Config{Settings: Settings{Port: 554}, Channels: []Channel{c}}
	for _, input := range []string{"rtsp://127.0.0.1/stream/live", "rtsp://localhost:554/test", "rtsp://localhost.:0554/test", "rtsp://[::1]/test"} {
		cfg.Channels[0].Source = input
		if cfg.validate() == nil {
			t.Errorf("loop accepted for %s", input)
		}
	}
	for _, input := range []string{"rtsp://127.0.0.1:18554/test", "rtsp://example.invalid/test", "rtsp://example.invalid:554/test"} {
		cfg.Channels[0].Source = input
		if err := cfg.validate(); err != nil {
			t.Fatal(err)
		}
	}
}

func TestDirectMountValidation(t *testing.T) {
	long := strings.Repeat("x", 32)
	for _, path := range []string{"", "s", "stream/live", "flow_9/river/a1/q", strings.Join([]string{long, long, long, long}, "/")} {
		c := directCamera("demo", path)
		want := path
		if want == "" {
			want = "demo"
		}
		if c.validate() != nil || c.mount() != want || c.raw() != want {
			t.Errorf("invalid copy handling for %q", path)
		}
		c.Mode = "mute"
		if c.validate() != nil || c.mount() != want || c.raw() != "raw-demo" {
			t.Errorf("invalid transcoded handling for %q", path)
		}
	}
	for _, path := range []string{"/a", "a/", "a//b", "a/b/c/d/e", long + "x", "too/" + long + "x", "a/1bad", "A", "a?user=redacted", "a#b", "a%2fb", "a/../b", "a\\b", "a\n", "a/b c", "a/-", "raw-cam", "test/raw-cam", "all", "all_others", "a/all_others", "con", "a/nul", "com1", "aux/ok"} {
		if directCamera("demo", path).validate() == nil {
			t.Errorf("invalid mount accepted %q", path)
		}
	}
	rtmp := directCamera("sink", "stream/live")
	rtmp.Mode, rtmp.Target, rtmp.Dest = "h264", "rtmp", "rtmp://example.invalid/live/test"
	rtmp.Size, rtmp.Audio, rtmp.Bitrate, rtmp.FPS = "original", "mute", 500, 15
	if rtmp.validate() == nil {
		t.Fatal("RTMP should not reserve an RTSP mount")
	}
	rtmp.Path = ""
	if err := rtmp.validate(); err != nil {
		t.Fatal(err)
	}
	cfg := Config{Settings: Settings{Port: 18554}, Channels: []Channel{directCamera("one", ""), directCamera("two", "one")}}
	if cfg.validate() == nil {
		t.Fatal("explicit and default path collision")
	}
	cfg.Channels[0].Path = "stream/live"
	cfg.Channels[1].Path = "stream/live"
	cfg.Channels[1].Mode = "mute"
	if cfg.validate() == nil {
		t.Fatal("copy and transcoded collision")
	}
	cfg.Channels[1].Path = "stream/live2"
	if err := cfg.validate(); err != nil {
		t.Fatal(err)
	}
}

func TestDirectLegacyConfigAndRedaction(t *testing.T) {
	a := testApp(t)
	a.cfg.Port = 554
	if err := a.apply("save", []byte(`{"id":"legacy","name":"原通道","source":"rtsp://demo:secret@example.invalid/cam","mode":"copy","target":"rtsp","transport":"tcp"}`)); err != nil {
		t.Fatal(err)
	}
	c := a.cfg.public().Channels[0]
	if c.mount() != "legacy" || !c.SourceSaved || c.Source != "" {
		t.Fatal("legacy channel or redaction changed")
	}
	c.Path = "stream/live"
	body, _ := json.Marshal(c)
	if err := a.apply("save", body); err != nil {
		t.Fatal(err)
	}
	stored, err := loadConfig(a.cfgFile)
	if err != nil || stored.Channels[0].raw() != "stream/live" || !strings.Contains(stored.Channels[0].Source, "secret") {
		t.Fatal("saved source or mount lost")
	}
	public, _ := json.Marshal(a.state())
	if strings.Contains(string(public), "secret") || !strings.Contains(string(public), `"path":"stream/live"`) {
		t.Fatal("state leaked secret or lost path")
	}
}

func TestDirectRecorderACL(t *testing.T) {
	for _, bad := range []string{"", "192.168.2.0/24", "0.0.0.0", "127.0.0.1", "192.0.2.1", "fd00::1", "10.2.0.1,10.2.0.2"} {
		cfg := baseConfig(Settings{Port: 554, NVR: bad}, 19001)
		if cfg["rtspAddress"] != "127.0.0.1:554" || len(cfg["authInternalUsers"].([]generic)) != 3 {
			t.Fatalf("unsafe bind or ACL for %s", bad)
		}
	}
	s := Settings{Port: 554, NVR: "10.1.2.3"}
	cfg := baseConfig(s, 19001)
	users := cfg["authInternalUsers"].([]generic)
	if cfg["rtspAddress"] != "0.0.0.0:554" || cfg["apiAddress"] != "127.0.0.1:19001" || len(users) != 4 {
		t.Fatal("unexpected ACL or bind")
	}
	for _, u := range users[:3] {
		if !slices.Equal(u["ips"].([]string), []string{"127.0.0.1"}) {
			t.Fatal("internal permission accessible remotely")
		}
	}
	allowed := users[3]["permissions"].([]generic)
	if !slices.Equal(users[3]["ips"].([]string), []string{s.NVR}) || len(allowed) != 1 || allowed[0]["action"] != "read" {
		t.Fatal("recorder has excess permissions")
	}
	pattern := allowed[0]["path"].(string)
	if !strings.HasPrefix(pattern, "~") {
		t.Fatal("missing MediaMTX regex marker")
	}
	re := regexp.MustCompile(pattern[1:])
	for _, path := range []string{"camera1", "stream/live", "a/b/c/d"} {
		if !re.MatchString(path) {
			t.Errorf("valid path denied %s", path)
		}
	}
	for _, path := range []string{"raw-demo", "x/raw-demo", "raw-demo/test", "a/b/c/d/e", "a//b", "foo/../raw-test", "foo%2Fraw-demo"} {
		if re.MatchString(path) {
			t.Errorf("private or invalid path allowed %s", path)
		}
	}
}

type directTransport func(*http.Request) (*http.Response, error)

func (f directTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestDirectAPIPaths(t *testing.T) {
	for _, mode := range []string{"copy", "mute"} {
		a := testApp(t)
		c := directCamera("internal", "stream/live")
		c.Mode = mode
		var calls []string
		client := &http.Client{Transport: directTransport(func(r *http.Request) (*http.Response, error) {
			calls = append(calls, r.Method+" "+r.URL.EscapedPath())
			return &http.Response{StatusCode: 200, Header: make(http.Header), Body: io.NopCloser(strings.NewReader("{}"))}, nil
		})}
		e := &engine{http: client, folder: a.folder, endpoint: "http://127.0.0.1/v3/", settings: Settings{Port: 554}}
		ctx, cancel := context.WithCancel(t.Context())
		cancel() // Exercise path setup and teardown without starting FFmpeg.
		w, err := startChannel(ctx, a, e, c, 0)
		if err != nil {
			t.Fatal(err)
		}
		w.shutdown(e)
		want := []string{"POST /v3/config/paths/replace/stream/live"}
		if mode == "mute" {
			want = append(want, "POST /v3/config/paths/replace/raw-internal", "DELETE /v3/config/paths/delete/raw-internal")
		}
		want = append(want, "DELETE /v3/config/paths/delete/stream/live")
		if !slices.Equal(want, calls) {
			t.Errorf("bad API paths %v", calls)
		}
	}
}

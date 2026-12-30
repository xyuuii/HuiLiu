package main

import (
	"bytes"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func mockCamera() Channel {
	c := directCamera("cam01", "")
	c.Source = ""
	c.Camera = Camera{CameraType: "dahua", CameraIP: "192.168.20.30", CameraPort: 554, CameraChannel: 1, CameraUser: "viewer", CameraPassword: "X@p#%: /&?字"}
	return c
}
func TestCameraTemplatesAndEncoding(t *testing.T) {
	for _, test := range []struct {
		brand           string
		channel, stream int
		path            string
	}{
		{"dahua", 1, 0, "/cam/realmonitor?channel=1&subtype=0"},
		{"dahua", 8, 1, "/cam/realmonitor?channel=8&subtype=1"},
		{"hikvision", 1, 0, "/Streaming/Channels/101"},
		{"hikvision", 13, 1, "/Streaming/Channels/1302"},
		{"custom", 0, 0, "/feed/live?track=1&view=abc"},
	} {
		c := mockCamera()
		c.CameraType = test.brand
		c.CameraChannel = test.channel
		c.CameraStream = test.stream
		if test.brand == "custom" {
			c.CameraPath = "feed/live?track=1&view=abc"
		}
		if err := c.setSource(Channel{}); err != nil {
			t.Fatal(err)
		}
		if err := c.validate(); err != nil {
			t.Fatal(err)
		}
		u, err := url.Parse(c.Source)
		if err != nil || u.Host != "192.168.20.30:554" || u.RequestURI() != test.path || u.User.Username() != c.CameraUser {
			t.Fatal("incorrect URL")
		}
		if pass, _ := u.User.Password(); pass != c.CameraPassword {
			t.Fatal("password encoding failed")
		}
	}
}
func TestCameraEditAndRedaction(t *testing.T) {
	a := testApp(t)
	c := mockCamera()
	c.CameraType = "custom"
	c.CameraPath = "/live?a=hiddenProof"
	b, _ := json.Marshal(c)
	if err := a.apply("save", b); err != nil {
		t.Fatal(err)
	}
	pg := a.cfg.public().Channels[0]
	if !pg.CameraPasswordSaved || pg.CameraPassword != "" || pg.CameraPath != "" || pg.Source != "" {
		t.Fatal("unredacted fields")
	}
	data, _ := json.Marshal(a.state())
	for _, v := range []string{"hiddenProof", "X@p", "X%40p"} {
		if bytes.Contains(data, []byte(v)) {
			t.Fatal("leak")
		}
	}
	pg.Name = "renamed"
	b, _ = json.Marshal(pg)
	if err := a.apply("save", b); err != nil || a.cfg.Channels[0].CameraPassword != c.CameraPassword || a.cfg.Channels[0].CameraPath != c.CameraPath {
		t.Fatal("edit dropped secret/path")
	}
	pg.CameraIP = "192.168.20.31"
	pg.CameraPath = "/next"
	b, _ = json.Marshal(pg)
	if err := a.apply("save", b); err == nil {
		t.Fatal("password moved to different host")
	}
	pg.CameraPassword = "new"
	b, _ = json.Marshal(pg)
	if err := a.apply("save", b); err != nil {
		t.Fatal(err)
	}
	cfg, e := loadConfig(a.cfgFile)
	if e != nil || cfg.Channels[0].CameraPassword != "new" || strings.Contains(cfg.Channels[0].Source, "hiddenProof") {
		t.Fatal("edit not persisted")
	}
}
func TestInvalidCamera(t *testing.T) {
	for _, change := range []func(*Channel){
		func(c *Channel) { c.CameraIP = "192.0.2.44:554:18554" },
		func(c *Channel) { c.CameraIP = "camera@192.0.2.44" },
		func(c *Channel) { c.CameraPort = 65536 },
		func(c *Channel) { c.CameraChannel = 257 },
		func(c *Channel) { c.CameraStream = 2 },
		func(c *Channel) { c.CameraPassword = "" },
		func(c *Channel) { c.CameraUser = "" },
		func(c *Channel) { c.CameraUser = "login:admin" },
		func(c *Channel) { c.CameraType = "custom"; c.CameraPath = "//host/other" },
		func(c *Channel) { c.CameraType = "custom"; c.CameraPath = "rtsp://other" },
	} {
		c := mockCamera()
		change(&c)
		if c.setSource(Channel{}) == nil {
			t.Error("invalid camera accepted")
		}
	}
	if endpoint("rtsp://192.0.2.44:554:18554/cam01", "rtsp") {
		t.Fatal("two ports accepted")
	}
}
func TestRecorderCredentials(t *testing.T) {
	s := Settings{Port: 18554, Host: "10.33.2.18", NVR: "10.33.2.19", NVRAuth: true, NVRUser: "recorder", NVRPassword: "test@password##"}
	if s.checkAuth() != nil {
		t.Fatal("legitimate user denied")
	}
	cfg := baseConfig(s, 19863)
	reader := cfg["authInternalUsers"].([]generic)[3]
	if reader["user"] != s.NVRUser || reader["pass"] == s.NVRPassword || reader["ips"].([]string)[0] != s.NVR || reader["permissions"].([]generic)[0]["action"] != "read" {
		t.Fatal("incorrect scope")
	}
	public := Config{Settings: s}.public()
	if !public.NVRPasswordSaved || public.NVRPassword != "" {
		t.Fatal("credential leak")
	}
	edit := public.Settings
	if edit.setRecorder(s) != nil || edit != s {
		t.Fatal("preserve password")
	}
	edit = public.Settings
	edit.NVR = "10.33.2.21"
	if edit.setRecorder(s) == nil {
		t.Fatal("NVR changed with old password")
	}
	for _, bad := range []string{"", "any", "ANY", "relaypub", "adminrelay", "user:name", "a\nb"} {
		v := s
		v.NVRUser = bad
		if v.checkAuth() == nil || len(baseConfig(v, 10932)["authInternalUsers"].([]generic)) != 3 {
			t.Fatal("invalid recorder authorized")
		}
	}
}
func TestImportPortableOne(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "channels.dat")
	cfg := Config{Settings: Settings{Port: 18554, Host: "127.0.0.1"}, Channels: []Channel{directCamera("one", "stream/live")}}
	if err := persist(p, cfg); err != nil {
		t.Fatal(err)
	}
	prior, _ := os.ReadFile(p)
	if err := importLegacy(dir); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(dir, profileName)
	loaded, e := loadConfig(target)
	if e != nil || len(loaded.Channels) != 1 || loaded.Channels[0] != cfg.Channels[0] {
		t.Fatal("bad import")
	}
	loaded.Channels[0].Name = "changed"
	if err := persist(target, loaded); err != nil {
		t.Fatal(err)
	}
	if err := importLegacy(dir); err != nil {
		t.Fatal(err)
	}
	after, _ := os.ReadFile(p)
	latest, _ := loadConfig(target)
	if !bytes.Equal(prior, after) || latest.Channels[0].Name != "changed" {
		t.Fatal("overwrote profile")
	}
}

func TestRejectUnusableRecorderPasswords(t *testing.T) {
	s := Settings{Port: 18554, Host: "10.33.2.18", NVR: "10.33.2.19", NVRAuth: true, NVRUser: "recorder"}
	for _, pass := range []string{"invalid%pass", "a:b", "x y", "a/b", "hello,world", "密码", "", "hello?", "b\\c"} {
		s.NVRPassword = pass
		if s.checkAuth() == nil {
			t.Fatal("invalid credential accepted")
		}
	}
	s.NVRPassword = "Aa01!#$&()*+.;<=>@[]^_{}-"
	if err := s.checkAuth(); err != nil {
		t.Fatal(err)
	}
}

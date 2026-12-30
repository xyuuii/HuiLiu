package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestPortableDefaults(t *testing.T) {
	a := testApp(t)
	if err := a.apply("notify", []byte("{}")); err == nil {
		t.Fatal("unexpected integration")
	}
	s, _ := json.Marshal(a.state())
	for _, v := range []string{"notify", "waterToken", "webhook", "微信通知", "告警", "激活码", "配套密钥"} {
		if strings.Contains(html, v) || strings.Contains(string(s), v) {
			t.Fatal(v)
		}
	}
	cfg, e := loadConfig(a.cfgFile)
	if e != nil || len(cfg.Channels) != 0 || cfg.Host != "127.0.0.1" || cfg.NVR != "" {
		t.Fatal("first run not isolated")
	}
}

func TestTitleOnlyAndSwitchOff(t *testing.T) {
	a := testApp(t)
	c := directCamera("camera", "")
	c.Title = "一号进水口"
	c.Mode = "overlay"
	c.BaseMode = "copy"
	c.Size = "original"
	c.FPS = 25
	c.Bitrate = 1800
	c.Audio = "mute"
	b, _ := json.Marshal(c)
	if err := a.apply("save", b); err != nil {
		t.Fatal(err)
	}
	filters := relayFilters(c, "windows")
	if !strings.Contains(filters, "title.txt") || strings.Contains(filters, "live.txt") {
		t.Fatal(filters)
	}
	if _, err := syncCaption(c, a.folder, time.Now()); err != nil {
		t.Fatal(err)
	}
	if raw, e := os.ReadFile(filepath.Join(a.folder, "title.txt")); e != nil || string(raw) != c.Title {
		t.Fatal("wrong title")
	}
	c.Source = ""
	c.Mode = c.BaseMode
	b, _ = json.Marshal(c)
	if err := a.apply("save", b); err != nil {
		t.Fatal(err)
	}
	q, e := loadConfig(a.cfgFile)
	if e != nil || len(q.Channels) != 1 || q.Channels[0].Title != c.Title || q.Channels[0].Source == "" || q.Channels[0].needsFF() {
		t.Fatal("toggle lost original")
	}
}

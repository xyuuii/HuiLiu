package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestJournalHistory(t *testing.T) {
	a := testApp(t)
	a.initJournal()
	j := a.journal
	when := time.Now().Format(journalLayout)
	guardLog(a.folder, "主程序已退出")
	guardLog(a.folder, "守护中 · 运行正常")
	guardLog(a.folder, "rtsp://never-copy-me")
	a.cfg.Channels = []Channel{{ID: "camera_a", Name: "private name", Source: "rtsp://user:secret@10.0.0.3:554/top?token=hidden"}}
	a.log("camera_a · 配置已保存")
	a.update("camera_a", status{Input: "断流重试", Warning: "上游拒绝访问，请核对账号和权限"})
	a.update("camera_a", status{Input: "已连接", Up: true})
	j.add("recorder", "info", "camera_a", "10.0.0.20", "录像机已开始取流")
	j.add("recorder", "error", "", "10.0.0.21", "认证失败")
	a.closeJournal()
	b := &app{folder: a.folder}
	b.initJournal()
	b.closeJournal()
	page, err := b.journalPage([]byte(`{"kind":"recorder","limit":1}`))
	if err != nil {
		t.Fatal(err)
	}
	got := page.(journalResult)
	if len(got.Items) != 1 || !got.More || got.Items[0].IP != "10.0.0.21" {
		t.Fatal("first page")
	}
	next, err := b.journal.read(journalQuery{Kind: "recorder", Offset: 1, Limit: 1})
	if err != nil || len(next.Items) != 1 || next.More || next.Items[0].IP != "10.0.0.20" {
		t.Fatal("next page")
	}
	filtered, err := j.read(journalQuery{Date: when, Level: "error", Q: "10.0.0.3"})
	if err != nil || len(filtered.Items) != 1 || filtered.Items[0].Channel != "camera_a" {
		t.Fatal("filter failed")
	}
	all, err := b.journal.read(journalQuery{})
	if err != nil || all.Warning != "" {
		t.Fatal("history read")
	}
	raw, _ := json.Marshal(all)
	for _, s := range []string{"secret", "token=hidden", "rtsp://", "never-copy-me", "private name", "守护中"} {
		if bytes.Contains(raw, []byte(s)) {
			t.Fatal("journal contained private text or heartbeat")
		}
	}
	for _, s := range []string{"主程序已退出", "画面恢复", "汇流主程序启动", "认证失败"} {
		if !bytes.Contains(raw, []byte(s)) {
			t.Fatal("missing " + s)
		}
	}
	if _, err := j.read(journalQuery{Date: "../../../../.."}); err == nil {
		t.Fatal("invalid date")
	}
	if _, err := j.read(journalQuery{Kind: "any"}); err == nil {
		t.Fatal("invalid kind")
	}
}

func TestJournalLimits(t *testing.T) {
	dir := t.TempDir()
	now := time.Now()
	old := dayPath(dir, now.AddDate(0, 0, -14).Format(journalLayout))
	yesterday := dayPath(dir, now.AddDate(0, 0, -1).Format(journalLayout))
	today := dayPath(dir, now.Format(journalLayout))
	for _, p := range []string{old, old + ".1", old + ".keep", yesterday, today, today + ".1"} {
		if err := os.WriteFile(p, bytes.Repeat([]byte{' '}, journalPart), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := pruneJournal(dir, now); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{old, old + ".1"} {
		if _, err := os.Stat(p); !os.IsNotExist(err) {
			t.Fatal("old log retained")
		}
	}
	if err := appendJournal(dir, journalEvent{Time: now.Format(time.DateTime), Kind: "system", Message: "test"}); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{old + ".keep", yesterday, today + ".1"} {
		if fi, e := os.Stat(p); e != nil || fi.Size() != journalPart {
			t.Fatal("pruned wrong file")
		}
	}
	if fi, e := os.Stat(today); e != nil || fi.Size() >= journalPart {
		t.Fatal("size limit")
	}
	j := &eventJournal{queue: make(chan journalEvent, 1)}
	j.add("system", "info", "", "", "first")
	j.add("system", "info", "", "", "second")
	if j.lost.Load() != 1 {
		t.Fatal("full queue should skip instead of blocking")
	}
}
func TestJournalParser(t *testing.T) {
	a := testApp(t)
	a.initJournal()
	m := newMediaJournal(a.journal, "10.12.0.4")
	c := Channel{ID: "cam17", Mode: "overlay", Path: "stream/live", Camera: Camera{CameraIP: "10.12.0.3"}}
	m.route(c, false)
	m.Write(bytes.Repeat([]byte{'x'}, 19000))
	m.Write([]byte("\n"))
	for _, line := range []string{
		"[path raw-cam17] [RTSP source] bad status code: 401 (Unauthorized)",
		"[path raw-cam17] [RTSP source] bad status code: 401 (Unauthorized)",
		"[path raw-cam17] [RTSP source] bad status code: 404 (Not found)",
		"[path raw-cam17] [RTSP source] dial tcp 10.12.0.3:554: i/o timeout",
		"[path raw-cam17] [RTSP source] rtsp://private:password@badpath/top?secret",
		"[RTSP] [conn 127.0.0.1:10880] opened",
		"[RTSP] [conn 10.12.0.10:3200] opened",
		"[RTSP] [conn 10.12.0.4:3400] opened",
		"[RTSP] [conn 10.12.0.4:3400] closed: EOF",
		"[RTSP] [conn 10.12.0.4:3401] failed to authenticate: authentication failed",
		"[RTSP] [conn 10.12.0.4:3401] closed: failed to authenticate: authentication failed",
		"[RTSP] [conn 10.12.0.4:3402] closed: path 'private-unknown' is not configured",
		"[RTSP] [conn 10.12.0.4:3500] opened",
		"[RTSP] [session a6c0c331] created by 10.12.0.4:3500",
		"[RTSP] [session a6c0c331] is reading from path 'stream/live', with TCP, 1 track (H264)",
		"[RTSP] [session a6c0c331] destroyed: torn down by 10.12.0.4:3500",
		"[RTSP] [conn 10.12.0.4:3500] closed: EOF",
		"[RTSP] [conn 10.12.0.4:3501] closed: rtsp://leaky:test@private/",
	} {
		raw, _ := json.Marshal(generic{"message": line, "level": "ERR"})
		m.Write(raw[:5])
		m.Write(append(raw[5:], '\r', '\n'))
	}
	a.closeJournal()
	out, err := a.journal.read(journalQuery{})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(out)
	for _, s := range []string{"401", "404", "超时", "未授权", "尚未开始", "录像机取流认证失败", "路径未配置", "已开始取流", "已断开取流"} {
		if bytes.Count(b, []byte(s)) != 1 {
			t.Fatal(s, string(b))
		}
	}
	for _, s := range []string{"private", "password", "raw-cam", "127.0.0.1", "secret", "stream/live", "rtsp://", "leaky"} {
		if bytes.Contains(b, []byte(s)) {
			t.Fatal("unredacted message")
		}
	}
	if len(m.sessions) != 0 || len(m.clients) != 1 {
		t.Fatal("session tracking")
	}
}

// Feed actual 1.23 logs through the production decoder. All network traffic
// stays on loopback. Replace only the synthetic client IP for recorder events
// because loopback clients are intentionally ignored in normal operation.
func TestJournalMediaIntegration(t *testing.T) {
	mtx, ff := os.Getenv("RELAY_TEST_MTX"), os.Getenv("RELAY_TEST_FFMPEG")
	if mtx == "" || ff == "" {
		t.Skip("test binaries not provided")
	}
	a := testApp(t)
	a.mtx = mtx
	a.ff = ff
	a.initJournal()
	defer a.closeJournal()
	port, err := freePort()
	if err != nil {
		t.Fatal(err)
	}
	eng, err := a.start(Settings{Host: "127.0.0.1", Port: port})
	if err != nil {
		t.Fatal(err)
	}
	defer eng.close()
	upstream, e := freePort()
	if e != nil {
		t.Fatal(e)
	}
	addr := fmt.Sprintf("127.0.0.1:%d", upstream)
	cfg := generic{"logLevel": "info", "logStructured": true, "rtspAddress": addr, "rtspTransports": []string{"tcp"}, "rtspAuthMethods": []string{"digest", "basic"}, "moq": false, "webrtc": false, "rtmp": false, "hls": false, "srt": false,
		"authInternalUsers": []generic{{"user": "any", "ips": []string{"127.0.0.1"}, "permissions": []generic{{"action": "publish"}}}, {"user": "viewer", "pass": "TestSecret99", "ips": []string{"127.0.0.1"}, "permissions": []generic{{"action": "read"}}}},
		"paths":             generic{"testvideo": generic{}}}
	raw, _ := json.Marshal(cfg)
	file := filepath.Join(a.folder, "sim.yml")
	if e = os.WriteFile(file, raw, 0600); e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	source := exec.CommandContext(ctx, mtx, file)
	var buf bytes.Buffer
	source.Stdout = &buf
	source.Stderr = &buf
	if e = source.Start(); e != nil {
		t.Fatal(e)
	}
	defer func() {
		if source.ProcessState == nil {
			source.Process.Kill()
			source.Wait()
		}
	}()
	seen := false
	for i := 0; i < 30; i++ {
		if l, e := net.DialTimeout("tcp", addr, 100*time.Millisecond); e == nil {
			l.Close()
			seen = true
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	if !seen {
		t.Fatal("fixture did not start")
	}
	publish := exec.CommandContext(ctx, ff, "-v", "error", "-re", "-f", "lavfi", "-i", "testsrc2=size=320x180:rate=10", "-c:v", "libx264", "-preset", "ultrafast", "-threads", "1", "-g", "10", "-tune", "zerolatency", "-f", "rtsp", "-rtsp_transport", "tcp", "rtsp://"+addr+"/testvideo")
	if err = publish.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { publish.Process.Kill(); publish.Wait() }()
	time.Sleep(time.Second)
	c := Channel{ID: "cam01", Path: "testvideo", Mode: "copy", Transport: "tcp", Source: "rtsp://viewer:BadExample@" + addr + "/testvideo"}
	w, err := startChannel(ctx, a, eng, c, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer w.shutdown(eng)
	for _, login := range []string{"", "viewer:TestSecret99@"} {
		load := exec.CommandContext(ctx, ff, "-v", "error", "-timeout", "4000000", "-rtsp_transport", "tcp", "-i", "rtsp://"+login+addr+"/testvideo", "-frames:v", "1", "-f", "null", "-")
		if (load.Run() == nil) != (login != "") {
			t.Fatal("unexpected client result")
		}
	}
	// MediaMTX intentionally delays rejected auth requests.
	for i := 0; i < 90; i++ {
		got, _ := a.journal.read(journalQuery{Kind: "camera", Q: "401"})
		if len(got.Items) > 0 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	time.Sleep(200 * time.Millisecond)
	source.Process.Kill()
	source.Wait()
	decoder := newMediaJournal(a.journal, "10.0.0.19")
	decoder.route(c, false)
	decoder.Write(bytes.ReplaceAll(buf.Bytes(), []byte("127.0.0.1:"), []byte("10.0.0.19:")))
	a.closeJournal()
	out, err := a.journal.read(journalQuery{})
	if err != nil {
		t.Fatal(err)
	}
	data, _ := json.Marshal(out)
	for _, want := range []string{"摄像头认证失败", "录像机取流认证失败", "录像机已开始取流", "录像机已断开取流", "10.0.0.19", "cam01"} {
		if !bytes.Contains(data, []byte(want)) {
			t.Fatal(want, string(data))
		}
	}
	for _, never := range []string{"BadExample", "TestSecret99", "viewer", "rtsp://"} {
		if strings.Contains(string(data), never) {
			t.Fatal("unredacted secret")
		}
	}
}

func TestJournalPartialTail(t *testing.T) {
	a := testApp(t)
	dir := logDir(a.folder)
	if err := prepareJournalDir(dir); err != nil {
		t.Fatal(err)
	}
	path := dayPath(dir, time.Now().Format(journalLayout))
	if err := os.WriteFile(path, []byte(`{"message":"unfinished`), 0600); err != nil {
		t.Fatal(err)
	}
	a.initJournal()
	a.closeJournal()
	out, err := a.journal.read(journalQuery{})
	if err != nil || len(out.Items) != 2 || out.Items[1].Message != "汇流主程序启动" {
		t.Fatal(out, err)
	}
}

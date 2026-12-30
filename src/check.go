package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image/jpeg"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// Isolated check. Never opens the user's production profile, camera or RTMP destination.
func checkLocal() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	bin := filepath.Join(filepath.Dir(exe), "bin")
	suffix := filepath.Ext(exe)
	if suffix != ".exe" {
		suffix = ""
	}
	temp, err := os.MkdirTemp("", "HuiLiu-check-*")
	if err != nil {
		return errors.New("无法创建临时文件夹")
	}
	defer os.RemoveAll(temp)
	temp, err = filepath.EvalSymlinks(temp)
	if err != nil {
		return errors.New("无法确定临时目录")
	}
	a := &app{mtx: filepath.Join(bin, "mediamtx"+suffix), ff: filepath.Join(bin, "ffmpeg"+suffix), folder: temp}
	if err = setupJob(); err != nil {
		return errors.New("进程管理不可用")
	}
	key := []byte(nonce())
	cipher, err := protect(key)
	if err != nil {
		return errors.New("无法使用当前用户保护配置")
	}
	decoded, err := unprotect(cipher)
	if err != nil || !bytes.Equal(key, decoded) {
		return errors.New("配置读写自检失败")
	}
	fmt.Println("[1/4] 当前用户配置读写正常")
	port, err := freePort()
	if err != nil {
		return errors.New("本机回环端口不可用")
	}
	eng, err := a.start(Settings{Port: port, Host: "127.0.0.1"})
	if err != nil {
		return errors.New("MediaMTX 启动失败，请确认 bin 目录完整且允许本机回环通信")
	}
	defer eng.close()
	if eng.call("POST", "config/paths/replace/test-input", generic{"source": "publisher"}, nil) != nil {
		return errors.New("无法创建测试输入")
	}
	fmt.Println("[2/4] MediaMTX 本机接口正常")
	ctx, stop := context.WithTimeout(context.Background(), 48*time.Second)
	defer stop()
	sink := fmt.Sprintf("rtsp://relaypub:%s@127.0.0.1:%d/test-input", eng.pub, port)
	cmd := exec.CommandContext(ctx, a.ff, "-nostdin", "-v", "error", "-re", "-f", "lavfi", "-i", "color=black:s=640x360:r=15", "-c:v", "libx264", "-preset", "ultrafast", "-tune", "zerolatency", "-threads", "1", "-g", "15", "-f", "rtsp", "-rtsp_transport", "tcp", sink)
	prepCmd(cmd)
	if err = cmd.Start(); err != nil {
		return errors.New("FFmpeg 启动失败，请确认 bin 目录完整")
	}
	defer func() { stop(); cmd.Wait() }()
	wait := func(sec int, fn func() bool) bool {
		end := time.Now().Add(time.Duration(sec) * time.Second)
		for time.Now().Before(end) && ctx.Err() == nil {
			if fn() {
				return true
			}
			time.Sleep(300 * time.Millisecond)
		}
		return false
	}
	up := func(path string) bool {
		var p pathInfo
		return eng.call("GET", "paths/get/"+path, nil, &p) == nil && p.up()
	}
	if !wait(8, func() bool { return up("test-input") }) {
		return errors.New("生成测试画面失败，请检查 FFmpeg 与本机 RTSP 通信")
	}
	file := filepath.Join(temp, "flow.txt")
	if os.WriteFile(file, []byte("瞬时流量：['12.34']m³/s"), 0600) != nil {
		return errors.New("无法创建模拟数据")
	}
	c := Channel{ID: "sample", Path: "stream/live", Name: "本机自检", Source: localURL(port, "test-input"), Transport: "tcp", Mode: "overlay", Target: "rtsp", Title: "本机自检 · 模拟数据", DataFile: file, StaleMin: 5, Size: "original", FPS: 15, Bitrate: 800, Audio: "mute", Detect: true, Seconds: 5, Enabled: true}
	w, err := startChannel(ctx, a, eng, c, 0)
	if err != nil {
		return err
	}
	defer w.shutdown(eng)
	if !wait(20, func() bool { return up(c.mount()) }) {
		return errors.New("转码输出超时，请确认 FFmpeg 和微软雅黑字体可用")
	}
	im, err := snapshot(ctx, a.ff, localURL(port, c.mount()))
	if err != nil {
		return errors.New("无法抓取转码测试图")
	}
	img, err := jpeg.Decode(bytes.NewReader(im))
	if err != nil {
		return errors.New("测试图无法解码")
	}
	for _, y := range []int{23, 41} {
		white := 0
		for j := y; j < y+17; j++ {
			for i := 20; i < 380; i++ {
				r, g, b, _ := img.At(i, j).RGBA()
				if r+g+b > 3*42000 {
					white++
				}
			}
		}
		if white < 15 {
			return errors.New("未发现完整的双行叠字")
		}
	}
	if !strings.HasSuffix(w.caption, " 更新") {
		return errors.New("模拟文字读取失败")
	}
	fmt.Println("[3/4] RTSP 拉流、H.264 转码、双行叠字与截图正常")
	if !wait(15, func() bool { return w.video.Load() == "black" }) {
		return errors.New("未识别叠字前的连续黑屏")
	}
	fmt.Println("[4/4] 叠字前黑屏检测正常")
	return nil
}

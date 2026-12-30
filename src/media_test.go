package main

import (
	"bufio"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestRelayArgs(t *testing.T) {
	const src = "rtsp://127.0.0.1:8554/source"
	const dst = "rtsp://127.0.0.1:8554/destination"
	const push = "rtmps://localhost/live/key?a=b&c=d"
	c := Channel{Mode: "mute", Audio: "silence"}
	cmd := strings.Join(relayArgs(c, src, dst), " ")
	if !strings.Contains(cmd, "-stats_period 2 -progress pipe:1 -rtsp_transport tcp -timeout 10000000 -i "+src) ||
		!strings.HasSuffix(cmd, "-c:v copy -an -f rtsp -rtsp_transport tcp "+dst) || strings.Contains(cmd, "anullsrc") {
		t.Fatal(cmd)
	}
	c = Channel{Mode: "overlay", Size: "1280x720", FPS: 25, Bitrate: 1800, Audio: "silence", Title: "not_in_args", DataFile: "not_in_args"}
	args := relayArgs(c, src, push)
	cmd = strings.Join(args, " ")
	for _, want := range []string{"-c:v libx264", "-profile:v baseline", "-ar 48000 -ac 2", "-pix_fmt yuv420p", "-tune zerolatency", "-g 50",
		"-b:v 1800k", "fps=25,scale=1280:720", "-map 1:a:0 -shortest", "-c:a aac", "-f flv", "textfile=title.txt", "textfile=live.txt"} {
		if !strings.Contains(cmd, want) {
			t.Errorf("missing %s in %s", want, cmd)
		}
	}
	if strings.Contains(cmd, "not_in_args") || strings.Count(cmd, ":reload=25:expansion=none") != 2 || args[len(args)-1] != push {
		t.Fatal(cmd)
	}
	if !strings.Contains(relayFilters(c, "windows"), `fontfile='C\:/Windows/Fonts/msyh.ttc'`) {
		t.Fatal("bad font escape")
	}
	c.Mode, c.Audio, c.Size = "h264", "aac", "original"
	cmd = strings.Join(relayArgs(c, src, dst), " ")
	if !strings.Contains(cmd, "-map 0:a:0?") || strings.Contains(cmd, "drawtext") || strings.Contains(cmd, "scale=") {
		t.Fatal(cmd)
	}
}

// A constant background ensures that the only possible source of differing
// video frames is the live text file. Renew it after seeing the first frame.
func TestCaptionReload(t *testing.T) {
	bin := os.Getenv("RELAY_TEST_FFMPEG")
	if bin == "" {
		t.Skip("RELAY_TEST_FFMPEG not set")
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	c := Channel{Mode: "overlay", Size: "original", FPS: 15, Title: "实时监控", DataFile: filepath.Join(dir, "flow.txt"), StaleMin: 5}
	update := func(value string) error {
		if err := os.WriteFile(c.DataFile, []byte("瞬时流量：['"+value+"']m³/s"), 0600); err != nil {
			return err
		}
		_, err := syncCaption(c, dir, time.Now())
		return err
	}
	if err := update("10.25"); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "-nostdin", "-hide_banner", "-loglevel", "error", "-re", "-f", "lavfi", "-i",
		"color=black:s=640x360:r=15:d=3", "-vf", relayFilters(c, runtime.GOOS), "-flush_packets", "1", "-f", "framemd5", "pipe:1")
	cmd.Dir = dir
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	var frames []string
	sc := bufio.NewScanner(stdout)
	for sc.Scan() {
		line := sc.Text()
		if strings.HasPrefix(line, "#") {
			continue
		}
		frames = append(frames, strings.TrimSpace(line[strings.LastIndexByte(line, ',')+1:]))
		if len(frames) == 1 {
			if err := update("37.89"); err != nil {
				t.Error(err)
			}
		}
	}
	if err := cmd.Wait(); err != nil {
		t.Fatal(err)
	}
	if err := sc.Err(); err != nil {
		t.Fatal(err)
	}
	if len(frames) != 45 || frames[0] == frames[44] {
		t.Fatal("caption did not update within three seconds")
	}
	for i := 1; i < len(frames); i++ {
		if frames[i] != frames[i-1] {
			if i%15 != 0 {
				t.Fatalf("caption changed off schedule at frame %d", i)
			}
			t.Logf("caption refreshed at frame %d", i)
		}
	}
}

func TestWindowsCaptionPaths(t *testing.T) {
	for _, path := range []string{`D:\数据\瞬时流量.txt`, `c:/data station/live.TXT`} {
		if !captionPathFor(path, "windows") {
			t.Errorf("valid path rejected %s", path)
		}
	}
	for _, path := range []string{"", `x.txt`, `C:feed.txt`, `//server/share/live.txt`, `\\?\C:\data.txt`, `\\.\pipe\x.txt`, `C:\..\file.txt`, `c:\dir \live.txt`, `d:\test:stream.txt`, `C:\dev\COM1.txt`, `D:\conIN$.txt`, `C:\NUL .txt`, `c:\a.csv`, "C:/evil\n.txt"} {
		if captionPathFor(path, "windows") {
			t.Errorf("unsafe path accepted %s", path)
		}
	}
}

func TestSyncCaption(t *testing.T) {
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(dir, "数据.txt")
	c := Channel{Title: "测试监控", DataFile: src, StaleMin: 2}
	now := time.Date(2026, 12, 25, 15, 7, 1, 0, time.Local)
	write := func(line string) {
		t.Helper()
		if err := os.WriteFile(src, []byte(line), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chtimes(src, now, now); err != nil {
			t.Fatal(err)
		}
	}
	check := func(at time.Time, want, status string) {
		t.Helper()
		got, err := syncCaption(c, dir, at)
		if err != nil || got != status {
			t.Fatalf("status %q error %v, want %q", got, err, status)
		}
		for n, w := range map[string]string{"title.txt": c.Title, "live.txt": want} {
			b, err := os.ReadFile(filepath.Join(dir, n))
			if err != nil || string(b) != w {
				t.Fatalf("got %q error %v, want %q", b, err, w)
			}
		}
	}
	check(now, "瞬时流量：文件不可用", "流量文件不可用")
	const good = "流量 15:07 更新"
	write("\ufeff瞬时流量：['26.39']m³/s\r\n" + strings.Repeat("data", 3000))
	check(now, "瞬时流量：26.39m³/s", good)
	cache := filepath.Join(dir, "live.txt")
	before, err := os.Stat(cache)
	if err != nil {
		t.Fatal(err)
	}
	check(now.Add(time.Minute), "瞬时流量：26.39m³/s", good)
	after, err := os.Stat(cache)
	if err != nil || !os.SameFile(before, after) || !before.ModTime().Equal(after.ModTime()) {
		t.Fatal("unchanged cache was rewritten")
	}
	check(now.Add(121*time.Second), "瞬时流量：数据已过期", "流量已过期")
	write(`流量 ["-1.25"] m³/s ['状态'] %{n}`)
	check(now, `流量 -1.25 m³/s ['状态'] %{n}`, good)
	for _, bad := range []string{"", "\xff", strings.Repeat("a", 4097)} {
		write(bad)
		check(now, "瞬时流量：格式异常", "流量文件格式异常")
	}
	write("正常")
	if _, err := syncCaption(c, src, now); err == nil {
		t.Fatal("writing to a file as directory should fail")
	}
	if link := filepath.Join(dir, "link.txt"); os.Symlink(src, link) == nil {
		c.DataFile = link
		check(now, "瞬时流量：文件不可用", "流量文件不可用")
	}
}

// Set RELAY_TEST_FFMPEG to an FFmpeg binary with drawtext enabled to run an
// offline encoder test. Only the RTSP input and network destination are replaced.
func TestRelayEncoder(t *testing.T) {
	bin := os.Getenv("RELAY_TEST_FFMPEG")
	if bin == "" {
		t.Skip("RELAY_TEST_FFMPEG not set")
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	c := Channel{Title: "测试监控", DataFile: filepath.Join(dir, "flow.txt"), StaleMin: 5, Mode: "overlay", Size: "1280x720", FPS: 15, Bitrate: 1200}
	if err := os.WriteFile(c.DataFile, []byte("瞬时流量：['26.39']m³/s %{literal}"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := syncCaption(c, dir, time.Now()); err != nil {
		t.Fatal(err)
	}
	for _, audio := range []string{"silence", "aac", "mute"} {
		c.Audio = audio
		args := relayArgs(c, "internal", "rtmp://localhost/test")
		start, end := slices.Index(args, "-rtsp_transport"), slices.Index(args, "internal")+1
		args = slices.Replace(args, start, end, "-f", "lavfi", "-i", "testsrc2=s=320x240:r=15:d=3")
		args[len(args)-1] = filepath.Join(dir, audio+".flv")
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		cmd := exec.CommandContext(ctx, bin, args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		cancel()
		res := string(out)
		if err != nil || !strings.Contains(res, "frame=45\n") || !strings.Contains(res, "progress=end") || audio == "silence" && !strings.Contains(res, "progress=continue") {
			t.Fatalf("%s %v %s", audio, err, res)
		}
		t.Logf("%s %s", audio, res)
	}
}

func TestQSVAndCombinedFrames(t *testing.T) {
	c := Channel{Encoder: "qsv", Mode: "overlay", FPS: 30, Size: "1280x720", Bitrate: 2500, Detect: true, Audio: "silence"}
	cmd := strings.Join(relayArgs(c, "src", "rtsp://127.0.0.1:18554/demo"), " ")
	for _, s := range []string{"-hwaccel d3d11va", "-c:v h264_qsv -profile:v baseline", "-ar 48000 -ac 2", "-progress pipe:2", "[0:v:0]split=2[main][orig]", "[orig]select=", "[main]fps=30", "pipe:1"} {
		if !strings.Contains(cmd, s) {
			t.Fatal("missing", s)
		}
	}
	if strings.Contains(cmd, "libx264") || strings.Count(cmd, "-i src") != 1 {
		t.Fatal("wrong decoder count")
	}
	w := &worker{}
	x := &monitorWriter{worker: w, det: blackDetector{state: "checking", threshold: 0}}
	frame := make([]byte, grayFrameSize)
	x.Write(frame[:3])
	x.Write(frame[3:])
	if w.video.Load() != "black" {
		t.Fatal("black input missed")
	}
	for i := range frame {
		frame[i] = 255
	}
	x.Write(append(frame, frame...))
	x.Write(frame)
	if w.video.Load() != "ok" {
		t.Fatal("recovery missed")
	}
}

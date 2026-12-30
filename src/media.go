package main

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Arguments go straight to exec.Command; neither user text nor filesystem
// paths from the UI are interpolated into filters. Input is the local source.
func (c Channel) shared() bool { return c.Detect && (c.Mode == "h264" || c.Mode == "overlay") }
func relayArgs(c Channel, input, output string) []string {
	progress := "pipe:1"
	if c.shared() {
		progress = "pipe:2"
	}
	args := []string{
		"-hide_banner", "-nostdin", "-loglevel", "error", "-nostats",
		"-filter_threads", "1", "-stats_period", "2", "-progress", progress,
		"-rtsp_transport", "tcp", "-timeout", "10000000",
	}
	if c.Encoder == "qsv" && (c.Mode == "overlay" || c.Mode == "h264") {
		args = append(args, "-hwaccel", "d3d11va", "-threads", "1")
	}
	args = append(args, "-i", input)
	if c.Mode == "mute" {
		args = append(args, "-map", "0:v:0", "-c:v", "copy", "-an")
	} else {
		if c.Audio == "silence" {
			// Read the synthetic audio at clock speed. Never let its infinite
			// duration keep an output alive after the last video frame.
			args = append(args, "-re", "-f", "lavfi", "-i", "anullsrc=r=48000:cl=stereo")
		}
		gop := strconv.Itoa(2 * c.FPS)
		rate := strconv.Itoa(c.Bitrate) + "k"
		vf := relayFilters(c, runtime.GOOS)
		if c.Encoder == "qsv" {
			vf += ",format=nv12"
		}
		if c.shared() {
			graph := "[0:v:0]split=2[main][orig];[orig]" + grayFilter + "[gray];[main]" + vf + "[live]"
			args = append(args, "-filter_complex_threads", "1", "-filter_complex", graph, "-map", "[live]")
		} else {
			args = append(args, "-map", "0:v:0", "-vf", vf)
		}
		if c.Encoder == "qsv" {
			args = append(args, "-c:v", "h264_qsv", "-profile:v", "baseline", "-pix_fmt", "nv12", "-preset", "veryfast", "-async_depth", "2")
		} else {
			args = append(args, "-c:v", "libx264", "-profile:v", "baseline", "-preset", "superfast", "-threads:v", "2", "-tune", "zerolatency", "-pix_fmt", "yuv420p", "-keyint_min", gop, "-sc_threshold", "0")
		}
		args = append(args, "-g", gop, "-bf", "0", "-b:v", rate, "-maxrate", rate, "-bufsize", strconv.Itoa(2*c.Bitrate)+"k")
		switch c.Audio {
		case "aac", "silence":
			if c.Audio == "silence" {
				args = append(args, "-map", "1:a:0", "-shortest", "-shortest_buf_duration", "2")
			} else {
				args = append(args, "-map", "0:a:0?")
			}
			args = append(args, "-c:a", "aac", "-ar", "48000", "-ac", "2", "-b:a", "96k")
		default:
			args = append(args, "-an")
		}
	}
	dest := strings.ToLower(output)
	if strings.HasPrefix(dest, "rtmp://") || strings.HasPrefix(dest, "rtmps://") {
		args = append(args, "-rw_timeout", "10000000", "-f", "flv", "-flvflags", "no_duration_filesize", output)
	} else {
		args = append(args, "-f", "rtsp", "-rtsp_transport", "tcp", output)
	}
	if c.shared() {
		args = append(args, "-map", "[gray]", "-an", "-fps_mode", "passthrough", "-c:v", "rawvideo", "-threads:v", "1", "-f", "rawvideo", "pipe:1")
	}
	return args
}

func relayFilters(c Channel, platform string) string {
	fps := strconv.Itoa(c.FPS)
	geometry := "pad=ceil(iw/2)*2:ceil(ih/2)*2"
	if c.Size == "1280x720" || c.Size == "1920x1080" {
		dim := strings.Replace(c.Size, "x", ":", 1)
		geometry = "scale=" + dim + ":force_original_aspect_ratio=decrease:force_divisible_by=2," +
			"pad=" + dim + ":(ow-iw)/2:(oh-ih)/2,setsar=1"
	}
	filters := "fps=" + fps + "," + geometry
	if c.Mode == "overlay" {
		// The filtergraph parser removes these quotes. The nested drawtext
		// parser then treats the escaped drive colon as part of the path.
		font := "C\\:/Windows/Fonts/msyh.ttc"
		if platform == "darwin" {
			font = "/System/Library/Fonts/STHeiti Medium.ttc"
		}
		line := func(file, y string) string {
			return ",drawtext=fontfile='" + font + "':textfile=" + file +
				":reload=" + fps + ":expansion=none:fontcolor=white:fontsize=h/24" +
				":bordercolor=black:borderw=2:x=w*0.033:y=h*" + y
		}
		filters += line("title.txt", "0.066")
		if c.DataFile != "" {
			filters += line("live.txt", "0.116")
		}
	}
	return filters
}

var (
	captionDevice   = regexp.MustCompile("(?i)^(con|prn|aux|nul|conin\\$|conout\\$|clock\\$|(?:com|lpt)[0-9¹²³])$")
	captionNumber   = regexp.MustCompile(`\[\s*(?:'\s*([+-]?(?:[0-9]+\.?[0-9]*|\.[0-9]+))\s*'|"\s*([+-]?(?:[0-9]+\.?[0-9]*|\.[0-9]+))\s*")\s*\]`)
	errCaptionCache = errors.New("无法写入字幕缓存，请检查工作目录权限")
)

// Validation does not require the file to exist. A missing feed can recover
// automatically when its producer creates the file.
func validCaptionPath(path string) bool {
	return captionPathFor(path, runtime.GOOS)
}

func captionPathFor(path, platform string) bool {
	if !utf8.ValidString(path) || len(path) > 4096 || strings.IndexFunc(path, unicode.IsControl) >= 0 ||
		!strings.HasSuffix(strings.ToLower(path), ".txt") {
		return false
	}
	if platform == "windows" {
		path = strings.ReplaceAll(path, "\\", "/")
		if len(path) < 4 || path[1:3] != ":/" ||
			!(path[0] >= 'A' && path[0] <= 'Z' || path[0] >= 'a' && path[0] <= 'z') {
			return false
		}
		path = path[3:]
	} else {
		if !strings.HasPrefix(path, "/") {
			return false
		}
		path = path[1:]
	}
	for _, part := range strings.Split(path, "/") {
		base, _, _ := strings.Cut(part, ".")
		if part == "" || strings.HasSuffix(part, " ") || strings.HasSuffix(part, ".") ||
			strings.ContainsAny(part, "\\:*?\"<>|") || captionDevice.MatchString(strings.TrimRight(base, " ")) {
			return false
		}
	}
	return true
}

func openCaption(path string) (*os.File, bool) {
	if !validCaptionPath(path) {
		return nil, false
	}
	path = filepath.FromSlash(path)
	root := filepath.VolumeName(path) + string(os.PathSeparator)
	if !localVolume(root) {
		return nil, false
	}
	disk, err := os.OpenRoot(root)
	if err != nil {
		return nil, false
	}
	defer disk.Close()
	rel := path[len(root):]
	// Check each path component, including directory junctions and devices.
	var current string
	for _, part := range strings.Split(rel, string(os.PathSeparator)) {
		current = filepath.Join(current, part)
		info, err := disk.Lstat(current)
		if err != nil || isCaptionLink(info) ||
			(current == rel && !info.Mode().IsRegular()) || (current != rel && !info.IsDir()) {
			return nil, false
		}
	}
	f, err := disk.Open(rel)
	return f, err == nil
}

// Return display text and a non-sensitive status. A failed or expired feed
// must replace the last good value rather than leave an old reading on screen.
func captionReading(c Channel, now time.Time) (string, string) {
	const unavailable = "瞬时流量：文件不可用"
	f, ok := openCaption(c.DataFile)
	if !ok {
		return unavailable, "流量文件不可用"
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		return unavailable, "流量文件不可用"
	}
	updated := fi.ModTime()
	if updated.After(now.Add(time.Minute)) {
		return "瞬时流量：时间异常", "流量文件时间异常"
	}
	if c.StaleMin > 0 && now.Sub(updated) > time.Duration(c.StaleMin)*time.Minute {
		return "瞬时流量：数据已过期", "流量已过期"
	}
	const maxLine = 4096
	b, err := io.ReadAll(io.LimitReader(f, maxLine+1))
	if err != nil {
		return unavailable, "流量文件不可用"
	}
	s, _, _ := strings.Cut(string(b), "\n")
	s, _, _ = strings.Cut(s, "\r")
	s = strings.TrimSpace(strings.TrimPrefix(s, "\ufeff"))
	if s == "" || len(s) > maxLine || !utf8.ValidString(s) || strings.IndexFunc(s, unicode.IsControl) >= 0 {
		return "瞬时流量：格式异常", "流量文件格式异常"
	}
	return captionNumber.ReplaceAllString(s, "$1$2"), "流量 " + updated.In(now.Location()).Format("15:04") + " 更新"
}

// The drawtext filter reads these fixed files periodically. Rename on the
// same volume to avoid partially written captions and skip identical values.
func cacheCaption(dir, name, text string) error {
	target := filepath.Join(dir, name)
	if fi, err := os.Lstat(target); err == nil {
		if !fi.Mode().IsRegular() || isCaptionLink(fi) {
			return errCaptionCache
		}
		if fi.Size() == int64(len(text)) {
			if b, err := os.ReadFile(target); err == nil && string(b) == text {
				return nil
			}
		}
	}
	tmp, err := os.CreateTemp(dir, ".subtitle-*")
	if err != nil {
		return errCaptionCache
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.WriteString(text)
	if closeErr := tmp.Close(); err != nil || closeErr != nil {
		return errCaptionCache
	}
	for i := 0; i < 3; i++ {
		if os.Rename(tmp.Name(), target) == nil {
			return nil
		}
		if runtime.GOOS != "windows" {
			break
		}
		// A Windows reader can briefly hold a non-delete-sharing handle.
		time.Sleep(10 * time.Millisecond)
	}
	return errCaptionCache
}

func syncCaption(c Channel, dir string, now time.Time) (string, error) {
	if c.DataFile == "" {
		return "", cacheCaption(dir, "title.txt", strings.TrimSpace(c.Title))
	}
	live, status := captionReading(c, now)
	return saveLines(c, dir, live, status)
}
func saveLines(c Channel, dir, live, status string) (string, error) {
	title := strings.TrimSpace(c.Title)
	if i := strings.IndexAny(title, "\r\n"); i >= 0 {
		title = title[:i]
	}
	if err := cacheCaption(dir, "live.txt", live); err != nil {
		return "", err
	}
	if err := cacheCaption(dir, "title.txt", title); err != nil {
		return "", err
	}
	return status, nil
}

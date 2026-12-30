package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os/exec"
	"time"
)

const (
	grayFrameSize = 192 * 108
	grayFilter    = "select='isnan(prev_selected_t)+gte(t-prev_selected_t,0.5)',scale=192:108:flags=area,format=gray"
	jpegFilter    = "scale='min(iw,960)':'min(ih,960)':force_original_aspect_ratio=decrease:force_divisible_by=2"
)

// Allow a small light overlay such as the camera clock.
func blackFrame(gray []byte) bool {
	bright := 0
	for _, level := range gray {
		if level >= 25 {
			bright++
			if bright*100 > len(gray)*2 {
				return false
			}
		}
	}
	return len(gray) != 0
}

type blackDetector struct {
	threshold   time.Duration
	last, since time.Time
	clearFrames int
	state       string
}

func (d *blackDetector) sample(now time.Time, dark bool) string {
	// Do not count a gap in decoded video toward either consecutive streak.
	if now.Sub(d.last) > 2500*time.Millisecond {
		d.since = time.Time{}
		d.clearFrames = 0
	}
	d.last = now
	if dark {
		d.clearFrames = 0
		if d.since.IsZero() {
			d.since = now
		}
		if now.Sub(d.since) >= d.threshold {
			d.state = "black"
		}
	} else {
		d.since = time.Time{}
		d.clearFrames++
		if d.clearFrames >= 3 {
			d.state = "ok"
		}
	}
	return d.state
}

func monitorInputArgs(input string) []string {
	return []string{"-nostdin", "-hide_banner", "-loglevel", "error",
		"-rtsp_transport", "tcp", "-timeout", "10000000", "-analyzeduration", "1000000",
		"-threads", "2", "-i", input, "-map", "0:v:0", "-an", "-sn", "-dn",
		"-filter_threads", "1", "-threads", "1"}
}

func watchVideo(ctx context.Context, bin, input string, seconds int, report func(string)) {
	last := "checking"
	update := func(status string) {
		if status != last && ctx.Err() == nil {
			last = status
			report(status)
		}
	}
	for ctx.Err() == nil {
		outcome := watchOnce(ctx, bin, monitorInputArgs(input),
			time.Duration(max(seconds, 1))*time.Second, 15*time.Second, update)
		if ctx.Err() != nil {
			return
		}
		update(outcome)
		select {
		case <-ctx.Done():
			return
		case <-time.After(5 * time.Second):
		}
	}
}

func watchOnce(parent context.Context, bin string, args []string, threshold, quiet time.Duration, report func(string)) string {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	// Select decoded frames without synthesizing duplicates if timestamps jump.
	cmd := exec.CommandContext(ctx, bin, append(args, "-vf", grayFilter, "-fps_mode", "passthrough",
		"-c:v", "rawvideo", "-f", "rawvideo", "pipe:1")...)
	prepCmd(cmd)
	r, err := cmd.StdoutPipe()
	if err != nil || cmd.Start() != nil {
		return "error"
	}
	frames := make(chan bool)
	go func() {
		defer close(frames)
		frame := make([]byte, grayFrameSize)
		for {
			if _, err := io.ReadFull(r, frame); err != nil {
				return
			}
			select {
			case frames <- blackFrame(frame):
			case <-ctx.Done():
				return
			}
		}
	}()
	defer func() {
		cancel()
		r.Close()
		for range frames {
		}
		cmd.Wait()
	}()
	timer := time.NewTimer(quiet)
	defer timer.Stop()
	d := blackDetector{threshold: threshold, state: "checking"}
	for {
		select {
		case <-ctx.Done():
			return "error"
		case <-timer.C:
			return "no_frames"
		case dark, ok := <-frames:
			if !ok {
				return "error"
			}
			timer.Reset(quiet)
			report(d.sample(time.Now(), dark))
		}
	}
}

func snapshot(ctx context.Context, bin, input string) ([]byte, error) {
	return grabJPEG(ctx, bin, monitorInputArgs(input))
}

func grabJPEG(parent context.Context, bin string, args []string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(parent, 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, append(args, "-frames:v", "1", "-vf", jpegFilter,
		"-c:v", "mjpeg", "-q:v", "4", "-f", "image2pipe", "pipe:1")...)
	prepCmd(cmd)
	var buf bytes.Buffer
	cmd.Stdout = &buf
	if cmd.Run() != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("抓图失败，请检查源流和 FFmpeg")
	}
	b := buf.Bytes()
	if len(b) < 4 || b[0] != 0xff || b[1] != 0xd8 || b[len(b)-2] != 0xff || b[len(b)-1] != 0xd9 {
		return nil, errors.New("未获取到完整的 JPEG 画面")
	}
	return b, nil
}

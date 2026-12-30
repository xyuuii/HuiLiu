package main

import (
	"bytes"
	"context"
	"image/jpeg"
	"os/exec"
	"testing"
	"time"
)

func TestBlackFrameThreshold(t *testing.T) {
	img := bytes.Repeat([]byte{24}, grayFrameSize)
	if !blackFrame(img) || blackFrame(nil) {
		t.Fatal("invalid empty or dark frame classification")
	}
	allowance := grayFrameSize * 2 / 100
	for i := 0; i < allowance; i++ {
		img[i] = 255
	}
	if !blackFrame(img) {
		t.Fatal("small white overlay should be tolerated")
	}
	img[allowance] = 25
	if blackFrame(img) {
		t.Fatal("more than two percent bright pixels should end the dark streak")
	}
}

func TestBlackStreakAndRecovery(t *testing.T) {
	d := blackDetector{state: "checking", threshold: 3 * time.Second}
	start := time.Unix(1, 0)
	for _, step := range []struct {
		tick int
		dark bool
		want string
	}{
		{0, false, "checking"}, {1, false, "checking"}, {2, false, "ok"},
		{3, true, "ok"}, {5, true, "ok"}, {6, false, "ok"},
		{7, true, "ok"}, {10, true, "ok"}, {12, true, "ok"}, {13, true, "black"},
		{14, false, "black"}, {15, false, "black"}, {16, true, "black"},
		{17, false, "black"}, {18, false, "black"}, {19, false, "ok"},
		{20, true, "ok"}, {30, true, "ok"}, {34, true, "ok"}, {36, true, "black"},
	} {
		if got := d.sample(start.Add(time.Duration(step.tick)*500*time.Millisecond), step.dark); got != step.want {
			t.Fatalf("tick %d: %q, want %q", step.tick, got, step.want)
		}
	}
}

func TestVideoProbeCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	calls := 0
	watchVideo(ctx, "missing-ffmpeg-for-unit-test", "rtsp://127.0.0.1/test", 10, func(status string) {
		calls++
		if status != "error" {
			t.Fatalf("unexpected status %q", status)
		}
		cancel()
	})
	if calls != 1 {
		t.Fatalf("expected one error notification, got %d", calls)
	}
}

func TestFFmpegLocalFilters(t *testing.T) {
	bin, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("FFmpeg unavailable")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	args := func(source string) []string {
		return []string{"-hide_banner", "-nostdin", "-loglevel", "error", "-f", "lavfi", "-i", source,
			"-filter_threads", "1", "-threads", "1"}
	}
	for _, test := range []struct{ source, want string }{
		{"color=black:s=640x360:r=10:d=3,drawbox=x=4:y=6:w=128:h=16:color=white:t=fill", "black"},
		{"testsrc2=s=320x240:r=10:d=3", "ok"},
	} {
		var seen []string
		watchOnce(ctx, bin, args(test.source), 0, 3*time.Second, func(status string) { seen = append(seen, status) })
		if len(seen) != 6 || seen[len(seen)-1] != test.want {
			t.Fatalf("expected six samples ending in %q, got %v", test.want, seen)
		}
	}
	for _, test := range []struct {
		size string
		w, h int
	}{
		{"1920x1080", 960, 540}, {"320x240", 320, 240},
	} {
		frame, err := grabJPEG(ctx, bin, args("testsrc2=s="+test.size+":r=1:d=1"))
		if err != nil {
			t.Fatal(err)
		}
		img, err := jpeg.Decode(bytes.NewReader(frame))
		if err != nil {
			t.Fatal(err)
		}
		if img.Bounds().Dx() != test.w || img.Bounds().Dy() != test.h {
			t.Fatalf("unexpected JPEG size %v", img.Bounds())
		}
	}
	// Test the idle watchdog with a live local filter that drops every frame.
	unreadable := args("color=black:s=160x90:r=10,select=0")
	if result := watchOnce(ctx, bin, unreadable, time.Second, 250*time.Millisecond,
		func(string) { t.Error("unexpected frame") }); result != "no_frames" {
		t.Fatalf("unexpected watchdog status: %q", result)
	}
}

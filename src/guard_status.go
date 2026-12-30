package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"
)

const guardFile = "guard-state.json"

type guardSnapshot struct {
	Online   bool   `json:"online"`
	Paused   bool   `json:"paused"`
	State    string `json:"state"`
	Last     string `json:"last"`
	Restarts int    `json:"restarts"`
	At       string `json:"at"`
	Unix     int64  `json:"unix"`
	Guard    int    `json:"guardPid"`
	Manager  int    `json:"managerPid"`
	Ready    int    `json:"ready"`
	Active   int    `json:"active"`
	Live     bool   `json:"live"`
}

func guardPaused(dir string) bool {
	_, err := os.Lstat(filepath.Join(dir, "guard.pause"))
	return !errors.Is(err, os.ErrNotExist)
}
func setGuardPause(dir string, on bool) error {
	flag := filepath.Join(dir, "guard.pause")
	if on {
		f, err := os.OpenFile(flag, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if errors.Is(err, os.ErrExist) {
			return nil
		}
		if err != nil {
			return err
		}
		return f.Close()
	}
	err := os.Remove(flag)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	return err
}
func guardStatus(dir string, now time.Time) guardSnapshot {
	var s guardSnapshot
	if dir == "" {
		return s
	}
	if f, err := os.Open(filepath.Join(dir, guardFile)); err == nil {
		defer f.Close()
		if json.NewDecoder(io.LimitReader(f, 4096)).Decode(&s) != nil {
			s = guardSnapshot{}
		}
	}
	d := now.Sub(time.Unix(s.Unix, 0))
	s.Online = s.Online && s.Guard > 0 && d >= -time.Second && d < 25*time.Second
	s.Paused = guardPaused(dir)
	if !s.Online {
		s.State = "未检测到守护心跳"
	} else if s.Paused {
		s.State = "已暂停自动重启"
	}
	return s
}
func (s guardSnapshot) write(dir string, now time.Time) error {
	s.Unix = now.Unix()
	s.At = now.Format("15:04:05")
	f, err := os.CreateTemp(dir, ".guard-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(s)
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(dir, guardFile))
}
func guardLog(dir, message string) {
	// Only local fixed phrases and counts. One rolling backup; no child output.
	path := filepath.Join(dir, "guard.log")
	if info, e := os.Lstat(path); e == nil {
		if !info.Mode().IsRegular() || isCaptionLink(info) {
			return
		}
		if info.Size() >= 256*1024 {
			if os.Rename(path, path+".1") != nil {
				return
			}
		}
	}
	if f, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0600); err == nil {
		fmt.Fprintln(f, time.Now().Format("2006-01-02 15:04:05"), message)
		f.Close()
	}
}
func (a *app) controlGuard(body []byte) error {
	var req struct {
		Paused *bool `json:"paused"`
	}
	if json.Unmarshal(body, &req) != nil || req.Paused == nil {
		return errors.New("请选择暂停或恢复守护")
	}
	if !guardStatus(a.folder, time.Now()).Online {
		return errors.New("守护未在线，请双击「启动汇流.exe」")
	}
	if setGuardPause(a.folder, *req.Paused) != nil {
		return errors.New("无法更新维护状态，请检查当前用户的目录权限")
	}
	if *req.Paused {
		a.log("已暂停自动重启，现有视频不受影响")
	} else {
		a.log("已恢复自动重启")
	}
	return nil
}

// Store monotonic timestamps only from the stream-control goroutine. HTTP
// polling by the watchdog must never refresh a stuck engine's heartbeat.
func (a *app) heartbeat() { t := time.Now(); a.loopTime.Store(&t) }
func (a *app) loopAge() int64 {
	if t := a.loopTime.Load(); t != nil {
		return time.Since(*t).Milliseconds()
	}
	return -1
}

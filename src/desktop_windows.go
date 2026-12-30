package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/windows"
)

// A user-facing window must never be part of a background service job.
// On the first interactive launch the manager starts the client before setupJob.
// The service and the unattended guard never launch a window.
func launchPage(address string) {
	if address != consoleURL+"/" {
		return
	}
	self, err := os.Executable()
	if err != nil {
		return
	}
	root := filepath.Dir(self)
	if !isGuard() {
		root = filepath.Dir(root)
	}
	exe := filepath.Join(root, "app", "desktop", "HuiLiu.Desktop.exe")
	cmd := exec.Command(exe, "--show")
	cmd.Dir = filepath.Dir(exe)
	if err = cmd.Start(); err != nil {
		winMessage("无法启动桌面客户端。请完整解压文件夹，并确认 .NET Framework 4.8 和 WebView2 运行时已安装。", 0x30)
		return
	}
	go cmd.Wait()
}

// The GUI reads a fresh local entry URL over an inherited anonymous pipe.
// No data goes to the shell, a console, an on-disk handoff or the process list.
func desktopEntry() int {
	handle := windows.Handle(os.Stdout.Fd())
	typ, err := windows.GetFileType(handle)
	if err != nil || typ != windows.FILE_TYPE_PIPE {
		return 2
	}
	key, e := readKey()
	if e == nil {
		if !validConsole(key) {
			return 3
		}
		fmt.Fprintln(os.Stdout, consoleURL+"/_open/"+signed(key, "open"))
		return 0
	}
	if !errors.Is(e, os.ErrNotExist) {
		return 4
	}
	self, e := os.Executable()
	if e != nil {
		return 2
	}
	root := filepath.Dir(self)
	if !strings.EqualFold(filepath.Base(self), serviceExe) {
		return 2
	}
	// Only open the matching relay from this installation, in this user's session.
	proc, e := findRelay(filepath.Join(root, "app", "HuiLiu.exe"), consolePort)
	if e != nil || proc == nil {
		return 3
	}
	defer proc.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if !probeRelay(ctx, consolePort).Alive {
		return 3
	}
	if alive, e := proc.Alive(); e != nil || !alive {
		return 3
	}
	fmt.Fprintln(os.Stdout, consoleURL+"/")
	return 0
}

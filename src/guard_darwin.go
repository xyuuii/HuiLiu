package main

// Only compiled for isolated development tests on macOS. The shipping build
// uses Windows process handles, session and listener checks instead.
import (
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
)

func lockGuard(root string) (func(), error) {
	file, e := os.OpenFile(filepath.Join(root, "data", "guard.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if e != nil {
		return nil, e
	}
	if e = syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); e != nil {
		file.Close()
		return nil, e
	}
	return func() { file.Close() }, nil
}
func guardStart(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true} }

type darwinTestProc struct {
	pid int
	exe string
}

func (p *darwinTestProc) PID() int { return p.pid }
func (p *darwinTestProc) Alive() (bool, error) {
	out, e := exec.Command("/bin/ps", "-p", strconv.Itoa(p.pid), "-o", "comm=").Output()
	return e == nil && strings.TrimSpace(string(out)) == p.exe, e
}
func (p *darwinTestProc) Close() {}
func (p *darwinTestProc) Kill() error {
	if ok, _ := p.Alive(); ok {
		return syscall.Kill(p.pid, syscall.SIGKILL)
	}
	return errors.New("test process changed")
}
func findRelay(exe string, port int) (relayProcess, error) {
	out, e := exec.Command("/bin/ps", "-axww", "-o", "pid=,comm=").Output()
	if e != nil {
		return nil, e
	}
	var cur relayProcess
	for _, line := range strings.Split(string(out), "\n") {
		raw, name, ok := strings.Cut(strings.TrimSpace(line), " ")
		if !ok || strings.TrimSpace(name) != exe {
			continue
		}
		pid, err := strconv.Atoi(raw)
		if cur != nil || err != nil || pid <= 1 {
			return nil, errors.New("test process ambiguous")
		}
		cur = &darwinTestProc{pid, exe}
	}
	if cur == nil {
		l, err := net.Listen("tcp4", "127.0.0.1:"+strconv.Itoa(port))
		if err != nil {
			return nil, err
		}
		l.Close()
	}
	return cur, nil
}

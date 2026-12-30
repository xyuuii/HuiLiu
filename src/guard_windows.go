package main

import (
	"encoding/binary"
	"errors"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"unsafe"
)

var (
	guardKernel     = syscall.NewLazyDLL("kernel32.dll")
	guardImageName  = guardKernel.NewProc("QueryFullProcessImageNameW")
	guardMutex      = guardKernel.NewProc("CreateMutexW")
	guardTCPTable   = syscall.NewLazyDLL("iphlpapi.dll").NewProc("GetExtendedTcpTable")
	errGuardProcess = errors.New("无法确认汇流进程身份")
	errGuardPort    = errors.New("管理端口归属不明确")
	errGuardChanged = errors.New("进程或监听状态已变化，已取消终止")
)

// One guard per Windows session, even if two copies of the application
// occupy separate directories. The Local namespace is scoped to the session.
func lockGuard(root string) (func(), error) {
	name, _ := syscall.UTF16PtrFromString("Local\\HuiLiuPortable.Guard")
	h, _, err := guardMutex.Call(0, 0, uintptr(unsafe.Pointer(name)))
	if h == 0 {
		return nil, errors.New("无法创建守护程序互斥锁")
	}
	closeLock := sync.OnceFunc(func() { syscall.CloseHandle(syscall.Handle(h)) })
	if err == syscall.ERROR_ALREADY_EXISTS {
		closeLock()
		return nil, errors.New("当前会话已有守护程序")
	}
	// The named object's existence is the lock. There is no owning thread.
	return closeLock, nil
}

// The guard must not join the relay's kill-on-close job. The relay creates
// its own job after it has started, independently of the guard's lifetime.
func guardStart(cmd *exec.Cmd) {
	const createNoWindow = 0x08000000
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.HideWindow = true
	cmd.SysProcAttr.NoInheritHandles = true
	cmd.SysProcAttr.CreationFlags |= createNoWindow | syscall.CREATE_NEW_PROCESS_GROUP
}

type guardOwner struct {
	session uint32
	user    string
}

// Read the primary token via the held process handle, never via a PID lookup.
func guardOwnerOf(handle syscall.Handle) (guardOwner, error) {
	var token syscall.Token
	if err := syscall.OpenProcessToken(handle, syscall.TOKEN_QUERY, &token); err != nil {
		return guardOwner{}, errGuardProcess
	}
	defer token.Close()
	var session, n uint32
	if err := syscall.GetTokenInformation(token, syscall.TokenSessionId, (*byte)(unsafe.Pointer(&session)), 4, &n); err != nil || n != 4 {
		return guardOwner{}, errGuardProcess
	}
	user, err := token.GetTokenUser()
	if err != nil {
		return guardOwner{}, errGuardProcess
	}
	sid, err := user.User.Sid.String()
	if err != nil || sid == "" {
		return guardOwner{}, errGuardProcess
	}
	return guardOwner{session, sid}, nil
}

type windowsRelay struct {
	mu        sync.Mutex
	handle    syscall.Handle
	pid       uint32
	exe       string
	port      int
	listening bool
}

func (p *windowsRelay) PID() int { return int(p.pid) }
func (p *windowsRelay) Close() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.handle != 0 {
		syscall.CloseHandle(p.handle)
		p.handle = 0
	}
}

func (p *windowsRelay) aliveLocked() (bool, error) {
	if p.handle == 0 {
		return false, errGuardProcess
	}
	result, err := syscall.WaitForSingleObject(p.handle, 0)
	if err != nil {
		return false, errGuardProcess
	}
	switch result {
	case syscall.WAIT_OBJECT_0:
		return false, nil
	case syscall.WAIT_TIMEOUT:
		return true, nil
	default:
		return false, errGuardProcess
	}
}
func (p *windowsRelay) Alive() (bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.aliveLocked()
}

func (p *windowsRelay) Kill() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	// A self-test, second launcher or unrelated listener may have appeared
	// during the watchdog's grace period. Recheck before acting.
	now, err := scanRelay(p.exe, p.port)
	if err != nil {
		return err
	}
	if now == nil {
		return errGuardChanged
	}
	defer now.Close()
	if now.pid != p.pid || now.listening != p.listening {
		return errGuardChanged
	}
	if alive, err := p.aliveLocked(); err != nil || !alive {
		return errGuardChanged
	}
	// Only terminate the original kernel object, even if its PID was reused.
	if err := syscall.TerminateProcess(p.handle, 1); err != nil {
		return errors.New("无法终止原汇流进程")
	}
	result, err := syscall.WaitForSingleObject(p.handle, 5000)
	if err != nil || result != syscall.WAIT_OBJECT_0 {
		return errors.New("尚未确认汇流进程退出")
	}
	return nil
}

func inspectRelay(pid uint32, exe string, port int) (*windowsRelay, error) {
	const queryLimitedInformation = 0x1000
	h, err := syscall.OpenProcess(queryLimitedInformation|syscall.SYNCHRONIZE|syscall.PROCESS_TERMINATE, false, pid)
	if err != nil {
		return nil, errGuardProcess
	}
	defer func() {
		if h != 0 {
			syscall.CloseHandle(h)
		}
	}()
	buf := make([]uint16, 32768)
	n := uint32(len(buf))
	ok, _, _ := guardImageName.Call(uintptr(h), 0, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&n)))
	if ok == 0 || n == 0 || int(n) >= len(buf) {
		return nil, errGuardProcess
	}
	image := filepath.Clean(syscall.UTF16ToString(buf[:n]))
	if !strings.EqualFold(image, exe) {
		return nil, nil
	}
	self, err := syscall.GetCurrentProcess()
	if err != nil || pid == uint32(syscall.Getpid()) {
		return nil, errGuardProcess
	}
	expected, err := guardOwnerOf(self)
	if err != nil {
		return nil, err
	}
	actual, err := guardOwnerOf(h)
	if err != nil || actual != expected {
		return nil, errGuardProcess
	}
	p := &windowsRelay{handle: h, pid: pid, exe: exe, port: port}
	h = 0 // transfer ownership
	return p, nil
}

// TCP_TABLE_OWNER_PID_LISTENER rows are DWORD-aligned on Windows x64.
// Addresses and ports are in network order, counts and PIDs in native order.
// Only a single IPv4 listener at 127.0.0.1 is valid. Concurrent wildcard,
// IPv6 or other-address listeners on this port leave ownership ambiguous.
func guardListener(data []byte, family, port int) (uint32, error) {
	stride, portAt := 24, 8
	if family == syscall.AF_INET6 {
		stride, portAt = 56, 20
	} else if family != syscall.AF_INET {
		return 0, errGuardPort
	}
	if len(data) < 4 {
		return 0, errGuardPort
	}
	count := int(binary.LittleEndian.Uint32(data))
	if count > (len(data)-4)/stride {
		return 0, errGuardPort
	}
	var owner uint32
	for i := 0; i < count; i++ {
		row := data[4+i*stride : 4+(i+1)*stride]
		if int(binary.BigEndian.Uint16(row[portAt:])) != port {
			continue
		}
		if family != syscall.AF_INET || binary.BigEndian.Uint32(row[4:]) != 0x7f000001 || owner != 0 {
			return 0, errGuardPort
		}
		owner = binary.LittleEndian.Uint32(row[20:])
		if owner == 0 {
			return 0, errGuardPort
		}
	}
	return owner, nil
}

func guardListenerPID(family, port int) (uint32, error) {
	const tableOwnerPIDListener = 3
	size := uint32(4096)
	for attempt := 0; attempt < 4 && size >= 4 && size <= 16<<20; attempt++ {
		buf := make([]byte, size)
		code, _, _ := guardTCPTable.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)),
			0, uintptr(family), tableOwnerPIDListener, 0)
		if code == uintptr(syscall.ERROR_INSUFFICIENT_BUFFER) {
			continue
		}
		if code != 0 || int(size) > len(buf) {
			return 0, errGuardPort
		}
		return guardListener(buf[:size], family, port)
	}
	return 0, errGuardPort
}

func scanRelay(exe string, port int) (result *windowsRelay, err error) {
	if !filepath.IsAbs(exe) || !strings.EqualFold(filepath.Ext(exe), ".exe") || port < 1 || port > 65535 {
		return nil, errGuardProcess
	}
	exe = filepath.Clean(exe)
	snap, err := syscall.CreateToolhelp32Snapshot(syscall.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil, errGuardProcess
	}
	defer syscall.CloseHandle(snap)
	var found *windowsRelay
	defer func() {
		if err != nil && found != nil {
			found.Close()
		}
	}()
	var entry syscall.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	next := syscall.Process32First(snap, &entry)
	if next != nil {
		return nil, errGuardProcess
	}
	for ; next == nil; next = syscall.Process32Next(snap, &entry) {
		if !strings.EqualFold(filepath.Base(exe), syscall.UTF16ToString(entry.ExeFile[:])) {
			continue
		}
		p, e := inspectRelay(entry.ProcessID, exe, port)
		if e != nil {
			return nil, e
		}
		if p == nil {
			continue
		}
		if found != nil {
			p.Close()
			return nil, errors.New("检测到多个汇流实例，暂不干预")
		}
		found = p
	}
	if next != syscall.ERROR_NO_MORE_FILES {
		return nil, errGuardProcess
	}
	if _, e := guardListenerPID(syscall.AF_INET6, port); e != nil {
		return nil, e
	}
	owner, e := guardListenerPID(syscall.AF_INET, port)
	if e != nil {
		return nil, e
	}
	if owner != 0 && (found == nil || found.pid != owner) {
		return nil, errGuardPort
	}
	if found != nil {
		if alive, e := found.Alive(); e != nil || !alive {
			return nil, errGuardChanged
		}
		found.listening = owner != 0
	}
	return found, nil
}

func findRelay(exe string, port int) (relayProcess, error) {
	p, err := scanRelay(exe, port)
	if p == nil {
		return nil, err
	}
	return p, nil
}

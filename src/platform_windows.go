package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"unsafe"
)

var (
	dpapiDLL      = syscall.NewLazyDLL("crypt32.dll")
	protectData   = dpapiDLL.NewProc("CryptProtectData")
	unprotectData = dpapiDLL.NewProc("CryptUnprotectData")
	relayJob      syscall.Handle
	driveType     = syscall.NewLazyDLL("kernel32.dll").NewProc("GetDriveTypeW")
)

// Reject mapped drives and non-disk paths before looking up any data files.
func localVolume(root string) bool {
	ptr, err := syscall.UTF16PtrFromString(root)
	if err != nil {
		return false
	}
	typ, _, _ := driveType.Call(uintptr(unsafe.Pointer(ptr)))
	return typ == 2 || typ == 3 || typ == 6 // Removable, fixed or RAM disk.
}

func isCaptionLink(fi os.FileInfo) bool {
	attr, ok := fi.Sys().(*syscall.Win32FileAttributeData)
	return !ok || attr.FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0
}

type dpapiBlob struct {
	size uint32
	data *byte
}

func protect(data []byte) ([]byte, error)   { return callDPAPI(protectData, data) }
func unprotect(data []byte) ([]byte, error) { return callDPAPI(unprotectData, data) }

func callDPAPI(proc *syscall.LazyProc, data []byte) ([]byte, error) {
	const cryptProtectUIForbidden = 1 // User scope. Do not set CRYPTPROTECT_LOCAL_MACHINE.
	if uint64(len(data)) > 0xffffffff {
		return nil, errors.New("DPAPI input too large")
	}
	in := dpapiBlob{uint32(len(data)), unsafe.SliceData(data)}
	var out dpapiBlob
	ok, _, err := proc.Call(uintptr(unsafe.Pointer(&in)), 0, 0, 0, 0,
		cryptProtectUIForbidden, uintptr(unsafe.Pointer(&out)))
	runtime.KeepAlive(data)
	if ok == 0 {
		return nil, fmt.Errorf("%s: %w", proc.Name, err)
	}
	defer syscall.LocalFree(syscall.Handle(unsafe.Pointer(out.data)))
	raw := unsafe.Slice(out.data, out.size)
	result := bytes.Clone(raw)
	clear(raw)
	return result, nil
}

// Windows SDK JOBOBJECT_EXTENDED_LIMIT_INFORMATION for the 64-bit launcher.
type jobExtendedLimits struct {
	basic struct {
		processTime, jobTime         int64
		flags                        uint32
		minWorkingSet, maxWorkingSet uintptr
		activeProcesses              uint32
		affinity                     uintptr
		priority, scheduling         uint32
	}
	ioCounters                                                 [6]uint64
	processMemory, jobMemory, peakProcessMemory, peakJobMemory uintptr
}

// Run once before starting any managed processes. A null security descriptor
// makes the new handle non-inheritable. Windows closes it on launcher exit.
func setupJob() error {
	const (
		jobObjectExtendedLimitInformation = 9
		jobObjectLimitKillOnJobClose      = 0x2000
	)
	kernel := syscall.NewLazyDLL("kernel32.dll")
	process, err := syscall.GetCurrentProcess()
	if err != nil {
		return err
	}
	h, _, err := kernel.NewProc("CreateJobObjectW").Call(0, 0)
	if h == 0 {
		return fmt.Errorf("CreateJobObjectW: %w", err)
	}
	var limits jobExtendedLimits
	limits.basic.flags = jobObjectLimitKillOnJobClose
	ok, _, err := kernel.NewProc("SetInformationJobObject").Call(h,
		jobObjectExtendedLimitInformation, uintptr(unsafe.Pointer(&limits)), unsafe.Sizeof(limits))
	if ok == 0 {
		syscall.CloseHandle(syscall.Handle(h))
		return fmt.Errorf("SetInformationJobObject: %w", err)
	}
	ok, _, err = kernel.NewProc("AssignProcessToJobObject").Call(h, uintptr(process))
	if ok == 0 {
		syscall.CloseHandle(syscall.Handle(h))
		return fmt.Errorf("AssignProcessToJobObject: %w", err)
	}
	relayJob = syscall.Handle(h)
	return nil
}

func prepCmd(cmd *exec.Cmd) {
	const createNoWindow = 0x08000000
	if cmd.SysProcAttr == nil {
		cmd.SysProcAttr = &syscall.SysProcAttr{}
	}
	cmd.SysProcAttr.HideWindow = true
	cmd.SysProcAttr.CreationFlags |= createNoWindow
	// Give the existing live publisher priority over this relay's encoders.
	if strings.EqualFold(filepath.Base(cmd.Path), "ffmpeg.exe") {
		const belowNormalPriorityClass = 0x00004000
		cmd.SysProcAttr.CreationFlags |= belowNormalPriorityClass
	}
}

func winMessage(message string, flags uintptr) uintptr {
	title, _ := syscall.UTF16PtrFromString("汇流 · 桌面版")
	body, _ := syscall.UTF16PtrFromString(message)
	result, _, _ := syscall.NewLazyDLL("user32.dll").NewProc("MessageBoxW").Call(0, uintptr(unsafe.Pointer(body)), uintptr(unsafe.Pointer(title)), flags)
	runtime.KeepAlive(title)
	runtime.KeepAlive(body)
	return result
}
func launchError(code int) {
	msg := map[int]string{2: "无法访问本机配置，请核对 Windows 账户和目录权限。", 5: "其他实例正在启动，或管理端口 18687 已被占用。请确认只打开一份汇流。", 6: "程序文件不完整。请先将整个压缩包解压到电脑，再双击「启动汇流.exe」。", 7: "当前账户无法读取已保存的配置。原文件已保留。", 8: "管理器暂未响应。请检查本机端口及守护日志。"}[code]
	if msg == "" {
		msg = "启动未完成，请检查程序目录。"
	}
	winMessage(msg, 0x30)
}
func confirmResume() bool {
	return winMessage("守护已暂停。恢复守护并启动上次启用的通道？", 0x24|0x100) == 6
}
func openGuard() {
	self, e := os.Executable()
	if e == nil {
		cmd := exec.Command(filepath.Join(filepath.Dir(filepath.Dir(self)), "启动汇流.exe"))
		if cmd.Start() == nil {
			return
		}
	}
	launchError(6)
}

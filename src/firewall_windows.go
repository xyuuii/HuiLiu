package main

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
)

//go:embed inbound.ps1
var inboundScript string

const fwServiceID = "HuiLiuRtspFirewall"
const mediaHash = "337b20b0c3c348dc96f7762734da7a71d1d37e4dfe4dcf291a88ffb467c193f7"

func mediaFile(root string) string { return filepath.Join(root, "app", "bin", "mediamtx.exe") }
func validMedia(root string) bool {
	if root == "" || !filepath.IsAbs(root) || strings.HasPrefix(root, "\\") {
		return false
	}
	for _, path := range []string{root, filepath.Join(root, "app"), filepath.Join(root, "app", "bin"), mediaFile(root)} {
		inf, err := os.Lstat(path)
		if err != nil || isCaptionLink(inf) {
			return false
		}
	}
	f, err := os.Open(mediaFile(root))
	if err != nil {
		return false
	}
	defer f.Close()
	h := sha256.New()
	if _, err = io.Copy(h, f); err != nil {
		return false
	}
	return fmt.Sprintf("%x", h.Sum(nil)) == mediaHash
}

// The only elevated operation is this embedded rule reconciler. The program
// is pinned, and no script, command, module path or filename comes from the UI.
func firewallRun(ctx context.Context, root string, r inbound, write, resolve bool) int {
	if root == "" || !filepath.IsAbs(root) || strings.HasPrefix(root, "\\") {
		return fwProgram
	}
	if r.remote != "" {
		if !r.live() {
			return fwOffline
		}
		if !validMedia(root) {
			return fwProgram
		}
	}
	if write && !windows.GetCurrentProcessToken().IsElevated() {
		return fwDenied
	}
	sys, err := windows.GetSystemDirectory()
	if err != nil {
		return fwFailed
	}
	win := filepath.Dir(sys)
	ps := filepath.Join(sys, "WindowsPowerShell", "v1.0")
	exe := mediaFile(root)
	sum := sha256.Sum256([]byte(strings.ToLower(exe)))
	limited, cancel := context.WithTimeout(ctx, 40*time.Second)
	defer cancel()
	cmd := exec.CommandContext(limited, filepath.Join(ps, "powershell.exe"), "-NoProfile", "-NonInteractive", "-NoLogo", "-Command", inboundScript)
	cmd.Dir = sys
	prepCmd(cmd)
	for _, v := range os.Environ() {
		k, _, _ := strings.Cut(v, "=")
		k = strings.ToUpper(k)
		if k != "PATH" && k != "PSMODULEPATH" && !strings.HasPrefix(k, "HL_") {
			cmd.Env = append(cmd.Env, v)
		}
	}
	flag := func(v bool) string {
		if v {
			return "1"
		}
		return "0"
	}
	cmd.Env = append(cmd.Env, "Path="+sys+";"+win+";"+ps, "PSModulePath="+filepath.Join(ps, "Modules"),
		"HL_WRITE="+flag(write), "HL_RESOLVE="+flag(resolve), "HL_PROGRAM="+exe,
		"HL_RULEID="+fmt.Sprintf("%x", sum[:12]), "HL_LOCAL="+r.host, "HL_PORT="+strconv.Itoa(r.port), "HL_RECORDER="+r.remote)
	if err = cmd.Run(); err == nil {
		return fwOK
	}
	if limited.Err() != nil {
		return fwBusy
	}
	if cmd.ProcessState != nil {
		if c := cmd.ProcessState.ExitCode(); c >= fwFailed && c <= fwCheckFailed {
			return c
		}
	}
	return fwFailed
}

type firewallService struct{}

func (firewallService) Execute(args []string, _ <-chan svc.ChangeRequest, ch chan<- svc.Status) (bool, uint32) {
	ch <- svc.Status{State: svc.Running}
	if len(args) < 2 || !strings.EqualFold(args[0], fwServiceID) {
		return true, fwFailed
	}
	r, resolve, err := decodeScope(args[1:])
	if err != nil {
		return true, fwFailed
	}
	code := firewallRun(context.Background(), serviceRoot(), r, true, resolve)
	return code != 0, uint32(code)
}
func installFirewall(m *mgr.Mgr, root, sid string) (*mgr.Service, error) {
	s, e := m.CreateService(fwServiceID, filepath.Join(root, serviceExe), mgr.Config{
		StartType: mgr.StartManual, ErrorControl: mgr.ErrorNormal, DisplayName: "汇流 RTSP 防火墙配置",
		Description: "按需为汇流媒体程序配置指定录像机的单个 TCP 取流端口，完成后退出。", Dependencies: []string{"MpsSvc"},
	}, "--firewall-service")
	if e != nil {
		return nil, e
	}
	// Only the relay service can start/query, besides SYSTEM and administrators.
	sd, e := windows.SecurityDescriptorFromString("D:P(A;;GA;;;SY)(A;;GA;;;BA)(A;;0x14;;;" + sid + ")")
	if e == nil {
		var acl *windows.ACL
		acl, _, e = sd.DACL()
		if e == nil {
			e = windows.SetSecurityInfo(s.Handle, windows.SE_SERVICE, windows.DACL_SECURITY_INFORMATION, nil, nil, acl, nil)
		}
	}
	if e != nil {
		s.Delete()
		s.Close()
		return nil, e
	}
	return s, nil
}
func openFirewall() (*mgr.Service, error) {
	scm, e := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if e != nil {
		return nil, e
	}
	defer windows.CloseServiceHandle(scm)
	name, e := windows.UTF16PtrFromString(fwServiceID)
	if e != nil {
		return nil, e
	}
	h, e := windows.OpenService(scm, name, windows.SERVICE_QUERY_STATUS|windows.SERVICE_START)
	if e != nil {
		return nil, e
	}
	return &mgr.Service{Handle: h}, nil
}
func helperIdle(ctx context.Context, s *mgr.Service) (svc.Status, error) {
	for {
		st, err := s.Query()
		if err != nil || st.State == svc.Stopped {
			return st, err
		}
		select {
		case <-ctx.Done():
			return st, ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
	}
}
func firewallSCM(ctx context.Context, r inbound, resolve bool) int {
	s, e := openFirewall()
	if e != nil {
		return fwNotInstalled
	}
	defer s.Close()
	limit, cancel := context.WithTimeout(ctx, 95*time.Second)
	defer cancel()
	if _, e = helperIdle(limit, s); e != nil {
		return fwBusy
	}
	if e = s.Start(r.args(resolve)...); e != nil {
		return fwNotInstalled
	}
	st, e := helperIdle(limit, s)
	if e != nil {
		return fwBusy
	}
	if st.Win32ExitCode == 0 {
		return fwOK
	}
	if st.Win32ExitCode == 1066 && st.ServiceSpecificExitCode >= fwFailed && st.ServiceSpecificExitCode <= fwCheckFailed {
		return int(st.ServiceSpecificExitCode)
	}
	return fwFailed
}
func removeFirewall(m *mgr.Mgr, root string) error {
	s, e := m.OpenService(fwServiceID)
	if e != nil {
		return e
	}
	defer s.Close()
	cfg, e := s.Config()
	if e != nil || !strings.EqualFold(cfg.BinaryPathName, syscall.EscapeArg(filepath.Join(root, serviceExe))+" --firewall-service") {
		return errors.New("防火墙组件路径不匹配，未修改")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	if _, e = helperIdle(ctx, s); e != nil {
		return e
	}
	if code := firewallRun(ctx, root, inbound{}, true, false); code != 0 {
		return fmt.Errorf("未能确认已清理汇流防火墙规则，状态 %d", code)
	}
	return s.Delete()
}

func platformFirewall(ctx context.Context, r inbound, resolve, startup bool) int {
	if r.remote != "" && !r.live() {
		return fwOffline
	}
	if serviceKey != "" {
		return firewallSCM(ctx, r, resolve)
	}
	exe, err := os.Executable()
	if err != nil {
		return fwProgram
	}
	root := filepath.Dir(filepath.Dir(exe))
	if windows.GetCurrentProcessToken().IsElevated() {
		return firewallRun(ctx, root, r, true, resolve)
	}
	if startup {
		code := firewallRun(ctx, root, r, false, false)
		if code != fwMissing {
			return code
		}
	}
	return desktopElevate(ctx, root, r, resolve)
}

// ShellExecuteEx shows the normal Windows consent dialog. Use its process
// handle, not a writable result file, to obtain the helper's exit status.
type elevateInfo struct {
	Size, Mask                        uint32
	Window                            uintptr
	Verb, File, Parameters, Directory *uint16
	Show                              int32
	Instance, IDList                  uintptr
	Class                             *uint16
	Key                               uintptr
	HotKey                            uint32
	Icon                              uintptr
	Process                           windows.Handle
}

func desktopElevate(ctx context.Context, root string, r inbound, resolve bool) int {
	p := func(s string) *uint16 { v, _ := windows.UTF16PtrFromString(s); return v }
	info := elevateInfo{Mask: 0x40 | 0x100, Verb: p("runas"), File: p(filepath.Join(root, serviceExe)), Parameters: p("--desktop-firewall " + strings.Join(r.args(resolve), " ")), Directory: p(root), Show: 1}
	info.Size = uint32(unsafe.Sizeof(info))
	launch := windows.NewLazySystemDLL("shell32.dll").NewProc("ShellExecuteExW")
	ok, _, e := launch.Call(uintptr(unsafe.Pointer(&info)))
	runtime.KeepAlive(&info)
	if ok == 0 || info.Process == 0 {
		if errors.Is(e, windows.ERROR_CANCELLED) || errors.Is(e, windows.ERROR_ACCESS_DENIED) {
			return fwDenied
		}
		return fwFailed
	}
	defer windows.CloseHandle(info.Process)
	for i := 0; i < 200 && ctx.Err() == nil; i++ {
		w, e := windows.WaitForSingleObject(info.Process, 300)
		if e != nil {
			return fwFailed
		}
		if w == windows.WAIT_OBJECT_0 {
			var code uint32
			if windows.GetExitCodeProcess(info.Process, &code) != nil {
				return fwFailed
			}
			if code == 0 || (code >= fwFailed && code <= fwCheckFailed) {
				return int(code)
			}
			return fwFailed
		}
	}
	return fwBusy
}
func fireCommand(mode string, args []string) (bool, int) {
	switch mode {
	case "--firewall-service":
		if svc.Run(fwServiceID, firewallService{}) != nil {
			return true, fwFailed
		}
		return true, 0
	case "--desktop-firewall":
		if !windows.GetCurrentProcessToken().IsElevated() {
			return true, fwDenied
		}
		r, resolve, e := decodeScope(args[1:])
		if e != nil {
			return true, fwFailed
		}
		self, e := os.Executable()
		if e != nil {
			return true, fwProgram
		}
		root := filepath.Dir(self)
		if strings.EqualFold(root, serviceRoot()) {
			return true, fwConflict
		}
		return true, firewallRun(context.Background(), root, r, true, resolve)
	}
	return false, 0
}

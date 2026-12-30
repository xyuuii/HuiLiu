package main

import (
	"bufio"
	"crypto/sha256"
	"errors"
	"fmt"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/svc"
	"golang.org/x/sys/windows/svc/mgr"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

var installedFiles = []string{
	serviceExe, "app/HuiLiu.exe", "app/bin/mediamtx.exe", "app/bin/ffmpeg.exe",
	"app/desktop/HuiLiu.Desktop.exe", "app/desktop/HuiLiu.Desktop.exe.config",
	"app/desktop/Microsoft.Web.WebView2.Core.dll", "app/desktop/Microsoft.Web.WebView2.WinForms.dll", "app/desktop/WebView2Loader.dll",
	"app/licenses/HuiLiu-LICENSE.txt", "app/licenses/WebView2-LICENSE.txt", "app/licenses/MediaMTX-LICENSE.txt",
	"app/licenses/FFmpeg-LICENSE.txt", "app/licenses/FFmpeg-README.txt", "app/licenses/Go-LICENSE.txt", "app/licenses/NOTICE.txt", "app/licenses/x-sys-LICENSE.txt",
}

func checkedDir(path string) error {
	if err := os.Mkdir(path, 0700); err != nil && !os.IsExist(err) {
		return err
	}
	f, err := os.Lstat(path)
	if err != nil || !f.IsDir() || isCaptionLink(f) {
		return errors.New("安装目录不可用或为重定向目录")
	}
	return nil
}
func secureACL(path, sddl string) error {
	sd, e := windows.SecurityDescriptorFromString(sddl)
	if e != nil {
		return e
	}
	acl, _, e := sd.DACL()
	if e != nil {
		return e
	}
	return windows.SetNamedSecurityInfo(path, windows.SE_FILE_OBJECT, windows.DACL_SECURITY_INFORMATION|windows.PROTECTED_DACL_SECURITY_INFORMATION, nil, nil, acl, nil)
}

func destFile(name string) string {
	if name == "app/HuiLiu.exe" {
		return "app/HuiLiuWorker.exe"
	}
	return name
}
func installCopy(root, from string) error {
	sums, err := os.Open(filepath.Join(from, "app", "SHA256SUMS.txt"))
	if err != nil {
		return err
	}
	defer sums.Close()
	hashes := map[string]string{}
	scan := bufio.NewScanner(sums)
	for scan.Scan() {
		h, file, ok := strings.Cut(scan.Text(), "  ")
		if ok {
			hashes[file] = h
		}
	}
	if scan.Err() != nil {
		return scan.Err()
	}
	for _, sub := range []string{"app", "app/bin", "app/licenses", "app/desktop"} {
		if e := checkedDir(filepath.Join(root, sub)); e != nil {
			return e
		}
	}
	for _, name := range installedFiles {
		if err := copyPart(filepath.Join(from, name), filepath.Join(root, destFile(name)), hashes[name]); err != nil {
			return fmt.Errorf("复制 %s 失败：%w", name, err)
		}
	}
	return nil
}
func copyPart(src, dest, want string) error {
	f, e := os.Lstat(src)
	if e != nil || !f.Mode().IsRegular() || isCaptionLink(f) || len(want) != 64 {
		return errors.New("安装包不完整")
	}
	input, e := os.Open(src)
	if e != nil {
		return e
	}
	defer input.Close()
	tmp, e := os.CreateTemp(filepath.Dir(dest), ".install-")
	if e != nil {
		return e
	}
	defer os.Remove(tmp.Name())
	h := sha256.New()
	_, e = io.Copy(io.MultiWriter(tmp, h), input)
	if x := tmp.Close(); e == nil {
		e = x
	}
	if e != nil {
		return e
	}
	if fmt.Sprintf("%x", h.Sum(nil)) != want {
		return errors.New("校验不一致，请重新解压")
	}
	return os.Rename(tmp.Name(), dest)
}
func serviceStop(s *mgr.Service) error {
	st, e := s.Query()
	if e != nil {
		return e
	}
	if st.State != svc.Stopped && st.State != svc.StopPending {
		if _, e = s.Control(svc.Stop); e != nil {
			return e
		}
	}
	for n := 0; n < 80; n++ {
		if st, e = s.Query(); e != nil {
			return e
		}
		if st.State == svc.Stopped {
			return nil
		}
		time.Sleep(time.Second / 4)
	}
	return errors.New("服务尚未停止")
}

func installService(operator string) error {
	if !windows.GetCurrentProcessToken().IsElevated() {
		return errors.New("需要管理员权限")
	}
	sid, e := windows.StringToSid(operator)
	if e != nil || sid.String() != operator {
		return errors.New("安装账户无效")
	}
	root := serviceRoot()
	if root == "" {
		return errors.New("程序目录不可用")
	}
	self, e := os.Executable()
	if e != nil {
		return e
	}
	source := filepath.Dir(filepath.Dir(self))
	if strings.EqualFold(root, source) {
		return errors.New("请从解压后的软件包安装")
	}
	m, e := mgr.Connect()
	if e != nil {
		return e
	}
	defer m.Disconnect()
	if old, err := m.OpenService(serviceID); err == nil {
		old.Close()
		return errors.New("开机服务已存在，未覆盖。请先检查服务状态")
	} else if !errors.Is(err, windows.ERROR_SERVICE_DOES_NOT_EXIST) {
		return err
	}
	probe, e := net.Listen("tcp4", "127.0.0.1:18687")
	if e != nil {
		return errors.New("请先完全退出桌面版或释放管理端口 18687")
	}
	probe.Close()
	marker := filepath.Join(root, ".huiliu-service")
	if _, err := os.Lstat(root); err == nil {
		if content, x := os.ReadFile(marker); x != nil || string(content) != serviceID {
			return errors.New("发现其他同名安装目录，已停止")
		}
	}
	if err := checkedDir(root); err != nil {
		return err
	}
	if err := os.WriteFile(marker, []byte(serviceID), 0600); err != nil {
		return err
	}
	store := filepath.Join(root, "data")
	if err := checkedDir(store); err != nil {
		return err
	}
	if e = installCopy(root, source); e != nil {
		return e
	}
	account := "NT SERVICE\\" + serviceID
	s, e := m.CreateService(serviceID, filepath.Join(root, serviceExe), mgr.Config{
		ServiceStartName: account, StartType: mgr.StartAutomatic, DisplayName: serviceTitle, Description: "汇流开机推流、录像机取流和进程守护", SidType: windows.SERVICE_SID_TYPE_UNRESTRICTED, ErrorControl: mgr.ErrorNormal, Dependencies: []string{"Tcpip"},
	}, "--service")
	if e != nil {
		return fmt.Errorf("注册 Windows 服务失败：%w", e)
	}
	defer s.Close()
	ok := false
	keyPath := filepath.Join(root, "access.key")
	defer func() {
		if !ok {
			if serviceStop(s) == nil {
				if s.Delete() == nil {
					os.Remove(keyPath)
				}
			}
		}
	}()
	acct, _, _, e := windows.LookupSID("", account)
	if e != nil {
		return fmt.Errorf("获取服务身份：%w", e)
	}
	if e = secureACL(store, "D:P(A;OICI;FA;;;SY)(A;OICI;FA;;;BA)(A;OICI;0x1301bf;;;"+acct.String()+")"); e != nil {
		return fmt.Errorf("保护数据目录：%w", e)
	}
	if e = os.WriteFile(keyPath, []byte{}, 0600); e != nil {
		return e
	}
	if e = secureACL(keyPath, "D:P(A;;FA;;;SY)(A;;FA;;;BA)(A;;FR;;;"+acct.String()+")(A;;FR;;;"+operator+")"); e != nil {
		return fmt.Errorf("保护管理凭据：%w", e)
	}
	key := nonce()
	if e = os.WriteFile(keyPath, []byte(key), 0600); e != nil {
		return e
	}
	if e = s.SetRecoveryActions([]mgr.RecoveryAction{{Type: mgr.ServiceRestart, Delay: 5 * time.Second}, {Type: mgr.ServiceRestart, Delay: 20 * time.Second}, {Type: mgr.ServiceRestart, Delay: time.Minute}}, 3600); e != nil {
		return e
	}
	if e = s.SetRecoveryActionsOnNonCrashFailures(true); e != nil {
		return e
	}
	helper, err := installFirewall(m, root, acct.String())
	if err != nil {
		return fmt.Errorf("创建防火墙组件失败：%w", err)
	}
	defer func() {
		if !ok {
			helper.Delete()
		}
		helper.Close()
	}()
	if e = s.Start(); e != nil {
		return fmt.Errorf("服务启动失败：%w", e)
	}
	if !waitConsole(key, 23*time.Second) {
		st, _ := s.Query()
		return fmt.Errorf("服务管理页未就绪，状态 %d，系统代码 %d。请检查 %s", st.State, st.Win32ExitCode, filepath.Join(store, "guard.log"))
	}
	ok = true
	fmt.Println("开机服务已启动，已核验管理页响应。")
	return nil
}
func uninstallService() error {
	if !windows.GetCurrentProcessToken().IsElevated() {
		return errors.New("需要管理员权限")
	}
	root := serviceRoot()
	if root == "" {
		return errors.New("找不到程序目录")
	}
	m, e := mgr.Connect()
	if e != nil {
		return e
	}
	defer m.Disconnect()
	s, e := m.OpenService(serviceID)
	if e != nil {
		return e
	}
	defer s.Close()
	cfg, e := s.Config()
	if e != nil || !strings.EqualFold(cfg.BinaryPathName, syscall.EscapeArg(filepath.Join(root, serviceExe))+" --service") {
		return errors.New("已注册的服务与本程序不匹配，取消操作")
	}
	if e = serviceStop(s); e != nil {
		return e
	}
	if e = removeFirewall(m, root); e != nil {
		_ = s.Start()
		return fmt.Errorf("未能清理防火墙配置，请重试：%w", e)
	}
	if e = s.Delete(); e != nil {
		return e
	}
	if e = os.Remove(filepath.Join(root, "access.key")); e != nil && !os.IsNotExist(e) {
		return e
	}
	for _, name := range installedFiles {
		f := filepath.Join(root, destFile(name))
		if e = os.Remove(f); e != nil && !os.IsNotExist(e) {
			fmt.Println("保留占用中的文件", name)
		}
	}
	fmt.Println("开机服务已卸载。保留加密配置和历史日志，重装时继续使用。")
	return nil
}

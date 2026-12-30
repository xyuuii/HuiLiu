package main

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// The same Windows user can upgrade without a second handoff of camera URLs.
// A 1.0 reader ignores recorder credentials. Never write 1.1 secrets into its file.
const profileName = "channels-v11.dat"

func importLegacy(dir string) error {
	target := filepath.Join(dir, profileName)
	if _, err := os.Lstat(target); !errors.Is(err, os.ErrNotExist) {
		return err
	}
	old := filepath.Join(dir, "channels.dat")
	fi, err := os.Lstat(old)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil || !fi.Mode().IsRegular() || isCaptionLink(fi) {
		return errors.New("旧配置不可读")
	}
	cfg, err := loadConfig(old)
	if err != nil {
		return err
	}
	return persist(target, cfg)
}

type Camera struct {
	CameraType          string `json:"cameraType,omitempty"`
	CameraIP            string `json:"cameraIP,omitempty"`
	CameraPort          int    `json:"cameraPort,omitempty"`
	CameraUser          string `json:"cameraUser,omitempty"`
	CameraPassword      string `json:"cameraPassword,omitempty"`
	CameraPasswordSaved bool   `json:"cameraPasswordSaved,omitempty"`
	CameraChannel       int    `json:"cameraChannel,omitempty"`
	CameraStream        int    `json:"cameraStream"`
	CameraPath          string `json:"cameraPath,omitempty"`
}

func (c Camera) manual() bool { return c.CameraType == "" || c.CameraType == "url" }

func validField(s string, max int) bool {
	return len(s) <= max && utf8.ValidString(s) && strings.IndexFunc(s, unicode.IsControl) < 0
}

// Use url.UserPassword for raw form values. Paths cannot override the camera
// authority, and no password is ever returned to the management page.
func (c Camera) address() (string, error) {
	addr, e := netip.ParseAddr(c.CameraIP)
	if e != nil || !addr.Is4() || addr.IsUnspecified() || addr.IsMulticast() || c.CameraIP == "255.255.255.255" {
		return "", errors.New("摄像头 IP 请只填 IPv4 地址，端口单独填写")
	}
	if c.CameraPort < 1 || c.CameraPort > 65535 {
		return "", errors.New("摄像头端口应在 1 至 65535 之间")
	}
	if !validField(c.CameraUser, 128) || strings.Contains(c.CameraUser, ":") || !validField(c.CameraPassword, 512) {
		return "", errors.New("请检查摄像头账号和密码，用户名不能包含冒号或换行")
	}
	if (c.CameraUser == "") != (c.CameraPassword == "") {
		return "", errors.New("请同时填写摄像头用户名和密码，免认证时同时留空")
	}
	if c.CameraType != "custom" && (c.CameraChannel < 1 || c.CameraChannel > 256 || c.CameraStream < 0 || c.CameraStream > 1) {
		return "", errors.New("摄像头通道应为 1 至 256，码流可选主码流或辅码流")
	}
	var path string
	switch c.CameraType {
	case "dahua":
		path = fmt.Sprintf("/cam/realmonitor?channel=%d&subtype=%d", c.CameraChannel, c.CameraStream)
	case "hikvision":
		path = fmt.Sprintf("/Streaming/Channels/%d%02d", c.CameraChannel, 1+c.CameraStream)
	case "custom":
		if c.CameraPath == "" || strings.Contains(c.CameraPath, "://") || strings.HasPrefix(c.CameraPath, "//") || strings.ContainsAny(c.CameraPath, "#\\ ") || !validField(c.CameraPath, 2048) {
			return "", errors.New("请填写摄像头取流路径，完整地址请切换到地址模式")
		}
		path = "/" + strings.TrimPrefix(c.CameraPath, "/")
	default:
		return "", errors.New("请选择摄像头厂商")
	}
	u, err := url.Parse("rtsp://" + net.JoinHostPort(c.CameraIP, strconv.Itoa(c.CameraPort)) + path)
	if err != nil || u.Hostname() != c.CameraIP || u.User != nil || strings.IndexFunc(u.Path, unicode.IsControl) >= 0 {
		return "", errors.New("请检查摄像头取流路径")
	}
	if c.CameraUser != "" {
		u.User = url.UserPassword(c.CameraUser, c.CameraPassword)
	}
	return u.String(), nil
}

func (c *Channel) setSource(old Channel) error {
	c.Source = strings.TrimSpace(c.Source)
	if c.manual() {
		if c.Source == "" && old.manual() {
			c.Source = old.Source
		}
		c.Camera = Camera{CameraType: c.CameraType}
		return nil
	}
	c.CameraIP = strings.TrimSpace(c.CameraIP)
	c.CameraUser = strings.TrimSpace(c.CameraUser)
	c.CameraPasswordSaved = false
	if c.CameraPort == 0 {
		c.CameraPort = 554
	}
	if c.CameraChannel == 0 {
		c.CameraChannel = 1
	}
	sameDevice := !old.manual() && old.CameraIP == c.CameraIP && old.CameraPort == c.CameraPort && c.CameraUser == old.CameraUser
	if c.CameraType == "custom" {
		c.CameraPath = strings.TrimSpace(c.CameraPath)
		if c.CameraPath == "" && old.CameraType == "custom" && sameDevice {
			c.CameraPath = old.CameraPath
		}
	} else {
		c.CameraPath = ""
	}
	if c.CameraPassword == "" && c.CameraUser != "" {
		if !sameDevice || old.CameraPassword == "" {
			return errors.New("首次配置或更改摄像头 IP、端口、账号后，请填写摄像头密码")
		}
		c.CameraPassword = old.CameraPassword
	}
	raw, err := c.address()
	if err != nil {
		return err
	}
	c.Source = raw
	return nil
}

func (s *Settings) setRecorder(old Settings) error {
	s.NVR = strings.TrimSpace(s.NVR)
	s.NVRUser = strings.TrimSpace(s.NVRUser)
	s.NVRPasswordSaved = false
	if s.NVR == "" {
		s.Host = "127.0.0.1"
		s.NVRAuth = false
	}
	if !s.NVRAuth {
		s.NVRUser = ""
		s.NVRPassword = ""
		return nil
	}
	if s.NVRPassword == "" {
		if old.NVRAuth && old.NVR == s.NVR && old.NVRUser == s.NVRUser {
			s.NVRPassword = old.NVRPassword
		}
		if s.NVRPassword == "" {
			return errors.New("首次配置或更换录像机 IP、账号后，请填写取流密码")
		}
	}
	return s.checkAuth()
}

// Match the bundled MediaMTX internal credential alphabet before any running
// streams are restarted. Upstream camera passwords go through url.UserPassword.
var readerCredential = regexp.MustCompile("^[a-zA-Z0-9!#$&()*+.;<=>@\\[\\]^_{}-]+$")

func (s Settings) checkAuth() error {
	if !s.NVRAuth {
		if s.NVRUser != "" || s.NVRPassword != "" {
			return errors.New("请确认录像机取流认证方式")
		}
		return nil
	}
	if !privateRecorder(s.NVR) {
		return errors.New("请填写授权录像机的局域网 IPv4")
	}
	user := strings.ToLower(s.NVRUser)
	if len(s.NVRUser) > 64 || !readerCredential.MatchString(s.NVRUser) || user == "any" || user == "adminrelay" || user == "relaypub" {
		return errors.New("取流用户名无效或已保留。可使用英文字母和数字，最长 64 位")
	}
	if len(s.NVRPassword) > 128 || !readerCredential.MatchString(s.NVRPassword) {
		return errors.New("取流密码最长 128 位，可用英文字母、数字和 ! # $ & ( ) * + - . ; < = > @ [ ] ^ _ { }")
	}
	return nil
}

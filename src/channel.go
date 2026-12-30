package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

type Channel struct {
	Camera
	BaseMode    string `json:"baseMode"`
	Encoder     string `json:"encoder"`
	ID          string `json:"id"`
	Name        string `json:"name"`
	Source      string `json:"source"`
	Transport   string `json:"transport"`
	Mode        string `json:"mode"`
	Target      string `json:"target"`
	Path        string `json:"path"`
	Dest        string `json:"dest"`
	Title       string `json:"title"`
	DataFile    string `json:"dataFile"`
	StaleMin    int    `json:"staleMin"`
	Size        string `json:"size"`
	FPS         int    `json:"fps"`
	Bitrate     int    `json:"bitrate"`
	Audio       string `json:"audio"`
	Detect      bool   `json:"detect"`
	Seconds     int    `json:"seconds"`
	Recover     bool   `json:"recover"`
	Enabled     bool   `json:"enabled"`
	SourceSaved bool   `json:"sourceSaved,omitempty"`
	DestSaved   bool   `json:"destSaved,omitempty"`
}
type Settings struct {
	NVRAuth          bool   `json:"nvrAuth"`
	NVRUser          string `json:"nvrUser,omitempty"`
	NVRPassword      string `json:"nvrPassword,omitempty"`
	NVRPasswordSaved bool   `json:"nvrPasswordSaved,omitempty"`
	Port             int    `json:"port"`
	NVR              string `json:"nvr"`
	Host             string `json:"host"`
}
type Config struct {
	Settings
	Channels []Channel `json:"channels"`
}

func nonce() string {
	p := make([]byte, 24)
	if _, err := rand.Read(p); err != nil {
		panic("no randomness")
	}
	return hex.EncodeToString(p)
}
func (cfg Config) clone() Config { cfg.Channels = append([]Channel{}, cfg.Channels...); return cfg }
func (cfg Config) public() Config {
	out := cfg.clone()
	out.NVRPasswordSaved = out.NVRPassword != ""
	out.NVRPassword = ""
	for i := range out.Channels {
		c := &out.Channels[i]
		c.SourceSaved = c.Source != ""
		c.DestSaved = c.Dest != ""
		c.CameraPasswordSaved = c.CameraPassword != ""
		c.CameraPassword = ""
		c.CameraPath = ""
		c.Source = ""
		c.Dest = ""
	}
	return out
}
func (cfg Config) index(id string) int {
	return slices.IndexFunc(cfg.Channels, func(c Channel) bool { return c.ID == id })
}

// The public RTSP mount is independent of the internal channel ID. Never use
// the mount to build a filename, worker key or caption directory.
func (c Channel) mount() string {
	if c.Path != "" {
		return c.Path
	}
	return c.ID
}
func (c Channel) raw() string {
	if c.Mode == "copy" {
		return c.mount()
	}
	return "raw-" + c.ID
}
func (c Channel) needsFF() bool { return c.Mode != "copy" || c.Detect }
func hosts() []string {
	out := []string{"127.0.0.1"}
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		p, e := netip.ParsePrefix(a.String())
		if e == nil && p.Addr().Is4() && p.Addr().IsPrivate() {
			out = append(out, p.Addr().String())
		}
	}
	sort.Strings(out[1:])
	return slices.Compact(out)
}
func validRTSPPort(port int) bool {
	return port == 554 || (port >= 1024 && port <= 65535 && port != consolePort)
}
func privateRecorder(ip string) bool {
	addr, err := netip.ParseAddr(ip)
	return err == nil && addr.Is4() && addr.IsPrivate()
}
func (s Settings) validate() error {
	if err := s.checkAuth(); err != nil {
		return err
	}
	if !validRTSPPort(s.Port) {
		return errors.New("端口可选 554 或 1024 到 65535，保留管理端口 18687")
	}
	if s.NVR != "" {
		if !privateRecorder(s.NVR) || slices.Contains(hosts(), s.NVR) {
			return errors.New("请填写录像机的局域网 IPv4，不能填写本机地址")
		}
		if s.Host == "127.0.0.1" || !slices.Contains(hosts(), s.Host) {
			return errors.New("请选择录像机能访问的电脑网卡")
		}
	}
	return nil
}

// Keep this grammar shared with the recorder's read ACL. The hyphen in
// internal raw-<id> paths is deliberately outside its character set.
const mountPattern = "^[a-z][a-z0-9_]{0,31}(/[a-z][a-z0-9_]{0,31}){0,3}$"

var channelID = regexp.MustCompile("^[a-z][a-z0-9_]{0,23}$")
var publicMount = regexp.MustCompile(mountPattern)

func validMount(path string) bool {
	if !publicMount.MatchString(path) {
		return false
	}
	for part := range strings.SplitSeq(path, "/") {
		if part == "all_others" || part == "all" || captionDevice.MatchString(part) {
			return false
		}
	}
	return true
}

func endpoint(raw, scheme string) bool {
	if len(raw) > 4096 || strings.ContainsAny(raw, " \t\r\n\x00#\\") {
		return false
	}
	u, e := url.Parse(raw)
	if e != nil || u.Hostname() == "" || u.Opaque != "" || !(u.Scheme == scheme || u.Scheme == scheme+"s") {
		return false
	}
	if strings.Count(u.Host, ":") > 1 && !strings.HasPrefix(u.Host, "[") || strings.HasSuffix(u.Host, ":") {
		return false
	}
	if u.Port() != "" {
		p, e := strconv.Atoi(u.Port())
		if e != nil || p < 1 || p > 65535 {
			return false
		}
	}
	if scheme == "rtmp" && (strings.Trim(u.Path, "/") == "" || strings.ContainsAny(raw, "\v\f")) {
		return false
	}
	return true
}
func (c Channel) validate() error {
	if !c.manual() {
		raw, err := c.address()
		if err != nil {
			return err
		}
		if raw != c.Source {
			return errors.New("摄像头取流配置不匹配")
		}
	}
	if !channelID.MatchString(c.ID) || c.ID == "all_others" || captionDevice.MatchString(c.ID) {
		return errors.New("通道标识须以小写字母开头，只可使用小写字母、数字、下划线，最多 24 位，不能是 all_others")
	}
	if c.Name == "" || utf8.RuneCountInString(c.Name) > 60 || strings.ContainsAny(c.Name, "\r\n") || strings.Contains(c.Name, "://") {
		return errors.New("请输入简短通道名，请勿用地址作为名称")
	}
	if !endpoint(c.Source, "rtsp") {
		return errors.New("请输入完整的 RTSP 或 RTSPS 地址，密码中的特殊字符请先做 URL 编码")
	}
	if !slices.Contains([]string{"tcp", "udp", "automatic"}, c.Transport) {
		return errors.New("不支持的拉流方式")
	}
	if !slices.Contains([]string{"copy", "mute", "h264", "overlay"}, c.Mode) {
		return errors.New("请选择视频处理方式")
	}
	if c.Target != "rtsp" && c.Target != "rtmp" {
		return errors.New("请选择输出方式")
	}
	if c.Target != "rtsp" && c.Path != "" {
		return errors.New("仅 RTSP 输出可以设置取流路径")
	}
	if c.Target == "rtsp" && !validMount(c.mount()) {
		return errors.New("RTSP 路径最多 4 段，每段以小写字母开头，限 32 位小写字母、数字或下划线，不能使用保留名")
	}
	if c.Target == "rtmp" && (!(c.Mode == "h264" || c.Mode == "overlay") || !endpoint(c.Dest, "rtmp")) {
		return errors.New("RTMP 推流需选择 H.264 或画面叠字，并填写完整推流地址")
	}
	if c.Encoder != "" && c.Encoder != "cpu" && c.Encoder != "qsv" {
		return errors.New("请选择可用的编码器")
	}
	if c.Mode == "overlay" {
		if len(c.Title) == 0 || utf8.RuneCountInString(c.Title) > 80 || strings.ContainsAny(c.Title, "\x00\r\n") {
			return errors.New("固定文字需要 1 到 80 个字符，只能单行")
		}
		if c.DataFile != "" && !validCaptionPath(c.DataFile) {
			return errors.New("请选择本地磁盘上的 .txt 绝对路径，不支持网络或设备路径")
		}
		if c.DataFile != "" && (c.StaleMin < 2 || c.StaleMin > 1440) {
			return errors.New("数据过期时间须在 2 到 1440 分钟之间")
		}
	}
	if c.Mode == "overlay" || c.Mode == "h264" {
		if !slices.Contains([]string{"original", "1280x720", "1920x1080"}, c.Size) || !slices.Contains([]int{15, 20, 25, 30}, c.FPS) || c.Bitrate < 256 || c.Bitrate > 16000 || !slices.Contains([]string{"aac", "mute", "silence"}, c.Audio) {
			return errors.New("请检查分辨率、帧率、码率和音频选择")
		}
	}
	if c.Detect && (c.Seconds < 5 || c.Seconds > 600) {
		return errors.New("黑屏判定时间应为 5 到 600 秒")
	}
	return nil
}
func (cfg Config) validate() error {
	if err := cfg.checkAuth(); err != nil {
		return err
	}
	for i, c := range cfg.Channels {
		if err := c.validate(); err != nil {
			return err
		}
		u, _ := url.Parse(c.Source)
		port, _ := strconv.Atoi(u.Port())
		if u.Port() == "" && u.Scheme == "rtsp" {
			port = 554
		}
		if port == cfg.Port {
			host := strings.TrimSuffix(u.Hostname(), ".")
			ip, _ := netip.ParseAddr(host)
			if strings.EqualFold(host, "localhost") || ip.IsLoopback() || ip.IsUnspecified() || slices.Contains(hosts(), host) {
				return errors.New("请勿把本工具的输出作为输入，以免循环拉流")
			}
		}
		for j := 0; j < i; j++ {
			other := cfg.Channels[j]
			if other.ID == c.ID {
				return errors.New("通道标识重复")
			}
			if c.Target == "rtsp" && other.Target == "rtsp" && c.mount() == other.mount() {
				return errors.New("RTSP 取流路径已被其他通道使用")
			}
			if other.Enabled && c.Enabled && c.Target == "rtmp" && other.Target == "rtmp" && c.Dest == other.Dest {
				return errors.New("已有通道向相同地址推流")
			}
		}
	}
	return nil
}
func loadConfig(path string) (Config, error) {
	cfg := Config{Settings: Settings{Port: 18554, Host: "127.0.0.1"}, Channels: []Channel{}}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return cfg, nil
	}
	if err != nil {
		return cfg, err
	}
	raw, err := unprotect(data)
	if err != nil {
		return cfg, err
	}
	defer clear(raw)
	if err = json.Unmarshal(raw, &cfg); err != nil {
		return cfg, err
	}
	if !validRTSPPort(cfg.Port) {
		return cfg, errors.New("port")
	}
	if cfg.NVR != "" && !privateRecorder(cfg.NVR) {
		return cfg, errors.New("ip")
	}
	return cfg, cfg.validate()
}
func persist(path string, cfg Config) error {
	data, err := json.Marshal(cfg)
	if err != nil {
		return err
	}
	defer clear(data)
	secret, err := protect(data)
	if err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".saving-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(secret)
	if err == nil {
		err = tmp.Sync()
	}
	e := tmp.Close()
	if err != nil {
		return err
	}
	if e != nil {
		return e
	}
	return os.Rename(tmp.Name(), path)
}
func localURL(port int, path string) string { return fmt.Sprintf("rtsp://127.0.0.1:%d/%s", port, path) }

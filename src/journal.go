package main

import (
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type journalEvent struct {
	Time    string `json:"time"`
	Kind    string `json:"kind"`
	Level   string `json:"level"`
	Channel string `json:"channel"`
	IP      string `json:"ip"`
	Message string `json:"message"`
}

type journalQuery struct {
	Kind   string `json:"kind"`
	Level  string `json:"level"`
	Date   string `json:"date"`
	Q      string `json:"q"`
	Offset int    `json:"offset"`
	Limit  int    `json:"limit"`
}

type journalResult struct {
	Items   []journalEvent `json:"items"`
	More    bool           `json:"more"`
	Warning string         `json:"warning,omitempty"`
}

type eventJournal struct {
	disk, reading, write sync.Mutex
	closed               bool
	folder               string
	queue                chan journalEvent
	done                 chan struct{}
	lost                 atomic.Uint64
	err                  atomic.Bool
}

func (a *app) initJournal() {
	j := &eventJournal{folder: a.folder, queue: make(chan journalEvent, 512), done: make(chan struct{})}
	a.journal = j
	go j.run()
	j.add("system", "info", "", "", "汇流主程序启动")
}

func (a *app) closeJournal() {
	j := a.journal
	if j == nil {
		return
	}
	j.add("system", "info", "", "", "汇流主程序退出")
	j.write.Lock()
	if !j.closed {
		j.closed = true
		close(j.queue)
	}
	j.write.Unlock()
	select {
	case <-j.done:
	case <-time.After(2 * time.Second):
	}
}

func (j *eventJournal) add(kind, level, id, ip, msg string) {
	if j == nil {
		return
	}
	j.write.Lock()
	defer j.write.Unlock()
	if j.closed {
		return
	}
	ev := journalEvent{time.Now().Format(time.DateTime), kind, level, id, ip, msg}
	select {
	case j.queue <- ev:
	default:
		j.lost.Add(1)
	}
}

func (a *app) journalPage(query []byte) (any, error) {
	var q journalQuery
	if len(query) > 0 && json.Unmarshal(query, &q) != nil {
		return nil, errors.New("日志筛选条件无效")
	}
	if a.journal == nil {
		return nil, errors.New("日志未启动")
	}
	return a.journal.read(q)
}

// Called under a.Lock only for application-generated status text. Route
// matching never copies a source URL or a caption line into the journal.
func (a *app) recordLog(line string) {
	if a.journal == nil || strings.ContainsAny(line, "\r\n@?\\") || strings.Contains(line, "://") || len(line) > 512 {
		return
	}
	kind, level, id, ip, msg := "system", "info", "", "", line
	if ch, body, found := strings.Cut(line, " · "); found && channelID.MatchString(ch) {
		id, msg = ch, body
		if idx := a.cfg.index(id); idx >= 0 {
			ip = journalIP(a.cfg.Channels[idx])
		}
		switch {
		case strings.HasPrefix(body, "已连接 ") && strings.HasSuffix(body, " 个读者"):
			// Local screenshots can also increase MediaMTX's reader count.
			return
		case strings.HasPrefix(body, "RTSP ") || strings.HasPrefix(body, "RTMP ") || strings.HasPrefix(body, "等待") || strings.HasPrefix(body, "正在处理") || strings.HasPrefix(body, "FFmpeg "):
			kind = "system"
			ip = ""
		case body == "配置已保存" || body == "手动重连" || body == "已停用" || body == "正在启用" || body == "已移除":
			kind = "system"
		default:
			kind = "camera"
		}
	}
	switch {
	case strings.Contains(msg, "失败") || strings.Contains(msg, "拒绝") || strings.Contains(msg, "找不到") || strings.Contains(msg, "不支持"):
		level = "error"
	case strings.Contains(msg, "异常") || strings.Contains(msg, "过期") || strings.Contains(msg, "不可用") || strings.Contains(msg, "重试") || strings.Contains(msg, "黑屏") || strings.Contains(msg, "超时") || strings.Contains(msg, "中断") || strings.Contains(msg, "重启"):
		level = "warn"
	}
	a.journal.add(kind, level, id, ip, msg)
}

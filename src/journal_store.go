package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	journalDays   = 14
	journalPart   = 1 << 20 // At most two 1 MiB files per calendar day.
	journalLayout = "2006-01-02"
)

func logDir(folder string) string    { return filepath.Join(folder, "logs") }
func dayPath(dir, day string) string { return filepath.Join(dir, "events-"+day+".jsonl") }

func safeJournalObject(path string, dir bool) error {
	fi, e := os.Lstat(path)
	if e != nil {
		return e
	}
	if isCaptionLink(fi) || (dir && !fi.IsDir()) || (!dir && !fi.Mode().IsRegular()) {
		return errors.New("日志文件或目录类型异常")
	}
	return nil
}

func prepareJournalDir(dir string) error {
	if err := os.Mkdir(dir, 0700); err != nil && !os.IsExist(err) {
		return err
	}
	return safeJournalObject(dir, true)
}

func pruneJournal(dir string, now time.Time) error {
	if err := prepareJournalDir(dir); err != nil {
		return err
	}
	files, e := os.ReadDir(dir)
	if e != nil {
		return e
	}
	first := now.AddDate(0, 0, 1-journalDays).Format(journalLayout)
	// Keep the newest days if an outage resets the wall clock. Do not
	// erase yesterday's evidence simply because this boot has a stale date.
	kept := map[string]bool{now.Format(journalLayout): true}
	for i := len(files) - 1; i >= 0; i-- {
		f := files[i]
		name := strings.TrimSuffix(f.Name(), ".1")
		if !strings.HasPrefix(name, "events-") || !strings.HasSuffix(name, ".jsonl") {
			continue
		}
		day := strings.TrimSuffix(strings.TrimPrefix(name, "events-"), ".jsonl")
		if _, err := time.Parse(journalLayout, day); err != nil {
			continue
		}
		if day >= first && (kept[day] || len(kept) < journalDays) {
			kept[day] = true
			continue
		}
		path := filepath.Join(dir, f.Name())
		if safeJournalObject(path, false) == nil {
			if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
				return err
			}
		}
	}
	return nil
}

// A power loss may leave a partial final JSON line. Terminate it before
// appending the first event on the next boot, without rewriting earlier data.
func separateTail(path string) error {
	if err := safeJournalObject(path, false); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	f, err := os.OpenFile(path, os.O_RDWR|os.O_APPEND, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || fi.Size() == 0 || fi.Size() >= journalPart {
		return err
	}
	var last [1]byte
	if _, err = f.ReadAt(last[:], fi.Size()-1); err != nil {
		return err
	}
	if last[0] != '\n' {
		_, err = f.Write([]byte{'\n'})
	}
	return err
}

func appendJournal(dir string, ev journalEvent) error {
	if err := prepareJournalDir(dir); err != nil {
		return err
	}
	path := dayPath(dir, ev.Time[:10])
	b, err := json.Marshal(ev)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	fi, err := os.Lstat(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if fi != nil {
		if !fi.Mode().IsRegular() || isCaptionLink(fi) {
			return errors.New("日志文件类型异常")
		}
		if fi.Size()+int64(len(b)) > journalPart {
			if err := safeJournalObject(path+".1", false); err != nil && !os.IsNotExist(err) {
				return err
			}
			if err := os.Rename(path, path+".1"); err != nil {
				return err
			}
		}
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if e := f.Close(); err == nil {
		err = e
	}
	return err
}

func (j *eventJournal) run() {
	defer close(j.done)
	tick := time.NewTicker(time.Hour)
	defer tick.Stop()
	dir := logDir(j.folder)
	var day string
	for {
		select {
		case now := <-tick.C:
			j.disk.Lock()
			if pruneJournal(dir, now) != nil {
				j.err.Store(true)
			}
			j.disk.Unlock()
		case ev, ok := <-j.queue:
			if !ok {
				return
			}
			j.disk.Lock()
			if d := ev.Time[:10]; day != d {
				if pruneJournal(dir, time.Now()) != nil || separateTail(dayPath(dir, d)) != nil {
					j.err.Store(true)
				}
				day = d
			}
			if appendJournal(dir, ev) != nil {
				j.err.Store(true)
			}
			j.disk.Unlock()
		}
	}
}

func (j *eventJournal) file(path string, maxSize int64) ([]byte, error) {
	j.disk.Lock()
	defer j.disk.Unlock()
	if err := safeJournalObject(path, false); err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, err
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	b, err := io.ReadAll(io.LimitReader(file, maxSize+1))
	if int64(len(b)) > maxSize {
		return nil, errors.New("日志文件超出上限")
	}
	return b, err
}

// Only fixed supervisor phrases are joined. Keep old/new files independent
// from the stream manager's writer so a crash can never lose its own restart.
func guardMessageLevel(m string) string {
	switch m {
	case "开机服务启动，独立守护已启用", "独立守护已启动", "已启动汇流", "已暂停自动重启", "管理器重新响应", "主程序及启用通道恢复就绪":
		return "info"
	case "开机服务无法建立进程保护", "开机服务无法读取维护状态", "启动失败，程序或服务配置不可读，已保留配置", "守护意外退出", "主程序已退出", "主程序启动失败", "主程序持续无响应", "无法确认主程序身份", "已结束无响应的汇流，等待释放端口", "程序或配置不可用，已保留当前进程", "无法读取程序或配置，保留原文件", "启动失败，稍后重试":
		return "error"
	case "守护已退出", "管理器退出", "已重新启动汇流，等待通道就绪", "正在限制重启频率", "进程或管理端口归属不明，未操作", "等待管理器响应", "未终止进程，等待重新核验":
		return "warn"
	}
	return ""
}

func (j *eventJournal) read(q journalQuery) (journalResult, error) {
	out := journalResult{Items: []journalEvent{}}
	if q.Kind != "" && q.Kind != "system" && q.Kind != "camera" && q.Kind != "recorder" || q.Level != "" && q.Level != "info" && q.Level != "warn" && q.Level != "error" || len(q.Q) > 512 || q.Offset < 0 || q.Offset > 1000000 {
		return out, errors.New("日志筛选条件无效")
	}
	if q.Date != "" {
		if _, e := time.Parse(journalLayout, q.Date); e != nil {
			return out, errors.New("请选择有效日期")
		}
	}
	if q.Limit <= 0 {
		q.Limit = 100
	}
	if q.Limit > 500 {
		q.Limit = 500
	}
	if !j.reading.TryLock() {
		return out, errors.New("正在读取其他日志，请稍后重试")
	}
	defer j.reading.Unlock()
	if j.err.Load() {
		out.Warning = "部分日志写入或清理失败，请检查磁盘空间和目录权限。"
	}
	if n := j.lost.Load(); n > 0 {
		out.Warning += fmt.Sprintf("日志繁忙，已略过 %d 条事件。", n)
	}
	query := strings.ToLower(strings.TrimSpace(q.Q))
	matches := func(ev journalEvent) bool {
		return (q.Kind == "" || ev.Kind == q.Kind) && (q.Level == "" || ev.Level == q.Level) && (query == "" || strings.Contains(strings.ToLower(ev.Time+" "+ev.Channel+" "+ev.IP+" "+ev.Message), query))
	}
	emit := func(ev journalEvent) bool {
		if !matches(ev) {
			return true
		}
		if q.Offset > 0 {
			q.Offset--
			return true
		}
		if len(out.Items) == q.Limit {
			out.More = true
			return false
		}
		out.Items = append(out.Items, ev)
		return true
	}
	now := time.Now()
	guards := map[string][]journalEvent{}
	if q.Kind == "" || q.Kind == "system" {
		for _, name := range []string{"guard.log", "guard.log.1"} {
			b, e := j.file(filepath.Join(j.folder, name), 260<<10)
			if e != nil {
				out.Warning = "部分守护日志读取失败。"
				continue
			}
			for len(b) > 0 {
				b = bytes.TrimRight(b, "\n\r")
				sep := bytes.LastIndexByte(b, '\n')
				line := string(b[sep+1:])
				b = b[:max(sep, 0)]
				if len(line) < 21 || line[19] != ' ' {
					continue
				}
				if _, e := time.Parse(time.DateTime, line[:19]); e != nil {
					continue
				}
				m := line[20:]
				level := guardMessageLevel(m)
				if level == "" {
					continue
				}
				guards[line[:10]] = append(guards[line[:10]], journalEvent{Time: line[:19], Kind: "system", Level: level, Message: "守护 · " + m})
			}
		}
	}
	dir := logDir(j.folder)
	if e := safeJournalObject(dir, true); e != nil && !os.IsNotExist(e) {
		return out, errors.New("日志目录不可用，请检查权限")
	}
	for i := 0; i < journalDays; i++ {
		d := now.AddDate(0, 0, -i).Format(journalLayout)
		if q.Date != "" && q.Date != d {
			continue
		}
		g := guards[d]
		sort.SliceStable(g, func(a, b int) bool { return g[a].Time > g[b].Time })
		for _, suffix := range []string{"", ".1"} {
			b, err := j.file(dayPath(dir, d)+suffix, journalPart)
			if err != nil {
				out.Warning = "部分日志文件读取失败，请检查目录权限。"
				continue
			}
			for len(b) > 0 {
				b = bytes.TrimRight(b, "\n\r")
				sep := bytes.LastIndexByte(b, '\n')
				line := b[sep+1:]
				b = b[:max(0, sep)]
				var ev journalEvent
				if len(line) > 2048 || json.Unmarshal(line, &ev) != nil || len(ev.Time) != 19 || !strings.HasPrefix(ev.Time, d) {
					continue
				}
				for len(g) > 0 && g[0].Time > ev.Time {
					if !emit(g[0]) {
						return out, nil
					}
					g = g[1:]
				}
				if !emit(ev) {
					return out, nil
				}
			}
		}
		for _, ev := range g {
			if !emit(ev) {
				return out, nil
			}
		}
	}
	return out, nil
}

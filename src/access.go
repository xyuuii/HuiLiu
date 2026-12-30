package main

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Set once, before starting an SCM supervisor or managed child. No shared
// bearer secret in the HTML, browser command line or Windows process args.
var serviceKey string
var serviceFolder string

const consoleURL = "http://127.0.0.1:18687"

func proof(key, scope string) string {
	mac := hmac.New(sha256.New, []byte(key))
	mac.Write([]byte(scope))
	return hex.EncodeToString(mac.Sum(nil))
}
func signed(key, scope string) string {
	v := strconv.FormatInt(time.Now().Unix(), 10) + "." + nonce()
	return v + "." + proof(key, scope+"|"+v)
}
func matches(a, b string) bool {
	return a != "" && subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}
func verify(key, scope, v string, ttl int64) bool {
	parts := strings.Split(v, ".")
	if len(parts) != 3 || len(parts[1]) != 48 || key == "" {
		return false
	}
	t, err := strconv.ParseInt(parts[0], 10, 64)
	now := time.Now().Unix()
	return err == nil && t >= now-ttl && t <= now+2 && matches(parts[2], proof(key, scope+"|"+parts[0]+"."+parts[1]))
}
func seedCipher(key string) (cipher.AEAD, error) {
	h := sha256.Sum256([]byte("huiliu/import/1/" + key))
	block, e := aes.NewCipher(h[:])
	if e != nil {
		return nil, e
	}
	return cipher.NewGCM(block)
}
func wrapSeed(key string, c Config) ([]byte, error) {
	plain, e := json.Marshal(c)
	if e != nil {
		return nil, e
	}
	defer clear(plain)
	g, e := seedCipher(key)
	if e != nil {
		return nil, e
	}
	iv := make([]byte, g.NonceSize())
	if _, e = rand.Read(iv); e != nil {
		return nil, e
	}
	return g.Seal(iv, iv, plain, nil), nil
}
func (a *app) receiveSeed(key string, b []byte) error {
	g, e := seedCipher(key)
	if e != nil || len(b) < g.NonceSize() {
		return errors.New("invalid transfer")
	}
	plain, e := g.Open(nil, b[:g.NonceSize()], b[g.NonceSize():], nil)
	if e != nil {
		return e
	}
	defer clear(plain)
	var c Config
	if json.Unmarshal(plain, &c) != nil || !validRTSPPort(c.Port) || c.NVR != "" && !privateRecorder(c.NVR) || c.validate() != nil {
		return errors.New("invalid profile")
	}
	a.Lock()
	defer a.Unlock()
	if _, err := os.Lstat(a.cfgFile); !os.IsNotExist(err) || len(a.cfg.Channels) > 0 {
		return os.ErrExist
	}
	if err := persist(a.cfgFile, c); err != nil {
		return err
	}
	a.cfg = c
	a.queueFirewallLocked(false, false)
	a.logLocked("已导入桌面版配置")
	select {
	case a.wake <- struct{}{}:
	default:
	}
	return nil
}
func (a *app) serviceAccess(next http.Handler, host, key string) http.Handler {
	if key == "" {
		return next
	}
	var lock sync.Mutex
	used := map[string]time.Time{}
	claim := func(code string) bool {
		if !verify(key, "open", code, 90) {
			return false
		}
		lock.Lock()
		defer lock.Unlock()
		now := time.Now()
		for v, exp := range used {
			if exp.Before(now) {
				delete(used, v)
			}
		}
		if _, exists := used[code]; exists {
			return false
		}
		used[code] = now.Add(100 * time.Second)
		return true
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("X-Frame-Options", "DENY")
		if r.Host != host || r.Header.Get("Sec-Fetch-Site") == "cross-site" {
			http.Error(w, "local only", 403)
			return
		}
		path := r.URL.Path
		if path == "/_import" && r.Method == "POST" && r.Header.Get("Origin") == "" && r.Header.Get("Content-Type") == "application/octet-stream" {
			b, e := io.ReadAll(http.MaxBytesReader(w, r.Body, 4<<20))
			if e != nil {
				http.Error(w, "size", 400)
				return
			}
			e = a.receiveSeed(key, b)
			if errors.Is(e, os.ErrExist) {
				w.WriteHeader(409)
				return
			}
			if e != nil {
				http.Error(w, "profile rejected", 400)
				return
			}
			w.WriteHeader(204)
			return
		}
		if code, ok := strings.CutPrefix(path, "/_open/"); ok && r.Method == "GET" && claim(code) {
			http.SetCookie(w, &http.Cookie{Name: "HLConsole", Value: signed(key, "browser"), Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: 43200})
			http.Redirect(w, r, "/", http.StatusSeeOther)
			return
		}
		cookie, _ := r.Cookie("HLConsole")
		readonly := path == "/" || path == "/api/state"
		if cookie != nil && verify(key, "browser", cookie.Value, 43200) || readonly && (matches(r.Header.Get("X-HL-Access"), key) || verify(key, "probe:"+path, r.Header.Get("X-HL-Probe"), 10)) {
			if path == "/" && r.Header.Get("X-HL-Probe") != "" {
				w.Header().Set("X-HL-Ready", proof(key, "ready:"+r.Header.Get("X-HL-Probe")))
			}
			next.ServeHTTP(w, r)
			return
		}
		if path == "/" && r.Method == "GET" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.WriteHeader(403)
			io.WriteString(w, "<!DOCTYPE html><meta charset=utf-8><title>汇流 · 开机服务</title><body style='font:16px/1.8 Microsoft YaHei,sans-serif;margin:10%;color:#183759'><h2>汇流 · 开机服务</h2>请在安装服务的 Windows 账户下双击「启动汇流.exe」，重新打开管理页。<p>关闭本页不影响推流。</p>")
			return
		}
		http.Error(w, "not signed in", 403)
	})
}

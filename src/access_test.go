package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestServiceConsole(t *testing.T) {
	a := testApp(t)
	a.initJournal()
	defer a.closeJournal()
	key := nonce()
	host := "127.0.0.1:18687"
	handler := a.serviceAccess(a.handler(host), host, key)
	call := func(path, diag string, c *http.Cookie) *httptest.ResponseRecorder {
		meth := "GET"
		if strings.HasPrefix(path, "/api/") {
			meth = "POST"
		}
		req := httptest.NewRequest(meth, "http://"+host+path, strings.NewReader("{}"))
		req.Header.Set("Origin", "http://"+host)
		req.Header.Set("X-Token", a.token)
		req.Header.Set("Content-Type", "application/json")
		if diag != "" {
			req.Header.Set("X-HL-Access", diag)
		}
		if c != nil {
			req.AddCookie(c)
		}
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if strings.Contains(w.Body.String(), key) {
			t.Fatal("leaked key")
		}
		return w
	}
	if call("/", "", nil).Code != 403 || call("/api/state", "", nil).Code != 403 || call("/api/logs", "", nil).Code != 403 {
		t.Fatal("unsigned service request")
	}
	if call("/", key, nil).Code != 200 || call("/api/state", key, nil).Code != 200 || call("/api/save", key, nil).Code != 403 {
		t.Fatal("read-only probe")
	}
	ticket := "/_open/" + signed(key, "open")
	claim := call(ticket, "", nil)
	if claim.Code != 303 || call(ticket, "", nil).Code != 403 {
		t.Fatal("ticket not single use")
	}
	cookie := claim.Result().Cookies()[0]
	if !cookie.HttpOnly || call("/", "", cookie).Code != 200 || call("/api/logs", "", cookie).Code != 200 {
		t.Fatal("session error")
	}
}
func TestProfileTransfer(t *testing.T) {
	key := nonce()
	a := testApp(t)
	c := mockCamera()
	if err := c.setSource(Channel{}); err != nil {
		t.Fatal(err)
	}
	a.cfg.Channels = []Channel{c}
	b, err := wrapSeed(key, a.cfg)
	if err != nil || bytes.Contains(b, []byte(c.CameraPassword)) || bytes.Contains(b, []byte(c.CameraIP)) {
		t.Fatal("invalid envelope")
	}
	d := testApp(t)
	if d.receiveSeed(nonce(), b) == nil {
		t.Fatal("unexpected key")
	}
	if err = d.receiveSeed(key, b); err != nil {
		t.Fatal(err)
	}
	if err = d.receiveSeed(key, b); !os.IsExist(err) {
		t.Fatal("existing profile replaced")
	}
	saved, err := loadConfig(d.cfgFile)
	if err != nil || saved.Channels[0] != c {
		t.Fatal("import lost data")
	}
}

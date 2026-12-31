package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func transferFixture(t *testing.T) (*Desktop, func(string, string, string, int) *httptest.ResponseRecorder) {
	t.Helper()
	cfg := Config{Folder: t.TempDir(), PINMode: pinNone}
	s := newShare(cfg, "PC", func() {}, func(string) {})
	s.log = openTransferLog(t.TempDir(), nil)
	s.sessions["one"] = newSession(Device{"one", "iPhone"})
	s.sessions["two"] = newSession(Device{"two", "iPhone 2"})
	d := &Desktop{cfg: cfg, active: s, log: s.log}
	t.Cleanup(d.Stop)
	h := s.handler(assets, "test")
	return d, func(device, path, body string, offset int) *httptest.ResponseRecorder {
		method := "POST"
		if strings.HasPrefix(path, "file?") {
			method = "GET"
		}
		r := httptest.NewRequest(method, "http://test/api/"+path, strings.NewReader(body))
		r.AddCookie(&http.Cookie{Name: "airtoss", Value: device})
		r.Header.Set("X-AirToss", "1")
		if offset >= 0 {
			r.Header.Set("X-AirToss-Transfer", "job")
			r.Header.Set("X-AirToss-Size", "8")
			r.Header.Set("X-AirToss-Offset", fmt.Sprint(offset))
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
}
func TestShortageAndCancelCheckpoint(t *testing.T) {
	d, call := transferFixture(t)
	const batch = `{"bytes":9007199254740991,"ids":["job","job"]}`
	call("one", "upload?name=video.bin&phase=part", "abcd", 0)
	info := d.Activity()
	if len(info.Tasks) != 1 || info.Tasks[0].Bytes != 4 || info.Tasks[0].Total != 8 || !info.Awake {
		t.Fatal(info)
	}
	res := call("one", "space", batch, -1)
	var data map[string]int64
	if json.Unmarshal(res.Body.Bytes(), &data) != nil || data["need"] != 9007199254740987 || len(data) != 2 || d.Activity().Space == nil {
		t.Fatal(res.Body.String())
	}
	if call("one", "space", `{"bytes":1}`, -1).Code != 204 || d.Activity().Space != nil {
		t.Fatal("space warning persisted")
	}
	call("two", "cancel?id=job", "", -1)
	if len(d.Activity().Tasks) != 1 {
		t.Fatal("cancelled another visitor's transfer")
	}
	call("one", "cancel?id=job", "", -1)
	contents, err := os.ReadDir(filepath.Join(d.cfg.Folder, "iPhone"))
	if err != nil || len(contents) != 0 || len(d.Activity().Tasks) != 0 || d.Activity().Awake {
		t.Fatal(contents, err, d.Activity())
	}
	if log := d.History().Items; len(log) != 1 || log[0].Result != "已取消" {
		t.Fatal(log)
	}
	if call("one", "upload?name=video.bin&phase=probe", "", 0).Header().Get("X-AirToss-Offset") != "0" {
		t.Fatal("cancelled progress resurfaced")
	}
}
func waitTransferState(t *testing.T, condition func() bool) {
	t.Helper()
	until := time.Now().Add(3 * time.Second)
	for !condition() {
		if time.Now().After(until) {
			t.Fatal("transfer state did not settle")
		}
		time.Sleep(5 * time.Millisecond)
	}
}
func TestDrainingProtectsOnlyStartedFiles(t *testing.T) {
	d, call := transferFixture(t)
	const part = "upload?name=video.bin&phase=part"
	call("one", part, "abcd", 0)
	call("two", part, "ABCD", 0)
	d.mu.Lock()
	d.armExpiry(10 * time.Millisecond)
	d.mu.Unlock()
	waitTransferState(t, func() bool { return d.State().Draining })
	for _, path := range []string{"login", "folder?sub=deny", "archive", "file?name=deny", "upload?name=deny"} {
		if code := call("one", path, "", -1).Code; code != 423 {
			t.Fatal(path, code)
		}
	}
	if res := call("one", part, "efgh", 4); res.Code != 200 {
		t.Fatal(res.Body.String())
	}
	if live := d.Activity(); len(live.Tasks) != 1 || !live.Awake || live.Tasks[0].Peer != "iPhone 2" {
		t.Fatal(live)
	}
	if err := d.ExtendSharing(d.State().Expires); err != nil || d.State().Draining {
		t.Fatal(err)
	}
	if res := call("one", "upload?name=next.txt", "123", -1); res.Code != 200 {
		t.Fatal(res.Body.String())
	}
	d.mu.Lock()
	d.cancelExpiry()
	d.armExpiry(10 * time.Millisecond)
	d.mu.Unlock()
	waitTransferState(t, func() bool { return d.State().Draining })
	if res := call("two", part, "EFGH", 4); res.Code != 200 {
		t.Fatal(res.Body.String())
	}
	waitTransferState(t, func() bool { return !d.State().Running })
	if b, err := os.ReadFile(filepath.Join(d.cfg.Folder, "iPhone 2", "video.bin")); err != nil || string(b) != "ABCDEFGH" {
		t.Fatal(string(b), err)
	}
	sleepGuard.Lock()
	defer sleepGuard.Unlock()
	if sleepGuard.count != 0 || sleepGuard.enabled {
		t.Fatal("sleep request leaked", sleepGuard.count)
	}
}
func TestLiveDownloadExpiry(t *testing.T) {
	d, _ := transferFixture(t)
	w := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "/api/archive", nil)
	d.active.download(w, r, "iPhone", "files.zip", func(out http.ResponseWriter) {
		out.Header().Set("Content-Length", "8")
		_, _ = out.Write([]byte("abcd"))
		d.mu.Lock()
		d.armExpiry(15 * time.Millisecond)
		d.mu.Unlock()
		waitTransferState(t, func() bool { return d.State().Draining })
		if state := d.Activity(); len(state.Tasks) != 1 || state.Tasks[0].Bytes != 4 || state.Tasks[0].Total != 8 {
			t.Fatal(state)
		}
		_, _ = out.Write([]byte("efgh"))
	})
	waitTransferState(t, func() bool { return !d.State().Running })
	if w.Body.String() != "abcdefgh" || d.History().Items[0].Result != "已完成" {
		t.Fatal(w.Body.String(), d.History())
	}
}

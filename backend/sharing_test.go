package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestUploadOnlySwitch(t *testing.T) {
	cfg := Config{Folder: t.TempDir(), PINMode: pinRandom, Temporary: true, Minutes: 30}
	s := newShare(cfg, "PC", func() {}, func(string) {})
	s.sessions["one"] = newSession(Device{"one", "phone"})
	s.log = openTransferLog(t.TempDir(), nil)
	d := Desktop{cfg: cfg, cfgFile: filepath.Join(t.TempDir(), "settings.json"), active: s}
	d.resetExpiry()
	defer d.Stop()
	before := d.State()
	handler := s.handler(assets, "test")
	call := func(method, path, body string, status int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, "http://test/api/"+path, strings.NewReader(body))
		r.AddCookie(&http.Cookie{Name: "airtoss", Value: "one"})
		r.Header.Set("X-AirToss", "1")
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != status {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
		}
		return w
	}
	call("POST", "upload?name=private.txt", "abc", 200)
	var ticket string
	if err := json.Unmarshal(call("POST", "archive", `{"dir":"phone","names":["private.txt"]}`, 200).Body.Bytes(), &ticket); err != nil {
		t.Fatal(err)
	}
	old := s.reads
	if err := d.SetAccess("upload"); err != nil {
		t.Fatal(err)
	}
	saved := Desktop{cfgFile: d.cfgFile}
	saved.loadConfig()
	if !saved.cfg.UploadOnly || saved.cfg.ReadOnly || old.Err() == nil || !strings.Contains(call("GET", "state", "", 200).Body.String(), `"uploadOnly":true`) {
		t.Fatal("permission was not saved or synced")
	}
	for _, p := range []string{"files", "file?name=private.txt", "file?name=private.txt&preview=1", "file?name=private.txt&thumb=1", "archive?id=" + ticket} {
		call("GET", p, "", 403)
	}
	call("HEAD", "file?name=private.txt", "", 403)
	call("POST", "archive", `{"dir":"phone","names":["private.txt"]}`, 403)
	r := call("POST", "upload?name=guest.txt", "abc", 200)
	if strings.TrimSpace(r.Body.String()) != `"guest.txt"` || r.Header().Get("X-AirToss-Dir") != "" || r.Header().Get("X-AirToss-Duplicate") != "" || s.log.items[0].Result != "已跳过重复" {
		t.Fatal("duplicate exposed to guest or not recorded by host")
	}
	call("POST", "upload?name=private.txt", "xyz", 200)
	call("POST", "message", `{"text":"hello"}`, 204)
	files, err := d.Files("phone")
	if err != nil || len(files) != 2 {
		t.Fatal(files, err)
	}
	if err := d.SetAccess("read"); err != nil {
		t.Fatal(err)
	}
	call("GET", "archive?id="+ticket, "", 404)
	call("POST", "upload?name=new.txt", "test", 403)
	call("GET", "files", "", 200)
	if err := d.SetAccess("write"); err != nil {
		t.Fatal(err)
	}
	r = call("POST", "upload?name=another.txt", "abc", 200)
	if r.Header().Get("X-AirToss-Duplicate") != "1" {
		t.Fatal("missing duplicate feedback")
	}
	if after := d.State(); after.Code != before.Code || after.Expires != before.Expires || after.ReadOnly || after.UploadOnly || len(after.Messages) != 1 {
		t.Fatal("sharing state changed")
	}
}

func TestDuplicatePublication(t *testing.T) {
	dir := t.TempDir()
	content := strings.Repeat("a", 300000)
	var published atomic.Int32
	for i := range 6 {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			t.Parallel()
			f, err := save(t.Context(), dir, "", fmt.Sprintf("%d.txt", i), strings.NewReader(content), int64(len(content)), fileTimes{}, saveOptions{})
			if err != nil {
				t.Fatal(err)
			}
			if !f.Duplicate {
				published.Add(1)
			}
		})
	}
	t.Cleanup(func() {
		entries, err := os.ReadDir(dir)
		if err != nil || len(entries) != 1 || published.Load() != 1 {
			t.Errorf("published=%d, entries=%v: %v", published.Load(), entries, err)
		}
	})
}

func TestDuplicateContentAndScope(t *testing.T) {
	base := t.TempDir()
	if err := os.Mkdir(filepath.Join(base, "sub"), 0700); err != nil {
		t.Fatal(err)
	}
	put := func(dir, name, data string) savedFile {
		t.Helper()
		saved, err := save(t.Context(), base, dir, name, strings.NewReader(data), int64(len(data)), fileTimes{}, saveOptions{})
		if err != nil {
			t.Fatal(err)
		}
		return saved
	}
	common := strings.Repeat("a", 300000)
	first := put("", "file.txt", common+"1")
	original := filepath.Join(base, first.Name)
	st, _ := os.Stat(original)
	duplicate := put("", "copy.txt", common+"1")
	other := put("", "file.txt", common+"2")
	sub := put("sub", "file.txt", common+"1")
	now, err := os.Stat(original)
	if err != nil || !duplicate.Duplicate || duplicate.Name != first.Name || other.Name != "file (1).txt" || other.Duplicate || sub.Duplicate || !now.ModTime().Equal(st.ModTime()) {
		t.Fatal(first, duplicate, other, sub, err)
	}
}

func TestExtendSharing(t *testing.T) {
	cfg := Config{Folder: t.TempDir(), Temporary: true, Minutes: 60}
	d := Desktop{cfg: cfg, active: newShare(cfg, "PC", func() {}, func(string) {})}
	defer d.Stop()
	d.mu.Lock()
	d.armExpiry(time.Minute + 10*time.Millisecond)
	d.mu.Unlock()
	deadline := d.State().Expires
	for end := time.Now().Add(2 * time.Second); ; {
		d.mu.Lock()
		fired := d.reminder == nil
		d.mu.Unlock()
		if fired {
			break
		}
		if time.Now().After(end) {
			t.Fatal("missing one-minute warning")
		}
		time.Sleep(time.Millisecond * 5)
	}
	if err := d.ExtendSharing(deadline); err != nil {
		t.Fatal(err)
	}
	if delta := d.State().Expires - deadline; delta < 1800000 || delta > 1800100 || d.State().Config.Minutes != 60 {
		t.Fatal(delta)
	}
	if d.ExtendSharing(deadline) == nil {
		t.Fatal("stale reminder accepted")
	}
	d.Stop()
	if d.reminder != nil || d.expiry != nil || d.State().Expires != 0 {
		t.Fatal("stale timers after stop")
	}
}

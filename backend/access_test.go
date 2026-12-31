package main

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestReadOnlySwitch(t *testing.T) {
	cfg := Config{Folder: t.TempDir(), PINMode: pinRandom, Temporary: true, Minutes: 30}
	d := Desktop{cfg: cfg, cfgFile: filepath.Join(t.TempDir(), "settings.json")}
	if err := d.SetReadOnly(true); err != nil {
		t.Fatal(err)
	}
	reopened := &Desktop{cfgFile: d.cfgFile}
	reopened.loadConfig()
	if !reopened.State().ReadOnly {
		t.Fatal("read-only mode did not persist before start")
	}
	s := newShare(reopened.cfg, "PC", func() {}, func(string) {})
	s.sessions["one"] = newSession(Device{"one", "phone"})
	reopened.active = s
	reopened.resetExpiry()
	defer reopened.Stop()
	before := reopened.State()
	if !before.ReadOnly || before.Expires == 0 || before.Code == "" {
		t.Fatal("new share did not inherit its configuration")
	}
	handler := s.handler(assets, "test")
	call := func(method, path, body string, want int) string {
		t.Helper()
		req := httptest.NewRequest(method, "http://test/api/"+path, strings.NewReader(body))
		req.AddCookie(&http.Cookie{Name: "airtoss", Value: "one"})
		req.Header.Set("X-AirToss", "1")
		req.Header.Set("X-AirToss-Transfer", "same-file")
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != want {
			t.Fatalf("%s: expected %d, got %d %s", path, want, rec.Code, rec.Body.String())
		}
		return rec.Body.String()
	}
	upload := "upload?sub=photos&name=a.txt"
	call("POST", "folder?dir=empty", "", 403)
	call("POST", upload, "data", 403)
	if entries, err := os.ReadDir(cfg.Folder); err != nil || len(entries) != 0 {
		t.Fatalf("read-only requests changed the share: %v %v", entries, err)
	}
	if err := reopened.SetReadOnly(false); err != nil {
		t.Fatal(err)
	}
	call("POST", "folder?dir=empty", "", 204)
	call("POST", upload, "data", 200)
	if err := reopened.SetReadOnly(true); err != nil {
		t.Fatal(err)
	}
	call("POST", "upload?name=blocked.txt", "blocked", 403)
	call("POST", "folder?dir=blocked", "", 403)
	if got := call("GET", "file?dir=phone/photos&name=a.txt", "", 200); got != "data" {
		t.Fatal("download was affected by the mode change")
	}
	call("POST", "archive", `{"dir":"phone","folder":"photos"}`, 200)
	call("POST", "message", `{"text":"hello"}`, 204)
	if !strings.Contains(call("GET", "state", "", 200), `"readOnly":true`) {
		t.Fatal("existing guest did not see read-only state")
	}
	if after := reopened.State(); after.Code != before.Code || after.Expires != before.Expires || len(after.Messages) != 1 {
		t.Fatal("changing permissions reset PIN, expiry or chat")
	}
	reopened.cfgFile = filepath.Join(cfg.Folder, "phone", "photos", "a.txt", "settings.json")
	if reopened.SetReadOnly(false) == nil || !reopened.State().ReadOnly {
		t.Fatal("failed config write changed active permissions")
	}
	call("POST", "folder?dir=blocked", "", 403)
}

func TestReadOnlyInterruptsUpload(t *testing.T) {
	cfg := Config{Folder: t.TempDir(), PINMode: pinNone}
	s := newShare(cfg, "PC", func() {}, func(string) {})
	s.sessions["phone"] = newSession(Device{"phone", "phone"})
	d := Desktop{cfg: cfg, active: s, cfgFile: filepath.Join(t.TempDir(), "settings.json")}
	defer d.Stop()
	server := httptest.NewUnstartedServer(nil)
	server.Config.Handler = s.handler(assets, server.Listener.Addr().String())
	server.Start()
	defer server.Close()
	reader, writer := io.Pipe()
	defer writer.Close()
	req, _ := http.NewRequest("POST", server.URL+"/api/upload?name=large.bin", reader)
	req.Header.Set("X-AirToss", "1")
	req.AddCookie(&http.Cookie{Name: "airtoss", Value: "phone"})
	client := server.Client()
	client.Timeout = 5 * time.Second
	done := make(chan error, 1)
	go func() {
		res, err := client.Do(req)
		if err == nil {
			res.Body.Close()
			if res.StatusCode != http.StatusForbidden {
				t.Errorf("interrupted upload returned %s", res.Status)
			}
		}
		done <- err
	}()
	if _, err := writer.Write(bytes.Repeat([]byte{'a'}, 65536)); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for {
		files, _ := filepath.Glob(filepath.Join(cfg.Folder, "phone", "*.part"))
		if len(files) == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("upload did not start")
		}
		time.Sleep(10 * time.Millisecond)
	}
	for _, readOnly := range []bool{true, false} {
		if err := d.SetReadOnly(readOnly); err != nil {
			t.Fatal(err)
		}
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("the server was still waiting for the rest of the upload")
	}
	if files, err := os.ReadDir(filepath.Join(cfg.Folder, "phone")); err != nil || len(files) != 0 {
		t.Fatalf("interrupted upload left files: %v %v", files, err)
	}
}

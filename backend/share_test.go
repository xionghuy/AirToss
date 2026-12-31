package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestParallelUploads(t *testing.T) {
	base := t.TempDir()
	if err := os.Mkdir(filepath.Join(base, "相册"), 0700); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			value := fmt.Sprint(i)
			name, err := save(t.Context(), base, "相册", "假期.jpg", strings.NewReader(value), 1, fileTimes{}, saveOptions{})
			if err != nil {
				t.Error(err)
				return
			}
			b, err := os.ReadFile(filepath.Join(base, "相册", name.Name))
			if err != nil || string(b) != value {
				t.Errorf("wrong content: %s %v", b, err)
			}
		}()
	}
	wg.Wait()
	_, err := save(t.Context(), base, "相册", "中断.jpg", strings.NewReader("short"), 100, fileTimes{}, saveOptions{})
	if err == nil {
		t.Error("incomplete file was accepted")
	}
	files, err := os.ReadDir(filepath.Join(base, "相册"))
	if err != nil || len(files) != 6 {
		t.Fatalf("files = %v, %v", files, err)
	}
}

func TestAirTossUpgrade(t *testing.T) {
	home, appdata := t.TempDir(), t.TempDir()
	oldFolder := filepath.Join(home, "Documents", "LanFly")
	if err := os.MkdirAll(oldFolder, 0700); err != nil {
		t.Fatal(err)
	}
	legacy := &Desktop{cfgFile: filepath.Join(appdata, "LanFly", "settings.json")}
	want := Config{Folder: t.TempDir(), PINMode: pinFixed, Dark: true}
	if err := legacy.saveConfig(want); err != nil {
		t.Fatal(err)
	}
	open := func() *Desktop {
		d := &Desktop{cfg: Config{Folder: filepath.Join(home, "Documents", appName), PINMode: pinNone},
			cfgFile: filepath.Join(appdata, appName, "settings.json")}
		d.loadUserSettings(home, appdata)
		return d
	}
	d := open()
	if d.cfg != want {
		t.Fatalf("did not retain previous settings: %+v", d.cfg)
	}
	if err := d.SetDark(false); err != nil {
		t.Fatal(err)
	}
	if open().cfg.Dark {
		t.Fatal("old preferences replaced newer AirToss settings")
	}
	legacy.loadConfig()
	if legacy.cfg != want {
		t.Fatal("changed LanFly settings")
	}
	appdata = t.TempDir()
	if open().cfg.Folder != oldFolder {
		t.Fatal("lost default folder when no preferences were saved")
	}
}

func TestPINModes(t *testing.T) {
	d := Desktop{cfgFile: filepath.Join(t.TempDir(), "settings.json")}
	folder := t.TempDir()
	for _, mode := range []string{pinFixed, pinNone, pinRandom, pinFixed} {
		cfg := Config{Folder: folder, PINMode: mode}
		if err := d.Configure(cfg); err != nil {
			t.Fatal(err)
		}
		reopened := Desktop{cfgFile: d.cfgFile}
		reopened.loadConfig()
		if reopened.cfg != cfg {
			t.Fatalf("failed to restore %s", mode)
		}
		s := newShare(reopened.cfg, "电脑", func() {}, func(string) {})
		login := func(pin string, want int) {
			t.Helper()
			r := httptest.NewRequest("POST", "/api/login", strings.NewReader(`{"pin":"`+pin+`"}`))
			w := httptest.NewRecorder()
			s.login(w, r)
			if w.Code != want {
				t.Fatalf("%s login: got %d, want %d", mode, w.Code, want)
			}
		}
		switch mode {
		case pinFixed:
			login("", 401)
			login("0", 401)
			login("1234", 401)
			login("0000", 204)
		case pinNone:
			login("", 204)
		case pinRandom:
			login("", 401)
			login(s.pin, 204)
		}
	}
}

func TestLegacyConfig(t *testing.T) {
	folder := t.TempDir()
	d := Desktop{cfgFile: filepath.Join(t.TempDir(), "settings.json")}
	for enabled, mode := range map[bool]string{true: pinRandom, false: pinNone} {
		b, _ := json.Marshal(map[string]any{"folder": folder, "pin": enabled, "port": 8080, "clipboard": false})
		if err := os.WriteFile(d.cfgFile, b, 0600); err != nil {
			t.Fatal(err)
		}
		d.loadConfig()
		if d.cfg.Folder != folder || d.cfg.PINMode != mode {
			t.Fatalf("legacy config not migrated for pin=%t", enabled)
		}
	}
}

func TestTransferAndMessages(t *testing.T) {
	base := t.TempDir()
	received := make(chan string, 1)
	server := httptest.NewUnstartedServer(nil)
	s := newShare(Config{Folder: base, PINMode: pinRandom}, "书房电脑", func() {}, func(m string) { received <- m })
	addr := server.Listener.Addr().String()
	server.Config.Handler = s.handler(assets, addr)
	server.Start()
	defer server.Close()
	defer s.close()
	client := server.Client()
	client.Jar, _ = cookiejar.New(nil)
	call := func(method, path, body string, want int) []byte {
		t.Helper()
		req, _ := http.NewRequest(method, server.URL+"/api/"+path, strings.NewReader(body))
		req.Header.Set("X-AirToss", "1")
		if strings.HasPrefix(path, "upload?") {
			req.Header.Set("X-AirToss-Modified", "1653472650123")
		}
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		b, err := io.ReadAll(res.Body)
		if err != nil || res.StatusCode != want {
			t.Fatalf("%s: %v %d %s", path, err, res.StatusCode, b)
		}
		return b
	}
	call("GET", "files", "", 401)
	if len(s.pin) != 4 || strings.Trim(s.pin, "0123456789") != "" {
		t.Fatal("expected a four-digit PIN")
	}
	call("POST", "login", `{"pin":"`+s.pin+`"}`, 204)
	u, _ := url.Parse(server.URL)
	req := http.Header{}
	req.Add("Cookie", client.Jar.Cookies(u)[0].String())
	conn, _, err := websocket.DefaultDialer.Dial("ws://"+addr+"/api/live", req)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.SetReadDeadline(time.Now().Add(4 * time.Second))
	expectEvent := func(want string) {
		t.Helper()
		_, event, err := conn.ReadMessage()
		if err != nil || string(event) != want {
			t.Fatalf("expected %q event, got %q: %v", want, event, err)
		}
	}
	expectEvent("state")
	q := "?name=" + url.QueryEscape("照片 & 01.jpg")
	data := strings.Repeat("一二三", 100000)
	call("POST", "upload"+q, data, 200)
	expectEvent("files")
	if !bytes.Equal(call("GET", "file"+q+"&dir=浏览器", "", 200), []byte(data)) {
		t.Fatal("download differs")
	}
	var items []Entry
	if json.Unmarshal(call("GET", "files?dir=浏览器", "", 200), &items) != nil || len(items) != 1 || !items[0].Image {
		t.Fatal(items)
	}
	if items[0].Time != 1653472650123 {
		t.Fatalf("lost browser modification time: %d", items[0].Time)
	}
	d := Desktop{active: s, cfg: Config{Folder: base, PINMode: pinRandom}, cfgFile: filepath.Join(t.TempDir(), "settings.json")}
	if err := d.SetDark(true); err != nil {
		t.Fatal(err)
	}
	expectEvent("state")
	if !bytes.Contains(call("GET", "state", "", 200), []byte(`"dark":true`)) {
		t.Fatal("connected client did not receive dark theme")
	}
	reopened := Desktop{cfgFile: d.cfgFile}
	reopened.loadConfig()
	if !reopened.cfg.Dark || reopened.cfg.PINMode != pinRandom {
		t.Fatal("theme or PIN mode not persisted")
	}
	res, err := http.Get(server.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	index, err := io.ReadAll(res.Body)
	res.Body.Close()
	if err != nil || !bytes.Contains(index, []byte(`data-theme="dark"`)) || !bytes.Contains(index, []byte(`content="#000000"`)) {
		t.Fatal("new visitor did not receive dark theme before PIN login")
	}
	call("POST", "message", `{"text":"第一行\n第二行","id":"send-1"}`, 204)
	if <-received != "第一行\n第二行" {
		t.Fatal("newline lost")
	}
	expectEvent("state")
	call("POST", "message", `{"text":"第一行\n第二行","id":"send-1"}`, 204)
	if len(received) != 0 || len(s.snapshot("host").Messages) != 1 {
		t.Fatal("retry duplicated a message or clipboard write")
	}
	devices := s.snapshot("host").Devices
	if len(devices) != 1 {
		t.Fatal(devices)
	}
	if err := s.send(Device{"host", "电脑"}, devices[0].ID, "已收到", "reply"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(call("GET", "state", "", 200)), "已收到") {
		t.Fatal("reply missing")
	}
	if len(s.snapshot("another").Messages) != 0 {
		t.Fatal("private message routed to wrong device")
	}
}

func TestLocalImportKeepsOriginal(t *testing.T) {
	base := t.TempDir()
	src := filepath.Join(t.TempDir(), "空文件.txt")
	if err := os.WriteFile(src, nil, 0600); err != nil {
		t.Fatal(err)
	}
	original := time.Unix(1653472650, 0)
	if err := os.Chtimes(src, original, original); err != nil {
		t.Fatal(err)
	}
	d := Desktop{ctx: context.Background(), cfg: Config{Folder: base}}
	if _, err := d.Import("", src); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{src, filepath.Join(base, "空文件.txt")} {
		if st, err := os.Stat(file); err != nil || !st.ModTime().Equal(original) {
			t.Fatalf("missing file or changed modification time: %s (%v)", file, err)
		}
	}
}

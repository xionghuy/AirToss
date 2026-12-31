package main

import (
	"crypto/rand"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"golang.org/x/sys/windows/registry"
)

func TestPortableStorage(t *testing.T) {
	home, appdata, dir := t.TempDir(), t.TempDir(), t.TempDir()
	old := filepath.Join(home, "Documents", appName)
	prev := &Desktop{cfgFile: filepath.Join(appdata, appName, "settings.json")}
	if err := prev.saveConfig(Config{Folder: old, PINMode: pinFixed, ReadOnly: true}); err != nil {
		t.Fatal(err)
	}
	open := func(dir string) *Desktop {
		d := &Desktop{cfg: Config{PINMode: pinNone}}
		d.initStorage(home, appdata, dir)
		return d
	}
	d := open(dir)
	if !d.portable || d.folder() != filepath.Join(dir, "共享文件") || !isDirectory(d.folder()) || !d.cfg.ReadOnly || d.cfg.PINMode != pinFixed {
		t.Fatal(d.State())
	}
	if err := d.SetDark(true); err != nil {
		t.Fatal(err)
	}
	other := t.TempDir()
	b, err := os.ReadFile(d.cfgFile)
	if err != nil || strings.Contains(string(b), filepath.Base(dir)+`\\`) {
		t.Fatalf("expected relative folder: %s %v", b, err)
	}
	if err := os.WriteFile(filepath.Join(other, filepath.Base(d.cfgFile)), b, 0600); err != nil {
		t.Fatal(err)
	}
	moved := open(other)
	if !moved.cfg.Dark || moved.folder() != filepath.Join(other, "共享文件") || !isDirectory(moved.folder()) {
		t.Fatal("portable folder did not follow the program")
	}
	prev.loadConfig()
	if prev.cfg.Dark || prev.folder() != old {
		t.Fatal("old settings changed")
	}
	custom := t.TempDir()
	if err := prev.saveConfig(Config{Folder: custom, PINMode: pinRandom}); err != nil {
		t.Fatal(err)
	}
	if open(t.TempDir()).folder() != custom {
		t.Fatal("custom share lost during upgrade")
	}
	if fallback := open(d.cfgFile); fallback.portable || fallback.folder() != custom {
		t.Fatal("cannot fall back when executable directory is unavailable")
	}
}

func TestStartupPreferences(t *testing.T) {
	// Exercise Windows registry serialization outside the real Run key.
	key := `Software\AirTossTest-` + rand.Text()
	t.Cleanup(func() { registry.DeleteKey(registry.CURRENT_USER, key) })
	exe := filepath.Join(t.TempDir(), "测试 目录", "AirToss-1.11.exe")
	for _, want := range []StartupOptions{{Enabled: true}, {true, true, true}, {true, true, false}, {true, false, true}, {}} {
		if err := writeStartup(key, exe, want); err != nil {
			t.Fatal(err)
		}
		path, got, err := readStartup(key)
		if err != nil || got != want || (want.Enabled && path != exe) || (!want.Enabled && path != "") {
			t.Fatalf("expected %+v, got %s %+v %v", want, path, got, err)
		}
	}
}

func TestDisconnectOneDevice(t *testing.T) {
	s := newShare(Config{Folder: t.TempDir(), PINMode: pinNone}, "PC", func() {}, func(string) {})
	server := httptest.NewUnstartedServer(nil)
	addr := server.Listener.Addr().String()
	server.Config.Handler = s.handler(assets, addr)
	server.Start()
	defer server.Close()
	defer s.close()
	login := func() string {
		t.Helper()
		r, _ := http.NewRequest("POST", server.URL+"/api/login", strings.NewReader("{}"))
		r.Header.Set("X-AirToss", "1")
		r.Header.Set("User-Agent", "Mozilla/5.0 (iPhone; CPU iPhone OS)")
		res, err := server.Client().Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		return res.Cookies()[0].String()
	}
	connect := func(cookie string) *websocket.Conn {
		t.Helper()
		c, _, err := websocket.DefaultDialer.Dial("ws://"+addr+"/api/live", http.Header{"Cookie": {cookie}})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Close() })
		c.SetReadDeadline(time.Now().Add(3 * time.Second))
		if _, _, err := c.ReadMessage(); err != nil {
			t.Fatal(err)
		}
		return c
	}
	one, two := login(), login()
	a, b, other := connect(one), connect(one), connect(two)
	d := Desktop{active: s}
	list := d.State().Devices
	if len(list) != 2 || list[0].Name != "iPhone" || list[1].Name != "iPhone 2" || list[0].IP != "127.0.0.1" {
		t.Fatal(list)
	}
	if err := d.Disconnect(list[0].ID); err != nil {
		t.Fatal(err)
	}
	for _, c := range []*websocket.Conn{a, b} {
		if _, _, err := c.ReadMessage(); !websocket.IsCloseError(err, 4001) {
			t.Fatalf("expected explicit disconnect, got %v", err)
		}
	}
	for cookie, status := range map[string]int{one: 410, two: 200} {
		req, _ := http.NewRequest("GET", server.URL+"/api/state", nil)
		req.Header.Set("Cookie", cookie)
		res, err := server.Client().Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != status || strings.Contains(string(body), "127.0.0.1") {
			t.Fatalf("unexpected guest state: %d %s", res.StatusCode, body)
		}
	}
	s.broadcast("files", "all")
	if _, event, err := other.ReadMessage(); err != nil || string(event) != "files" || len(d.State().Devices) != 1 {
		t.Fatal("disconnect affected another device")
	}
}

func TestQuickShareAndHistory(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(t.TempDir(), "只分享这个.txt")
	if err := os.WriteFile(path, []byte("hello"), 0600); err != nil {
		t.Fatal(err)
	}
	d := &Desktop{log: openTransferLog(dir, nil)}
	start := func(ttl time.Duration) string {
		t.Helper()
		f, err := os.Open(path)
		if err != nil {
			t.Fatal(err)
		}
		if err := d.startQuick(f, "127.0.0.1", ttl); err != nil {
			t.Fatal(err)
		}
		return d.State().Quick.URL
	}
	defer d.StopQuickShare()
	link := start(time.Minute)
	client := http.Client{Timeout: 3 * time.Second}
	for _, test := range []struct {
		path, method string
		status       int
	}{
		{"api/files", "GET", 404}, {"", "GET", 404}, {"other.txt", "GET", 404},
		{filepath.Base(link), "POST", 404}, {filepath.Base(link), "HEAD", 200}, {filepath.Base(link), "GET", 200},
	} {
		req, _ := http.NewRequest(test.method, link[:strings.LastIndex(link, "/")+1]+test.path, nil)
		res, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		body, _ := io.ReadAll(res.Body)
		res.Body.Close()
		if res.StatusCode != test.status || (test.method == "GET" && test.status == 200 && string(body) != "hello") {
			t.Fatalf("unexpected response: %s %s", res.Status, body)
		}
	}
	d.StopQuickShare()
	if res, err := client.Get(link); err == nil {
		res.Body.Close()
		t.Fatal("closed link still active")
	}
	if d.State().Running || d.State().Quick != nil {
		t.Fatal("quick sharing enabled directory sharing")
	}
	d.log = openTransferLog(dir, nil)
	items := d.History().Items
	if len(items) != 1 || items[0].Name != filepath.Base(path) || items[0].Bytes != 5 || items[0].Result != "已发送" {
		t.Fatal(items)
	}
	if err := d.ClearHistory(); err != nil || len(openTransferLog(dir, nil).items) != 0 {
		t.Fatalf("clear: %v", err)
	}
	start(50 * time.Millisecond)
	deadline := time.Now().Add(time.Second)
	for d.State().Quick != nil && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if d.State().Quick != nil {
		t.Fatal("link did not expire")
	}
}

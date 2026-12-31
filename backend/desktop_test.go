package main

import (
	"context"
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

func TestSharingPreferencesOnLaunch(t *testing.T) {
	home, appdata, dir := t.TempDir(), t.TempDir(), t.TempDir()
	open := func() *Desktop {
		d := &Desktop{}
		d.initStorage(home, appdata, dir)
		return d
	}
	d := open()
	if cfg := d.State().Config; cfg.Temporary || cfg.ReadOnly || cfg.PINMode != pinRandom {
		t.Fatalf("unexpected first launch defaults: %+v", cfg)
	}
	if err := d.SetTemporary(true, 30); err != nil {
		t.Fatal(err)
	}
	if err := d.SetReadOnly(true); err != nil {
		t.Fatal(err)
	}
	if err := d.Configure(Config{Folder: d.folder(), PINMode: pinNone}); err != nil {
		t.Fatal(err)
	}
	if cfg := open().State().Config; !cfg.Temporary || cfg.Minutes != 30 || !cfg.ReadOnly || cfg.PINMode != pinNone {
		t.Fatalf("saved sharing preferences were not restored: %+v", cfg)
	}
}

func TestPortableStorage(t *testing.T) {
	home, appdata, dir := t.TempDir(), t.TempDir(), t.TempDir()
	old := filepath.Join(home, "Documents", appName)
	prev := &Desktop{cfgFile: filepath.Join(appdata, appName, "settings.json")}
	oldConfig := Config{Folder: old, PINMode: pinNone, Temporary: true, Minutes: 30, ReadOnly: true, Dark: true}
	if err := prev.saveConfig(oldConfig); err != nil {
		t.Fatal(err)
	}
	open := func(dir string) *Desktop {
		d := &Desktop{}
		d.initStorage(home, appdata, dir)
		return d
	}
	d := open(dir)
	if !d.portable || d.folder() != filepath.Join(dir, "共享文件") || !isDirectory(d.folder()) || !d.cfg.Dark {
		t.Fatal(d.State())
	}
	if d.cfg.Temporary || d.cfg.ReadOnly || d.cfg.PINMode != pinRandom {
		t.Fatalf("old per-user sharing options leaked into a new portable setup: %+v", d.cfg)
	}
	if err := d.SetTemporary(true, 60); err != nil {
		t.Fatal(err)
	}
	if err := d.Configure(Config{Folder: d.folder(), PINMode: pinFixed}); err != nil {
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
	if !moved.cfg.Temporary || moved.cfg.Minutes != 60 || moved.cfg.PINMode != pinFixed {
		t.Fatalf("lost local sharing preferences: %+v", moved.cfg)
	}
	prev.loadConfig()
	if prev.cfg != oldConfig {
		t.Fatal("old settings changed")
	}
	custom := t.TempDir()
	oldConfig.Folder = custom
	if err := prev.saveConfig(oldConfig); err != nil {
		t.Fatal(err)
	}
	if open(t.TempDir()).folder() != custom {
		t.Fatal("custom share lost during upgrade")
	}
	if fallback := open(d.cfgFile); fallback.portable || fallback.cfg != oldConfig {
		t.Fatal("cannot fall back when executable directory is unavailable")
	}
}

func TestRemoveLegacyLoginEntry(t *testing.T) {
	// Use a private test key, never the user's actual login entries.
	key := `Software\AirTossTest-` + rand.Text()
	k, _, err := registry.CreateKey(registry.CURRENT_USER, key, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { registry.DeleteKey(registry.CURRENT_USER, key) })
	defer k.Close()
	dir := filepath.Join(t.TempDir(), "测试 目录")
	legacy := `"` + filepath.Join(dir, "AirToss-1.12.exe") + `"`
	for command, remove := range map[string]bool{
		legacy + " --startup --share":                                       true,
		`"` + filepath.Join(dir, "AirToss-1.11.exe") + `" --startup --tray`: true,
		legacy:                        false,
		legacy + " --startup --other": false,
		`"` + filepath.Join(t.TempDir(), "AirToss-1.12.exe") + `" --startup`: false,
	} {
		if err := k.SetStringValue(appName, command); err != nil {
			t.Fatal(err)
		}
		removeLegacyLoginEntry(key, dir)
		got, _, err := k.GetStringValue(appName)
		if (remove && err != registry.ErrNotExist) || (!remove && (err != nil || got != command)) {
			t.Fatalf("unexpected login command after upgrading %q: %q (%v)", command, got, err)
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

func TestDownloadHistoryOutcomes(t *testing.T) {
	log := openTransferLog(t.TempDir(), nil)
	for _, tc := range []struct {
		name   string
		status int
		length string
		cancel bool
		result string
		bytes  int64
		total  int64
	}{
		{"cancelled stream", 200, "", true, "发送中断", 3, 0},
		{"short body", 200, "243", false, "发送中断", 3, 243},
		{"exact length", 200, "3", false, "已完成", 3, 3},
		{"late cancellation", 200, "3", true, "已完成", 3, 3},
		{"exceeds length", 200, "2", false, "已完成", 3, 2},
		{"range", 206, "3", false, "分段发送", 3, 0},
		{"missing file", 404, "3", false, "失败", 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			req := httptest.NewRequestWithContext(ctx, "GET", "/api/file?name=a.txt", nil)
			log.download(httptest.NewRecorder(), req, "下载", "iPhone", "a.txt", func(w http.ResponseWriter) {
				if tc.length != "" {
					w.Header().Set("Content-Length", tc.length)
				}
				w.WriteHeader(tc.status)
				_, _ = w.Write([]byte("abc"))
				if tc.cancel {
					cancel()
				}
			})
			if got := log.items[0]; got.Result != tc.result || got.Bytes != tc.bytes || got.Total != tc.total {
				t.Fatalf("unexpected download record: %+v", got)
			}
		})
	}
}

func TestPreviousDownloadHistory(t *testing.T) {
	dir := t.TempDir()
	log := openTransferLog(dir, nil)
	log.add(Transfer{Kind: "下载", Name: "old.zip", Bytes: 1024, Result: "已发送"})
	log.add(Transfer{Kind: "下载", Name: "app.apk", Bytes: 1000, Total: 1000, Result: "已发送"})
	log.add(Transfer{Kind: "下载", Name: "partial.apk", Bytes: 999, Total: 1000, Result: "发送中断"})
	items := openTransferLog(dir, nil).items
	if len(items) != 3 || items[0].Result != "发送中断" || items[1].Result != "已完成" || items[2].Result != "已发送" {
		t.Fatalf("unexpected legacy download records: %+v", items)
	}
}

func TestTransferHistory(t *testing.T) {
	dir := t.TempDir()
	base := t.TempDir()
	path := filepath.Join(base, "共享文件.txt")
	if err := os.WriteFile(path, []byte("hello"), 0600); err != nil {
		t.Fatal(err)
	}
	s := newShare(Config{Folder: base, PINMode: pinNone}, "PC", func() {}, func(string) {})
	s.log = openTransferLog(dir, nil)
	s.sessions["one"] = newSession(Device{"one", "iPhone"})
	req := httptest.NewRequest("GET", "http://test/api/file?name="+filepath.Base(path), nil)
	req.AddCookie(&http.Cookie{Name: "airtoss", Value: "one"})
	res := httptest.NewRecorder()
	handler := s.handler(assets, "test")
	handler.ServeHTTP(res, req)
	req.Header.Set("Range", "bytes=1-2")
	partial := httptest.NewRecorder()
	handler.ServeHTTP(partial, req)
	s.close()
	if partial.Code != http.StatusPartialContent || partial.Body.String() != "el" {
		t.Fatalf("unexpected range: %d %s", partial.Code, partial.Body.String())
	}
	if res.Code != http.StatusOK || res.Body.String() != "hello" {
		t.Fatalf("unexpected download: %d %s", res.Code, res.Body.String())
	}
	d := &Desktop{log: openTransferLog(dir, nil)}
	items := d.History().Items
	if len(items) != 2 || items[0].Result != "发送中断" || items[0].Bytes != 2 || items[0].Total != 5 ||
		items[1].Name != filepath.Base(path) || items[1].Bytes != 5 || items[1].Total != 5 ||
		items[1].Kind != "下载" || items[1].Peer != "iPhone" || items[1].Result != "已完成" {
		t.Fatal(items)
	}
	if err := d.ClearHistory(); err != nil || len(openTransferLog(dir, nil).items) != 0 {
		t.Fatalf("clear: %v", err)
	}
}

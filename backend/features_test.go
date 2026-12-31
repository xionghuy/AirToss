package main

import (
	"archive/zip"
	"bytes"
	"encoding/json"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestFolderUploadRetryAndArchive(t *testing.T) {
	base := t.TempDir()
	s := newShare(Config{Folder: base, PINMode: pinNone}, "PC", func() {}, func(string) {})
	s.sessions["one"] = newSession(Device{"one", "phone"})
	s.sessions["two"] = newSession(Device{"two", "PC"})
	s.log = openTransferLog(t.TempDir(), nil)
	var receipts []string
	s.uploaded = func(name string) { receipts = append(receipts, name) }
	handler := s.handler(assets, "test")
	call := func(owner, method, path, id, body string, want int) []byte {
		t.Helper()
		req := httptest.NewRequest(method, "http://test/api/"+path, strings.NewReader(body))
		req.AddCookie(&http.Cookie{Name: "airtoss", Value: owner})
		req.Header.Set("X-AirToss", "1")
		req.Header.Set("X-AirToss-Transfer", id)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != want {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body.String())
		}
		if method == "GET" && strings.HasPrefix(path, "archive?") && want == 200 {
			if w.Result().ContentLength != int64(w.Body.Len()) || s.log.items[0].Total != int64(w.Body.Len()) {
				t.Fatalf("ZIP size mismatch: header=%d, history=%d, actual=%d", w.Result().ContentLength, s.log.items[0].Total, w.Body.Len())
			}
		}
		return w.Body.Bytes()
	}
	call("one", "POST", "folder?dir=photos/empty", "", "", 204)
	if !isDirectory(filepath.Join(base, "phone", "photos", "empty")) {
		t.Fatal("empty folder missing")
	}
	for range 2 {
		call("one", "POST", "upload?sub=photos/day1&name=春.txt", "abc", "first", 200)
	}
	call("one", "POST", "upload?sub=photos/day1&name=B.txt", "def", "second", 200)
	files, err := listing(base, "phone/photos/day1")
	if err != nil || len(files) != 2 || len(receipts) != 2 {
		t.Fatalf("unexpected files or duplicate receipt: %v %v %v", files, receipts, err)
	}
	call("one", "GET", "file?dir=phone/photos/day1&name=B.txt&preview=1", "", "", 200)
	call("one", "HEAD", "file?dir=phone/photos/day1&name=B.txt", "", "", 200)
	if len(s.log.items) != 2 || s.log.items[1].Name != "春.txt" || s.log.items[1].Peer != "phone" {
		t.Fatalf("retry, preview or HEAD changed transfer history: %+v", s.log.items)
	}
	call("one", "POST", "folder?dir=photos/../other", "", "", 400)
	call("one", "POST", "archive", "", `{"dir":"phone","names":["photos"]}`, 400)
	call("one", "POST", "archive", "", `{"folder":"../photos"}`, 400)
	call("one", "POST", "archive", "", `{"folder":"photos","names":["one"]}`, 400)
	call("one", "POST", "archive", "", `{"dir":"phone/photos/day1","folder":"B.txt"}`, 400)
	call("one", "POST", "archive", "", `{"dir":"phone/photos/day1","names":["B.txt","B.txt"]}`, 400)
	body := `{"dir":"phone/photos/day1","names":["春.txt","B.txt"]}`
	call("", "POST", "archive", "", body, 401)
	var id string
	if json.Unmarshal(call("one", "POST", "archive", "", body, 200), &id) != nil || id == "" {
		t.Fatal("missing archive ticket")
	}
	url := "archive?id=" + id
	call("two", "GET", url, "", "", 404)
	data := call("one", "GET", url, "", "", 200)
	call("one", "GET", url, "", "", 404)
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil || len(z.File) != 2 {
		t.Fatalf("bad archive: %v", err)
	}
	for name, want := range map[string]string{"春.txt": "first", "B.txt": "second"} {
		f, err := z.Open(name)
		if err != nil {
			t.Fatal(err)
		}
		got, err := io.ReadAll(f)
		f.Close()
		if err != nil || string(got) != want {
			t.Fatalf("wrong ZIP content for %s: %v", name, err)
		}
	}
	if err := os.WriteFile(filepath.Join(base, "phone", "photos", ".hidden"), []byte("skip"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(call("one", "POST", "archive", "", `{"dir":"phone","folder":"photos"}`, 200), &id); err != nil {
		t.Fatal(err)
	}
	url = "archive?id=" + id
	call("two", "GET", url, "", "", 404)
	data = call("one", "GET", url, "", "", 200)
	call("one", "GET", url, "", "", 404)
	z, err = zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if len(s.log.items) != 4 || s.log.items[0].Name != "photos.zip" || s.log.items[1].Name != "AirToss.zip" ||
		s.log.items[0].Bytes != int64(len(data)) || s.log.items[0].Result != "已完成" {
		t.Fatalf("incorrect archive history: %+v", s.log.items)
	}
	if err != nil || len(z.File) != 5 {
		t.Fatalf("folder ZIP should contain only 3 directories and 2 files: %v", err)
	}
	wantFiles := map[string]string{
		"photos/": "", "photos/empty/": "", "photos/day1/": "",
		"photos/day1/春.txt": "first", "photos/day1/B.txt": "second",
	}
	for _, entry := range z.File {
		want, ok := wantFiles[entry.Name]
		if !ok {
			t.Fatalf("unexpected ZIP entry %s", entry.Name)
		}
		delete(wantFiles, entry.Name)
		f, err := entry.Open()
		if err != nil {
			t.Fatal(err)
		}
		content, err := io.ReadAll(f)
		f.Close()
		if err != nil || string(content) != want {
			t.Fatalf("folder ZIP contents of %s: %q, %v", entry.Name, content, err)
		}
	}
}

// Stop partway through the response, before the ZIP directory can be written.
type interruptedArchiveWriter struct {
	*httptest.ResponseRecorder
	limit int
}

func (w interruptedArchiveWriter) Write(p []byte) (int, error) {
	remaining := w.limit - w.Body.Len()
	if len(p) <= remaining {
		return w.ResponseRecorder.Write(p)
	}
	n, _ := w.ResponseRecorder.Write(p[:remaining])
	return n, io.ErrClosedPipe
}

func TestInterruptedArchiveSize(t *testing.T) {
	base := t.TempDir()
	if err := os.WriteFile(filepath.Join(base, "应用.apk"), make([]byte, 64<<10), 0600); err != nil {
		t.Fatal(err)
	}
	s := newShare(Config{Folder: base, PINMode: pinNone}, "PC", func() {}, func(string) {})
	defer s.close()
	s.log = openTransferLog(t.TempDir(), nil)
	a := archiveRequest{Names: []string{"应用.apk"}}
	req := httptest.NewRequest("GET", "/api/archive", nil)
	full := httptest.NewRecorder()
	s.writeArchive(full, req, a, "AirToss.zip")
	w := interruptedArchiveWriter{httptest.NewRecorder(), 10240}
	func() {
		defer func() {
			if got := recover(); got != http.ErrAbortHandler {
				t.Fatalf("expected an aborted response, got %v", got)
			}
		}()
		s.log.download(w, req, "下载", "iPhone", "AirToss.zip", func(out http.ResponseWriter) {
			s.writeArchive(out, req, a, "AirToss.zip")
		})
	}()
	got := s.log.items[0]
	if got.Result != "发送中断" || got.Bytes != int64(w.limit) || got.Total != int64(full.Body.Len()) || got.Total <= 64<<10 {
		t.Fatalf("partial ZIP: %+v, actual archive length %d", got, full.Body.Len())
	}
}

func TestThumbnailAndOriginal(t *testing.T) {
	base := t.TempDir()
	var imageData bytes.Buffer
	if err := png.Encode(&imageData, image.NewRGBA(image.Rect(0, 0, 900, 450))); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(base, "large.png")
	if err := os.WriteFile(path, imageData.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	get := func(query string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		serveFile(base, w, httptest.NewRequest("GET", "/api/file?name=large.png&"+query, nil))
		return w
	}
	cfg, err := jpeg.DecodeConfig(get("thumb=1").Body)
	if err != nil || cfg.Height != 128 || cfg.Width != 128 {
		t.Fatalf("thumbnail: %+v %v", cfg, err)
	}
	if !bytes.Equal(get("preview=1").Body.Bytes(), imageData.Bytes()) {
		t.Fatal("preview is not the original")
	}
	if err := os.WriteFile(path, []byte("invalid image"), 0600); err != nil {
		t.Fatal(err)
	}
	if get("thumb=1").Code != 404 {
		t.Fatal("stale thumbnail returned")
	}
}

func TestMessageRetries(t *testing.T) {
	var copies atomic.Int32
	s := newShare(Config{PINMode: pinNone}, "PC", func() {}, func(string) { copies.Add(1) })
	send := func(from, id string) {
		if err := s.send(Device{from, from}, "host", "same text", id); err != nil {
			t.Error(err)
		}
	}
	var wg sync.WaitGroup
	for range 12 {
		wg.Go(func() { send("phone", "one") })
	}
	wg.Wait()
	send("phone", "two")
	send("tablet", "one")
	if len(s.snapshot("host").Messages) != 3 || copies.Load() != 3 {
		t.Fatal("must deduplicate only the same sender and request")
	}
}

func TestTemporaryShare(t *testing.T) {
	cfg := Config{Folder: t.TempDir(), PINMode: pinNone}
	s := newShare(cfg, "PC", func() {}, func(string) {})
	d := &Desktop{cfg: cfg, cfgFile: filepath.Join(t.TempDir(), "settings.json"), active: s}
	if d.SetTemporary(true, 0) == nil || d.SetTemporary(true, 1441) == nil {
		t.Fatal("invalid duration accepted")
	}
	if err := d.SetTemporary(true, 5); err != nil {
		t.Fatal(err)
	}
	reopened := Desktop{cfgFile: d.cfgFile}
	reopened.loadConfig()
	if !reopened.cfg.Temporary || reopened.cfg.Minutes != 5 || d.State().Expires <= time.Now().UnixMilli() {
		t.Fatal("timer preferences not persisted or timer not scheduled")
	}
	if err := d.SetTemporary(false, 5); err != nil || d.State().Expires != 0 || d.active != s {
		t.Fatal("disabling the timer should keep sharing", err)
	}
	d.mu.Lock()
	d.armExpiry(time.Millisecond)
	d.resetExpiry()
	d.armExpiry(40 * time.Millisecond)
	d.mu.Unlock()
	deadline := time.Now().Add(3 * time.Second)
	for {
		s.mu.Lock()
		closed := s.closed
		s.mu.Unlock()
		if closed {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timer failed to stop sharing")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if d.active != nil || d.State().Expires != 0 || !isDirectory(cfg.Folder) {
		t.Fatal("expired share still active or folder removed")
	}
}

func TestWatchAndPlanFolder(t *testing.T) {
	base := t.TempDir()
	source := filepath.Join(t.TempDir(), "资料")
	folder := filepath.Join(source, "子目录")
	if err := os.MkdirAll(filepath.Join(folder, "空目录"), 0700); err != nil {
		t.Fatal(err)
	}
	events := make(chan bool, 1)
	stop, err := watchChanges(source, func() {
		select {
		case events <- true:
		default:
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	if err := os.WriteFile(filepath.Join(folder, "a.txt"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	select {
	case <-events:
	case <-time.After(3 * time.Second):
		t.Fatal("no recursive directory event")
	}
	d := Desktop{cfg: Config{Folder: base}, ctx: t.Context()}
	jobs := d.PlanImport("接收", []string{source})
	if len(jobs) != 2 {
		t.Fatal(jobs)
	}
	for _, job := range jobs {
		if _, err := d.Import(job.Dir, job.Source); err != nil {
			t.Fatal(err)
		}
	}
	items, err := d.Files("接收/资料/子目录")
	if err != nil || len(items) != 2 || !isDirectory(filepath.Join(base, "接收/资料/子目录/空目录")) {
		t.Fatal("directory structure lost", err)
	}
	if job := d.PlanImport("接收", []string{base}); len(job) != 1 || job[0].Error == "" {
		t.Fatal("recursive import accepted")
	}
}

package main

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestUploadCheckpoints(t *testing.T) {
	base := t.TempDir()
	s := newShare(Config{Folder: base, PINMode: pinNone}, "PC", func() {}, func(string) {})
	defer s.close()
	s.log = openTransferLog(t.TempDir(), nil)
	s.sessions["a"] = newSession(Device{"one", "iPhone"})
	s.sessions["b"] = newSession(Device{"two", "iPhone 2"})
	notices := 0
	s.uploaded = func(string) { notices++ }
	handler := s.handler(assets, "test")
	send := func(owner, id, name, body string, offset, length, code int, wantOffset string) *httptest.ResponseRecorder {
		t.Helper()
		phase := "part"
		if offset < 0 {
			phase = "probe"
		}
		r := httptest.NewRequest("POST", "http://test/api/upload?name="+name+"&phase="+phase, strings.NewReader(body))
		r.ContentLength = int64(length)
		r.AddCookie(&http.Cookie{Name: "airtoss", Value: owner})
		r.Header.Set("X-AirToss", "1")
		r.Header.Set("X-AirToss-Transfer", id)
		r.Header.Set("X-AirToss-Size", "12")
		r.Header.Set("X-AirToss-Modified", "1653472650123")
		r.Header.Set("X-AirToss-Offset", strconv.Itoa(offset))
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != code || w.Header().Get("X-AirToss-Offset") != wantOffset {
			t.Fatalf("%s@%d: HTTP %d offset=%s body=%s", name, offset, w.Code, w.Header().Get("X-AirToss-Offset"), w.Body.String())
		}
		return w
	}
	send("a", "job", "film.bin", "", -1, 0, 204, "0")
	send("a", "job", "film.bin", "abcd", 0, 4, 204, "4")
	send("a", "job", "film.bin", "xx", 4, 4, 400, "") // body interrupted mid-chunk
	send("a", "job", "film.bin", "", -1, 0, 204, "4")
	send("b", "job", "film.bin", "", -1, 0, 204, "0")
	send("a", "job", "other.bin", "efgh", 4, 4, 400, "")
	send("a", "job", "film.bin", "abcd", 0, 4, 204, "4") // stale retry
	send("a", "job", "film.bin", "ijkl", 8, 4, 204, "4") // skipped bytes
	send("a", "job", "film.bin", "nope", 10, 4, 400, "")
	if items, err := listing(base, "iPhone"); err != nil || len(items) != 0 || len(s.log.items) != 0 || notices != 0 {
		t.Fatal("partial transfer became visible", items, err)
	}
	send("a", "job", "film.bin", "efgh", 4, 4, 204, "8")
	send("a", "job", "film.bin", "ijkl", 8, 4, 200, "")
	send("a", "job", "film.bin", "", -1, 0, 200, "") // lost completion acknowledgement
	send("a", "job", "film.bin", "ijkl", 8, 4, 200, "")
	path := filepath.Join(base, "iPhone", "film.bin")
	got, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(got, []byte("abcdefghijkl")) || notices != 1 || len(s.log.items) != 1 || s.log.items[0].Bytes != 12 {
		t.Fatal(string(got), err, notices, s.log.items)
	}
	if st, err := os.Stat(path); err != nil || st.ModTime().UnixMilli() != 1653472650123 {
		t.Fatal("timestamp lost")
	}
	s.setUploadOnly(true)
	send("a", "copy", "again.bin", "abcd", 0, 4, 204, "4")
	for _, out := range []*httptest.ResponseRecorder{send("a", "copy", "again.bin", "efghijkl", 4, 8, 200, ""), send("a", "copy", "again.bin", "", -1, 0, 200, "")} {
		if strings.TrimSpace(out.Body.String()) != `"again.bin"` || out.Header().Get("X-AirToss-Duplicate") != "" || out.Header().Get("X-AirToss-Dir") != "" {
			t.Fatal("duplicate leaked in upload-only mode")
		}
	}
	if len(s.log.items) != 2 || s.log.items[0].Result != "已跳过重复" || notices != 1 {
		t.Fatal(s.log.items)
	}
	send("a", "later", "new.bin", "abcd", 0, 4, 204, "4")
	s.setReadOnly(true)
	send("a", "later", "new.bin", "", -1, 0, 403, "")
	s.setReadOnly(false)
	send("a", "later", "new.bin", "", -1, 0, 204, "0")
	send("a", "later", "new.bin", "abcd", 0, 4, 204, "4")
	s.close()
	if files, err := os.ReadDir(filepath.Dir(path)); err != nil || len(files) != 1 || files[0].Name() != "film.bin" {
		t.Fatal("partial files left behind", files, err)
	}
}

// A client that missed the first acknowledgement must be able to probe the
// committed offset, retry a short second part and finish with just one record.
func TestJSONCheckpointAfterLostReply(t *testing.T) {
	d, _ := transferFixture(t)
	h := d.active.handler(assets, "test")
	const total = 2*chunkSize + 17
	request := func(phase string, offset int, payload string, declared int, code int) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest("POST", "http://test/api/upload?name=movie.mov&phase="+phase, strings.NewReader(payload))
		r.AddCookie(&http.Cookie{Name: "airtoss", Value: "one"})
		r.ContentLength = int64(declared)
		r.Header.Set("X-AirToss", "1")
		r.Header.Set("X-AirToss-Ack", "json")
		r.Header.Set("X-AirToss-Transfer", "movie")
		r.Header.Set("X-AirToss-Size", strconv.Itoa(total))
		r.Header.Set("X-AirToss-Offset", strconv.Itoa(offset))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != code {
			t.Fatalf("%s at %d: HTTP %d, %s", phase, offset, w.Code, w.Body.String())
		}
		return w
	}
	checkpoint := func(w *httptest.ResponseRecorder, want int) {
		t.Helper()
		var ack struct {
			Offset *int `json:"offset"`
		}
		if err := json.Unmarshal(w.Body.Bytes(), &ack); err != nil || ack.Offset == nil || *ack.Offset != want || w.Header().Get("Content-Length") != strconv.Itoa(w.Body.Len()) {
			t.Fatalf("want offset %d, got %q", want, w.Body.String())
		}
	}
	probe := func() *httptest.ResponseRecorder { return request("probe", 0, "", 0, 200) }
	checkpoint(probe(), 0)
	first, second, tail := strings.Repeat("A", chunkSize), strings.Repeat("B", chunkSize), strings.Repeat("C", 17)
	request("part", 0, first, chunkSize, 200) // discard acknowledgement
	checkpoint(probe(), chunkSize)
	request("part", chunkSize, "interrupted", chunkSize, 503)
	checkpoint(probe(), chunkSize)
	checkpoint(request("part", chunkSize, second, chunkSize, 200), 2*chunkSize)
	request("part", 2*chunkSize, tail, len(tail), 200)
	var name string
	if json.Unmarshal(probe().Body.Bytes(), &name) != nil || name != "movie.mov" || len(d.History().Items) != 1 {
		t.Fatal("missing or repeated final acknowledgement")
	}
	b, err := os.ReadFile(filepath.Join(d.cfg.Folder, "iPhone", name))
	if err != nil || string(b) != first+second+tail {
		t.Fatal("incorrect resumed file", err)
	}
}

func TestStreamResumeFromCompleteBlocks(t *testing.T) {
	d, _ := transferFixture(t)
	h := d.active.handler(assets, "test")
	const total = 2*chunkSize + 599
	const id = "iphone-stream"
	call := func(owner, phase string, offset int, body []byte, declared int, code int) string {
		t.Helper()
		r := httptest.NewRequest("POST", "http://test/api/upload?name=clip.mov&phase="+phase, bytes.NewReader(body))
		if phase == "progress" {
			r.Method = "GET"
			r.URL.Path = "/api/upload-progress"
		}
		r.AddCookie(&http.Cookie{Name: "airtoss", Value: owner})
		r.ContentLength = int64(declared)
		r.Header.Set("X-AirToss", "1")
		r.Header.Set("X-AirToss-Ack", "json")
		r.Header.Set("X-AirToss-Size", strconv.Itoa(total))
		r.Header.Set("X-AirToss-Offset", strconv.Itoa(offset))
		r.Header.Set("X-AirToss-Transfer", id)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != code {
			t.Fatalf("%s: got %d want %d: %s", phase, w.Code, code, w.Body.String())
		}
		return strings.TrimSpace(w.Body.String())
	}
	content := make([]byte, total)
	for i := range content {
		content[i] = byte(i % 251)
	}
	call("one", "stream", 0, nil, total-1, 400)
	call("one", "part", 0, nil, total, 400)
	if len(d.Activity().Tasks) != 0 {
		t.Fatal("invalid bodies admitted")
	}
	call("one", "stream", 0, content[:chunkSize+123], total, 503)
	if got := call("one", "probe", 0, nil, 0, 200); got != `{"offset":4194304}` {
		t.Fatal(got)
	}
	if got := call("one", "progress", 0, nil, 0, 200); got != "4194304" {
		t.Fatal(got)
	}
	if got := call("two", "progress", 0, nil, 0, 200); got != "0" {
		t.Fatal("cross-device progress", got)
	}
	if len(d.History().Items) != 0 {
		t.Fatal("interruption logged as completion")
	}
	for offset := chunkSize; offset < total; offset += 1 << 20 {
		piece := content[offset:min(offset+(1<<20), total)]
		call("one", "part", offset, piece, len(piece), 200)
	}
	if got := call("one", "probe", 0, nil, 0, 200); got != `"clip.mov"` {
		t.Fatal(got)
	}
	saved, err := os.ReadFile(filepath.Join(d.cfg.Folder, "iPhone", "clip.mov"))
	if err != nil || !bytes.Equal(saved, content) || len(d.History().Items) != 1 || len(d.Activity().Tasks) != 0 {
		t.Fatal("invalid resumed stream", err)
	}
}

func TestCancelActiveStream(t *testing.T) {
	d, call := transferFixture(t)
	srv := httptest.NewUnstartedServer(nil)
	srv.Config.Handler = d.active.handler(assets, srv.Listener.Addr().String())
	srv.Start()
	defer srv.Close()
	reader, writer := io.Pipe()
	defer writer.Close()
	req, err := http.NewRequest("POST", srv.URL+"/api/upload?name=cancel.mov&phase=stream", reader)
	if err != nil {
		t.Fatal(err)
	}
	req.AddCookie(&http.Cookie{Name: "airtoss", Value: "one"})
	req.ContentLength = 3 * chunkSize
	req.Header.Set("X-AirToss", "1")
	req.Header.Set("X-AirToss-Transfer", "job")
	req.Header.Set("X-AirToss-Size", strconv.FormatInt(req.ContentLength, 10))
	req.Header.Set("X-AirToss-Offset", "0")
	done := make(chan struct{})
	go func() {
		defer close(done)
		res, err := srv.Client().Do(req)
		if err == nil {
			res.Body.Close()
		}
	}()
	if _, err := writer.Write(make([]byte, chunkSize+65536)); err != nil {
		t.Fatal(err)
	}
	waitTransferState(t, func() bool {
		tasks := d.Activity().Tasks
		return len(tasks) == 1 && tasks[0].Bytes > chunkSize
	})
	call("one", "cancel?id=job", "", -1)
	waitTransferState(t, func() bool { return len(d.Activity().Tasks) == 0 })
	writer.Close()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("stream still blocked after cancel")
	}
	files, err := os.ReadDir(filepath.Join(d.cfg.Folder, "iPhone"))
	if err != nil || len(files) != 0 {
		t.Fatal("cancel left files", files, err)
	}
	if items := d.History().Items; len(items) != 1 || items[0].Result != "已取消" {
		t.Fatal(items)
	}
	if got := call("one", "upload?name=cancel.mov&phase=probe", "", 0).Header().Get("X-AirToss-Offset"); got != "0" {
		t.Fatal("cancelled transfer resumed", got)
	}
}

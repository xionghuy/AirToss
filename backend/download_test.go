package main

import (
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"
)

func rangeDownload(t *testing.T, size int64) (*Desktop, func(http.ResponseWriter, string, string, string)) {
	t.Helper()
	d, _ := transferFixture(t)
	f, err := os.Create(filepath.Join(d.cfg.Folder, "IMG_1657.mov"))
	if err != nil {
		t.Fatal(err)
	}
	if err = f.Truncate(size); err != nil {
		t.Fatal(err)
	}
	if err = f.Close(); err != nil {
		t.Fatal(err)
	}
	h := d.active.handler(assets, "test")
	return d, func(w http.ResponseWriter, device, id, span string) {
		url := "http://test/api/file?name=IMG_1657.mov"
		if id != "" {
			url += "&dl=" + id
		}
		r := httptest.NewRequest("GET", url, nil)
		r.AddCookie(&http.Cookie{Name: "airtoss", Value: device})
		if span != "" {
			r.Header.Set("Range", "bytes="+span)
		}
		h.ServeHTTP(w, r)
	}
}

// Model a download manager which opens several unbounded ranges and then
// closes each connection when the next worker has covered the rest.
type rangeSink struct {
	*httptest.ResponseRecorder
	left    int
	started chan<- struct{}
	release <-chan struct{}
}

func (w *rangeSink) Write(p []byte) (int, error) {
	if w.started != nil {
		w.started <- struct{}{}
		w.started = nil
		<-w.release
	}
	n := min(len(p), w.left)
	w.left -= n
	if n < len(p) {
		return n, io.ErrClosedPipe
	}
	return n, nil
}
func TestAndroidParallelDownload(t *testing.T) {
	for _, id := range []string{"click", ""} {
		t.Run("dl="+id, func(t *testing.T) { testParallelDownload(t, id) })
	}
}
func testParallelDownload(t *testing.T, id string) {
	const size = 68851170
	const step = (size + 3) / 4
	d, send := rangeDownload(t, size)
	send(&rangeSink{ResponseRecorder: httptest.NewRecorder(), left: 128 << 10}, "one", id, "")
	if len(d.History().Items) != 0 {
		t.Fatal("failed a preliminary request")
	}
	started, release, finished := make(chan struct{}, 4), make(chan struct{}), make(chan struct{}, 4)
	defer func() {
		if release != nil {
			close(release)
		}
	}()
	for i := range 4 {
		start := i * step
		w := &rangeSink{ResponseRecorder: httptest.NewRecorder(), left: step + 1024*1024, started: started, release: release}
		go func() { send(w, "one", id, strconv.Itoa(start)+"-"); finished <- struct{}{} }()
	}
	for range 4 {
		select {
		case <-started:
		case <-time.After(3 * time.Second):
			t.Fatal("range did not start")
		}
	}
	tasks := d.Activity().Tasks
	if len(tasks) != 1 || tasks[0].Total != size || tasks[0].Bytes != 128<<10 {
		t.Fatal("expected one full-size task", tasks)
	}
	close(release)
	release = nil
	for range 4 {
		<-finished
	}
	items := d.History().Items
	if len(items) != 1 || items[0].Bytes != size || items[0].Total != size || items[0].Result != "已完成" || len(d.Activity().Tasks) != 0 {
		t.Fatal(items, d.Activity())
	}
	if id == "" {
		return
	}
	send(httptest.NewRecorder(), "one", id, "-12")
	if len(d.History().Items) != 1 {
		t.Fatal("late retry created a second result")
	}
}

func TestRangeOverlapAndGap(t *testing.T) {
	d, send := rangeDownload(t, 100)
	for _, span := range []string{"60-", "0-49", "0-49", "-40"} {
		send(httptest.NewRecorder(), "one", "a", span)
	}
	tasks := d.Activity().Tasks
	if len(tasks) != 1 || tasks[0].Bytes != 90 || tasks[0].Total != 100 || len(d.History().Items) != 0 {
		t.Fatal("overlap hid a gap", tasks)
	}
	send(httptest.NewRecorder(), "two", "a", "50-59")
	send(httptest.NewRecorder(), "one", "b", "50-59")
	if len(d.Activity().Tasks) != 3 {
		t.Fatal("mixed clicks or devices")
	}
	send(httptest.NewRecorder(), "one", "a", "50-59")
	items := d.History().Items
	if len(items) != 1 || items[0].Result != "已完成" || items[0].Bytes != 100 {
		t.Fatal(items)
	}
	d.Stop()
	items = d.History().Items
	if len(items) != 3 || items[0].Result != "发送中断" || items[0].Bytes != 10 || items[1].Bytes != 10 {
		t.Fatal(items)
	}
}

func TestDownloadLateResumeAndRepeat(t *testing.T) {
	for _, tc := range []struct{ first, next string }{{"a", "a"}, {"", ""}, {"a", ""}, {"", "a"}} {
		t.Run("first="+tc.first+";next="+tc.next, func(t *testing.T) { testLateResume(t, tc.first, tc.next) })
	}
}
func testLateResume(t *testing.T, first, next string) {
	d, send := rangeDownload(t, 100)
	send(httptest.NewRecorder(), "one", first, "0-49")
	// End the inter-request grace without slowing down the test suite.
	s := d.active
	s.mu.Lock()
	for _, g := range s.downloads {
		s.settleDownload(g)
	}
	s.mu.Unlock()
	items := d.History().Items
	if len(items) != 1 || items[0].Result != "发送中断" || items[0].Bytes != 50 {
		t.Fatal(items)
	}
	send(httptest.NewRecorder(), "one", next, "50-")
	send(httptest.NewRecorder(), "one", "b", "")
	items = d.History().Items
	if len(items) != 2 || items[0].Result != "已完成" || items[1].Result != "已完成" {
		t.Fatal(items)
	}
}

// A browser or an older page may hand the system downloader an untagged URL.
// Replay the observed write counts using four overlapping, open-ended ranges.
func TestAndroidDownloadWithoutClickID(t *testing.T) {
	const size = 91228508
	const step = size / 4
	for _, tc := range []struct{ name, probe, worker string }{
		{"untagged", "", ""}, {"workers lost ID", "click", ""}, {"probe missing ID", "", "click"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			d, send := rangeDownload(t, size)
			send(&rangeSink{ResponseRecorder: httptest.NewRecorder(), left: 98304}, "one", tc.probe, "")
			for i, n := range []int{26542080, 22807127, 25165824, 25165824} {
				start := []int{0, 3 * step, step, 2 * step}[i]
				send(&rangeSink{ResponseRecorder: httptest.NewRecorder(), left: n}, "one", tc.worker, fmt.Sprintf("%d-", start))
				if i < 3 {
					if tasks := d.Activity().Tasks; len(tasks) != 1 || tasks[0].Total != size || len(d.History().Items) != 0 {
						t.Errorf("part %d: %d live, %d history", i, len(tasks), len(d.History().Items))
					}
				}
			}
			if items := d.History().Items; len(items) != 1 || items[0].Result != "已完成" || items[0].Bytes != size || items[0].Total != size || len(d.Activity().Tasks) != 0 {
				t.Fatalf("wanted one full send, got %+v", items)
			}
		})
	}
}

func TestUntaggedDownloadBoundaries(t *testing.T) {
	d, send := rangeDownload(t, 100)
	send(httptest.NewRecorder(), "one", "", "0-49")
	send(httptest.NewRecorder(), "two", "", "50-")
	send(httptest.NewRecorder(), "one", "", "0-49")
	if tasks := d.Activity().Tasks; len(tasks) != 2 || tasks[0].Bytes != 50 || tasks[1].Bytes != 50 {
		t.Fatal("mixed sessions or double-counted bytes", tasks)
	}
	send(httptest.NewRecorder(), "one", "", "50-")
	send(httptest.NewRecorder(), "one", "", "")
	if got := d.History().Items; len(got) != 2 || got[0].Bytes != 100 || got[1].Bytes != 100 {
		t.Fatal("merged two complete downloads", got)
	}
	send(httptest.NewRecorder(), "two", "", "0-49")
	if got := d.History().Items; len(got) != 3 || got[0].Bytes != 100 {
		t.Fatal(got)
	}
}

func TestUntaggedDownloadExpiry(t *testing.T) {
	d, send := rangeDownload(t, 100)
	send(httptest.NewRecorder(), "one", "", "0-49")
	s := d.active
	s.mu.Lock()
	s.draining = true
	s.mu.Unlock()
	denied := httptest.NewRecorder()
	send(denied, "two", "", "50-")
	if denied.Code != http.StatusLocked {
		t.Fatalf("new transfer after expiry: %d", denied.Code)
	}
	resume := httptest.NewRecorder()
	send(resume, "one", "", "50-")
	if resume.Code != http.StatusPartialContent || len(d.History().Items) != 1 || len(d.Activity().Tasks) != 0 {
		t.Fatal("existing download blocked", resume.Code, d.History())
	}
}

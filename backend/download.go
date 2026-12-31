package main

import (
	"context"
	"crypto/rand"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

// One browser click may issue a short probe followed by several overlapping
// requests. Never combine independent clicks, sessions or versions of a file.
type downloadKey struct {
	device, dir, name, id string
	modified, size        int64
}

type byteSpan struct{ lo, hi int64 } // half-open

type downloadGroup struct {
	key            downloadKey
	peer, recordID string
	task           *activity
	spans          []byteSpan
	covered        int64
	active         int
	idle           *time.Timer
	recorded       bool
	lastRecorded   int64
	complete       bool
	last           time.Time
}

// Merge only bytes that Write actually accepted. Several Android workers may
// each ask for bytes=N- and stop early when the next worker takes over.
func (g *downloadGroup) include(lo, hi int64) {
	hi = min(hi, g.key.size)
	if lo < 0 || hi <= lo {
		return
	}
	i := 0
	for i < len(g.spans) && g.spans[i].hi < lo {
		i++
	}
	j := i
	for j < len(g.spans) && g.spans[j].lo <= hi {
		prev := g.spans[j]
		lo, hi = min(lo, prev.lo), max(hi, prev.hi)
		g.covered -= prev.hi - prev.lo
		j++
	}
	g.spans = slices.Replace(g.spans, i, j, byteSpan{lo, hi})
	g.covered += hi - lo
}

const downloadGrace = 6 * time.Second

// Older pages and some system download managers omit the click ID. In that
// case use one unfinished download for this session and file version. Never
// combine two explicit IDs or guess between multiple possible downloads.
// Caller holds s.mu.
func (s *share) matchDownload(key downloadKey, ranged bool) *downloadGroup {
	if g := s.downloads[key]; g != nil {
		if key.id != "" || g.active > 0 || (!g.complete && (g.task != nil || ranged)) {
			return g
		}
		// A fresh untagged GET after completion is a separate download.
		s.forgetDownload(g)
	}
	if key.id != "" {
		anonymous := key
		anonymous.id = ""
		g := s.downloads[anonymous]
		if g == nil || g.complete || !ranged {
			return nil
		}
		// An untagged probe was followed by a tagged range. Adopt the ID so
		// subsequent requests for another click remain independent.
		delete(s.downloads, anonymous)
		g.key.id = key.id
		s.downloads[key] = g
		return g
	}
	var match *downloadGroup
	for k, g := range s.downloads {
		k.id = ""
		if k != key || g.complete || (g.task == nil && !ranged) {
			continue
		}
		if match != nil {
			return nil
		}
		match = g
	}
	return match
}

func (s *share) downloadFile(w http.ResponseWriter, r *http.Request, d Device) {
	q := r.URL.Query()
	id, dir, name := q.Get("dl"), q.Get("dir"), q.Get("name")
	if len(id) > 80 {
		http.Error(w, "下载编号无效", http.StatusBadRequest)
		return
	}
	if r.Method != "GET" {
		s.download(w, r, d.Name, name, func(out http.ResponseWriter) { serveFile(s.base, out, r) })
		return
	}
	f, st, err := openSharedFile(s.base, dir, name)
	if err != nil {
		s.download(w, r, d.Name, name, func(out http.ResponseWriter) { http.NotFound(out, r) })
		return
	}
	defer f.Close()
	key := downloadKey{d.ID, dir, name, id, st.ModTime().UnixNano(), st.Size()}
	s.mu.Lock()
	g := s.matchDownload(key, r.Header.Get("Range") != "")
	if s.closed || s.reads == nil || (s.draining && (g == nil || !s.tasks[g.task])) {
		s.mu.Unlock()
		expiredRequest(w)
		return
	}
	if g == nil {
		if s.downloads == nil {
			s.downloads = make(map[downloadKey]*downloadGroup)
		}
		// Bound bookkeeping for late retries without evicting active workers.
		if len(s.downloads) >= 256 {
			var oldest *downloadGroup
			for _, candidate := range s.downloads {
				if candidate.task == nil && (oldest == nil || candidate.last.Before(oldest.last)) {
					oldest = candidate
				}
			}
			if oldest == nil {
				s.mu.Unlock()
				http.Error(w, "下载任务过多，请稍后重试", http.StatusTooManyRequests)
				return
			}
			s.forgetDownload(oldest)
		}
		g = &downloadGroup{key: key, peer: d.Name, recordID: rand.Text()}
		s.downloads[key] = g
	}
	if g.idle != nil {
		g.idle.Stop()
		g.idle = nil
	}
	if g.task == nil {
		// Cancelling the first HTTP request must not cancel other workers.
		g.task = newActivity(context.Background(), "下载", d.Name, name, key.size, g.covered)
		s.tasks[g.task] = true
	}
	g.active++
	s.mu.Unlock()
	out := &rangeWriter{ResponseWriter: w, share: s, group: g}
	control := http.NewResponseController(w)
	defer control.SetWriteDeadline(time.Time{})
	defer out.finish()
	serveOpenedFile(out, r, f, st)
	_ = control.Flush()
}

// Mutations of the group and its timer are serialized by share.mu. Never hold
// it over a network write. Each writer reports its own accepted prefix.
type rangeWriter struct {
	http.ResponseWriter
	share       *share
	group       *downloadGroup
	status      int
	start, sent int64
	last        time.Time
}

func (w *rangeWriter) WriteHeader(code int) {
	w.status = code
	w.start = -1
	switch code {
	case http.StatusOK:
		w.start = 0
	case http.StatusPartialContent:
		// Use the actual response after If-Range and suffix resolution. A
		// multipart MIME body is not itself a contiguous range of file bytes.
		if raw, ok := strings.CutPrefix(w.Header().Get("Content-Range"), "bytes "); ok {
			if first, _, ok := strings.Cut(raw, "-"); ok {
				if n, err := strconv.ParseInt(first, 10, 64); err == nil {
					w.start = n
				}
			}
		}
	}
	w.ResponseWriter.WriteHeader(code)
}
func (w *rangeWriter) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.WriteHeader(http.StatusOK)
	}
	report := time.Since(w.last) > 150*time.Millisecond
	if report {
		_ = http.NewResponseController(w.ResponseWriter).SetWriteDeadline(time.Now().Add(transferIdleTimeout))
	}
	n, err := w.ResponseWriter.Write(p)
	w.sent += int64(n)
	if report && w.start >= 0 {
		w.last = time.Now()
		w.share.mu.Lock()
		w.report()
		w.share.mu.Unlock()
	}
	return n, err
}
func (w *rangeWriter) report() {
	g := w.group
	if w.start < 0 || w.status == 0 {
		return
	}
	g.include(w.start, w.start+w.sent)
	g.task.update(g.covered, g.key.size)
	if g.covered == g.key.size {
		g.complete = true
	}
}
func (w *rangeWriter) finish() {
	s, g := w.share, w.group
	s.mu.Lock()
	defer s.mu.Unlock()
	w.report()
	g.active--
	if g.active != 0 {
		return
	}
	if w.status == http.StatusNotModified && g.covered == 0 && !g.complete {
		s.forgetDownload(g)
		return
	}
	if g.complete || s.closed || s.reads == nil || w.status >= 400 {
		s.settleDownload(g)
		return
	}
	// A range may finish before the next connection is opened. Do not issue
	// a failure for a short-lived gap between requests.
	s.scheduleDownload(g, downloadGrace, s.settleDownload)
}
func (s *share) scheduleDownload(g *downloadGroup, delay time.Duration, fn func(*downloadGroup)) {
	var timer *time.Timer
	timer = time.AfterFunc(delay, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if g.idle == timer {
			fn(g)
		}
	})
	g.idle = timer
}
func (s *share) forgetDownload(g *downloadGroup) {
	if g.idle != nil {
		g.idle.Stop()
		g.idle = nil
	}
	if g.task != nil {
		s.finishLocked(g.task)
		g.task = nil
	}
	delete(s.downloads, g.key)
}
func (s *share) settleDownload(g *downloadGroup) {
	if g.task != nil {
		s.finishLocked(g.task)
		g.task = nil
	}
	if !g.recorded || g.covered > g.lastRecorded {
		result := "发送中断"
		if g.complete {
			result = "已完成"
		}
		s.log.add(Transfer{downloadID: g.recordID, Kind: "下载", Peer: g.peer, Name: g.key.name, Bytes: g.covered, Total: g.key.size, Result: result})
		g.recorded = true
		g.lastRecorded = g.covered
	}
	if s.closed || s.reads == nil {
		s.forgetDownload(g)
		return
	}
	g.last = time.Now()
	s.scheduleDownload(g, 2*time.Minute, s.forgetDownload)
}
func (s *share) finishIdleDownloads(device string) {
	for _, g := range s.downloads {
		if g.active == 0 && (device == "" || g.key.device == device) {
			if g.task != nil {
				s.settleDownload(g)
			}
			s.forgetDownload(g)
		}
	}
}

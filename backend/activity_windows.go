package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"sync"
	"time"

	"golang.org/x/sys/windows"
)

// SetThreadExecutionState is scoped to an OS thread. All simultaneous copies
// share one request, released on the same thread when the last transfer ends.
var sleepGuard struct {
	sync.Mutex
	count   int
	release chan struct{}
	enabled bool
}

func holdSystem() {
	sleepGuard.Lock()
	defer sleepGuard.Unlock()
	sleepGuard.count++
	if sleepGuard.count != 1 {
		return
	}
	stop, ready := make(chan struct{}), make(chan bool)
	sleepGuard.release = stop
	go func() {
		runtime.LockOSThread()
		defer runtime.UnlockOSThread()
		call := windows.NewLazySystemDLL("kernel32.dll").NewProc("SetThreadExecutionState")
		const continuous, systemRequired = 0x80000000, 1
		prev, _, _ := call.Call(continuous | systemRequired)
		ready <- prev != 0
		<-stop
		if prev != 0 {
			call.Call(continuous)
		}
	}()
	sleepGuard.enabled = <-ready
}
func releaseSystem() {
	sleepGuard.Lock()
	defer sleepGuard.Unlock()
	sleepGuard.count--
	if sleepGuard.count == 0 {
		close(sleepGuard.release)
		sleepGuard.enabled = false
	}
}

type LiveTransfer struct {
	Name  string `json:"name"`
	Kind  string `json:"kind"`
	Peer  string `json:"peer"`
	Bytes int64  `json:"bytes"`
	Total int64  `json:"total"`
	Speed int64  `json:"speed"`
}
type activity struct {
	mu sync.Mutex
	LiveTransfer
	start, sample, seen time.Time
	previous            int64
	ctx                 context.Context
	cancel              context.CancelFunc
	idle                *time.Timer // only accessed under share.mu
}

func newActivity(parent context.Context, kind, peer, name string, total, offset int64) *activity {
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	now := time.Now()
	holdSystem()
	return &activity{LiveTransfer: LiveTransfer{Kind: kind, Peer: peer, Name: name, Total: total, Bytes: offset}, ctx: ctx, cancel: cancel, start: now, seen: now, sample: now, previous: offset}
}
func (a *activity) update(n, total int64) {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := time.Now()
	if n < a.Bytes {
		a.previous = n
		a.sample = now
		a.Speed = 0
	}
	a.Bytes = n
	if total > 0 {
		a.Total = total
	}
	if elapsed := now.Sub(a.sample); elapsed >= 400*time.Millisecond {
		a.Speed = int64(float64(n-a.previous) / elapsed.Seconds())
		a.sample, a.previous = now, n
	}
	a.seen = now
}
func (a *activity) snapshot() LiveTransfer {
	a.mu.Lock()
	defer a.mu.Unlock()
	v := a.LiveTransfer
	if time.Since(a.seen) > 3*time.Second {
		v.Speed = 0
	}
	return v
}
func (a *activity) finish() { a.cancel(); releaseSystem() }

// The share lock serializes admission with the transition to draining.
func (s *share) finishLocked(a *activity) {
	if _, ok := s.tasks[a]; !ok {
		return
	}
	delete(s.tasks, a)
	if a.idle != nil {
		a.idle.Stop()
		a.idle = nil
	}
	a.finish()
}
func (s *share) finishTask(a *activity) { s.mu.Lock(); defer s.mu.Unlock(); s.finishLocked(a) }

// The checkpoint itself is retained longer than a live task. A vanished browser
// cannot keep the PC awake or postpone expiry for the whole resume lifetime.
const chunkGrace = 20 * time.Second

func (s *share) restTask(a *activity) {
	var timer *time.Timer
	timer = time.AfterFunc(chunkGrace, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if a.idle == timer {
			s.finishLocked(a)
		}
	})
	a.idle = timer
}

type DiskInfo struct {
	Volume string `json:"volume,omitempty"`
	Free   uint64 `json:"free"`
	Total  uint64 `json:"total,omitempty"`
	Need   int64  `json:"need"`
	Peer   string `json:"peer,omitempty"`
	until  time.Time
}

func checkSpace(base string, need int64, peer string) (*DiskInfo, error) {
	if need <= 0 {
		return nil, nil
	}
	path, err := windows.UTF16PtrFromString(filepath.Clean(base) + `\`)
	info := &DiskInfo{Volume: filepath.VolumeName(base), Need: need, Peer: peer, until: time.Now().Add(3 * time.Minute)}
	if err != nil || windows.GetDiskFreeSpaceEx(path, &info.Free, &info.Total, nil) != nil {
		return nil, errors.New("无法检查共享目录的可用空间，请检查磁盘连接和目录权限")
	}
	if uint64(need) <= info.Free {
		return nil, nil
	}
	return info, nil
}
func (d *Desktop) CheckSpace(need int64) (*DiskInfo, error) {
	info, err := checkSpace(d.folder(), need, "本机")
	d.mu.Lock()
	d.shortage = info
	d.mu.Unlock()
	return info, err
}
func (s *share) preflight(w http.ResponseWriter, r *http.Request, v Device) {
	var body struct {
		Bytes int64    `json:"bytes"`
		IDs   []string `json:"ids"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20)).Decode(&body) != nil || body.Bytes < 0 {
		http.Error(w, "文件大小无效", 400)
		return
	}
	s.mu.Lock()
	if s.writes == nil {
		s.mu.Unlock()
		writeError(w, errReadOnly)
		return
	}
	// Retries only need space for bytes that have not reached the host yet.
	seen := make(map[string]bool)
	for _, id := range body.IDs {
		if seen[id] {
			continue
		}
		seen[id] = true
		if u := s.uploads[uploadKey{v.ID, id}]; u != nil && u.pending != nil {
			body.Bytes -= min(body.Bytes, u.pending.stage.written)
		}
	}
	s.mu.Unlock()
	info, err := checkSpace(s.base, body.Bytes, v.Name)
	if err != nil {
		writeError(w, err)
		return
	}
	s.mu.Lock()
	if info == nil {
		delete(s.shortages, v.ID)
	} else {
		s.shortages[v.ID] = info
	}
	s.mu.Unlock()
	if info == nil {
		w.WriteHeader(204)
		return
	}
	// Never send drive letters or total disk capacity to a browser.
	reply(w, DiskInfo{Need: info.Need, Free: info.Free})
}

type ActivityState struct {
	Tasks []LiveTransfer `json:"tasks"`
	Space *DiskInfo      `json:"space,omitempty"`
	Awake bool           `json:"awake"`
}

func (d *Desktop) Activity() ActivityState {
	d.mu.Lock()
	s, base := d.active, d.cfg.Folder
	tasks := make([]*activity, 0, len(d.local))
	for _, a := range d.local {
		tasks = append(tasks, a)
	}
	info := d.shortage
	d.mu.Unlock()
	if s != nil {
		s.mu.Lock()
		for a := range s.tasks {
			tasks = append(tasks, a)
		}
		for id, item := range s.shortages {
			if time.Now().After(item.until) {
				delete(s.shortages, id)
				continue
			}
			if info == nil || info.until.Before(item.until) {
				info = item
			}
		}
		s.mu.Unlock()
	}
	sort.Slice(tasks, func(i, j int) bool { return tasks[i].start.Before(tasks[j].start) })
	state := ActivityState{Tasks: []LiveTransfer{}}
	for _, a := range tasks {
		state.Tasks = append(state.Tasks, a.snapshot())
	}
	sleepGuard.Lock()
	state.Awake = sleepGuard.enabled && len(tasks) > 0
	sleepGuard.Unlock()
	if info != nil {
		current, err := checkSpace(base, info.Need, info.Peer)
		if (err == nil && current == nil) || time.Now().After(info.until) {
			d.mu.Lock()
			if d.shortage == info {
				d.shortage = nil
			}
			d.mu.Unlock()
			if s != nil {
				s.mu.Lock()
				for id, item := range s.shortages {
					if item == info {
						delete(s.shortages, id)
					}
				}
				s.mu.Unlock()
			}
		} else {
			state.Space = current
		}
	}
	return state
}

func (d *Desktop) startLocal(id, peer, name string, size int64) (*activity, func()) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.local == nil {
		d.local = make(map[string]*activity)
	}
	a := newActivity(d.ctx, "导入", peer, name, size, 0)
	d.local[id] = a
	return a, func() {
		d.mu.Lock()
		if d.local[id] == a {
			delete(d.local, id)
		}
		d.mu.Unlock()
		a.finish()
	}
}
func (d *Desktop) CancelImport(id string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if a := d.local[id]; a != nil && id != "" {
		a.cancel()
	}
}

// Activity is scoped to attachment GETs; metadata requests and previews do not
// count as transfers, and ZIP preparation is tracked before the first byte.
// Refresh the deadline only as data moves. A vanished device must not hold
// a draining share or a Windows power request indefinitely. Do not impose a
// total duration limit on large files or on local duplicate detection.
const transferIdleTimeout = 2 * time.Minute

// Release the writer before the browser probes after 12 seconds of silence.
// These requests can be resumed, unlike a one-shot small file upload.
const resumableReadTimeout = 8 * time.Second

type uploadReader struct {
	io.ReadCloser
	control *http.ResponseController
	timeout time.Duration
	next    time.Time
}

func (body *uploadReader) Read(p []byte) (int, error) {
	if now := time.Now(); now.After(body.next) {
		_ = body.control.SetReadDeadline(now.Add(body.timeout))
		body.next = now.Add(min(body.timeout/8, 5*time.Second))
	}
	return body.ReadCloser.Read(p)
}

type liveWriter struct {
	http.ResponseWriter
	a            *activity
	bytes, total int64
	last         time.Time
}

func (w *liveWriter) Write(p []byte) (int, error) {
	if time.Since(w.last) > 150*time.Millisecond {
		_ = http.NewResponseController(w.ResponseWriter).SetWriteDeadline(time.Now().Add(transferIdleTimeout))
	}
	if w.last.IsZero() {
		w.total, _ = strconv.ParseInt(w.Header().Get("Content-Length"), 10, 64)
	}
	n, err := w.ResponseWriter.Write(p)
	w.bytes += int64(n)
	if time.Since(w.last) > 150*time.Millisecond || w.bytes == w.total {
		w.a.update(w.bytes, w.total)
		w.last = time.Now()
	}
	return n, err
}
func (s *share) download(w http.ResponseWriter, r *http.Request, peer, name string, send func(http.ResponseWriter)) {
	if r.Method != "GET" {
		send(w)
		return
	}
	s.mu.Lock()
	if s.closed || s.draining {
		s.mu.Unlock()
		expiredRequest(w)
		return
	}
	a := newActivity(r.Context(), "下载", peer, name, 0, 0)
	s.tasks[a] = true
	s.mu.Unlock()
	defer s.finishTask(a)
	defer http.NewResponseController(w).SetWriteDeadline(time.Time{})
	s.log.download(&liveWriter{ResponseWriter: w, a: a}, r, "下载", peer, name, send)
	_ = http.NewResponseController(w).Flush()
}
func expiredRequest(w http.ResponseWriter) {
	http.Error(w, "共享已到期，不再接受新任务", http.StatusLocked)
}

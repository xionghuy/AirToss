package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

const historyLimit = 100

type Transfer struct {
	Time   int64  `json:"time"`
	Kind   string `json:"kind"`
	Peer   string `json:"peer"`
	Name   string `json:"name"`
	Bytes  int64  `json:"bytes"`
	Total  int64  `json:"total,omitempty"` // Full file size, when known for a download.
	Result string `json:"result"`
	Dir    string `json:"dir,omitempty"`
	FileID string `json:"fileID,omitempty"`
}

func (t *Transfer) checkCompletion() {
	if t.Kind == "下载" && t.Result != "失败" && t.Total > 0 && t.Bytes >= t.Total {
		t.Result = "已完成"
	}
}

type transferLog struct {
	mu         sync.Mutex
	path       string
	items      []Transfer
	notify     func()
	savedEvent func(Transfer)
	unsaved    bool
}

// Replace only after a complete write, so unplugging a portable drive mid-write
// does not truncate the last good settings or history file.
func writeJSON(path string, v any) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".airtoss-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(v)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func openTransferLog(dir string, notify func()) *transferLog {
	l := &transferLog{path: filepath.Join(dir, ".airtoss-history.json"), notify: notify}
	if b, err := os.ReadFile(l.path); err == nil && json.Unmarshal(b, &l.items) == nil {
		l.items = l.items[:min(len(l.items), historyLimit)]
		// Older records may already have both byte counts. Do not infer
		// missing totals from files that could have changed since then.
		for i := range l.items {
			l.items[i].checkCompletion()
		}
	} else {
		l.items = nil
	}
	return l
}

func (l *transferLog) add(t Transfer) {
	if l == nil {
		return
	}
	l.mu.Lock()
	t.Time = time.Now().UnixMilli()
	l.items = append([]Transfer{t}, l.items[:min(len(l.items), historyLimit-1)]...)
	l.unsaved = writeJSON(l.path, l.items) != nil
	l.mu.Unlock()
	if l.notify != nil {
		l.notify()
	}
}

func (l *transferLog) saved(kind, peer, name string, stored savedFile, size int64, err error) {
	result := "已保存"
	if err != nil {
		result = "失败"
	} else {
		name = stored.Name
		if stored.Duplicate {
			result = "已跳过重复"
		}
	}
	record := Transfer{Kind: kind, Peer: peer, Name: name, Bytes: size, Result: result, Dir: stored.Dir, FileID: stored.FileID}
	l.add(record)
	if err == nil && l != nil && l.savedEvent != nil {
		l.savedEvent(record)
	}
}

type TransferHistory struct {
	Items   []Transfer `json:"items"`
	Unsaved bool       `json:"unsaved"`
}

func (d *Desktop) History() TransferHistory {
	l := d.log
	if l == nil {
		return TransferHistory{Items: []Transfer{}}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return TransferHistory{Items: append([]Transfer{}, l.items...), Unsaved: l.unsaved}
}

func (d *Desktop) ClearHistory() error {
	l := d.log
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := os.Remove(l.path); err != nil && !os.IsNotExist(err) {
		return errors.New("无法清空传输记录，请检查目录权限")
	}
	l.items, l.unsaved = nil, false
	return nil
}

type downloadWriter struct {
	http.ResponseWriter
	status int
	bytes  int64
	failed bool
}

func (w *downloadWriter) WriteHeader(code int) {
	w.status = code
	w.ResponseWriter.WriteHeader(code)
}

func (w *downloadWriter) Write(p []byte) (int, error) {
	n, err := w.ResponseWriter.Write(p)
	w.bytes += int64(n)
	w.failed = w.failed || err != nil || n != len(p)
	return n, err
}

// Count only attachment responses. A completed response means the host sent
// the data; a browser may still cancel the local save afterwards.
func (l *transferLog) download(w http.ResponseWriter, r *http.Request, kind, peer, name string, send func(http.ResponseWriter)) {
	if l == nil || r.Method != "GET" {
		send(w)
		return
	}
	out := &downloadWriter{ResponseWriter: w, status: 200}
	complete := false
	defer func() {
		if out.status == http.StatusNotModified {
			return
		}
		result := "失败"
		expected, err := strconv.ParseInt(w.Header().Get("Content-Length"), 10, 64)
		switch {
		case out.status != http.StatusOK && out.status != http.StatusPartialContent:
			out.bytes = 0 // Exclude the HTTP error body.
		case out.failed || r.Context().Err() != nil || (complete && err == nil && expected != out.bytes):
			// A cancelled download and a broken connection can look identical.
			result = "发送中断"
		case complete && out.status == http.StatusPartialContent:
			result = "分段发送"
		case complete && err == nil && expected == 0:
			result = "已完成" // Explicitly empty file, not an unknown length.
		case complete:
			result = "已发送"
		}
		var total int64
		if out.status == http.StatusOK && err == nil && expected > 0 {
			total = expected
		} else if out.status == http.StatusPartialContent {
			// Content-Length covers only the requested range, not the whole file.
			// Multipart ranges may have no known file size.
			_, length, _ := strings.Cut(w.Header().Get("Content-Range"), "/")
			if size, err := strconv.ParseInt(length, 10, 64); err == nil && size > 0 {
				total = size
			}
		}
		record := Transfer{Kind: kind, Peer: peer, Name: name, Bytes: out.bytes, Total: total, Result: result}
		record.checkCompletion()
		l.add(record)
	}()
	send(out)
	complete = true
}

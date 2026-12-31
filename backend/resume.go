package main

import (
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"
)

const (
	chunkSize      = 4 << 20
	resumeLifetime = 30 * time.Minute
	maxPaused      = 64
)

var errInterrupted = errors.New("文件传输中断")

type uploadInfo struct {
	dir, name, modified string
	size                int64
}
type uploadSpec struct {
	info                    uploadInfo
	chunked, probe, jsonAck bool
	offset                  int64
}
type partialUpload struct {
	info   uploadInfo
	stage  *stagedFile
	expiry *time.Timer
}

func parseUpload(r *http.Request, dir, name, id string) (uploadSpec, error) {
	spec := uploadSpec{info: uploadInfo{dir, name, r.Header.Get("X-AirToss-Modified"), r.ContentLength}}
	phase := r.URL.Query().Get("phase")
	if phase == "" {
		return spec, nil
	}
	size, e := strconv.ParseInt(r.Header.Get("X-AirToss-Size"), 10, 64)
	stream := phase == "stream"
	if id == "" || e != nil || size <= 0 || (phase != "part" && phase != "probe" && !stream) {
		return spec, errors.New("续传参数无效")
	}
	spec.info.size = size
	spec.chunked = true
	spec.jsonAck = r.Header.Get("X-AirToss-Ack") == "json"
	spec.probe = phase == "probe"
	if spec.probe {
		if r.ContentLength != 0 {
			return spec, errors.New("进度查询不能包含文件")
		}
		return spec, nil
	}
	offset, e := strconv.ParseInt(r.Header.Get("X-AirToss-Offset"), 10, 64)
	if e != nil || offset < 0 || offset >= size || r.ContentLength <= 0 || r.ContentLength > size-offset ||
		(!stream && r.ContentLength > chunkSize) || (stream && r.ContentLength != size-offset) {
		return spec, errors.New("分片位置或长度无效")
	}
	spec.offset = offset
	return spec, nil
}

// New clients request an explicit response body for every checkpoint. Keep
// the original 204 protocol for tabs still running an older frontend.
func (spec uploadSpec) replyOffset(w http.ResponseWriter, n int64) {
	if spec.jsonAck {
		data := `{"offset":` + strconv.FormatInt(n, 10) + `}`
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		w.Header().Set("Content-Length", strconv.Itoa(len(data)))
		_, _ = io.WriteString(w, data)
		return
	}
	w.Header().Set("X-AirToss-Offset", strconv.FormatInt(n, 10))
	w.WriteHeader(http.StatusNoContent)
}

// The live counter can include an unfinished block. It is for display only;
// a resume must still probe the parked checkpoint under the writer lock.
func (s *share) uploadProgress(w http.ResponseWriter, r *http.Request, d Device) {
	key := uploadKey{d.ID, r.Header.Get("X-AirToss-Transfer")}
	s.mu.Lock()
	entry := s.uploads[key]
	var received int64
	if entry != nil && entry.task != nil {
		received = entry.task.snapshot().Bytes
	}
	s.mu.Unlock()
	reply(w, received)
}

// Only one writer can own a transfer at a time. Probes never create files.
func (s *share) claimUpload(w http.ResponseWriter, key uploadKey, spec uploadSpec, access *writeAccess, visitor *session) (*partialUpload, *activity) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.writes != access {
		http.Error(w, errReadOnly.Error(), 403)
		return nil, nil
	}
	var part *partialUpload
	var task *activity
	var offset int64
	if old := s.uploads[key]; old != nil {
		if old.Name != "" {
			if s.reads == nil {
				reply(w, spec.info.name)
			} else {
				replySaved(w, old.savedFile)
			}
			return nil, nil
		}
		part = old.pending
		task = old.task
		if part == nil {
			http.Error(w, "文件仍在传输，请稍后重试", 409)
			return nil, nil
		}
		if !spec.chunked || part.info != spec.info {
			http.Error(w, "文件或目标目录已变化，请重新选择", 400)
			return nil, nil
		}
		offset = part.stage.written
	}
	if s.closed || (s.draining && !s.tasks[task]) {
		expiredRequest(w)
		return nil, nil
	}
	if spec.probe || spec.offset != offset {
		spec.replyOffset(w, offset)
		return nil, nil
	}
	if part != nil {
		part.expiry.Stop()
	} else if len(s.uploads) >= 1024 {
		var oldest uploadKey
		var at time.Time
		for k, v := range s.uploads {
			if v.Name != "" && (at.IsZero() || v.at.Before(at)) {
				oldest, at = k, v.at
			}
		}
		if at.IsZero() {
			http.Error(w, "传输任务过多", 429)
			return nil, nil
		}
		delete(s.uploads, oldest)
	}
	if task == nil || !s.tasks[task] {
		task = newActivity(visitor.ctx, "上传", visitor.Name, spec.info.name, spec.info.size, offset)
		s.tasks[task] = true
	} else if task.idle != nil {
		task.idle.Stop()
		task.idle = nil
	}
	s.uploads[key] = &uploadResult{task: task}
	return part, task
}

func (part *partialUpload) receive(r *http.Request, task *activity, access *writeAccess) (savedFile, error) {
	stage := part.stage
	buf := make([]byte, 256*1024)
	// A single HTTP upload can cover many checkpoints. Keep only complete
	// blocks on disconnect, using the same stage and offset as part requests.
	opts := saveOptions{access: access, report: func(n int64) {
		task.update(stage.written+n, part.info.size)
	}}
	remaining := r.ContentLength
	for remaining > 0 {
		length := min(remaining, int64(chunkSize))
		err := stage.appendBody(r.Context(), io.LimitReader(r.Body, length), length, buf, opts)
		if err == nil {
			remaining -= length
			continue
		}
		if errors.Is(err, errInterrupted) || r.Context().Err() != nil {
			// Discard the incomplete block before a new writer can resume.
			if stage.file.Truncate(stage.written) == nil {
				if _, seekErr := stage.file.Seek(stage.written, io.SeekStart); seekErr == nil {
					return savedFile{}, errInterrupted
				}
			}
			return savedFile{}, errors.New("无法恢复分片，请重新上传")
		}
		return savedFile{}, err
	}
	if stage.written < part.info.size {
		return savedFile{}, nil
	}
	task.update(stage.written, part.info.size)
	// After the last full body, losing the HTTP connection must not discard the
	// entire file during duplicate detection. Disconnect and revocation still apply.
	return stage.publish(task.ctx, buf, uploadTimes(part.info.modified), access)
}

// A parked stage owns one file and directory handle. Bound their lifetime and
// count. A timer from an earlier chunk cannot remove a newly parked stage.
func (s *share) parkUpload(key uploadKey, part *partialUpload, visitor *session, access *writeAccess) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.writes != access || visitor.ctx.Err() != nil || s.uploads[key].cancelled {
		return false
	}
	paused := 0
	var oldest uploadKey
	var at time.Time
	for k, v := range s.uploads {
		if v.pending == nil {
			continue
		}
		paused++
		if at.IsZero() || v.at.Before(at) {
			oldest, at = k, v.at
		}
	}
	if paused >= maxPaused {
		s.discardPaused(oldest)
	}
	task := s.uploads[key].task
	task.update(part.stage.written, part.info.size)
	s.restTask(task)
	entry := &uploadResult{pending: part, at: time.Now(), task: task}
	s.uploads[key] = entry
	part.expiry = time.AfterFunc(resumeLifetime, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if s.uploads[key] == entry {
			s.discardPaused(key)
		}
	})
	return true
}

// Caller holds s.mu. A mode switch, disconnect or stop invalidates old stages.
func (s *share) discardPaused(key uploadKey) {
	s.finishLocked(s.uploads[key].task)
	part := s.uploads[key].pending
	delete(s.uploads, key)
	part.expiry.Stop()
	part.stage.discard()
}
func (s *share) dropPaused(device string) {
	for key, item := range s.uploads {
		if item.pending != nil && (device == "" || device == key.device) {
			s.discardPaused(key)
		}
	}
}

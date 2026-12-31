package main

import (
	"bufio"
	"context"
	"crypto/rand"
	"errors"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"
)

func createFolder(base, rel string) error {
	root, err := openDirectory(base, rel, true)
	if err != nil {
		return errors.New("无法创建目录，请检查名称和权限")
	}
	return root.Close()
}

type importItem struct {
	Source string `json:"source"`
	Dir    string `json:"dir"`
	Folder bool   `json:"folder"`
	Size   int64  `json:"size"`
	Error  string `json:"error,omitempty"`
}

// Finish walking before copying anything. Keep one job per file (and empty
// folder), so retrying one unreadable file cannot duplicate its siblings.
func (d *Desktop) PlanImport(dest string, sources []string) []importItem {
	base := d.folder()
	var jobs []importItem
	for _, source := range sources {
		source = filepath.Clean(source)
		name := filepath.Base(source)
		job := importItem{Source: source, Dir: dest}
		st, err := os.Lstat(source)
		if err != nil || !filepath.IsAbs(source) || !validName(name) || st.Mode()&os.ModeSymlink != 0 {
			job.Error = "文件或文件夹不可用"
		} else if st.IsDir() {
			target := filepath.Join(base, filepath.FromSlash(dest), name)
			rel, err := filepath.Rel(source, target)
			if err == nil && filepath.IsLocal(rel) {
				job.Error = "不能把文件夹复制到自身或其子目录"
			} else {
				jobs = append(jobs, walkImport(source, dest)...)
				continue
			}
		} else {
			job.Size = st.Size()
		}
		jobs = append(jobs, job)
	}
	return jobs
}

func walkImport(source, dest string) []importItem {
	var jobs []importItem
	err := filepath.WalkDir(source, func(path string, f fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !validName(f.Name()) || f.Type()&os.ModeSymlink != 0 {
			if f.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if !f.IsDir() && !f.Type().IsRegular() {
			return nil
		}
		rel, err := filepath.Rel(filepath.Dir(source), path)
		if err != nil {
			return err
		}
		parent := filepath.Dir(rel)
		dir := dest
		if parent != "." {
			dir = filepath.ToSlash(filepath.Join(dest, parent))
		}
		// A parent with children will be created while importing those children.
		if n := len(jobs); n > 0 && jobs[n-1].Folder && jobs[n-1].Source == filepath.Dir(path) {
			jobs = jobs[:n-1]
		}
		job := importItem{Source: path, Dir: dir, Folder: f.IsDir()}
		if !job.Folder {
			info, err := f.Info()
			if err != nil {
				job.Error = "无法读取文件信息"
			} else {
				job.Size = info.Size()
			}
		}
		jobs = append(jobs, job)
		return nil
	})
	if err != nil {
		return []importItem{{Source: source, Dir: dest, Error: "无法读取文件夹中的部分内容，请检查权限"}}
	}
	return jobs
}

// This route exists only inside the desktop WebView. Stream pasted pixels
// through the same temporary-file and name collision handling as imports.
func (d *Desktop) pasteImage(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Query().Get("name")
	size, err := strconv.ParseInt(r.Header.Get("X-AirToss-Size"), 10, 64)
	if err != nil || size <= 0 || !validName(name) {
		http.Error(w, "剪贴板图片无效", 400)
		return
	}
	body := bufio.NewReader(http.MaxBytesReader(w, r.Body, size))
	header, _ := body.Peek(512)
	kind := images[strings.ToLower(filepath.Ext(name))]
	if kind == "" || http.DetectContentType(header) != kind {
		http.Error(w, "不支持此剪贴板图片格式", 400)
		return
	}
	a, finish := d.startLocal(r.Header.Get("X-AirToss-Transfer"), "本机粘贴", name, size)
	defer finish()
	stop := context.AfterFunc(r.Context(), a.cancel)
	defer stop()
	stored, err := save(a.ctx, d.folder(), r.URL.Query().Get("dir"), name, body, size, fileTimes{}, saveOptions{report: func(n int64) { a.update(n, size) }})
	if err != nil && a.ctx.Err() != nil {
		err = errCancelled
	}
	d.log.saved("导入", "本机粘贴", name, stored, size, err)
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	if !stored.Duplicate {
		d.queueFiles()
	}
	if stored.Duplicate && stored.FileID != "" {
		w.Header().Set("X-AirToss-File", stored.FileID)
	}
	replySaved(w, stored)
}

var errReadOnly = errors.New("当前为只读共享，无法上传或创建文件夹")

// Each writable period gets its own permission. Revoking it cancels old
// uploads permanently, even if the host immediately enables uploads again.
type writeAccess struct {
	mu     sync.RWMutex
	ctx    context.Context
	cancel context.CancelFunc
}

// Called during initialization or with s.mu held. Only folder creation and
// final publication hold the read lock, never the network transfer.
func (s *share) setReadOnly(readOnly bool) {
	if readOnly && s.writes != nil {
		s.writes.mu.Lock()
		s.writes.cancel()
		s.writes.mu.Unlock()
		s.writes = nil
		clear(s.shortages)
		s.dropPaused("")
	} else if !readOnly && s.writes == nil {
		ctx, cancel := context.WithCancel(context.Background())
		s.writes = &writeAccess{ctx: ctx, cancel: cancel}
	}
}

func (a *writeAccess) createFolder(base, dir string) error {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.ctx.Err() != nil {
		return errReadOnly
	}
	return createFolder(base, dir)
}

func writeError(w http.ResponseWriter, err error) {
	status := http.StatusBadRequest
	if errors.Is(err, errReadOnly) {
		status = http.StatusForbidden
	}
	http.Error(w, err.Error(), status)
}

type uploadKey struct{ device, id string }

func replySaved(w http.ResponseWriter, file savedFile) {
	if file.Dir != "" {
		w.Header().Set("X-AirToss-Dir", url.PathEscape(file.Dir))
	}
	if file.Duplicate {
		w.Header().Set("X-AirToss-Duplicate", "1")
	}
	reply(w, file.Name)
}

func (s *share) replyUpload(w http.ResponseWriter, name string, file savedFile) {
	s.mu.Lock()
	uploadOnly := s.reads == nil
	s.mu.Unlock()
	if uploadOnly {
		// A drop box must not expose existing names, collisions or duplicates.
		reply(w, name)
		return
	}
	replySaved(w, file)
}

var errCancelled = errors.New("已取消传输")

// An upload ID is scoped to this authenticated device. Cancel active reads or
// discard their parked checkpoints; never delete a published file.
func (s *share) cancelUpload(w http.ResponseWriter, r *http.Request, v Device) {
	key := uploadKey{v.ID, r.URL.Query().Get("id")}
	s.mu.Lock()
	delete(s.shortages, v.ID)
	if u := s.uploads[key]; u != nil && u.task != nil {
		if u.pending != nil {
			name := u.pending.info.name
			n := u.pending.stage.written
			s.discardPaused(key)
			s.mu.Unlock()
			s.log.saved("上传", v.Name, name, savedFile{}, n, errCancelled)
			w.WriteHeader(204)
			return
		}
		u.cancelled = true
		u.task.cancel()
	}
	s.mu.Unlock()
	w.WriteHeader(204)
}

type uploadResult struct {
	task      *activity
	cancelled bool
	savedFile
	at      time.Time
	pending *partialUpload // nil with an empty Name means a request owns this slot
}

// A transfer ID covers the whole file, not an individual request. A retry
// after a lost final response replays the original result without logging twice.
func (s *share) upload(w http.ResponseWriter, r *http.Request, visitor *session, access *writeAccess) {
	device := visitor.Device
	q := r.URL.Query()
	name := q.Get("name")
	dir := uploadDirectory(device.Name, q.Get("dir"), q.Get("sub"))
	key := uploadKey{device.ID, r.Header.Get("X-AirToss-Transfer")}
	if !validName(name) || len(key.id) > 80 {
		http.Error(w, "文件名或传输编号无效", 400)
		return
	}
	spec, err := parseUpload(r, dir, name, key.id)
	if err != nil {
		writeError(w, err)
		return
	}
	if key.id == "" {
		key.id = rand.Text()
	}
	part, task := s.claimUpload(w, key, spec, access, visitor)
	if task == nil {
		return
	}
	parked := false
	defer func() {
		if !parked {
			s.finishTask(task)
		}
	}()
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	r = r.WithContext(ctx)
	control := http.NewResponseController(w)
	timeout := transferIdleTimeout
	if spec.chunked {
		timeout = resumableReadTimeout
	}
	r.Body = &uploadReader{ReadCloser: r.Body, control: control, timeout: timeout}
	defer control.SetReadDeadline(time.Time{})
	interrupt := sync.OnceFunc(func() { cancel(); _ = http.NewResponseController(w).SetReadDeadline(time.Now()) })
	stopTask := context.AfterFunc(task.ctx, interrupt)
	defer func() {
		if !stopTask() {
			interrupt()
		}
	}()
	// Interrupt a blocked body read on permission changes, including a switch
	// back to writable while an old request is still winding down.
	done := make(chan struct{})
	stop := context.AfterFunc(access.ctx, func() {
		_ = http.NewResponseController(w).SetReadDeadline(time.Now())
		close(done)
	})
	if part == nil {
		// Check again at admission, including older clients and changes since the
		// batch preflight. Never charge a partially written file for its full size.
		var shortage *DiskInfo
		shortage, err = checkSpace(s.base, spec.info.size, device.Name)
		if shortage != nil {
			s.mu.Lock()
			s.shortages[device.ID] = shortage
			s.mu.Unlock()
			err = errors.New("电脑磁盘空间不足，请释放空间后重试")
		}
		if err == nil {
			err = access.createFolder(s.base, dir)
		}
	}
	var stored savedFile
	if err == nil {
		if spec.chunked {
			if part == nil {
				var stage *stagedFile
				stage, err = beginSave(s.base, dir, name)
				if err == nil {
					part = &partialUpload{info: spec.info, stage: stage}
				}
			}
			if err == nil {
				stored, err = part.receive(r, task, access)
			}
		} else {
			stored, err = save(r.Context(), s.base, dir, name, r.Body, r.ContentLength, uploadTimes(spec.info.modified), saveOptions{access: access, report: func(n int64) { task.update(n, spec.info.size) }})
		}
	}
	if !stop() {
		<-done
	}
	if err != nil && access.ctx.Err() != nil {
		err = errReadOnly
	}
	// Keep only confirmed bytes. A disconnected sender can query the offset
	// even if the response to its previous chunk never arrived.
	if part != nil && stored.Name == "" && (err == nil || errors.Is(err, errInterrupted)) {
		offset := part.stage.written
		if s.parkUpload(key, part, visitor, access) {
			parked = true
			if err != nil {
				if spec.jsonAck && errors.Is(err, errInterrupted) {
					// Don't reuse a connection with an incomplete request body.
					w.Header().Set("Connection", "close")
					http.Error(w, err.Error(), http.StatusServiceUnavailable)
				} else {
					writeError(w, err)
				}
			} else {
				spec.replyOffset(w, offset)
				if spec.jsonAck {
					_ = control.Flush()
				}
			}
			return
		}
		err = errReadOnly
	}
	if part != nil {
		part.stage.discard()
	}
	s.mu.Lock()
	if err != nil && s.uploads[key].cancelled {
		err = errCancelled
	}
	if err != nil {
		delete(s.uploads, key)
	} else {
		s.uploads[key] = &uploadResult{savedFile: stored, at: time.Now()}
	}
	s.mu.Unlock()
	s.log.saved("上传", device.Name, name, stored, spec.info.size, err)
	if err != nil {
		writeError(w, err)
		return
	}
	if !stored.Duplicate {
		s.filesChanged()
		if s.uploaded != nil {
			s.uploaded(stored.Name)
		}
	}
	s.replyUpload(w, name, stored)
	// Flush the final confirmation before a draining share may close its sockets.
	_ = http.NewResponseController(w).Flush()
}

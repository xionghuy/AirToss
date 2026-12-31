package main

import (
	"bufio"
	"context"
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
	stored, err := save(r.Context(), d.folder(), r.URL.Query().Get("dir"), name, body, size, fileTimes{}, saveOptions{})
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

type uploadResult struct {
	savedFile
	at time.Time
}

// Retain recent successes across a lost HTTP response. Only the first request
// with a given device and transfer ID is allowed to publish the file.
func (s *share) upload(w http.ResponseWriter, r *http.Request, device Device, access *writeAccess) {
	q := r.URL.Query()
	dir, name := q.Get("dir"), q.Get("name")
	key := uploadKey{device.ID, r.Header.Get("X-AirToss-Transfer")}
	if !validName(name) || len(key.id) > 80 {
		http.Error(w, "文件名或传输编号无效", 400)
		return
	}
	if key.id != "" {
		s.mu.Lock()
		if prev := s.uploads[key]; prev != nil {
			stored := prev.savedFile
			s.mu.Unlock()
			if stored.Name == "" {
				http.Error(w, "文件仍在传输，请稍后重试", 409)
			} else {
				s.replyUpload(w, name, stored)
			}
			return
		}
		if len(s.uploads) >= 1024 {
			var oldest uploadKey
			var at time.Time
			for k, v := range s.uploads {
				if v.Name != "" && (at.IsZero() || v.at.Before(at)) {
					oldest, at = k, v.at
				}
			}
			if at.IsZero() {
				s.mu.Unlock()
				http.Error(w, "传输任务过多", 429)
				return
			}
			delete(s.uploads, oldest)
		}
		s.uploads[key] = &uploadResult{}
		s.mu.Unlock()
	}
	dir = uploadDirectory(device.Name, dir, q.Get("sub"))
	err := access.createFolder(s.base, dir)
	var stored savedFile
	if err == nil {
		times := uploadTimes(r.Header.Get("X-AirToss-Modified"))
		// Interrupt a blocked body read as well as active transfers. Wait for
		// the callback before returning the response writer to net/http.
		done := make(chan struct{})
		stop := context.AfterFunc(access.ctx, func() {
			_ = http.NewResponseController(w).SetReadDeadline(time.Now())
			close(done)
		})
		stored, err = save(r.Context(), s.base, dir, name, r.Body, r.ContentLength, times, saveOptions{access: access})
		if !stop() {
			<-done
		}
		if err != nil && access.ctx.Err() != nil {
			err = errReadOnly
		}
	}
	if key.id != "" {
		s.mu.Lock()
		if err != nil {
			delete(s.uploads, key)
		} else {
			s.uploads[key] = &uploadResult{stored, time.Now()}
		}
		s.mu.Unlock()
	}
	s.log.saved("上传", device.Name, name, stored, r.ContentLength, err)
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
}

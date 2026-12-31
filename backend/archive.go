package main

import (
	"archive/zip"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

// A short-lived ticket lets the browser stream to its download manager without
// putting a long list of names in the URL or buffering a ZIP in JavaScript.
type archiveRequest struct {
	Dir   string   `json:"dir"`
	Names []string `json:"names"`
	owner string
}

func (a archiveRequest) check(base string) (*os.Root, error) {
	if len(a.Names) == 0 || len(a.Names) > 2000 {
		return nil, errors.New("一次请选择 1 至 2000 个文件")
	}
	root, err := directory(base, a.Dir)
	if err != nil {
		return nil, errors.New("目录不可用")
	}
	seen := make(map[string]bool)
	for _, name := range a.Names {
		key := strings.ToLower(name)
		if !validName(name) || seen[key] {
			root.Close()
			return nil, errors.New("选择中有重复或无效的文件")
		}
		seen[key] = true
		st, err := root.Lstat(name)
		if err != nil || !st.Mode().IsRegular() {
			root.Close()
			return nil, errors.New("文件已变化，请刷新后重新选择")
		}
	}
	return root, nil
}

func (s *share) prepareArchive(w http.ResponseWriter, r *http.Request, owner string) {
	var a archiveRequest
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 2<<20)).Decode(&a) != nil {
		http.Error(w, "选择列表无效或过大", 400)
		return
	}
	root, err := a.check(s.base)
	if err != nil {
		http.Error(w, err.Error(), 400)
		return
	}
	root.Close()
	a.owner = owner
	token := rand.Text()
	s.mu.Lock()
	if len(s.archives) >= 32 {
		s.mu.Unlock()
		http.Error(w, "下载任务过多，请稍后重试", 429)
		return
	}
	s.archives[token] = a
	s.mu.Unlock()
	time.AfterFunc(time.Minute, func() {
		s.mu.Lock()
		delete(s.archives, token)
		s.mu.Unlock()
	})
	reply(w, token)
}

func (s *share) downloadArchive(w http.ResponseWriter, r *http.Request, owner string) {
	token := r.URL.Query().Get("id")
	s.mu.Lock()
	a := s.archives[token]
	if a.owner == owner {
		delete(s.archives, token)
	}
	s.mu.Unlock()
	if a.owner != owner {
		http.NotFound(w, r)
		return
	}
	root, err := a.check(s.base)
	if err != nil {
		http.Error(w, err.Error(), 404)
		return
	}
	defer root.Close()
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", `attachment; filename="AirToss.zip"`)
	z := zip.NewWriter(w)
	for _, name := range a.Names {
		if err := addFile(z, root, name); err != nil {
			// Never finish a partial archive as a successful HTTP response.
			panic(http.ErrAbortHandler)
		}
	}
	if z.Close() != nil {
		panic(http.ErrAbortHandler)
	}
}

func addFile(z *zip.Writer, root *os.Root, name string) error {
	st, err := root.Lstat(name)
	if err != nil || !st.Mode().IsRegular() {
		return os.ErrNotExist
	}
	f, err := root.Open(name)
	if err != nil {
		return err
	}
	defer f.Close()
	h, err := zip.FileInfoHeader(st)
	if err != nil {
		return err
	}
	h.Name, h.Method = name, zip.Store
	dst, err := z.CreateHeader(h)
	if err != nil {
		return err
	}
	_, err = io.CopyN(dst, f, st.Size())
	return err
}

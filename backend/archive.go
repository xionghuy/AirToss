package main

import (
	"archive/zip"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"math"
	"mime"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
)

// A short-lived ticket lets the browser stream to its download manager without
// putting a long list of names in the URL or buffering a ZIP in JavaScript.
type archiveRequest struct {
	Dir    string   `json:"dir"`
	Names  []string `json:"names"`
	Folder string   `json:"folder"`
	owner  string
}

func (a archiveRequest) check(base string) (*os.Root, error) {
	if a.Folder != "" {
		if !validName(a.Folder) || len(a.Names) != 0 {
			return nil, errors.New("请选择一个有效的文件夹")
		}
		rel := a.Folder
		if a.Dir != "" {
			rel = a.Dir + "/" + rel
		}
		root, err := directory(base, rel)
		if err != nil {
			return nil, errors.New("文件夹不可用，请刷新后重新选择")
		}
		return root, nil
	}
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
	if s.reads == nil || r.Context().Err() != nil {
		s.mu.Unlock()
		http.Error(w, "当前无法下载", http.StatusForbidden)
		return
	}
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

func (s *share) downloadArchive(w http.ResponseWriter, r *http.Request, owner Device) {
	token := r.URL.Query().Get("id")
	s.mu.Lock()
	a := s.archives[token]
	if a.owner == owner.ID {
		delete(s.archives, token)
	}
	s.mu.Unlock()
	if a.owner != owner.ID {
		http.NotFound(w, r)
		return
	}
	filename := "AirToss.zip"
	if a.Folder != "" {
		filename = a.Folder + ".zip"
	}
	s.log.download(w, r, "下载", owner.Name, filename, func(out http.ResponseWriter) {
		s.writeArchive(out, r, a, filename)
	})
}

func (s *share) writeArchive(w http.ResponseWriter, r *http.Request, a archiveRequest, filename string) {
	root, err := a.check(s.base)
	if err != nil {
		http.Error(w, err.Error(), 404)
		return
	}
	defer root.Close()
	entries, err := a.plan(r.Context(), root)
	if err != nil {
		http.Error(w, "无法读取文件列表，请刷新后重试", http.StatusConflict)
		return
	}
	w.Header().Set("Content-Type", "application/zip")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": filename}))
	w.Header().Set("Content-Length", strconv.FormatInt(archiveSize(entries), 10))
	z := zip.NewWriter(w)
	for _, entry := range entries {
		if r.Context().Err() != nil || entry.write(z, root) != nil {
			// Never finish a partial archive as a successful HTTP response.
			panic(http.ErrAbortHandler)
		}
	}
	if z.Close() != nil {
		panic(http.ErrAbortHandler)
	}
}

type archiveEntry struct {
	path   string // Empty for directory entries.
	header *zip.FileHeader
}

// Freeze only metadata. The length calculation and the writer must use the
// same list even when a file is added while the archive is being sent.
func (a archiveRequest) plan(ctx context.Context, root *os.Root) ([]archiveEntry, error) {
	var entries []archiveEntry
	add := func(path, name string) error {
		st, err := root.Lstat(path)
		if err != nil || !st.Mode().IsRegular() {
			return os.ErrNotExist
		}
		h, err := zip.FileInfoHeader(st)
		if err != nil {
			return err
		}
		h.Name, h.Method = name, zip.Store
		entries = append(entries, archiveEntry{path, h})
		return nil
	}
	if a.Folder == "" {
		for _, name := range a.Names {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			if err := add(name, name); err != nil {
				return nil, err
			}
		}
		return entries, nil
	}
	err := fs.WalkDir(root.FS(), ".", func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		name := a.Folder
		if path != "." {
			if !validName(entry.Name()) || entry.Type()&os.ModeSymlink != 0 {
				if entry.IsDir() {
					return fs.SkipDir
				}
				return nil
			}
			name += "/" + path
		}
		if entry.IsDir() {
			entries = append(entries, archiveEntry{header: &zip.FileHeader{Name: name + "/"}})
			return nil
		}
		if !entry.Type().IsRegular() {
			return nil
		}
		return add(path, name)
	})
	return entries, err
}

// zip.Store leaves payload lengths unchanged. Account for archive/zip's
// CreateHeader framing without reading file contents twice or staging a ZIP.
func archiveSize(entries []archiveEntry) int64 {
	const localHeader, centralHeader, endRecord = 30, 46, 22
	var offset, directory int64
	for _, e := range entries {
		h := e.header
		meta := int64(len(h.Name) + len(h.Extra))
		if !h.Modified.IsZero() {
			meta += 9 // extended timestamp in both headers
		}
		size := int64(h.UncompressedSize64)
		var zip64 int64
		if offset >= math.MaxUint32 {
			zip64 += 8 // local header offset
		}
		if size >= math.MaxUint32 {
			zip64 += 16 // stored and original sizes
		}
		if zip64 != 0 {
			directory += 4 + zip64
		}
		directory += centralHeader + meta
		offset += localHeader + meta + size
		if e.path != "" {
			offset += 16 // signed data descriptor with CRC and both sizes
			if size >= math.MaxUint32 {
				offset += 8
			}
		}
	}
	total := offset + directory + endRecord
	if len(entries) >= math.MaxUint16 || offset >= math.MaxUint32 || directory >= math.MaxUint32 {
		total += 56 + 20 // ZIP64 end record and locator
	}
	return total
}

func (e archiveEntry) write(z *zip.Writer, root *os.Root) error {
	if e.path == "" {
		_, err := z.CreateHeader(e.header)
		return err
	}
	st, err := root.Lstat(e.path)
	if err != nil || !st.Mode().IsRegular() || st.Size() != int64(e.header.UncompressedSize64) || !st.ModTime().Equal(e.header.Modified) {
		return os.ErrInvalid
	}
	f, err := root.Open(e.path)
	if err != nil {
		return err
	}
	defer f.Close()
	dst, err := z.CreateHeader(e.header)
	if err != nil {
		return err
	}
	_, err = io.CopyN(dst, f, st.Size())
	return err
}

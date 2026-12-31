package main

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"
)

type Entry struct {
	Name  string `json:"name"`
	Dir   bool   `json:"dir"`
	Size  int64  `json:"size"`
	Time  int64  `json:"time"`
	Image bool   `json:"image"`
}

var images = map[string]string{
	".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".png": "image/png",
	".webp": "image/webp", ".gif": "image/gif", ".avif": "image/avif", ".bmp": "image/bmp",
}

func validName(n string) bool {
	return n != "" && utf8.ValidString(n) && !strings.HasPrefix(n, ".") &&
		!strings.ContainsAny(n, `/\:*?"<>|`+"\x00\r\n") && !strings.HasSuffix(n, ".") &&
		!strings.HasSuffix(n, " ") && filepath.IsLocal(n)
}

// Resolve only existing directories under the selected share. Never join user
// input to the absolute host path when opening files for the browser.
func directory(base, rel string) (*os.Root, error) {
	return openDirectory(base, rel, false)
}

func openDirectory(base, rel string, create bool) (*os.Root, error) {
	if rel != "" {
		for _, name := range strings.Split(rel, "/") {
			if !validName(name) {
				return nil, fs.ErrInvalid
			}
		}
	}
	root, err := os.OpenRoot(base)
	if err != nil {
		return nil, err
	}
	if rel == "" {
		return root, nil
	}
	for _, name := range strings.Split(rel, "/") {
		st, err := root.Lstat(name)
		if create && errors.Is(err, fs.ErrNotExist) {
			if err = root.Mkdir(name, 0700); err == nil || errors.Is(err, fs.ErrExist) {
				st, err = root.Lstat(name)
			}
		}
		if err != nil || !st.IsDir() || st.Mode()&os.ModeSymlink != 0 {
			root.Close()
			return nil, fs.ErrNotExist
		}
		next, err := root.OpenRoot(name)
		root.Close()
		if err != nil {
			return nil, err
		}
		root = next
	}
	return root, nil
}

func listing(base, rel string) ([]Entry, error) {
	root, err := directory(base, rel)
	if err != nil {
		return nil, errors.New("目录不可用，请检查共享目录")
	}
	defer root.Close()
	files, err := fs.ReadDir(root.FS(), ".")
	if err != nil {
		return nil, errors.New("无法读取此目录")
	}
	result := make([]Entry, 0, len(files))
	for _, f := range files {
		if !validName(f.Name()) || f.Type()&os.ModeSymlink != 0 {
			continue
		}
		st, err := f.Info()
		if err != nil || (!st.IsDir() && !st.Mode().IsRegular()) {
			continue
		}
		result = append(result, Entry{f.Name(), st.IsDir(), st.Size(), st.ModTime().UnixMilli(), !st.IsDir() && images[strings.ToLower(path.Ext(f.Name()))] != ""})
	}
	sort.SliceStable(result, func(i, j int) bool { return result[i].Time > result[j].Time })
	return result, nil
}

func serveFile(base string, w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	name := q.Get("name")
	if !validName(name) {
		http.NotFound(w, r)
		return
	}
	root, err := directory(base, q.Get("dir"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer root.Close()
	st, err := root.Lstat(name)
	if err != nil || !st.Mode().IsRegular() {
		http.NotFound(w, r)
		return
	}
	f, err := root.Open(name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	w.Header().Set("Cache-Control", "private, no-store")
	ext := strings.ToLower(path.Ext(name))
	kind := images[ext]
	if q.Get("thumb") == "1" {
		if kind == "" || !thumbnail(w, r, f, st) {
			http.NotFound(w, r)
		}
		return
	}
	// iOS can request HEIF originals without advertising them to all browsers.
	if ext == ".heic" || ext == ".heif" {
		kind = "image/" + ext[1:]
	}
	if q.Get("preview") == "1" && kind != "" {
		w.Header().Set("Content-Type", kind)
	} else {
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	}
	http.ServeContent(w, r, name, st.ModTime(), f)
}

type saveOptions struct {
	report func(int64)
	access *writeAccess // Only browser uploads are subject to the share mode.
}

// The hidden file is never listed or downloadable. Windows Rename is not
// exclusive; use a hard link to publish without replacing another upload.
func save(ctx context.Context, base, rel, name string, src io.Reader, size int64, times fileTimes, opts saveOptions) (string, error) {
	if opts.access != nil && opts.access.ctx.Err() != nil {
		return "", errReadOnly
	}
	if !validName(name) {
		return "", errors.New("该文件名不可用，请重命名")
	}
	root, err := directory(base, rel)
	if err != nil {
		return "", errors.New("目标目录不可用")
	}
	defer root.Close()
	tmp := ".airtoss-" + rand.Text() + ".part"
	f, err := root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		return "", errors.New("共享目录不可写")
	}
	defer root.Remove(tmp)
	defer f.Close()
	buf := make([]byte, 256*1024)
	var written int64
	var last time.Time
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		n, readErr := src.Read(buf)
		if opts.access != nil && opts.access.ctx.Err() != nil {
			return "", errReadOnly
		}
		if n > 0 {
			if _, err := f.Write(buf[:n]); err != nil {
				return "", errors.New("写入失败，请检查磁盘空间")
			}
			written += int64(n)
			if opts.report != nil && time.Since(last) > 150*time.Millisecond {
				opts.report(written)
				last = time.Now()
			}
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return "", errors.New("文件传输中断")
		}
	}
	if (size >= 0 && written != size) || ctx.Err() != nil {
		return "", errors.New("传输未完成")
	}
	ext := path.Ext(name)
	preserveTimes(f, written, strings.ToLower(ext), times)
	if err := f.Close(); err != nil || ctx.Err() != nil {
		return "", errors.New("传输未完成")
	}
	if opts.access != nil {
		opts.access.mu.RLock()
		defer opts.access.mu.RUnlock()
		if opts.access.ctx.Err() != nil {
			return "", errReadOnly
		}
	}
	for i := 0; i < 10000; i++ {
		dst := name
		if i > 0 {
			dst = fmt.Sprintf("%s (%d)%s", strings.TrimSuffix(name, ext), i, ext)
		}
		err = root.Link(tmp, dst)
		if err == nil {
			return dst, nil
		}
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		// exFAT and removable drives may not support hard links.
		if err = publishFallback(root, tmp, dst); err == nil {
			return dst, nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return "", errors.New("无法保存文件，请检查文件名和目录权限")
		}
	}
	return "", errors.New("同名文件过多，请重命名")
}

func publishFallback(root *os.Root, tmp, dst string) error {
	reserved, err := root.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	reserved.Close()
	if err := root.Rename(tmp, dst); err != nil {
		root.Remove(dst)
		return err
	}
	return nil
}

package main

import (
	"bytes"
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
	"slices"
	"sort"
	"strings"
	"sync"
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
		if err != nil || !st.IsDir() || isReparse(st) {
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
		if err != nil || isReparse(st) || (!st.IsDir() && !st.Mode().IsRegular()) {
			continue
		}
		result = append(result, Entry{f.Name(), st.IsDir(), st.Size(), st.ModTime().UnixMilli(), !st.IsDir() && images[strings.ToLower(path.Ext(f.Name()))] != ""})
	}
	sort.SliceStable(result, func(i, j int) bool { return result[i].Time > result[j].Time })
	return result, nil
}

func openSharedFile(base, dir, name string) (*os.File, fs.FileInfo, error) {
	if !validName(name) {
		return nil, nil, fs.ErrNotExist
	}
	root, err := directory(base, dir)
	if err != nil {
		return nil, nil, err
	}
	defer root.Close()
	st, err := root.Lstat(name)
	if err != nil || isReparse(st) || !st.Mode().IsRegular() {
		return nil, nil, fs.ErrNotExist
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, nil, err
	}
	st, err = f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		f.Close()
		return nil, nil, fs.ErrNotExist
	}
	return f, st, nil
}

func serveFile(base string, w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	f, st, err := openSharedFile(base, q.Get("dir"), q.Get("name"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	defer f.Close()
	serveOpenedFile(w, r, f, st)
}

func serveOpenedFile(w http.ResponseWriter, r *http.Request, f *os.File, st fs.FileInfo) {
	q := r.URL.Query()
	name := q.Get("name")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	w.Header().Set("Cache-Control", "private, no-store")
	ext := strings.ToLower(path.Ext(name))
	kind := images[ext]
	if q.Get("thumb") == "1" {
		if (kind == "" && !isVideo(ext)) || !thumbnail(w, r, f, st) {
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

type savedFile struct {
	Name      string `json:"name"`
	Duplicate bool   `json:"duplicate"`
	Dir       string `json:"dir,omitempty"`
	FileID    string `json:"fileID,omitempty"`
}

// Equal files always have equal lengths. Serialize only the final comparison
// and publication for a size bucket, never the incoming network stream.
var publishLocks [64]sync.Mutex

func duplicateName(ctx context.Context, root *os.Root, incoming *os.File, name string, size int64, buf []byte, access *writeAccess) string {
	dir, err := root.Open(".")
	if err != nil {
		return ""
	}
	defer dir.Close()
	for {
		entries, err := dir.ReadDir(128)
		for _, item := range entries {
			if ctx.Err() != nil || (access != nil && access.ctx.Err() != nil) {
				return ""
			}
			if !item.Type().IsRegular() || !validName(item.Name()) {
				continue
			}
			st, e := item.Info()
			if e != nil || st.Size() != size || !st.Mode().IsRegular() {
				continue
			}
			other, e := root.Open(item.Name())
			if e != nil {
				continue
			}
			mov := strings.EqualFold(path.Ext(name), ".mov") && strings.EqualFold(path.Ext(item.Name()), ".mov")
			equal := equalFiles(ctx, incoming, other, size, buf, access, mov)
			other.Close()
			if equal {
				current, e := root.Lstat(item.Name())
				if e == nil && current.Mode().IsRegular() && current.Size() == size && current.ModTime().Equal(st.ModTime()) && os.SameFile(st, current) {
					return item.Name()
				}
			}
		}
		if err != nil {
			return ""
		}
	}
}

func equalFiles(ctx context.Context, a, b *os.File, size int64, buf []byte, access *writeAccess, mov bool) bool {
	var fields []movieField
	half := len(buf) / 2
	for off := int64(0); off < size; {
		if ctx.Err() != nil || (access != nil && access.ctx.Err() != nil) {
			return false
		}
		n := min(int64(half), size-off)
		x, y := buf[:n], buf[half:half+int(n)]
		if _, err := a.ReadAt(x, off); err != nil {
			return false
		}
		if _, err := b.ReadAt(y, off); err != nil {
			return false
		}
		if !bytes.Equal(x, y) {
			if !mov {
				return false
			}
			if fields == nil {
				fields = movieExportFields(a, size)
				if len(fields) == 0 || !slices.Equal(fields, movieExportFields(b, size)) {
					return false
				}
			}
			// Only mask the scratch buffers. Never edit either movie on disk.
			for _, field := range fields {
				lo, hi := max(field.begin-off, 0), min(field.end-off, n)
				if lo < hi {
					clear(x[lo:hi])
					clear(y[lo:hi])
				}
			}
			if !bytes.Equal(x, y) {
				return false
			}
		}
		off += n
	}
	return true
}

type saveOptions struct {
	report func(int64)
	access *writeAccess // Only browser uploads are subject to the share mode.
}

// Keep an unpublished transfer open under its original os.Root. Interrupted
// browser uploads can retain this stage without re-opening a client-supplied path.
type stagedFile struct {
	base, dir, name, tmp string
	root                 *os.Root
	file                 *os.File
	written              int64
}

func beginSave(base, dir, name string) (*stagedFile, error) {
	if !validName(name) {
		return nil, errors.New("该文件名不可用，请重命名")
	}
	root, err := directory(base, dir)
	if err != nil {
		return nil, errors.New("目标目录不可用")
	}
	tmp := ".airtoss-" + rand.Text() + ".part"
	activeParts.Store(tmp, true)
	f, err := root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		activeParts.Delete(tmp)
		root.Close()
		return nil, errors.New("共享目录不可写")
	}
	return &stagedFile{base: base, dir: dir, name: name, tmp: tmp, root: root, file: f}, nil
}

func (stage *stagedFile) discard() {
	stage.file.Close()
	stage.root.Remove(stage.tmp)
	stage.root.Close()
	activeParts.Delete(stage.tmp)
}

func save(ctx context.Context, base, rel, name string, src io.Reader, size int64, times fileTimes, opts saveOptions) (savedFile, error) {
	if opts.access != nil && opts.access.ctx.Err() != nil {
		return savedFile{}, errReadOnly
	}
	stage, err := beginSave(base, rel, name)
	if err != nil {
		return savedFile{}, err
	}
	defer stage.discard()
	buf := make([]byte, 256*1024)
	if err := stage.appendBody(ctx, src, size, buf, opts); err != nil {
		return savedFile{}, err
	}
	return stage.publish(ctx, buf, times, opts.access)
}

func (stage *stagedFile) appendBody(ctx context.Context, src io.Reader, size int64, buf []byte, opts saveOptions) error {
	f := stage.file
	var written int64
	var last time.Time
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, readErr := src.Read(buf)
		if opts.access != nil && opts.access.ctx.Err() != nil {
			return errReadOnly
		}
		if n > 0 {
			if _, err := f.Write(buf[:n]); err != nil {
				return errors.New("写入失败，请检查磁盘空间")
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
			return errInterrupted
		}
	}
	if (size >= 0 && written != size) || ctx.Err() != nil {
		return errInterrupted
	}
	stage.written += written
	return nil
}

// Windows Rename is not exclusive. Publish only the fully received file, using
// the same duplicate detection, timestamps and collision rules for every source.
func (stage *stagedFile) publish(ctx context.Context, buf []byte, times fileTimes, access *writeAccess) (savedFile, error) {
	base, rel, name := stage.base, stage.dir, stage.name
	root, tmp, f, written := stage.root, stage.tmp, stage.file, stage.written
	lock := &publishLocks[written%int64(len(publishLocks))]
	lock.Lock()
	defer lock.Unlock()
	duplicate := duplicateName(ctx, root, f, name, written, buf, access)
	ext := path.Ext(name)
	if duplicate == "" {
		preserveTimes(f, written, strings.ToLower(ext), times)
	}
	if err := f.Close(); err != nil || ctx.Err() != nil {
		return savedFile{}, errors.New("传输未完成")
	}
	if access != nil {
		access.mu.RLock()
		defer access.mu.RUnlock()
		if access.ctx.Err() != nil {
			return savedFile{}, errReadOnly
		}
	}
	if duplicate != "" {
		return describeSaved(base, rel, duplicate, true), nil
	}
	for i := 0; i < 10000; i++ {
		dst := name
		if i > 0 {
			dst = fmt.Sprintf("%s (%d)%s", strings.TrimSuffix(name, ext), i, ext)
		}
		err := root.Link(tmp, dst)
		if err == nil {
			return describeSaved(base, rel, dst, false), nil
		}
		if errors.Is(err, fs.ErrExist) {
			continue
		}
		// exFAT and removable drives may not support hard links.
		if err = publishFallback(root, tmp, dst); err == nil {
			return describeSaved(base, rel, dst, false), nil
		}
		if !errors.Is(err, fs.ErrExist) {
			return savedFile{}, errors.New("无法保存文件，请检查文件名和目录权限")
		}
	}
	return savedFile{}, errors.New("同名文件过多，请重命名")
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

package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func isReparse(st os.FileInfo) bool {
	info, ok := st.Sys().(*syscall.Win32FileAttributeData)
	return st.Mode()&os.ModeSymlink != 0 || ok && info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0
}

var activeParts sync.Map
var transferPart = regexp.MustCompile(`^\.airtoss-[A-Z2-7]{26}\.part$`)

func cleanTransfers(base string) {
	if st, err := os.Lstat(base); err != nil || !st.IsDir() || isReparse(st) {
		return
	}
	root, err := os.OpenRoot(base)
	if err != nil {
		return
	}
	defer root.Close()
	cutoff := time.Now().Add(-24 * time.Hour)
	_ = fs.WalkDir(root.FS(), ".", func(path string, e fs.DirEntry, err error) error {
		if err != nil || path == "." {
			return nil
		}
		if e.IsDir() {
			if st, err := e.Info(); err != nil || !validName(e.Name()) || isReparse(st) {
				return fs.SkipDir
			}
			return nil
		}
		if !transferPart.MatchString(e.Name()) {
			return nil
		}
		if _, active := activeParts.Load(e.Name()); active {
			return nil
		}
		name := filepath.FromSlash(path)
		if st, err := root.Lstat(name); err == nil && st.Mode().IsRegular() && !isReparse(st) && st.ModTime().Before(cutoff) {
			_ = root.Remove(name)
		}
		return nil
	})
}

var errGone = errors.New("原文件已移动、删除或替换，请刷新目录")

// A path alone is ambiguous after a share change or a replacement with the same name.
func fileIdentity(f *os.File) string {
	var info windows.ByHandleFileInformation
	if windows.GetFileInformationByHandle(windows.Handle(f.Fd()), &info) != nil {
		return ""
	}
	return fmt.Sprintf("%08x-%08x%08x-%08x%08x", info.VolumeSerialNumber, info.FileIndexHigh, info.FileIndexLow, info.CreationTime.HighDateTime, info.CreationTime.LowDateTime)
}

func describeSaved(base, dir, name string, duplicate bool) savedFile {
	result := savedFile{Name: name, Dir: dir, Duplicate: duplicate}
	if !validName(name) {
		return result
	}
	root, err := directory(base, dir)
	if err != nil {
		return result
	}
	defer root.Close()
	st, err := root.Lstat(name)
	if err != nil || !st.Mode().IsRegular() || isReparse(st) {
		return result
	}
	f, err := root.Open(name)
	if err != nil {
		return result
	}
	defer f.Close()
	result.FileID = fileIdentity(f)
	return result
}

func (d *Desktop) FileTarget(dir, name string) (savedFile, error) {
	t := describeSaved(d.folder(), dir, name, false)
	if t.FileID == "" {
		return savedFile{}, errGone
	}
	return t, nil
}

func (d *Desktop) targetPath(t savedFile) (string, error) {
	base := d.folder()
	if t.FileID == "" || describeSaved(base, t.Dir, t.Name, false).FileID != t.FileID {
		return "", errGone
	}
	return filepath.Join(base, filepath.FromSlash(t.Dir), t.Name), nil
}

// Only bound to the native window. No file management routes are exposed to visitors.
func (d *Desktop) FileAction(t savedFile, action, next string) (string, error) {
	path, err := d.targetPath(t)
	if err != nil {
		return "", err
	}
	from, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return "", errGone
	}
	switch action {
	case "locate":
		return "", selectInExplorer(path)
	case "path":
		return path, nil
	case "open":
		verb, _ := windows.UTF16PtrFromString("open")
		if windows.ShellExecute(0, verb, from, nil, nil, windows.SW_SHOWNORMAL) != nil {
			return "", errors.New("无法打开文件，请检查文件关联")
		}
		return "", nil
	case "rename":
		if !validName(next) {
			return "", errors.New("文件名不可用，请检查名称和后缀")
		}
		if next == t.Name {
			return "", nil
		}
		to, _ := windows.UTF16PtrFromString(filepath.Join(filepath.Dir(path), next))
		// MoveFile, unlike os.Rename on Windows, never replaces an existing target.
		if err := windows.MoveFile(from, to); err != nil {
			return "", errors.New("重命名失败，请检查是否重名或被占用")
		}
		d.log.renamed(t, next)
	case "delete":
		if !recycleFile(path) {
			return "", errors.New("删除已取消或文件被占用")
		}
	default:
		return "", errors.New("未知操作")
	}
	d.queueFiles()
	return "", nil
}

func (l *transferLog) renamed(t savedFile, next string) {
	if l == nil {
		return
	}
	l.mu.Lock()
	changed := false
	for i, entry := range l.items {
		if entry.FileID == t.FileID && entry.Name == t.Name && entry.Dir == t.Dir {
			l.items[i].Name = next
			changed = true
		}
	}
	if changed {
		l.unsaved = writeJSON(l.path, l.items) != nil
	}
	l.mu.Unlock()
	if changed && l.notify != nil {
		l.notify()
	}
}

var shFileOperation = windows.NewLazySystemDLL("shell32.dll").NewProc("SHFileOperationW")

func recycleFile(path string) bool {
	// SHFILEOPSTRUCTW expects a double-NUL terminated list. Prefer recycling;
	// keep Windows' permanent-delete warning on volumes without a Recycle Bin.
	names, err := windows.UTF16FromString(path)
	if err != nil {
		return false
	}
	names = append(names, 0)
	op := struct {
		hwnd     windows.HWND
		function uint32
		from, to *uint16
		flags    uint16
		aborted  int32
		mappings uintptr
		title    *uint16
	}{function: 3, from: &names[0], flags: 0x40 | 0x10 | 0x4000}
	result, _, _ := shFileOperation.Call(uintptr(unsafe.Pointer(&op)))
	runtime.KeepAlive(names)
	return result == 0 && op.aborted == 0
}

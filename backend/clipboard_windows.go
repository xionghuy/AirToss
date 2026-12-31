package main

import (
	"errors"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

var clipboardDLL = windows.NewLazySystemDLL("user32.dll")
var clipboardAvailable = clipboardDLL.NewProc("IsClipboardFormatAvailable")
var openClipboard = clipboardDLL.NewProc("OpenClipboard")
var closeClipboard = clipboardDLL.NewProc("CloseClipboard")
var getClipboardData = clipboardDLL.NewProc("GetClipboardData")
var dragQueryFile = windows.NewLazySystemDLL("shell32.dll").NewProc("DragQueryFileW")

// Explorer places paths in CF_HDROP. Read it only on a desktop paste gesture;
// never consume the shell's cut operation or expose paths through the LAN API.
func (d *Desktop) ClipboardFiles() ([]string, error) {
	const fileDrop = 15
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if available, _, _ := clipboardAvailable.Call(fileDrop); available == 0 {
		return nil, nil
	}
	if opened, _, _ := openClipboard.Call(0); opened == 0 {
		return nil, errors.New("剪贴板正忙，请再试一次")
	}
	defer closeClipboard.Call()
	drop, _, _ := getClipboardData.Call(fileDrop)
	if drop == 0 {
		return nil, nil
	}
	return fileDropPaths(drop)
}

func fileDropPaths(drop uintptr) ([]string, error) {
	count, _, _ := dragQueryFile.Call(drop, 0xffffffff, 0, 0)
	var files []string
	for i := uintptr(0); i < count; i++ {
		length, _, _ := dragQueryFile.Call(drop, i, 0, 0)
		if length == 0 || length > 32767 {
			return nil, errors.New("无法读取剪贴板文件路径")
		}
		buf := make([]uint16, length+1)
		n, _, _ := dragQueryFile.Call(drop, i, uintptr(unsafe.Pointer(&buf[0])), length+1)
		if n != length {
			return nil, errors.New("无法读取剪贴板文件路径")
		}
		files = append(files, windows.UTF16ToString(buf))
	}
	return files, nil
}

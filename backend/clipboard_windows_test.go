package main

import (
	"reflect"
	"strings"
	"testing"
	"unicode/utf16"
	"unsafe"

	"golang.org/x/sys/windows"
)

// A private DROPFILES block exercises the real shell parser without changing
// the user's clipboard. Include a directory and a long Unicode file name.
func TestFileDropPaths(t *testing.T) {
	paths := []string{`C:\目录\带 空格的文件.txt`, `D:\备份`, `C:\` + strings.Repeat(`子目录\`, 75) + `图.jpg`}
	data := utf16.Encode([]rune(strings.Join(paths, "\x00") + "\x00\x00"))
	kernel := windows.NewLazySystemDLL("kernel32.dll")
	h, _, err := kernel.NewProc("GlobalAlloc").Call(0x40, uintptr(20+2*len(data)))
	if h == 0 {
		t.Fatal(err)
	}
	defer kernel.NewProc("GlobalFree").Call(h)
	// GMEM_FIXED returns a pointer. Write the test buffer with the Win32 API.
	block := make([]uint16, 10+len(data))
	block[0], block[8] = 20, 1
	copy(block[10:], data)
	kernel.NewProc("RtlMoveMemory").Call(h, uintptr(unsafe.Pointer(&block[0])), uintptr(len(block)*2))
	got, err := fileDropPaths(h)
	if err != nil || !reflect.DeepEqual(got, paths) {
		t.Fatal(got, err)
	}
}

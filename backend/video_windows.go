package main

import (
	"encoding/binary"
	"image"

	"io"
	"os"
	"runtime"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

func isVideo(ext string) bool {
	switch ext {
	case ".mp4", ".m4v", ".mov", ".avi", ".mkv", ".webm", ".wmv", ".3gp", ".mpg", ".mpeg":
		return true
	}
	return false
}

// Read only the movie header, even if the video payload precedes moov.
func movieDuration(r io.ReaderAt, size int64) int64 {
	box := movieChild(movieChild(io.NewSectionReader(r, 0, size), "moov"), "mvhd")
	if box == nil {
		return 0
	}
	var h [32]byte
	if _, err := box.ReadAt(h[:20], 0); err != nil {
		return 0
	}
	scale, ticks := binary.BigEndian.Uint32(h[12:]), uint64(binary.BigEndian.Uint32(h[16:]))
	switch h[0] {
	case 0:
		if ticks == 0xffffffff {
			return 0
		}
	case 1:
		if _, err := box.ReadAt(h[20:], 20); err != nil {
			return 0
		}
		scale, ticks = binary.BigEndian.Uint32(h[20:]), binary.BigEndian.Uint64(h[24:])
	default:
		return 0
	}
	if scale == 0 || ticks == 0 || ticks/uint64(scale) > 86400*365 {
		return 0
	}
	return max(1, int64(ticks/uint64(scale)))
}

var (
	mfPlatform   = windows.NewLazySystemDLL("mfplat.dll")
	mfStart      = mfPlatform.NewProc("MFStartup")
	mfStop       = mfPlatform.NewProc("MFShutdown")
	mfAttributes = mfPlatform.NewProc("MFCreateAttributes")
	mfMediaType  = mfPlatform.NewProc("MFCreateMediaType")
	mfOpen       = windows.NewLazySystemDLL("mfreadwrite.dll").NewProc("MFCreateSourceReaderFromURL")
)

// COM method slots from mfobjects.h and mfreadwrite.h. All objects live on
// the worker thread until the frame is copied; the cache holds only JPEGs.
type mfObject struct{ table *[42]uintptr }

func (o *mfObject) release() { syscall.SyscallN(o.table[2], uintptr(unsafe.Pointer(o))) }

func (o *mfObject) setGUID(key, value string) bool {
	k, _ := windows.GUIDFromString(key)
	v, _ := windows.GUIDFromString(value)
	hr, _, _ := syscall.SyscallN(o.table[24], uintptr(unsafe.Pointer(o)), uintptr(unsafe.Pointer(&k)), uintptr(unsafe.Pointer(&v)))
	return int32(hr) >= 0
}

func videoThumbnail(file *os.File, size int64) thumbResult {
	result := thumbResult{seconds: movieDuration(file, size)}
	if mfStart.Find() != nil || mfOpen.Find() != nil {
		return result
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := windows.CoInitializeEx(0, windows.COINIT_MULTITHREADED); err != nil && err != syscall.Errno(1) {
		return result
	}
	defer windows.CoUninitialize()
	if hr, _, _ := mfStart.Call(0x20070, 0); int32(hr) < 0 {
		return result
	}
	defer mfStop.Call()
	path, err := windows.UTF16PtrFromString(file.Name())
	if err != nil {
		return result
	}
	var attrs, reader, media *mfObject
	if hr, _, _ := mfAttributes.Call(uintptr(unsafe.Pointer(&attrs)), 1); int32(hr) < 0 {
		return result
	}
	defer attrs.release()
	processing, _ := windows.GUIDFromString("{fb394f3d-ccf1-42ee-bbb3-f9b845d5681d}")
	// MF_SOURCE_READER_ENABLE_VIDEO_PROCESSING enables RGB conversion.
	if hr, _, _ := syscall.SyscallN(attrs.table[21], uintptr(unsafe.Pointer(attrs)), uintptr(unsafe.Pointer(&processing)), 1); int32(hr) < 0 {
		return result
	}
	if hr, _, _ := mfOpen.Call(uintptr(unsafe.Pointer(path)), uintptr(unsafe.Pointer(attrs)), uintptr(unsafe.Pointer(&reader))); int32(hr) < 0 {
		return result
	}
	defer reader.release()
	if result.seconds == 0 {
		result.seconds = reader.duration()
	}
	if hr, _, _ := mfMediaType.Call(uintptr(unsafe.Pointer(&media))); int32(hr) < 0 {
		return result
	}
	defer media.release()
	// MF_MT_MAJOR_TYPE = Video, MF_MT_SUBTYPE = RGB32.
	if !media.setGUID("{48eba18e-f8c9-4687-bf11-0a74c9f96a8f}", "{73646976-0000-0010-8000-00aa00389b71}") ||
		!media.setGUID("{f7e34c9a-42e8-4714-b74b-cb29d72c35e5}", "{00000016-0000-0010-8000-00aa00389b71}") {
		return result
	}
	const video = 0xfffffffc // MF_SOURCE_READER_FIRST_VIDEO_STREAM
	if hr, _, _ := syscall.SyscallN(reader.table[7], uintptr(unsafe.Pointer(reader)), video, 0, uintptr(unsafe.Pointer(media))); int32(hr) < 0 {
		return result
	}
	var format *mfObject
	if hr, _, _ := syscall.SyscallN(reader.table[6], uintptr(unsafe.Pointer(reader)), video, uintptr(unsafe.Pointer(&format))); int32(hr) < 0 {
		return result
	}
	defer format.release()
	dimensions, _ := windows.GUIDFromString("{1652c33d-d6b2-4012-b834-72030849a37d}")
	var frameSize uint64
	if hr, _, _ := syscall.SyscallN(format.table[8], uintptr(unsafe.Pointer(format)), uintptr(unsafe.Pointer(&dimensions)), uintptr(unsafe.Pointer(&frameSize))); int32(hr) < 0 {
		return result
	}
	width, height := int(frameSize>>32), int(uint32(frameSize))
	if width <= 0 || height <= 0 || width > 16000000/height {
		return result
	}
	strideKey, _ := windows.GUIDFromString("{644b4e48-1e02-4516-b0eb-c01ca9d49ac6}")
	stride := int32(-width * 4)
	syscall.SyscallN(format.table[7], uintptr(unsafe.Pointer(format)), uintptr(unsafe.Pointer(&strideKey)), uintptr(unsafe.Pointer(&stride)))
	for range 8 {
		var flags uint32
		var sample *mfObject
		hr, _, _ := syscall.SyscallN(reader.table[9], uintptr(unsafe.Pointer(reader)), video, 0, 0, uintptr(unsafe.Pointer(&flags)), 0, uintptr(unsafe.Pointer(&sample)))
		if int32(hr) < 0 {
			break
		}
		if sample != nil {
			defer sample.release()
			result.data = sample.frame(width, height, int(stride))
			break
		}
		if flags&3 != 0 {
			break
		}
	}
	return result
}

func (reader *mfObject) duration() int64 {
	key, _ := windows.GUIDFromString("{6c990d33-bb8e-477a-8598-0d5d96fcd88a}") // MF_PD_DURATION
	var v struct {
		kind         uint16
		reserved     [3]uint16
		value, extra uint64
	}
	hr, _, _ := syscall.SyscallN(reader.table[12], uintptr(unsafe.Pointer(reader)), 0xffffffff, uintptr(unsafe.Pointer(&key)), uintptr(unsafe.Pointer(&v)))
	if int32(hr) < 0 || v.kind != 21 || v.value == 0 {
		return 0
	}
	return max(1, int64(v.value/10000000))
}

func (sample *mfObject) frame(w, h, stride int) []byte {
	var buffer *mfObject
	if hr, _, _ := syscall.SyscallN(sample.table[41], uintptr(unsafe.Pointer(sample)), uintptr(unsafe.Pointer(&buffer))); int32(hr) < 0 {
		return nil
	}
	defer buffer.release()
	var pixels *byte
	var length uint32
	if hr, _, _ := syscall.SyscallN(buffer.table[3], uintptr(unsafe.Pointer(buffer)), uintptr(unsafe.Pointer(&pixels)), 0, uintptr(unsafe.Pointer(&length))); int32(hr) < 0 {
		return nil
	}
	defer syscall.SyscallN(buffer.table[4], uintptr(unsafe.Pointer(buffer)))
	pitch := max(stride, -stride)
	if pixels == nil || pitch < w*4 || pitch*h > int(length) {
		return nil
	}
	src := unsafe.Slice(pixels, pitch*h)
	// Sample into a small centered crop instead of allocating a full 4K RGBA copy.
	dst := image.NewRGBA(image.Rect(0, 0, 256, 256))
	side := min(w, h)
	for y := range 256 {
		row := (h-side)/2 + y*side/256
		if stride < 0 {
			row = h - 1 - row
		}
		for x := range 256 {
			offset := row*pitch + ((w-side)/2+x*side/256)*4
			p := dst.Pix[(y*256+x)*4:]
			p[0], p[1], p[2], p[3] = src[offset+2], src[offset+1], src[offset], 255
		}
	}
	return encodeThumbnail(dst)
}

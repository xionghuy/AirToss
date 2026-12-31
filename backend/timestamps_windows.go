package main

import (
	"io"
	"os"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/bep/imagemeta"
	"golang.org/x/sys/windows"
)

type fileTimes struct {
	created, modified time.Time
}

func uploadTimes(value string) fileTimes {
	ms, err := strconv.ParseInt(value, 10, 64)
	if err != nil || ms <= 0 {
		return fileTimes{}
	}
	return fileTimes{modified: time.UnixMilli(ms)}
}

func localTimes(st os.FileInfo) fileTimes {
	t := fileTimes{modified: st.ModTime()}
	if data, ok := st.Sys().(*syscall.Win32FileAttributeData); ok {
		t.created = time.Unix(0, data.CreationTime.Nanoseconds())
	}
	return t
}

// Keep the conversion to Windows FILETIME within the range of UnixNano.
func firstTime(candidates ...time.Time) time.Time {
	for _, t := range candidates {
		if t.Year() >= 1678 && t.Year() <= 2261 {
			return t
		}
	}
	return time.Time{}
}

// Set timestamps on the private temporary file, before publishing it. Never
// reopen a public filename or change the source file on a local import.
func preserveTimes(f *os.File, size int64, ext string, source fileTimes) {
	var media fileTimes
	r := io.NewSectionReader(f, 0, size)
	if format, ok := photoFormats[ext]; ok {
		media = photoTimes(r, format)
	} else {
		switch ext {
		case ".mov", ".mp4", ".m4v", ".3gp", ".3g2":
			media = movieTimes(r)
		}
	}
	created := firstTime(media.created, media.modified, source.created, source.modified)
	modified := firstTime(source.modified, media.modified, media.created, source.created)
	if created.IsZero() {
		return // No usable dates: leave Windows' normal creation/write times.
	}
	c := windows.NsecToFiletime(created.UnixNano())
	m := windows.NsecToFiletime(modified.UnixNano())
	// Some network volumes allow last-write time changes but not creation time.
	handle := windows.Handle(f.Fd())
	if windows.SetFileTime(handle, &c, nil, &m) != nil {
		_ = windows.SetFileTime(handle, nil, nil, &m)
	}
}

var photoFormats = map[string]imagemeta.ImageFormat{
	".jpeg": imagemeta.JPEG, ".jpg": imagemeta.JPEG, ".png": imagemeta.PNG,
	".heic": imagemeta.HEIF, ".heif": imagemeta.HEIF, ".avif": imagemeta.AVIF,
	".webp": imagemeta.WebP, ".tif": imagemeta.TIFF, ".tiff": imagemeta.TIFF,
	".dng": imagemeta.DNG,
}

func photoTimes(r io.ReadSeeker, format imagemeta.ImageFormat) fileTimes {
	tags := make(map[string]string)
	// Only read EXIF. In particular, don't decode the image or rewrite metadata.
	_, _ = imagemeta.Decode(imagemeta.Options{
		R: r, ImageFormat: format, Sources: imagemeta.EXIF, Timeout: 2 * time.Second,
		ShouldHandleTag: func(t imagemeta.TagInfo) bool {
			return strings.HasPrefix(t.Namespace, "IFD0") &&
				(strings.Contains(t.Tag, "Date") || strings.Contains(t.Tag, "Time"))
		},
		HandleTag: func(t imagemeta.TagInfo) error {
			if value, ok := t.Value.(string); ok {
				tags[t.Tag] = strings.TrimSpace(value)
			}
			return nil
		},
	})
	read := func(key, suffix string) time.Time {
		const layout = "2006:01:02 15:04:05"
		value := tags[key]
		if sub := tags["SubSecTime"+suffix]; sub != "" && strings.Trim(sub, "0123456789") == "" {
			value += "." + sub
		}
		if zone := tags["OffsetTime"+suffix]; zone != "" {
			if t, err := time.Parse(layout+"Z07:00", value+zone); err == nil {
				return t
			}
		}
		t, _ := time.ParseInLocation(layout, value, time.Local)
		return t
	}
	return fileTimes{
		created:  firstTime(read("DateTimeOriginal", "Original"), read("CreateDate", "Digitized")),
		modified: read("ModifyDate", ""),
	}
}

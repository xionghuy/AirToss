package main

import (
	"encoding/binary"
	"io"
	"iter"
	"strings"
	"time"
)

// Walk one level of QuickTime/ISO boxes by offset. Even when moov follows
// several GB of video, the mdat payload is never loaded into memory.
func boxes(r *io.SectionReader, start int64) iter.Seq2[string, *io.SectionReader] {
	return func(yield func(string, *io.SectionReader) bool) {
		// Keep children relative to the same reader so Outer reports file offsets.
		source, base, _ := r.Outer()
		var header [16]byte
		for n, pos := 0, start; n < 4096 && pos < r.Size(); n++ {
			if _, err := r.ReadAt(header[:8], pos); err != nil {
				return
			}
			length := int64(binary.BigEndian.Uint32(header[:4]))
			head := int64(8)
			switch length {
			case 0:
				length = r.Size() - pos
			case 1:
				if _, err := r.ReadAt(header[8:], pos+8); err != nil {
					return
				}
				length = int64(binary.BigEndian.Uint64(header[8:]))
				head = 16
			}
			if length < head || length > r.Size()-pos {
				return
			}
			if !yield(string(header[4:8]), io.NewSectionReader(source, base+pos+head, length-head)) {
				return
			}
			pos += length
		}
	}
}

func movieTimes(r *io.SectionReader) fileTimes {
	for kind, movie := range boxes(r, 0) {
		if kind != "moov" {
			continue
		}
		var header fileTimes
		var recorded time.Time
		for name, box := range boxes(movie, 0) {
			switch name {
			case "mvhd":
				header = movieHeader(box)
			case "meta":
				recorded = firstTime(appleDate(box), recorded)
			case "udta":
				for key, item := range boxes(box, 0) {
					if key == "meta" {
						recorded = firstTime(recorded, appleDate(item))
					}
				}
			}
		}
		header.created = firstTime(recorded, header.created)
		return header
	}
	return fileTimes{}
}

func movieHeader(r io.Reader) fileTimes {
	var data [20]byte
	if _, err := io.ReadFull(r, data[:12]); err != nil {
		return fileTimes{}
	}
	// QuickTime uses seconds since 1904-01-01 UTC. Zero means unspecified.
	stamp := func(sec uint64) time.Time {
		if sec == 0 || sec > 1<<34 {
			return time.Time{}
		}
		return time.Unix(int64(sec)-2082844800, 0).UTC()
	}
	switch data[0] {
	case 0:
		return fileTimes{stamp(uint64(binary.BigEndian.Uint32(data[4:]))), stamp(uint64(binary.BigEndian.Uint32(data[8:])))}
	case 1:
		if _, err := io.ReadFull(r, data[12:]); err == nil {
			return fileTimes{stamp(binary.BigEndian.Uint64(data[4:])), stamp(binary.BigEndian.Uint64(data[12:]))}
		}
	}
	return fileTimes{}
}

// iPhone stores com.apple.quicktime.creationdate as a numbered ilst entry.
// Its timezone-aware recording date is preferable to the movie export date.
func appleDate(meta *io.SectionReader) time.Time {
	var flags [4]byte
	if _, err := meta.ReadAt(flags[:], 0); err != nil {
		return time.Time{}
	}
	start := int64(0)
	if flags == [4]byte{} {
		start = 4 // ISO full box; classic QuickTime omits version and flags.
	}
	var index uint32
	var list *io.SectionReader
	for kind, box := range boxes(meta, start) {
		switch kind {
		case "keys":
			var i uint32
			for ns, key := range boxes(box, 8) {
				i++
				const field = "com.apple.quicktime.creationdate"
				if ns == "mdta" && key.Size() == int64(len(field)) {
					var b [len(field)]byte
					if _, err := io.ReadFull(key, b[:]); err == nil && string(b[:]) == field {
						index = i
						break
					}
				}
			}
		case "ilst":
			list = box
		}
	}
	if list == nil {
		return time.Time{}
	}
	for key, item := range boxes(list, 0) {
		if key != "\xa9day" && (index == 0 || binary.BigEndian.Uint32([]byte(key)) != index) {
			continue
		}
		for kind, data := range boxes(item, 0) {
			if kind != "data" || data.Size() <= 8 || data.Size() > 96 {
				continue
			}
			value := make([]byte, data.Size()-8)
			if _, err := data.ReadAt(value, 8); err != nil {
				continue
			}
			for _, layout := range []string{time.RFC3339, "2006-01-02T15:04:05Z0700", "2006-01-02T15:04:05"} {
				if t, err := time.ParseInLocation(layout, strings.Trim(string(value), "\x00 "), time.Local); err == nil {
					return t
				}
			}
		}
	}
	return time.Time{}
}

package main

import (
	"encoding/binary"
	"io"
)

// A new iPhone export can change QuickTime header dates and the private
// encoder data preceding the first AVC picture. Match only known fields at
// parsed offsets; the rest of the file (including the edit list, recording
// date, audio and every coded picture) must still match byte for byte.
type movieField struct{ begin, end int64 }

func movieChild(parent *io.SectionReader, name string) *io.SectionReader {
	if parent != nil {
		for kind, box := range boxes(parent, 0) {
			if kind == name {
				return box
			}
		}
	}
	return nil
}

func movieExportFields(src io.ReaderAt, size int64) []movieField {
	r := io.NewSectionReader(src, 0, size)
	var brand [12]byte
	if _, err := r.ReadAt(brand[:], 0); err != nil || string(brand[4:]) != "ftypqt  " {
		return nil
	}
	movie, media := movieChild(r, "moov"), movieChild(r, "mdat")
	if movie == nil || media == nil || media.Size() == 0 {
		return nil
	}
	var fields []movieField
	addDates := func(box *io.SectionReader) bool {
		if box == nil {
			return false
		}
		var version [1]byte
		if _, err := box.ReadAt(version[:], 0); err != nil || version[0] > 1 {
			return false
		}
		length := int64(8) << version[0]
		if box.Size() < 4+length+8 {
			return false
		}
		_, pos, _ := box.Outer()
		fields = append(fields, movieField{pos + 4, pos + 4 + length})
		return true
	}
	if !addDates(movieChild(movie, "mvhd")) {
		return nil
	}
	video := false
	for kind, track := range boxes(movie, 0) {
		if kind != "trak" {
			continue
		}
		mdia := movieChild(track, "mdia")
		if len(fields) > 128 || !addDates(movieChild(track, "tkhd")) || !addDates(movieChild(mdia, "mdhd")) {
			return nil
		}
		handler := movieChild(mdia, "hdlr")
		var typ [4]byte
		if handler == nil {
			return nil
		}
		if _, err := handler.ReadAt(typ[:], 8); err != nil {
			return nil
		}
		if string(typ[:]) != "vide" {
			continue
		}
		video = true
		table := movieChild(movieChild(mdia, "minf"), "stbl")
		if field, ok := avcExportField(table, media); ok {
			fields = append(fields, field)
		}
	}
	if !video {
		return nil
	}
	return fields
}

// Only the first length-prefixed NAL in the video track may qualify. Never
// scan compressed audio or video for a byte pattern that resembles metadata.
func avcExportField(table, media *io.SectionReader) (movieField, bool) {
	desc := movieChild(table, "stsd")
	if desc == nil {
		return movieField{}, false
	}
	var avc *io.SectionReader
	for kind, sample := range boxes(desc, 8) {
		if kind == "avc1" {
			for name, child := range boxes(sample, 78) {
				if name == "avcC" {
					avc = child
					break
				}
			}
		}
		break
	}
	var config [5]byte
	if avc == nil {
		return movieField{}, false
	}
	if _, err := avc.ReadAt(config[:], 0); err != nil || config[0] != 1 || config[4]&3 != 3 {
		return movieField{}, false
	}
	offsets := movieChild(table, "stco")
	width := 4
	if offsets == nil {
		offsets = movieChild(table, "co64")
		width = 8
	}
	var entry [12]byte
	if offsets == nil {
		return movieField{}, false
	}
	if _, err := offsets.ReadAt(entry[:4+width], 4); err != nil || binary.BigEndian.Uint32(entry[:4]) == 0 {
		return movieField{}, false
	}
	pos := int64(binary.BigEndian.Uint32(entry[4:]))
	if width == 8 {
		pos = int64(binary.BigEndian.Uint64(entry[4:]))
	}
	_, base, _ := media.Outer()
	if pos < base {
		return movieField{}, false
	}
	// H.264 user_data_unregistered (SEI type 5). Match the observed UUID and
	// field framing, including emulation-prevention bytes. Don't ignore any
	// other SEI messages or arbitrary bytes in the first video sample.
	const uuid = "\x47\x56\x4a\xdc\x5c\x4c\x43\x3f\x94\xef\xc5\x11\x3c\xd1\x43\xa8"
	var data [4 + 53]byte
	if _, err := media.ReadAt(data[:], pos-base); err != nil || binary.BigEndian.Uint32(data[:]) != 53 ||
		string(data[4:7]) != "\x06\x05\x2d" || string(data[7:23]) != uuid || data[23] != 1 || data[56] != 0x80 {
		return movieField{}, false
	}
	// Only the low three bytes between these markers are export-dependent.
	if string(data[40:48]) != "\x0b\x00\x00\x03\x00\x00\x03\x00" || data[51] != 0x0c {
		return movieField{}, false
	}
	return movieField{pos + 48, pos + 51}, true
}

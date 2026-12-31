package main

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

// Minimal QuickTime layout with separate sound, AVC metadata and picture
// payloads. Offsets are derived from the layout, not from a real user's file.
func exportFixture(stamp uint32, version byte, padding int) []byte {
	box := func(kind string, payload ...[]byte) []byte {
		data := bytes.Join(payload, nil)
		header := binary.BigEndian.AppendUint32(nil, uint32(8+len(data)))
		return append(append(header, kind...), data...)
	}
	header := make([]byte, 32)
	header[0] = version
	if version == 1 {
		binary.BigEndian.PutUint64(header[4:], uint64(stamp))
		binary.BigEndian.PutUint64(header[12:], uint64(stamp+1))
	} else {
		binary.BigEndian.PutUint32(header[4:], stamp)
		binary.BigEndian.PutUint32(header[8:], stamp+1)
	}
	ftyp := box("ftyp", []byte("qt  \x00\x00\x00\x00qt  "))
	lead := box("free", make([]byte, padding))
	sound := []byte("test audio")
	sei := []byte("\x06\x05\x2d\x47\x56\x4a\xdc\x5c\x4c\x43\x3f\x94\xef\xc5\x11\x3c\xd1\x43\xa8\x01\x00\x00\x03\x00\x06\x03\x00\x00\x03\x00\x03\x02\x01\xa7\x24\x00\x0b\x00\x00\x03\x00\x00\x03\x00\x00\x1a\xf4\x0c\x03\x91\x48\x01\x80")
	sei[46] = byte(stamp)
	mdat := box("mdat", sound, binary.BigEndian.AppendUint32(nil, uint32(len(sei))), sei, []byte("\x00\x00\x00\x08\x65picture"))
	off := uint32(len(ftyp) + len(lead) + 8 + len(sound))
	offsets := box("stco", []byte{0, 0, 0, 0, 0, 0, 0, 1}, binary.BigEndian.AppendUint32(nil, off))
	sample := box("avc1", make([]byte, 78), box("avcC", []byte{1, 100, 0, 42, 255}))
	desc := box("stsd", []byte{0, 0, 0, 0, 0, 0, 0, 1}, sample)
	mdia := box("mdia", box("mdhd", header), box("hdlr", make([]byte, 8), []byte("vide")), box("minf", box("stbl", desc, offsets)))
	moov := box("moov", box("mvhd", header), box("trak", box("tkhd", header), mdia), box("udta", []byte("recording-date")))
	return bytes.Join([][]byte{ftyp, lead, mdat, moov}, nil)
}

func TestMovieExportDuplicate(t *testing.T) {
	for _, version := range []byte{0, 1} {
		dir := t.TempDir()
		put := func(name string, p []byte) savedFile {
			t.Helper()
			f, err := save(t.Context(), dir, "", name, bytes.NewReader(p), int64(len(p)), fileTimes{}, saveOptions{})
			if err != nil {
				t.Fatal(err)
			}
			return f
		}
		first := exportFixture(100, version, 131072-95)
		repeat := exportFixture(120, version, 131072-95)
		put("clip.MOV", first)
		if f := put("again.mov", repeat); !f.Duplicate || f.Name != "clip.MOV" {
			t.Fatalf("missed export: %+v", f)
		}
		data, err := os.ReadFile(filepath.Join(dir, "clip.MOV"))
		if err != nil || !bytes.Equal(data, first) {
			t.Fatal("original changed")
		}
		for _, key := range []string{"audio", "picture", "recording-date", "\x47\x56\x4a\xdc", "\x91\x48\x01\x80"} {
			changed := bytes.Clone(repeat)
			i := bytes.Index(changed, []byte(key))
			if i < 0 {
				t.Fatal("fixture", key)
			}
			changed[i] ^= 1
			if f := put("clip.mov", changed); f.Duplicate {
				t.Fatalf("incorrectly dropped change in %q", key)
			}
		}
		if f := put("clip.bin", repeat); f.Duplicate {
			t.Fatal("unexpected movie handling for other file types")
		}
	}
}

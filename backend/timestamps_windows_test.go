package main

import (
	"bytes"
	"encoding/binary"
	"image"
	"image/jpeg"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/bep/imagemeta"
)

func TestSavedTimes(t *testing.T) {
	shot := time.Date(2022, 5, 25, 17, 57, 30, 0, time.FixedZone("", 8*3600))
	edited := time.Date(2024, 4, 14, 11, 35, 10, 123000000, time.UTC)
	var original, photo bytes.Buffer
	if err := jpeg.Encode(&original, image.NewGray(image.Rect(0, 0, 2, 2)), nil); err != nil {
		t.Fatal(err)
	}
	if err := imagemeta.Write(imagemeta.WriteOptions{
		R: &original, W: &photo, ImageFormat: imagemeta.JPEG, Meta: imagemeta.Meta{Date: shot},
	}); err != nil {
		t.Fatal(err)
	}
	check := func(name string, data []byte, source fileTimes, created, modified time.Time) {
		t.Helper()
		dir := t.TempDir()
		stored, err := save(t.Context(), dir, "", name, bytes.NewReader(data), int64(len(data)), source, saveOptions{})
		if err != nil {
			t.Fatal(err)
		}
		p := filepath.Join(dir, stored.Name)
		st, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		actual := localTimes(st)
		if !actual.created.Equal(created) || !actual.modified.Equal(modified) {
			t.Errorf("%s: created %v, modified %v; expected %v, %v", stored.Name, actual.created, actual.modified, created, modified)
		}
		if got, err := os.ReadFile(p); err != nil || !bytes.Equal(got, data) {
			t.Fatalf("file changed: %v", err)
		}
	}
	check("photo.JPEG", photo.Bytes(), fileTimes{modified: edited}, shot, edited)
	check("photo.JPEG", photo.Bytes(), fileTimes{}, shot, shot)
	check("file.txt", []byte("hello"), fileTimes{modified: edited}, edited, edited)

	// A movie's export time may be years later than its original recording.
	box := func(key, body string) string {
		return string(binary.BigEndian.AppendUint32(nil, uint32(len(body)+8))) + key + body
	}
	header := make([]byte, 20)
	header[0] = 1
	binary.BigEndian.PutUint64(header[4:], uint64(edited.Unix()+2082844800))
	mvhd := box("mvhd", string(header))
	keys := box("keys", "\x00\x00\x00\x00\x00\x00\x00\x01"+box("mdta", "com.apple.quicktime.creationdate"))
	date := box("data", "\x00\x00\x00\x01\x00\x00\x00\x00"+"2022-05-25T17:57:30+0800")
	meta := box("meta", keys+box("ilst", box("\x00\x00\x00\x01", date)))
	check("video.MOV", []byte(box("mdat", "video")+box("moov", mvhd+meta)), fileTimes{modified: edited}, shot, edited)
	check("movie.mp4", []byte(box("moov", mvhd)), fileTimes{}, edited.Truncate(time.Second), edited.Truncate(time.Second))
}

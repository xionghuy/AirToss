package main

import (
	"bytes"
	"image"
	"image/color"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	_ "golang.org/x/image/bmp"
	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

type thumbResult struct {
	data    []byte
	seconds int64
}
type thumbKey struct {
	path           string
	size, modified int64
}

var thumbs = struct {
	sync.Mutex
	data  map[thumbKey]thumbResult
	slots chan struct{}
}{data: make(map[thumbKey]thumbResult), slots: make(chan struct{}, 2)}

func thumbnail(w http.ResponseWriter, r *http.Request, file *os.File, st os.FileInfo) bool {
	key := thumbKey{file.Name(), st.Size(), st.ModTime().UnixNano()}
	thumbs.Lock()
	result, ok := thumbs.data[key]
	thumbs.Unlock()
	if !ok {
		select {
		case thumbs.slots <- struct{}{}:
		case <-r.Context().Done():
			return false
		}
		if isVideo(strings.ToLower(filepath.Ext(file.Name()))) {
			result = videoThumbnail(file, st.Size())
		} else {
			result.data = makeThumbnail(file, st.Size())
		}
		<-thumbs.slots
		thumbs.Lock()
		if len(thumbs.data) >= 256 {
			for k := range thumbs.data {
				delete(thumbs.data, k)
				break
			}
		}
		thumbs.data[key] = result
		thumbs.Unlock()
	}
	if result.seconds > 0 {
		w.Header().Set("X-AirToss-Duration", strconv.FormatInt(result.seconds, 10))
	}
	data := result.data
	if len(data) == 0 {
		return false
	}
	w.Header().Set("Content-Type", "image/jpeg")
	http.ServeContent(w, r, "thumbnail.jpg", st.ModTime(), bytes.NewReader(data))
	return true
}

func makeThumbnail(file io.ReaderAt, size int64) []byte {
	if size > 64<<20 {
		return nil
	}
	reader := io.NewSectionReader(file, 0, size)
	cfg, _, err := image.DecodeConfig(reader)
	if err != nil || cfg.Height <= 0 || cfg.Width <= 0 || cfg.Width > 32_000_000/cfg.Height {
		return nil
	}
	reader.Seek(0, io.SeekStart)
	src, _, err := image.Decode(reader)
	if err != nil {
		return nil
	}
	return encodeThumbnail(src)
}
func encodeThumbnail(src image.Image) []byte {
	b := src.Bounds()
	side := min(b.Dx(), b.Dy())
	x, y := b.Min.X+(b.Dx()-side)/2, b.Min.Y+(b.Dy()-side)/2
	dst := image.NewRGBA(image.Rect(0, 0, 128, 128))
	draw.Draw(dst, dst.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	draw.ApproxBiLinear.Scale(dst, dst.Bounds(), src, image.Rect(x, y, x+side, y+side), draw.Over, nil)
	var buf bytes.Buffer
	if jpeg.Encode(&buf, dst, &jpeg.Options{Quality: 80}) != nil {
		return nil
	}
	return buf.Bytes()
}

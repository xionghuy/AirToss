package main

import (
	"crypto/rand"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"os"
	"time"

	wr "github.com/wailsapp/wails/v2/pkg/runtime"
)

type QuickLink struct {
	AccessPoint
	Name    string `json:"name"`
	Bytes   int64  `json:"bytes"`
	Expires int64  `json:"expires"`
}

type quickShare struct {
	link   QuickLink
	server *http.Server
	file   *os.File
	timer  *time.Timer
}

// Empty name: choose any single local file, without importing its directory.
func (d *Desktop) QuickShare(dir, name, preferred string) error {
	var file *os.File
	var err error
	if name == "" {
		var path string
		path, err = wr.OpenFileDialog(d.ctx, wr.OpenDialogOptions{Title: "选择一个文件快速分享"})
		if err != nil || path == "" {
			return err
		}
		file, err = os.Open(path)
	} else if validName(name) {
		root, dirErr := directory(d.folder(), dir)
		if dirErr != nil {
			return errors.New("文件目录不可用")
		}
		defer root.Close()
		if st, err := root.Lstat(name); err != nil || !st.Mode().IsRegular() {
			return errors.New("请选择普通文件")
		}
		file, err = root.Open(name)
	}
	if err != nil || file == nil {
		return errors.New("无法打开文件")
	}
	addrs, err := lanAddresses()
	if err != nil || len(addrs) == 0 {
		file.Close()
		return errors.New("未找到局域网地址，请连接 Wi-Fi 或插入网线后重试")
	}
	addr := addrs[0]
	for _, a := range addrs {
		if preferred == "http://"+a+"/" {
			addr = a
		}
	}
	ip, _, _ := net.SplitHostPort(addr)
	return d.startQuick(file, ip, 10*time.Minute)
}

// Keep the original file handle, never a directory or a path to re-open later.
func (d *Desktop) startQuick(file *os.File, ip string, ttl time.Duration) error {
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		file.Close()
		return errors.New("请选择普通文件")
	}
	ln, err := net.Listen("tcp4", net.JoinHostPort(ip, "0"))
	if err != nil {
		file.Close()
		return errors.New("无法创建快速分享，请检查网络")
	}
	addr, path := ln.Addr().String(), "/"+rand.Text()
	until := time.Now().Add(ttl)
	q := &quickShare{file: file, link: QuickLink{accessPoint("http://" + addr + path), info.Name(), info.Size(), until.UnixMilli()}}
	q.server = &http.Server{ReadHeaderTimeout: 8 * time.Second, IdleTimeout: 30 * time.Second, MaxHeaderBytes: 32768,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Cache-Control", "no-store")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
			if r.Host != addr || r.URL.Path != path || (r.Method != "GET" && r.Method != "HEAD") || !time.Now().Before(until) {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "application/octet-stream")
			w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": info.Name()}))
			d.log.download(w, r, "快分享", deviceName(r.UserAgent()), info.Name(), func(out http.ResponseWriter) {
				http.ServeContent(out, r, info.Name(), info.ModTime(), io.NewSectionReader(file, 0, info.Size()))
			})
		})}
	d.mu.Lock()
	old := d.quick
	d.quick = q
	q.timer = time.AfterFunc(time.Until(until), func() { d.endQuick(q) })
	d.mu.Unlock()
	old.close()
	go func() {
		_ = q.server.Serve(ln)
		d.endQuick(q)
	}()
	return nil
}

func (q *quickShare) close() {
	if q != nil {
		q.timer.Stop()
		q.server.Close()
		q.file.Close()
	}
}

func (d *Desktop) StopQuickShare() { d.endQuick(nil) }

func (d *Desktop) endQuick(expected *quickShare) {
	d.mu.Lock()
	q := d.quick
	if q == nil || (expected != nil && expected != q) {
		d.mu.Unlock()
		return
	}
	d.quick = nil
	d.mu.Unlock()
	q.close()
	if expected != nil && d.ctx != nil {
		wr.EventsEmit(d.ctx, "sync")
	}
}

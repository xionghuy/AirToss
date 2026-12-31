package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/energye/systray"
	"github.com/wailsapp/wails/v2"
	wr "github.com/wailsapp/wails/v2/pkg/runtime"
	"golang.org/x/sys/windows"
)

// Run separately: WebView2 and the native tray each own a process-wide message loop.
func TestTrayShare(t *testing.T) {
	if os.Getenv("AIRTOSS_TRAY_CHECK") != "1" {
		t.Skip()
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED); err != nil {
		t.Fatal(err)
	}
	defer windows.CoUninitialize()
	d := &Desktop{host: "PC", cfg: Config{Folder: t.TempDir(), PINMode: pinNone}}
	if err := os.WriteFile(filepath.Join(d.cfg.Folder, "tray.txt"), []byte("online"), 0600); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewUnstartedServer(nil)
	s := newShare(d.cfg, d.host, server.Listener.Addr().String(), func() {}, func(string) {})
	server.Config.Handler = s.handler(assets)
	s.http, d.active = server.Config, s
	server.Start()
	defer server.Close()
	client := server.Client()
	client.Jar, _ = cookiejar.New(nil)
	req, _ := http.NewRequest("POST", server.URL+"/api/login", strings.NewReader(`{"pin":""}`))
	req.Header.Set("X-AirToss", "1")
	res, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 204 {
		t.Fatal(res.Status)
	}
	opts := appOptions(d)
	opts.SingleInstanceLock = nil
	opts.StartHidden = true
	beforeClose := opts.OnBeforeClose
	hidden := make(chan struct{}, 1)
	opts.OnBeforeClose = func(ctx context.Context) bool {
		if !beforeClose(ctx) {
			return false
		}
		hidden <- struct{}{}
		return true
	}
	verified := make(chan bool, 1)
	opts.OnDomReady = func(ctx context.Context) {
		wr.WindowExecJS(ctx, `setTimeout(()=>document.querySelector('[aria-label="关闭到托盘"]').click(), 500)`)
		go func() {
			defer systray.Quit()
			select {
			case <-hidden:
			case <-time.After(8 * time.Second):
				return
			}
			r, err := client.Get(server.URL + "/api/file?name=tray.txt")
			if err != nil {
				return
			}
			defer r.Body.Close()
			b, _ := io.ReadAll(r.Body)
			verified <- r.StatusCode == 200 && string(b) == "online"
		}()
	}
	if err := wails.Run(opts); err != nil {
		t.Fatal(err)
	}
	if len(verified) == 0 || !<-verified || !s.closed || d.active != nil {
		t.Fatal("expected an active download after title-bar close and a stopped share after tray exit")
	}
}

// Exercise the production WebView2 bridge and actual coordinates of the drop
// target without opening a visible window or binding a network interface.
func TestHiddenDesktop(t *testing.T) {
	if os.Getenv("AIRTOSS_NATIVE_CHECK") != "1" {
		t.Skip()
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED); err != nil {
		t.Fatal(err)
	}
	defer windows.CoUninitialize()
	base := t.TempDir()
	src := filepath.Join(t.TempDir(), "拖入的文件.txt")
	os.WriteFile(src, []byte("测试内容"), 0600)
	d := &Desktop{host: "电脑", cfg: Config{Folder: base, PINMode: pinNone}}
	opts := appOptions(d)
	opts.OnStartup = func(ctx context.Context) { d.ctx = ctx }
	opts.OnBeforeClose = nil
	opts.SingleInstanceLock = nil
	opts.StartHidden = true
	opts.OnDomReady = func(ctx context.Context) {
		wr.EventsOn(ctx, "feedback", func(v ...interface{}) { fmt.Println("UI result", v); wr.Quit(ctx) })
		time.AfterFunc(15*time.Second, func() { wr.Quit(ctx) })
		paths, _ := json.Marshal([]string{src})
		wr.WindowExecJS(ctx, fmt.Sprintf(`setTimeout(async()=>{
    try{
     const box=document.querySelector('.drop');
     if(!box)throw Error('Not rendered: '+document.body.innerText);
     const rect=box.getBoundingClientRect();
     runtime.EventsEmit('wails:file-drop',rect.left+40,rect.top+20,%s);
     setTimeout(()=>runtime.EventsEmit('feedback',document.body.innerText),2000)
    }catch(e){runtime.EventsEmit('feedback',String(e))}
  },1000)`, paths))
	}
	if err := wails.Run(opts); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(base, filepath.Base(src)))
	if string(b) != "测试内容" {
		t.Fatalf("dropped file is missing")
	}
}

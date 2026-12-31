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
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
	"unsafe"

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
	// Run with a private single-instance ID, even when the real app is in the tray.
	d := &Desktop{host: "PC", cfg: Config{PINMode: pinNone}}
	opts := appOptions(d)
	if id := os.Getenv("AIRTOSS_TRAY_SECOND"); id != "" {
		opts.SingleInstanceLock.UniqueId = id
		opts.Windows.WindowClassName = id + ".Main"
		// A test launched by a background runner may lack Explorer's foreground
		// rights. Probe our own rights without granting any to the parent.
		ok, _, _ := windows.NewLazySystemDLL("user32.dll").NewProc("AllowSetForegroundWindow").Call(uintptr(os.Getpid()))
		if ok != 0 {
			fmt.Println("foreground launch")
		}
		allowWindowActivation(opts.Windows.WindowClassName)
		opts.StartHidden = true
		opts.OnDomReady = wr.Quit
		if err := wails.Run(opts); err != nil {
			t.Fatal(err)
		}
		t.Fatal("started another desktop instead of activating the original")
	}
	d.cfg.Folder = t.TempDir()
	id := fmt.Sprintf("%s.Test.%d", instanceID, os.Getpid())
	opts.SingleInstanceLock.UniqueId = id
	opts.Windows.WindowClassName = id + ".Main"
	if err := os.WriteFile(filepath.Join(d.cfg.Folder, "tray.txt"), []byte("online"), 0600); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewUnstartedServer(nil)
	s := newShare(d.cfg, d.host, func() {}, func(string) {})
	s.uploaded = d.receivedFile
	addr := server.Listener.Addr().String()
	server.Config.Handler = s.handler(assets, addr)
	s.endpoints = map[string]*endpoint{addr: {server: server.Config}}
	d.active = s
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
		receipt := make(chan string, 2)
		wr.EventsOn(ctx, "received", func(v ...interface{}) { receipt <- fmt.Sprint(v...) })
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
			if r.StatusCode != 200 || string(b) != "online" {
				return
			}
			// Only newly published files should contribute to the combined receipt.
			for _, upload := range []struct{ name, body string }{{"one.txt", "first"}, {"two.txt", "second"}, {"copy.txt", "first"}} {
				req, _ := http.NewRequest("POST", server.URL+"/api/upload?name="+upload.name, strings.NewReader(upload.body))
				req.Header.Set("X-AirToss", "1")
				resp, err := client.Do(req)
				if err != nil {
					return
				}
				resp.Body.Close()
				if resp.StatusCode != 200 {
					return
				}
			}
			select {
			case body := <-receipt:
				if body != "已收到 2 个文件" {
					t.Errorf("unexpected notification: %q", body)
					return
				}
			case <-time.After(5 * time.Second):
				t.Error("no receipt while in the system tray")
				return
			}
			class, err := windows.UTF16PtrFromString(opts.Windows.WindowClassName)
			if err != nil {
				t.Error(err)
				return
			}
			h, _, _ := windows.NewLazySystemDLL("user32.dll").NewProc("FindWindowW").Call(uintptr(unsafe.Pointer(class)), 0)
			hwnd := windows.HWND(h)
			if hwnd == 0 || windows.IsWindowVisible(hwnd) {
				t.Error("expected the hidden main window")
				return
			}
			for _, state := range []string{"hidden", "minimised"} {
				if state == "minimised" {
					wr.WindowMinimise(ctx)
					if !waitForWindow(func() bool { return wr.WindowIsMinimised(ctx) }) {
						t.Error("window not minimised")
						return
					}
				}
				childCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
				child := exec.CommandContext(childCtx, os.Args[0], "-test.run=^TestTrayShare$")
				child.Env = append(os.Environ(), "AIRTOSS_TRAY_SECOND="+id)
				output, err := child.CombinedOutput()
				cancel()
				if err != nil {
					t.Errorf("second launch (%s): %v: %s", state, err, output)
					return
				}
				foreground := strings.Contains(string(output), "foreground launch")
				if !waitForWindow(func() bool {
					return windows.IsWindowVisible(hwnd) && !wr.WindowIsMinimised(ctx) &&
						(!foreground || windows.GetForegroundWindow() == hwnd)
				}) {
					t.Errorf("second launch did not restore the %s window (foreground permission: %t)", state, foreground)
					return
				}
				t.Logf("restored original %s window; foreground permission: %t; foreground: %t", state, foreground, windows.GetForegroundWindow() == hwnd)
			}
			check, err := client.Get(server.URL + "/api/file?name=tray.txt")
			if err != nil {
				t.Error(err)
				return
			}
			defer check.Body.Close()
			data, err := io.ReadAll(check.Body)
			verified <- err == nil && check.StatusCode == http.StatusOK && string(data) == "online"
		}()
	}
	if err := wails.Run(opts); err != nil {
		t.Fatal(err)
	}
	if len(verified) == 0 || !<-verified || !s.closed || d.active != nil {
		t.Fatal("expected a download and combined receipt after title-bar close, and a stopped share after tray exit")
	}
}

func waitForWindow(ready func() bool) bool {
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if ready() {
			return true
		}
		time.Sleep(25 * time.Millisecond)
	}
	return false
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
	folder := filepath.Join(t.TempDir(), "拖入的文件夹")
	if err := os.MkdirAll(filepath.Join(folder, "子目录"), 0700); err != nil {
		t.Fatal(err)
	}
	src := filepath.Join(folder, "子目录", "拖入的文件.txt")
	os.WriteFile(src, []byte("测试内容"), 0600)
	d := &Desktop{host: "电脑", cfg: Config{Folder: base, PINMode: pinNone}, cfgFile: filepath.Join(t.TempDir(), "settings.json")}
	d.log = openTransferLog(filepath.Dir(d.cfgFile), nil)
	d.active = newShare(d.cfg, d.host, func() {}, func(string) {})
	d.active.addresses = []AccessPoint{accessPoint("http://127.0.0.1:42724/")}
	opts := appOptions(d)
	opts.OnStartup = func(ctx context.Context) {
		d.ctx = ctx
		d.watchFolder()
	}
	opts.OnBeforeClose = nil
	opts.SingleInstanceLock = nil
	opts.StartHidden = true
	feedback := make(chan string, 1)
	opts.OnDomReady = func(ctx context.Context) {
		wr.EventsOn(ctx, "feedback", func(v ...interface{}) { feedback <- fmt.Sprint(v); wr.Quit(ctx) })
		time.AfterFunc(15*time.Second, func() { wr.Quit(ctx) })
		paths, _ := json.Marshal([]string{folder})
		time.AfterFunc(1800*time.Millisecond, func() {
			_ = os.WriteFile(filepath.Join(base, "外部新增.txt"), []byte("external"), 0600)
		})
		wr.WindowExecJS(ctx, fmt.Sprintf(`setTimeout(async()=>{
    try{
     const access=document.querySelector('[aria-label="共享权限"]');
     access.click();
     await Promise.resolve();
     document.querySelector('#access-modes-1').click();
     for(let i=0;i<50 && !access.innerText.includes('只读');i++)await new Promise(r=>setTimeout(r,30));
     if(!access.innerText.includes('只读'))throw Error('Read-only selection failed');
     const box=document.querySelector('.drop');
     if(!box || box.disabled)throw Error('Host import unavailable: '+document.body.innerText);
     const rect=box.getBoundingClientRect();
     runtime.EventsEmit('wails:file-drop',rect.left+40,rect.top+20,%s);
     const canvas=document.createElement('canvas');
     canvas.width=canvas.height=16;
     const blob=await new Promise(resolve=>canvas.toBlob(resolve));
     const data=new DataTransfer();
     data.items.add(new File([blob],'image.png',{type:'image/png'}));
     setTimeout(()=>window.dispatchEvent(new ClipboardEvent('paste',{clipboardData:data})),700);
     setTimeout(async()=>{
       const history=document.querySelector('.serviceStatus .historyAction');
       if(!history || history.innerText!=='传输记录' || history.querySelector('svg')){
         runtime.EventsEmit('feedback','Missing history text in the sharing status row');
         return;
       }
       history.click();
       for(let i=0;i<50 && document.querySelectorAll('.historyPanel .panelItem').length!==2;i++)await new Promise(r=>setTimeout(r,30));
       const records=document.querySelector('.historyPanel .panelScroll')?.innerText||'';
       document.querySelector('.controls > button').click();
       for(let i=0;i<50 && document.querySelector('.historyAction');i++)await new Promise(r=>setTimeout(r,30));
       if(document.querySelector('.historyAction, .historyPanel')){
         runtime.EventsEmit('feedback','History still visible after stopping');
         return;
       }
       runtime.EventsEmit('feedback',document.querySelector('.fileList').innerText, records);
     },2400)
    }catch(e){runtime.EventsEmit('feedback',String(e))}
  },1000)`, paths))
	}
	if err := wails.Run(opts); err != nil {
		t.Fatal(err)
	}
	if !d.State().ReadOnly {
		t.Fatal("WebView did not enable read-only sharing")
	}
	b, _ := os.ReadFile(filepath.Join(base, filepath.Base(folder), "子目录", filepath.Base(src)))
	if string(b) != "测试内容" {
		t.Fatalf("dropped file is missing")
	}
	if len(feedback) == 0 {
		t.Fatal("no WebView feedback")
	}
	if text := <-feedback; !strings.Contains(text, "外部新增.txt") || !strings.Contains(text, filepath.Base(folder)) ||
		!strings.Contains(text, "截图 ") || !strings.Contains(text, "拖入的文件.txt") || strings.Count(text, "已保存") != 2 {
		t.Fatalf("file list did not refresh: %s", text)
	}
	shots, _ := filepath.Glob(filepath.Join(base, "截图 *.png"))
	if len(shots) != 1 {
		t.Fatalf("expected one pasted screenshot, got %v", shots)
	}
	pixels, err := os.ReadFile(shots[0])
	if err != nil || http.DetectContentType(pixels) != "image/png" {
		t.Fatal("paste did not save the actual PNG")
	}
}

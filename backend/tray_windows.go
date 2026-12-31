package main

import (
	"context"
	_ "embed"
	"runtime"
	"sync/atomic"
	"unsafe"

	"github.com/energye/systray"
	wr "github.com/wailsapp/wails/v2/pkg/runtime"
	"golang.org/x/sys/windows"
)

//go:embed resources/airtoss.ico
var trayIcon []byte

//go:embed resources/airtoss-idle.ico
var idleIcon []byte

// Called with d.mu held so an old event cannot override a newer state.
func (d *Desktop) updateTray() {
	if d.tray == nil || !d.tray.ready.Load() {
		return
	}
	if d.active != nil {
		systray.SetIcon(trayIcon)
		systray.SetTooltip("AirToss · 正在共享")
	} else {
		systray.SetIcon(idleIcon)
		systray.SetTooltip("AirToss · 未开启共享")
	}
}

// Explorer grants the new process permission to take focus. Pass it to the
// existing window before Wails notifies that instance and exits this process.
// WindowShow then restores the window and focuses WebView2 on its UI thread.
func allowWindowActivation(className string) {
	class, err := windows.UTF16PtrFromString(className)
	if err != nil {
		return
	}
	user32 := windows.NewLazySystemDLL("user32.dll")
	hwnd, _, _ := user32.NewProc("FindWindowW").Call(uintptr(unsafe.Pointer(class)), 0)
	if hwnd == 0 {
		return
	}
	var pid uint32
	if _, err := windows.GetWindowThreadProcessId(windows.HWND(hwnd), &pid); err == nil && pid != 0 {
		user32.NewProc("AllowSetForegroundWindow").Call(uintptr(pid))
	}
}

type systemTray struct {
	ready atomic.Bool
}

func (t *systemTray) run(ctx context.Context, d *Desktop) {
	// The tray's hidden Win32 window and message loop must share an OS thread.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED) == nil {
		defer windows.CoUninitialize()
		if wr.InitializeNotifications(ctx) == nil {
			defer wr.CleanupNotifications(ctx)
			d.mu.Lock()
			d.notifications = true
			d.mu.Unlock()
		}
	}
	systray.SetOnClick(func(systray.IMenu) { wr.WindowShow(ctx) })
	var start, stop *systray.MenuItem
	systray.SetOnRClick(func(menu systray.IMenu) {
		if !t.ready.Load() {
			return
		}
		// Read the current state on every open, including after auto-expiry.
		d.mu.Lock()
		running := d.active != nil
		d.mu.Unlock()
		if running {
			start.Disable()
			stop.Enable()
		} else {
			start.Enable()
			stop.Disable()
		}
		_ = menu.ShowMenu()
	})
	report := func(err error) {
		if err != nil {
			wr.WindowShow(ctx)
			wr.EventsEmit(ctx, "trayError", err.Error())
		}
	}
	systray.Run(func() {
		start = systray.AddMenuItem("开启共享", "")
		start.Click(func() {
			report(d.Start())
			wr.EventsEmit(ctx, "sync")
		})
		stop = systray.AddMenuItem("停止共享", "")
		stop.Click(func() {
			d.Stop()
			wr.EventsEmit(ctx, "sync")
		})
		systray.AddMenuItem("打开共享目录", "").Click(func() { report(d.Open("", "")) })
		systray.AddSeparator()
		systray.AddMenuItem("彻底退出", "").Click(systray.Quit)
		d.mu.Lock()
		t.ready.Store(true)
		d.updateTray()
		d.mu.Unlock()
	}, func() {
		// Remove the icon first, then allow Wails to shut down the active share.
		if t.ready.Swap(false) {
			wr.Quit(ctx)
		}
	})
}

func (t *systemTray) hideOnClose(ctx context.Context) bool {
	// Never hide the only window if Windows could not register the tray icon.
	if !t.ready.Load() {
		return false
	}
	wr.WindowHide(ctx)
	return true
}

func (t *systemTray) stop() {
	if t.ready.Swap(false) {
		systray.Quit()
	}
}

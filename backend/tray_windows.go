package main

import (
	"context"
	_ "embed"
	"runtime"
	"sync/atomic"

	"github.com/energye/systray"
	wr "github.com/wailsapp/wails/v2/pkg/runtime"
	"golang.org/x/sys/windows"
)

//go:embed resources/airtoss.ico
var trayIcon []byte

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
	systray.Run(func() {
		systray.SetIcon(trayIcon)
		systray.SetTooltip(appName)
		systray.AddMenuItem("彻底退出", "").Click(systray.Quit)
		t.ready.Store(true)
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

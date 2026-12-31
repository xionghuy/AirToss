package main

import (
	"errors"
	"fmt"
	"sync"
	"time"

	wr "github.com/wailsapp/wails/v2/pkg/runtime"
	"golang.org/x/sys/windows"
)

// The stop event interrupts the blocking Win32 wait even on an idle directory.
func watchChanges(folder string, changed func()) (func(), error) {
	const flags = windows.FILE_NOTIFY_CHANGE_FILE_NAME | windows.FILE_NOTIFY_CHANGE_DIR_NAME |
		windows.FILE_NOTIFY_CHANGE_SIZE | windows.FILE_NOTIFY_CHANGE_LAST_WRITE
	h, err := windows.FindFirstChangeNotification(folder, true, flags)
	if err != nil {
		return nil, err
	}
	stop, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		windows.FindCloseChangeNotification(h)
		return nil, err
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer windows.FindCloseChangeNotification(h)
		for {
			event, err := windows.WaitForMultipleObjects([]windows.Handle{stop, h}, false, windows.INFINITE)
			if err != nil || event != windows.WAIT_OBJECT_0+1 {
				return
			}
			if windows.FindNextChangeNotification(h) != nil {
				return
			}
			changed()
		}
	}()
	// Never close a handle while a wait on it is still pending.
	return sync.OnceFunc(func() {
		windows.SetEvent(stop)
		go func() {
			<-done
			windows.CloseHandle(stop)
		}()
	}), nil
}

// Called with d.mu held. Keep an explicit transfer signal as a fallback on
// volumes which do not implement Windows directory change notifications.
func (d *Desktop) watchFolder() {
	if d.stopWatch != nil {
		d.stopWatch()
	}
	d.stopWatch, _ = watchChanges(d.cfg.Folder, d.queueFiles)
	if d.stopWatch == nil {
		d.stopWatch = func() {}
	}
}

func (d *Desktop) queueFiles() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.stopWatch == nil || d.refresh != nil {
		return
	}
	d.refresh = time.AfterFunc(300*time.Millisecond, func() {
		d.mu.Lock()
		d.refresh = nil
		s, enabled := d.active, d.stopWatch != nil
		d.mu.Unlock()
		if enabled {
			wr.EventsEmit(d.ctx, "files")
			if s != nil {
				s.broadcast("files", "all")
			}
		}
	})
}

func (d *Desktop) receivedFile(name string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.stopWatch == nil {
		return
	}
	d.receivedCount++
	if d.receipt != nil {
		d.receipt.Stop()
	}
	var timer *time.Timer
	timer = time.AfterFunc(1100*time.Millisecond, func() {
		d.mu.Lock()
		if d.receipt != timer {
			d.mu.Unlock()
			return
		}
		count, notifications := d.receivedCount, d.notifications
		d.receivedCount, d.receipt = 0, nil
		d.mu.Unlock()
		body := "已收到 " + name
		if count > 1 {
			body = fmt.Sprintf("已收到 %d 个文件", count)
		}
		wr.EventsEmit(d.ctx, "received", body)
		if notifications {
			_ = wr.SendNotification(d.ctx, wr.NotificationOptions{Title: "AirToss · 传输完成", Body: body})
		}
	})
	d.receipt = timer
}

func (d *Desktop) stopEvents() {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.stopWatch != nil {
		d.stopWatch()
		d.stopWatch = nil
	}
	if d.refresh != nil {
		d.refresh.Stop()
	}
	if d.receipt != nil {
		d.receipt.Stop()
		d.receipt = nil
	}
}

func (d *Desktop) SetTemporary(enabled bool, minutes int) error {
	if minutes < 1 || minutes > 1440 {
		return errors.New("请输入 1 至 1440 之间的整数分钟数")
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	cfg := d.cfg
	cfg.Temporary, cfg.Minutes = enabled, minutes
	if err := d.saveConfig(cfg); err != nil {
		return err
	}
	d.resetExpiry()
	return nil
}

// Called with d.mu held. A stopped timer might already be waiting for the
// mutex, so a callback can only stop the share and timer it belongs to.
func (d *Desktop) resetExpiry() {
	d.cancelExpiry()
	d.resumeSharing()
	if d.active != nil && d.cfg.Temporary {
		d.armExpiry(time.Duration(d.cfg.Minutes) * time.Minute)
	}
}

// Extend only the current deadline, keeping the next session's preference.
func (d *Desktop) ExtendSharing(deadline int64) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	remaining := time.Until(time.UnixMilli(deadline))
	if d.active == nil || d.expires != deadline || deadline == 0 || remaining > time.Minute {
		return errors.New("共享时间已变化")
	}
	d.cancelExpiry()
	d.resumeSharing()
	d.armExpiry(max(remaining, 0) + 30*time.Minute)
	return nil
}

func (d *Desktop) resumeSharing() {
	if s := d.active; s != nil {
		s.mu.Lock()
		was := s.draining
		s.draining = false
		s.mu.Unlock()
		if was {
			s.broadcast("state", "all")
		}
	}
}

func (d *Desktop) cancelExpiry() {
	if d.reminder != nil {
		d.reminder.Stop()
		d.reminder = nil
	}
	if d.expiry != nil {
		d.expiry.Stop()
		d.expiry = nil
	}
	d.expires = 0
}

func (d *Desktop) armExpiry(duration time.Duration) {
	s := d.active
	d.expires = time.Now().Add(duration).UnixMilli()
	var timer *time.Timer
	timer = time.AfterFunc(duration, func() {
		d.mu.Lock()
		if d.active != s || d.expiry != timer {
			d.mu.Unlock()
			return
		}
		s.mu.Lock()
		first := !s.draining
		s.draining = true
		active := len(s.tasks) > 0
		s.mu.Unlock()
		if active {
			// Only poll while draining. A reset, extension or explicit stop invalidates
			// this exact timer; never let an old callback stop a new session.
			timer.Reset(300 * time.Millisecond)
			d.mu.Unlock()
			if first {
				s.broadcast("state", "all")
				if d.ctx != nil {
					wr.EventsEmit(d.ctx, "sync")
				}
			}
			return
		}
		d.active = nil
		d.cancelExpiry()
		d.updateTray()
		d.mu.Unlock()
		s.close()
		if d.ctx != nil {
			wr.EventsEmit(d.ctx, "expired")
		}
	})
	d.expiry = timer
	if duration >= time.Minute {
		d.reminder = time.AfterFunc(duration-time.Minute, func() {
			d.mu.Lock()
			if d.active != s || d.expiry != timer || time.Now().UnixMilli() >= d.expires {
				d.mu.Unlock()
				return
			}
			deadline, notifications := d.expires, d.notifications
			d.reminder = nil
			d.mu.Unlock()
			if d.ctx != nil {
				wr.EventsEmit(d.ctx, "expiring", deadline)
				if notifications {
					_ = wr.SendNotification(d.ctx, wr.NotificationOptions{Title: "AirToss · 共享即将到期", Body: "共享将在 1 分钟内到期，正在传输的文件会继续。可延长 30 分钟。"})
				}
			}
		})
	}
}

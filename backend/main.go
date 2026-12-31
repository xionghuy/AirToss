package main

import (
	"context"
	"embed"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	winopts "github.com/wailsapp/wails/v2/pkg/options/windows"
	wr "github.com/wailsapp/wails/v2/pkg/runtime"
	"golang.org/x/sys/windows/registry"
)

//go:embed all:dist
var embedded embed.FS
var assets, _ = fs.Sub(embedded, "dist")

const (
	appName    = "AirToss"
	instanceID = "local.AirToss"
	sharePort  = 42724
	pinNone    = "none"
	pinRandom  = "random"
	pinFixed   = "fixed"
)

type Config struct {
	Folder     string `json:"folder"`
	PINMode    string `json:"pinMode"`
	ReadOnly   bool   `json:"readOnly"`
	UploadOnly bool   `json:"uploadOnly,omitempty"`
	Dark       bool   `json:"dark"`
	Temporary  bool   `json:"temporary"`
	Minutes    int    `json:"minutes"`
}
type LocalState struct {
	VisitorsUnsaved bool `json:"visitorsUnsaved,omitempty"`
	Snapshot
	Config       Config        `json:"config"`
	Running      bool          `json:"running"`
	Addresses    []AccessPoint `json:"addresses"`
	NetworkIssue string        `json:"networkIssue"`
	Code         string        `json:"code"`
	Expires      int64         `json:"expires"`
}
type Desktop struct {
	ctx           context.Context
	mu            sync.Mutex
	host          string
	cfg           Config
	cfgFile       string
	portable      bool
	log           *transferLog
	active        *share
	local         map[string]*activity
	shortage      *DiskInfo
	expiry        *time.Timer
	reminder      *time.Timer
	tray          *systemTray
	expires       int64
	stopWatch     func()
	refresh       *time.Timer
	receipt       *time.Timer
	receivedCount int
	notifications bool
}

func (d *Desktop) initDesktop() {
	home, _ := os.UserHomeDir()
	appdata, _ := os.UserConfigDir()
	d.host, _ = os.Hostname()
	exe, _ := os.Executable()
	if key, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Themes\Personalize`, registry.QUERY_VALUE); err == nil {
		light, _, err := key.GetIntegerValue("AppsUseLightTheme")
		key.Close()
		d.cfg.Dark = err == nil && light == 0
	}
	dir := filepath.Dir(exe)
	removeLegacyLoginEntry(`Software\Microsoft\Windows\CurrentVersion\Run`, dir)
	d.initStorage(home, appdata, dir)
	d.log = openTransferLog(filepath.Dir(d.cfgFile), func() { wr.EventsEmit(d.ctx, "history") })
	d.log.savedEvent = func(t Transfer) { wr.EventsEmit(d.ctx, "saved", t) }
}

// Remove only the login command created by a previous release in this folder.
func removeLegacyLoginEntry(key, dir string) {
	if !filepath.IsAbs(dir) {
		return
	}
	k, err := registry.OpenKey(registry.CURRENT_USER, key, registry.QUERY_VALUE|registry.SET_VALUE)
	if err != nil {
		return
	}
	defer k.Close()
	value, _, err := k.GetStringValue(appName)
	if err != nil {
		return
	}
	for _, name := range []string{"AirToss-1.11.exe", "AirToss-1.12.exe"} {
		command := `"` + filepath.Join(dir, name) + `" --startup`
		for _, suffix := range []string{"", " --tray", " --share", " --tray --share"} {
			if strings.EqualFold(value, command+suffix) {
				_ = k.DeleteValue(appName)
				return
			}
		}
	}
}

func defaultConfig(folder string, dark bool) Config {
	return Config{Folder: folder, PINMode: pinRandom, Dark: dark}
}

func isDirectory(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func (d *Desktop) State() LocalState {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := LocalState{Config: d.cfg, Snapshot: Snapshot{Host: d.host, Dark: d.cfg.Dark, ReadOnly: d.cfg.ReadOnly, UploadOnly: d.cfg.UploadOnly, Me: "host", Messages: []Message{}, Devices: []OnlineDevice{}}}
	if s := d.active; s != nil {
		out.Snapshot = s.snapshot("host")
		out.Running = true
		out.Addresses, out.NetworkIssue = s.networkState()
		s.mu.Lock()
		out.VisitorsUnsaved = s.visitors.unsaved
		s.mu.Unlock()
		out.Code = s.pin
		out.Expires = d.expires
	}
	return out
}

func (d *Desktop) Configure(cfg Config) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.active != nil {
		return errors.New("请先停止共享再修改目录或 PIN 码模式")
	}
	if cfg.PINMode != pinNone && cfg.PINMode != pinFixed && cfg.PINMode != pinRandom {
		return errors.New("请选择有效的 PIN 码模式")
	}
	cfg.Folder = filepath.Clean(cfg.Folder)
	if !filepath.IsAbs(cfg.Folder) || filepath.Dir(cfg.Folder) == cfg.Folder {
		return errors.New("请选择独立的共享文件夹")
	}
	f, err := os.OpenRoot(cfg.Folder)
	if err != nil {
		return errors.New("无法打开此共享文件夹")
	}
	f.Close()
	cfg.Dark, cfg.Temporary, cfg.Minutes = d.cfg.Dark, d.cfg.Temporary, d.cfg.Minutes
	cfg.ReadOnly, cfg.UploadOnly = d.cfg.ReadOnly, d.cfg.UploadOnly
	changed := d.cfg.Folder != cfg.Folder
	if err := d.saveConfig(cfg); err != nil {
		return err
	}
	if changed {
		d.shortage = nil
	}
	if changed && d.ctx != nil {
		d.watchFolder()
		go cleanTransfers(d.cfg.Folder)
	}
	return nil
}

func (d *Desktop) SetDark(dark bool) error {
	d.mu.Lock()
	cfg := d.cfg
	cfg.Dark = dark
	if err := d.saveConfig(cfg); err != nil {
		d.mu.Unlock()
		return err
	}
	s := d.active
	if s != nil {
		s.mu.Lock()
		s.dark = dark
		s.mu.Unlock()
	}
	d.mu.Unlock()
	if s != nil {
		s.broadcast("state", "all")
	}
	return nil
}

func (d *Desktop) SetReadOnly(readOnly bool) error {
	if readOnly {
		return d.SetAccess("read")
	}
	return d.SetAccess("write")
}

func (d *Desktop) SetAccess(mode string) error {
	if mode != "write" && mode != "read" && mode != "upload" {
		return errors.New("请选择有效的共享权限")
	}
	readOnly, uploadOnly := mode == "read", mode == "upload"
	d.mu.Lock()
	defer d.mu.Unlock()
	cfg := d.cfg
	if cfg.ReadOnly == readOnly && cfg.UploadOnly == uploadOnly {
		return nil
	}
	cfg.ReadOnly, cfg.UploadOnly = readOnly, uploadOnly
	if err := d.saveConfig(cfg); err != nil {
		return err
	}
	if s := d.active; s != nil {
		s.mu.Lock()
		s.setReadOnly(readOnly)
		s.setUploadOnly(uploadOnly)
		s.mu.Unlock()
		s.broadcast("state", "all")
	}
	return nil
}

func (d *Desktop) Start() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.active != nil {
		return nil
	}
	cfg := d.cfg
	addrs, err := lanAddresses()
	if err != nil || len(addrs) == 0 {
		return errors.New("未找到局域网地址，请连接 Wi-Fi 或插入网线后重试")
	}
	if root, err := os.OpenRoot(cfg.Folder); err != nil {
		return errors.New("请选择有效的共享目录")
	} else {
		root.Close()
	}
	s := newShare(cfg, d.host, func() { wr.EventsEmit(d.ctx, "sync") }, func(msg string) {
		_ = wr.ClipboardSetText(d.ctx, msg)
	})
	s.fileUpdate = d.queueFiles
	s.uploaded = d.receivedFile
	s.log = d.log
	s.visitors = loadVisitors(filepath.Dir(d.cfgFile))
	s.updateAddresses(addrs)
	if active, issue := s.networkState(); len(active) == 0 {
		s.close()
		return errors.New(issue)
	}
	d.active = s
	d.updateTray()
	d.resetExpiry()
	go s.watchNetwork()
	return nil
}
func (d *Desktop) Stop() {
	d.mu.Lock()
	s := d.active
	d.active = nil
	d.updateTray()
	d.resetExpiry()
	d.mu.Unlock()
	if s != nil {
		s.close()
	}
}
func (d *Desktop) folder() string { d.mu.Lock(); defer d.mu.Unlock(); return d.cfg.Folder }
func (d *Desktop) Send(to, text, id string) error {
	d.mu.Lock()
	s := d.active
	d.mu.Unlock()
	if s == nil {
		return errors.New("请先开启共享")
	}
	return s.send(Device{"host", s.host}, to, text, id)
}
func (d *Desktop) Files(rel string) ([]Entry, error) { return listing(d.folder(), rel) }
func (d *Desktop) PickFolder() (string, error) {
	return wr.OpenDirectoryDialog(d.ctx, wr.OpenDialogOptions{Title: "选择共享目录", CanCreateDirectories: true})
}
func (d *Desktop) PickFiles() ([]string, error) {
	return wr.OpenMultipleFilesDialog(d.ctx, wr.OpenDialogOptions{Title: "添加文件到共享目录"})
}
func (d *Desktop) Open(rel, name string) error {
	base := d.folder()
	root, err := directory(base, rel)
	if err != nil {
		return errors.New("目录不存在")
	}
	defer root.Close()
	dir := filepath.Join(base, filepath.FromSlash(rel))
	if name == "" {
		return exec.Command("explorer.exe", dir).Start()
	}
	if !validName(name) {
		return errors.New("文件名不可用")
	}
	return selectInExplorer(filepath.Join(dir, name))
}
func selectInExplorer(path string) error {
	return exec.Command("explorer.exe", "/select,", path).Start()
}

func (d *Desktop) Import(rel, source string) (stored savedFile, err error) {
	return d.ImportJob(rel, source, source)
}
func (d *Desktop) ImportJob(rel, source, id string) (stored savedFile, err error) {
	base := d.folder()
	if !filepath.IsAbs(source) {
		return savedFile{}, errors.New("请选择本机文件")
	}
	name := filepath.Base(source)
	info, err := os.Lstat(source)
	if err != nil || !validName(name) || info.Mode()&os.ModeSymlink != 0 {
		return savedFile{}, errors.New("无法打开文件或目录")
	}
	if info.IsDir() {
		if rel != "" {
			rel += "/"
		}
		if err := createFolder(base, rel+name); err != nil {
			return savedFile{}, err
		}
		d.queueFiles()
		return savedFile{Name: name}, nil
	}
	defer func() { d.log.saved("导入", "本机", name, stored, info.Size(), err) }()
	if strings.EqualFold(filepath.Clean(source), filepath.Join(base, filepath.FromSlash(rel), name)) {
		return describeSaved(base, rel, name, true), nil
	}
	f, err := os.Open(source)
	if err != nil {
		return savedFile{}, errors.New("无法打开文件")
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return savedFile{}, errors.New("不支持此文件类型")
	}
	if rel != "" {
		if err := createFolder(base, rel); err != nil {
			return savedFile{}, err
		}
	}
	a, finish := d.startLocal(id, "本机", name, st.Size())
	defer finish()
	stored, err = save(a.ctx, base, rel, name, f, st.Size(), localTimes(st), saveOptions{report: func(done int64) {
		a.update(done, st.Size())
		if d.ctx != nil {
			wr.EventsEmit(d.ctx, "progress", done, st.Size(), source)
		}
	}})
	if err != nil && a.ctx.Err() != nil {
		err = errCancelled
	}
	if err == nil && !stored.Duplicate {
		d.queueFiles()
	}
	return stored, err
}
func appOptions(d *Desktop) *options.App {
	const minWidth, minHeight = 820, 590
	tray := &systemTray{}
	d.tray = tray
	return &options.App{
		Title: appName, Frameless: true,
		Windows: &winopts.Options{WindowClassName: instanceID + ".Main"},
		Width:   minWidth, Height: minHeight,
		MinWidth: minWidth, MinHeight: minHeight,
		BackgroundColour: options.NewRGB(255, 255, 255),
		Bind:             []interface{}{d},
		OnStartup: func(ctx context.Context) {
			d.mu.Lock()
			d.ctx = ctx
			// Wails has acquired the single-instance lock. A second launch must
			// not migrate files still owned by an older running process.
			if d.cfg.Folder == "" {
				d.initDesktop()
			}
			d.watchFolder()
			go cleanTransfers(d.cfg.Folder)
			d.mu.Unlock()
			go tray.run(ctx, d)
		},
		OnBeforeClose: tray.hideOnClose,
		OnShutdown: func(ctx context.Context) {
			tray.stop()
			d.Stop()
			d.stopEvents()
		},
		SingleInstanceLock: &options.SingleInstanceLock{
			UniqueId: instanceID,
			OnSecondInstanceLaunch: func(options.SecondInstanceData) {
				if tray.ready.Load() {
					wr.WindowShow(d.ctx)
				}
			},
		},
		DragAndDrop: &options.DragAndDrop{EnableFileDrop: true},
		AssetServer: &assetserver.Options{Assets: assets, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == "POST" && r.URL.Path == "/api/paste" && r.Header.Get("X-AirToss") == "1" {
				d.pasteImage(w, r)
				return
			}
			if r.Method == "GET" && r.URL.Path == "/api/file" && (r.URL.Query().Get("preview") == "1" || r.URL.Query().Get("thumb") == "1") {
				serveFile(d.folder(), w, r)
				return
			}
			http.NotFound(w, r)
		})},
	}
}

func main() {
	opts := appOptions(&Desktop{})
	allowWindowActivation(opts.Windows.WindowClassName)
	err := wails.Run(opts)
	if err != nil {
		panic(err)
	}
}

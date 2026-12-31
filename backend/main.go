package main

import (
	"context"
	"embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	qrcode "github.com/skip2/go-qrcode"
	"github.com/wailsapp/wails/v2"
	"github.com/wailsapp/wails/v2/pkg/options"
	"github.com/wailsapp/wails/v2/pkg/options/assetserver"
	wr "github.com/wailsapp/wails/v2/pkg/runtime"
	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

//go:embed all:dist
var embedded embed.FS
var assets, _ = fs.Sub(embedded, "dist")

const (
	appName   = "AirToss"
	sharePort = 53721
	pinNone   = "none"
	pinRandom = "random"
	pinFixed  = "fixed"
)

type Config struct {
	Folder    string `json:"folder"`
	PINMode   string `json:"pinMode"`
	Dark      bool   `json:"dark"`
	Temporary bool   `json:"temporary"`
	Minutes   int    `json:"minutes"`
}
type LocalState struct {
	Snapshot
	Config  Config `json:"config"`
	URL     string `json:"url"`
	Code    string `json:"code"`
	QR      string `json:"qr"`
	Expires int64  `json:"expires"`
}
type Desktop struct {
	ctx           context.Context
	mu            sync.Mutex
	host          string
	cfg           Config
	cfgFile       string
	active        *share
	qr            string
	expiry        *time.Timer
	expires       int64
	stopWatch     func()
	refresh       *time.Timer
	receipt       *time.Timer
	receivedCount int
	notifications bool
}

func lanIP() string {
	const hardwareInterface = 1 // MIB_IF_ROW2.HardwareInterface
	ethernet := ""
	interfaces, _ := net.Interfaces()
	for _, nic := range interfaces {
		if nic.Flags&net.FlagUp == 0 || nic.Flags&net.FlagLoopback != 0 {
			continue
		}
		row := windows.MibIfRow2{InterfaceIndex: uint32(nic.Index)}
		if windows.GetIfEntry2Ex(windows.MibIfTableNormal, &row) != nil || row.InterfaceAndOperStatusFlags&hardwareInterface == 0 {
			continue
		}
		if row.Type != windows.IF_TYPE_IEEE80211 && row.Type != windows.IF_TYPE_ETHERNET_CSMACD {
			continue
		}
		addrs, _ := nic.Addrs()
		for _, addr := range addrs {
			if v, ok := addr.(*net.IPNet); ok && v.IP.To4() != nil && v.IP.IsPrivate() {
				if row.Type == windows.IF_TYPE_IEEE80211 {
					return v.IP.String()
				}
				if ethernet == "" {
					ethernet = v.IP.String()
				}
				break
			}
		}
	}
	return ethernet
}
func newDesktop() *Desktop {
	home, _ := os.UserHomeDir()
	appdata, _ := os.UserConfigDir()
	host, _ := os.Hostname()
	dir := filepath.Join(home, "Documents", appName)
	d := &Desktop{host: host, cfg: Config{Folder: dir, PINMode: pinNone}, cfgFile: filepath.Join(appdata, appName, "settings.json")}
	if key, err := registry.OpenKey(registry.CURRENT_USER, `Software\Microsoft\Windows\CurrentVersion\Themes\Personalize`, registry.QUERY_VALUE); err == nil {
		light, _, err := key.GetIntegerValue("AppsUseLightTheme")
		key.Close()
		d.cfg.Dark = err == nil && light == 0
	}
	d.loadUserSettings(home, appdata)
	if d.cfg.Folder == dir {
		os.MkdirAll(dir, 0700)
	}
	return d
}

func (d *Desktop) loadUserSettings(home, appdata string) {
	if _, err := os.Stat(d.cfgFile); !os.IsNotExist(err) {
		d.loadConfig()
		return
	}
	// Keep existing shares in place, including an old default folder with no saved settings.
	legacy := &Desktop{cfg: d.cfg, cfgFile: filepath.Join(appdata, "LanFly", "settings.json")}
	if old := filepath.Join(home, "Documents", "LanFly"); isDirectory(old) && !isDirectory(d.cfg.Folder) {
		legacy.cfg.Folder = old
	}
	legacy.loadConfig()
	if legacy.cfg != d.cfg {
		d.cfg = legacy.cfg
		_ = d.saveConfig(d.cfg)
	}
}

func isDirectory(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

func (d *Desktop) loadConfig() {
	if b, err := os.ReadFile(d.cfgFile); err == nil {
		var cfg struct {
			Config
			LegacyPIN bool `json:"pin"`
		}
		cfg.Dark = d.cfg.Dark
		if json.Unmarshal(b, &cfg) == nil && filepath.IsAbs(cfg.Folder) && filepath.Dir(cfg.Folder) != cfg.Folder {
			switch cfg.PINMode {
			case pinNone, pinFixed, pinRandom:
			case "":
				cfg.PINMode = pinNone
				if cfg.LegacyPIN {
					cfg.PINMode = pinRandom
				}
			default:
				cfg.PINMode = pinRandom
			}
			if cfg.Minutes < 1 || cfg.Minutes > 1440 {
				cfg.Temporary, cfg.Minutes = false, 0
			}
			d.cfg = cfg.Config
		}
	}
}
func (d *Desktop) State() LocalState {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := LocalState{Config: d.cfg, Snapshot: Snapshot{Host: d.host, Dark: d.cfg.Dark, Me: "host", Messages: []Message{}, Devices: []Device{}}}
	if s := d.active; s != nil {
		out.Snapshot = s.snapshot("host")
		out.URL = "http://" + s.addr + "/"
		out.Code = s.pin
		out.QR = d.qr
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
	changed := d.cfg.Folder != cfg.Folder
	if err := d.saveConfig(cfg); err != nil {
		return err
	}
	if changed && d.ctx != nil {
		d.watchFolder()
	}
	return nil
}

func (d *Desktop) saveConfig(cfg Config) error {
	b, _ := json.MarshalIndent(cfg, "", "  ")
	if os.MkdirAll(filepath.Dir(d.cfgFile), 0700) != nil || os.WriteFile(d.cfgFile, b, 0600) != nil {
		return errors.New("无法保存设置")
	}
	d.cfg = cfg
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

func (d *Desktop) Start() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.active != nil {
		return nil
	}
	cfg := d.cfg
	ip := lanIP()
	if ip == "" {
		return errors.New("未找到局域网地址，请连接 Wi-Fi 或插入网线后重试")
	}
	if root, err := os.OpenRoot(cfg.Folder); err != nil {
		return errors.New("请选择有效的共享目录")
	} else {
		root.Close()
	}
	addr := fmt.Sprintf("%s:%d", ip, sharePort)
	ln, err := net.Listen("tcp4", addr)
	if err != nil {
		return fmt.Errorf("无法开启共享，请检查网络连接或端口 %d 是否被占用", sharePort)
	}
	s := newShare(cfg, d.host, addr, func() { wr.EventsEmit(d.ctx, "sync") }, func(msg string) {
		_ = wr.ClipboardSetText(d.ctx, msg)
	})
	s.fileUpdate = d.queueFiles
	s.uploaded = d.receivedFile
	s.http = &http.Server{Handler: s.handler(assets), ReadHeaderTimeout: 8 * time.Second, IdleTimeout: 90 * time.Second, MaxHeaderBytes: 32768}
	code, _ := qrcode.New("http://"+addr+"/", qrcode.Medium)
	code.DisableBorder = true
	png, _ := code.PNG(-10)
	d.qr = "data:image/png;base64," + base64.StdEncoding.EncodeToString(png)
	d.active = s
	d.resetExpiry()
	go func() {
		if err := s.http.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			d.mu.Lock()
			if d.active == s {
				d.active = nil
				d.resetExpiry()
			}
			d.mu.Unlock()
			s.close()
			wr.EventsEmit(d.ctx, "sync")
		}
	}()
	return nil
}
func (d *Desktop) Stop() {
	d.mu.Lock()
	s := d.active
	d.active = nil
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
	return exec.Command("explorer.exe", "/select,", filepath.Join(dir, name)).Start()
}

func (d *Desktop) Import(rel, source string) (string, error) {
	base := d.folder()
	if !filepath.IsAbs(source) {
		return "", errors.New("请选择本机文件")
	}
	name := filepath.Base(source)
	info, err := os.Lstat(source)
	if err != nil || !validName(name) || info.Mode()&os.ModeSymlink != 0 {
		return "", errors.New("无法打开文件或目录")
	}
	if info.IsDir() {
		if rel != "" {
			rel += "/"
		}
		if err := createFolder(base, rel+name); err != nil {
			return "", err
		}
		d.queueFiles()
		return name, nil
	}
	f, err := os.Open(source)
	if err != nil {
		return "", errors.New("无法打开文件")
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() {
		return "", errors.New("不支持此文件类型")
	}
	if strings.EqualFold(filepath.Clean(source), filepath.Join(base, filepath.FromSlash(rel), name)) {
		return name, nil
	}
	if rel != "" {
		if err := createFolder(base, rel); err != nil {
			return "", err
		}
	}
	stored, err := save(d.ctx, base, rel, name, f, st.Size(), localTimes(st), func(done int64) {
		wr.EventsEmit(d.ctx, "progress", done, st.Size())
	})
	if err == nil {
		d.queueFiles()
	}
	return stored, err
}
func appOptions(d *Desktop) *options.App {
	const minWidth, minHeight = 820, 590
	var tray systemTray
	return &options.App{
		Title: appName, Frameless: true,
		Width: minWidth, Height: minHeight,
		MinWidth: minWidth, MinHeight: minHeight,
		BackgroundColour: options.NewRGB(255, 255, 255),
		Bind:             []interface{}{d},
		OnStartup: func(ctx context.Context) {
			d.ctx = ctx
			d.mu.Lock()
			d.watchFolder()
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
			UniqueId: "local.AirToss",
			OnSecondInstanceLaunch: func(options.SecondInstanceData) {
				if tray.ready.Load() {
					wr.WindowShow(d.ctx)
				}
			},
		},
		DragAndDrop: &options.DragAndDrop{EnableFileDrop: true},
		AssetServer: &assetserver.Options{Assets: assets, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == "GET" && r.URL.Path == "/api/file" && (r.URL.Query().Get("preview") == "1" || r.URL.Query().Get("thumb") == "1") {
				serveFile(d.folder(), w, r)
				return
			}
			http.NotFound(w, r)
		})},
	}
}

func main() {
	err := wails.Run(appOptions(newDesktop()))
	if err != nil {
		panic(err)
	}
}

package main

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf16"

	"golang.org/x/sys/windows/registry"
)

const runKey = `Software\Microsoft\Windows\CurrentVersion\Run`

// Startup belongs to the Windows user. Copying a portable folder must never
// enable startup or automatic sharing on another computer.
type StartupOptions struct {
	Enabled bool `json:"enabled"`
	Tray    bool `json:"tray"`
	Share   bool `json:"share"`
}

func (o StartupOptions) args() string {
	args := "--startup"
	if o.Tray {
		args += " --tray"
	}
	if o.Share {
		args += " --share"
	}
	return args
}

func startupFromCommand(command string) (string, StartupOptions) {
	path, args, ok := strings.Cut(strings.TrimPrefix(command, `"`), `" `)
	if ok && filepath.IsAbs(path) && strings.HasPrefix(command, `"`) {
		for _, tray := range []bool{false, true} {
			for _, share := range []bool{false, true} {
				o := StartupOptions{true, tray, share}
				if args == o.args() {
					return path, o
				}
			}
		}
	}
	return "", StartupOptions{}
}

func readStartup(key string) (string, StartupOptions, error) {
	k, err := registry.OpenKey(registry.CURRENT_USER, key, registry.QUERY_VALUE)
	if errors.Is(err, registry.ErrNotExist) {
		return "", StartupOptions{}, nil
	}
	if err != nil {
		return "", StartupOptions{}, errors.New("无法读取 Windows 启动设置")
	}
	defer k.Close()
	value, _, err := k.GetStringValue(appName)
	if err != nil && !errors.Is(err, registry.ErrNotExist) {
		return "", StartupOptions{}, errors.New("无法读取 AirToss 启动设置")
	}
	path, opts := startupFromCommand(value)
	return path, opts, nil
}

func writeStartup(key, exe string, opts StartupOptions) error {
	if !filepath.IsAbs(exe) {
		return errors.New("无法确定程序位置")
	}
	command := `"` + exe + `" ` + opts.args()
	if opts.Enabled && len(utf16.Encode([]rune(command))) >= 260 {
		return errors.New("程序路径过长，请将 AirToss 移到较短的路径")
	}
	k, _, err := registry.CreateKey(registry.CURRENT_USER, key, registry.SET_VALUE)
	if err == nil {
		defer k.Close()
		if opts.Enabled {
			err = k.SetStringValue(appName, command)
		} else {
			err = k.DeleteValue(appName)
			if errors.Is(err, registry.ErrNotExist) {
				return nil
			}
		}
	}
	if err != nil {
		return errors.New("无法更改开机自启动，请检查 Windows 设置")
	}
	return nil
}

func (d *Desktop) Startup() (StartupOptions, error) {
	path, opts, err := readStartup(runKey)
	if !strings.EqualFold(path, d.exe) {
		return StartupOptions{}, err
	}
	return opts, err
}

func (d *Desktop) SetStartup(opts StartupOptions) error {
	return writeStartup(runKey, d.exe, opts)
}

func (d *Desktop) launchOptions() StartupOptions {
	if d.exe == "" {
		return StartupOptions{}
	}
	path, opts, err := readStartup(runKey)
	if err != nil || !opts.Enabled {
		return StartupOptions{}
	}
	if !strings.EqualFold(path, d.exe) {
		// Only follow a version change in the same installation directory.
		if strings.EqualFold(filepath.Dir(path), filepath.Dir(d.exe)) &&
			strings.HasPrefix(filepath.Base(path), "AirToss-") && strings.HasPrefix(filepath.Base(d.exe), "AirToss-") {
			_ = d.SetStartup(opts)
		}
		return StartupOptions{}
	}
	if strings.Join(os.Args[1:], " ") != opts.args() {
		return StartupOptions{}
	}
	return opts
}

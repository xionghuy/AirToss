package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
)

const configName = ".airtoss-config.json"
const portableSettings = ".airtoss-settings.json"

type configDocument struct {
	Settings Config            `json:"settings"`
	Devices  map[string]string `json:"devices"`
	History  []Transfer        `json:"history"`
}

// Settings, visitor assignments and history have independent in-memory locks.
// Serialize the entire read/modify/replace operation, not just the final rename.
// Never acquire a desktop, share or history lock while holding this mutex.
var documentMu sync.Mutex

func readDocument(path string) (configDocument, error) {
	documentMu.Lock()
	defer documentMu.Unlock()
	return readDocumentLocked(path)
}

func readDocumentLocked(path string) (configDocument, error) {
	var doc configDocument
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return doc, nil
	}
	if err != nil {
		return doc, err
	}
	if err = json.Unmarshal(b, &doc); err != nil {
		return configDocument{}, err
	}
	if doc.Devices == nil || doc.History == nil {
		return configDocument{}, errors.New("配置文件不完整")
	}
	return doc, nil
}

func updateDocument(path string, change func(*configDocument)) error {
	documentMu.Lock()
	defer documentMu.Unlock()
	doc, err := readDocumentLocked(path)
	if err != nil {
		return err
	}
	change(&doc)
	return writeDocument(path, doc)
}

func writeDocument(path string, doc configDocument) error {
	if doc.Devices == nil {
		doc.Devices = map[string]string{}
	}
	if doc.History == nil {
		doc.History = []Transfer{}
	}
	return writeJSON(path, doc)
}

// Replace only after a complete write, so unplugging a portable drive mid-write
// does not truncate the last good configuration.
func writeJSON(path string, v any) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".airtoss-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	err = json.NewEncoder(f).Encode(v)
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

// Old settings had flat keys and earlier releases used a boolean PIN switch.
func decodeSettings(b []byte, dark bool) (Config, error) {
	var data struct {
		Config
		Settings  *Config `json:"settings"`
		LegacyPIN bool    `json:"pin"`
	}
	data.Dark = dark
	if err := json.Unmarshal(b, &data); err != nil {
		return Config{}, err
	}
	cfg := data.Config
	if data.Settings != nil {
		cfg = *data.Settings
	}
	if cfg.Folder == "" {
		return Config{}, errors.New("缺少共享目录")
	}
	switch cfg.PINMode {
	case pinNone, pinFixed, pinRandom:
	case "":
		cfg.PINMode = pinNone
		if data.LegacyPIN {
			cfg.PINMode = pinRandom
		}
	default:
		cfg.PINMode = pinRandom
	}
	if cfg.Minutes < 1 || cfg.Minutes > 1440 {
		cfg.Temporary, cfg.Minutes = false, 0
	}
	if cfg.UploadOnly {
		cfg.ReadOnly = false
	}
	return cfg, nil
}

func (d *Desktop) loadConfig() { d.readSettings(d.cfgFile) }
func (d *Desktop) readSettings(path string) {
	b, err := os.ReadFile(path)
	if err != nil {
		return
	}
	cfg, err := decodeSettings(b, d.cfg.Dark)
	if err != nil {
		return
	}
	if d.portable && filepath.IsLocal(cfg.Folder) && filepath.Clean(cfg.Folder) != "." {
		cfg.Folder = filepath.Join(filepath.Dir(path), cfg.Folder)
	}
	if filepath.IsAbs(cfg.Folder) && filepath.Dir(cfg.Folder) != cfg.Folder {
		d.cfg = cfg
	}
}

func exists(path string) bool { _, err := os.Lstat(path); return !os.IsNotExist(err) }

func (d *Desktop) initStorage(home, appdata, dir string) {
	old := filepath.Join(home, "Documents", appName)
	d.cfg = defaultConfig(old, d.cfg.Dark)
	d.cfgFile = filepath.Join(appdata, appName, configName)
	d.loadUserSettings(home, appdata)
	if filepath.IsAbs(dir) && d.initPortable(dir, old) {
		return
	}
	_ = migrateDocument(d.cfgFile, "settings.json", d.cfg)
	if d.cfg.Folder == old {
		_ = os.MkdirAll(old, 0700)
	}
}

func (d *Desktop) initPortable(dir, old string) bool {
	// A fresh portable installation inherits only the chosen folder and theme.
	local, folder := filepath.Join(dir, configName), filepath.Join(dir, "共享文件")
	candidate := defaultConfig(d.cfg.Folder, d.cfg.Dark)
	if strings.EqualFold(candidate.Folder, old) {
		candidate.Folder = folder
	}
	hasLegacy := exists(filepath.Join(dir, portableSettings))
	if !exists(local) {
		if !hasLegacy && candidate.Folder == folder && os.MkdirAll(folder, 0700) != nil {
			return false
		}
		if err := migrateDocument(local, portableSettings, relativeConfig(local, candidate)); err != nil && !hasLegacy {
			return false
		}
	}
	d.portable, d.cfgFile, d.cfg = true, local, candidate
	if exists(local) {
		d.loadConfig()
	} else {
		d.readSettings(filepath.Join(dir, portableSettings))
	}
	if d.cfg.Folder == folder {
		_ = os.MkdirAll(folder, 0700)
	}
	return true
}

func (d *Desktop) loadUserSettings(home, appdata string) {
	if exists(d.cfgFile) {
		d.loadConfig()
		return
	}
	if old := filepath.Join(appdata, appName, "settings.json"); exists(old) {
		d.readSettings(old)
		return
	}
	if old := filepath.Join(home, "Documents", "LanFly"); isDirectory(old) && !isDirectory(d.cfg.Folder) {
		d.cfg.Folder = old
	}
	d.readSettings(filepath.Join(appdata, "LanFly", "settings.json"))
}

// Migrate only the selected location. A committed document always wins; old
// history must never reappear after a user has explicitly cleared it.
func migrateDocument(path, settingsName string, defaults Config) error {
	if exists(path) {
		return nil
	}
	dir := filepath.Dir(path)
	doc := configDocument{Settings: defaults, Devices: map[string]string{}, History: []Transfer{}}
	sources := map[string][]byte{}
	for _, name := range []string{settingsName, ".airtoss-devices.json", ".airtoss-history.json"} {
		source := filepath.Join(dir, name)
		st, err := os.Lstat(source)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		if !st.Mode().IsRegular() || isReparse(st) {
			continue
		}
		data, err := os.ReadFile(source)
		if err != nil {
			return err
		}
		switch name {
		case settingsName:
			cfg, err := decodeSettings(data, defaults.Dark)
			if err != nil {
				continue
			}
			if settingsName == portableSettings && filepath.IsAbs(cfg.Folder) {
				cfg = relativeConfig(path, cfg)
			}
			doc.Settings = cfg
		case ".airtoss-devices.json":
			var devices map[string]string
			if json.Unmarshal(data, &devices) != nil || devices == nil {
				continue
			}
			doc.Devices = devices
		case ".airtoss-history.json":
			var history []Transfer
			if json.Unmarshal(data, &history) != nil || history == nil {
				continue
			}
			doc.History = history
		}
		sources[source] = data
	}
	if err := writeDocument(path, doc); err != nil {
		return err
	}
	saved, err := readDocument(path)
	if err != nil || !reflect.DeepEqual(doc, saved) {
		return errors.New("合并配置校验失败，已保留旧文件")
	}
	for source, original := range sources {
		if current, err := os.ReadFile(source); err == nil && bytes.Equal(current, original) {
			_ = os.Remove(source)
		}
	}
	return nil
}

func relativeConfig(path string, cfg Config) Config {
	if rel, err := filepath.Rel(filepath.Dir(path), cfg.Folder); err == nil && filepath.IsLocal(rel) && rel != "." {
		cfg.Folder = rel
	}
	return cfg
}

func (d *Desktop) saveConfig(cfg Config) error {
	stored := cfg
	if d.portable {
		stored = relativeConfig(d.cfgFile, cfg)
	}
	if updateDocument(d.cfgFile, func(doc *configDocument) { doc.Settings = stored }) != nil {
		return errors.New("无法保存设置")
	}
	d.cfg = cfg
	return nil
}

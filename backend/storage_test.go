package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
)

func TestUnifiedPortableMigration(t *testing.T) {
	home, appdata, dir := t.TempDir(), t.TempDir(), t.TempDir()
	cfg := Config{Folder: "共享文件", PINMode: pinFixed, Dark: true, UploadOnly: true, Temporary: true, Minutes: 60}
	names := map[string]string{"one": "iPhone", "two": "iPhone 2"}
	history := []Transfer{{Kind: "上传", Name: "照片.jpg", FileID: "file-1", Dir: "iPhone 2", Bytes: 123, Result: "已保存"}}
	for name, data := range map[string]any{portableSettings: cfg, ".airtoss-devices.json": names, ".airtoss-history.json": history} {
		if err := writeJSON(filepath.Join(dir, name), data); err != nil {
			t.Fatal(err)
		}
	}
	open := func() *Desktop {
		d := &Desktop{}
		d.initStorage(home, appdata, dir)
		d.log = openTransferLog(dir, nil)
		return d
	}
	d := open()
	checkSingleFile(t, dir)
	if d.cfg.Folder != filepath.Join(dir, cfg.Folder) || !reflect.DeepEqual(d.History().Items, history) || !reflect.DeepEqual(loadVisitors(dir).names, names) {
		t.Fatal("missing migrated data")
	}
	doc, err := readDocument(d.cfgFile)
	if err != nil || doc.Settings != cfg {
		t.Fatal("unexpected portable settings", err)
	}
	book := loadVisitors(dir)
	var wg sync.WaitGroup
	wg.Go(func() {
		for i := range 12 {
			if err := d.SetDark(i%2 == 0); err != nil {
				t.Error(err)
			}
		}
	})
	wg.Go(func() {
		for i := range 12 {
			book.names[fmt.Sprint(i)] = fmt.Sprintf("Android %d", i)
			book.persist()
			if book.unsaved {
				t.Error("lost device write")
			}
		}
	})
	wg.Go(func() {
		for i := range 12 {
			d.log.add(Transfer{Name: fmt.Sprint(i), Kind: "导入"})
		}
	})
	wg.Wait()
	d = open()
	if d.cfg.Dark || len(d.History().Items) != 13 || !reflect.DeepEqual(loadVisitors(dir).names, book.names) {
		t.Fatal("overlapping writes lost another section")
	}
	if err := d.ClearHistory(); err != nil {
		t.Fatal(err)
	}
	d = open()
	if len(d.History().Items) != 0 || d.cfg.Dark || d.cfg.PINMode != pinFixed || !d.cfg.UploadOnly || !reflect.DeepEqual(loadVisitors(dir).names, book.names) {
		t.Fatal("clearing history affected settings or devices")
	}
	checkSingleFile(t, dir)
}
func checkSingleFile(t *testing.T, dir string) {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(dir, "*.json"))
	if err != nil || len(files) != 1 || filepath.Base(files[0]) != configName {
		t.Fatal("expected only unified configuration", files, err)
	}
}
func TestConfigMigrationPreservesUnreadableData(t *testing.T) {
	dir := t.TempDir()
	bad := []byte(`{"unreadable":`)
	old := filepath.Join(dir, ".airtoss-history.json")
	if err := os.WriteFile(old, bad, 0600); err != nil {
		t.Fatal(err)
	}
	cfg := Config{Folder: "共享文件", PINMode: pinRandom}
	if err := writeJSON(filepath.Join(dir, portableSettings), cfg); err != nil {
		t.Fatal(err)
	}
	d := Desktop{}
	d.initStorage(t.TempDir(), t.TempDir(), dir)
	if b, err := os.ReadFile(old); err != nil || !bytes.Equal(b, bad) {
		t.Fatal("unreadable legacy data was deleted")
	}
	if err := os.WriteFile(d.cfgFile, bad, 0600); err != nil {
		t.Fatal(err)
	}
	d.log = openTransferLog(dir, nil)
	if d.SetDark(true) == nil || d.ClearHistory() == nil {
		t.Fatal("broken config was replaced")
	}
	if b, err := os.ReadFile(d.cfgFile); err != nil || !bytes.Equal(b, bad) {
		t.Fatal("unreadable unified data was replaced")
	}
}
func TestUnifiedFallbackMigration(t *testing.T) {
	home, data := t.TempDir(), t.TempDir()
	dir := filepath.Join(data, appName)
	cfg := Config{Folder: t.TempDir(), ReadOnly: true, PINMode: pinFixed}
	if err := writeJSON(filepath.Join(dir, "settings.json"), cfg); err != nil {
		t.Fatal(err)
	}
	if err := writeJSON(filepath.Join(dir, ".airtoss-devices.json"), map[string]string{"a": "iPhone"}); err != nil {
		t.Fatal(err)
	}
	d := Desktop{}
	d.initStorage(home, data, "")
	if d.portable || d.cfg != cfg || loadVisitors(dir).names["a"] != "iPhone" {
		t.Fatal("lost non-portable preferences or devices")
	}
	checkSingleFile(t, dir)

	// A stale settings file must not override the unified configuration on restart.
	if err := writeJSON(filepath.Join(dir, "settings.json"), Config{Folder: t.TempDir(), PINMode: pinNone}); err != nil {
		t.Fatal(err)
	}
	reopened := Desktop{}
	reopened.initStorage(home, data, "")
	if reopened.cfg != cfg {
		t.Fatal("stale settings replaced the unified configuration")
	}
}

package main

import (
	"bytes"
	"crypto/rand"
	"encoding/binary"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDeviceArchiveReconnect(t *testing.T) {
	dir, settings := t.TempDir(), t.TempDir()
	var s *share
	var handler http.Handler
	start := func() {
		s = newShare(Config{PINMode: pinFixed, Folder: dir}, "PC", func() {}, func(string) {})
		s.visitors = loadVisitors(settings)
		s.log = openTransferLog(settings, nil)
		handler = s.handler(assets, "test")
	}
	post := func(endpoint, body string, cookie *http.Cookie, code int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest("POST", "http://test/api/"+endpoint, strings.NewReader(body))
		req.Header.Set("User-Agent", "Mozilla (iPhone)")
		req.Header.Set("X-AirToss", "1")
		if cookie != nil {
			req.AddCookie(cookie)
		}
		out := httptest.NewRecorder()
		handler.ServeHTTP(out, req)
		if out.Code != code {
			t.Fatalf("%s: %d %s", endpoint, out.Code, out.Body.String())
		}
		return out
	}
	login := func(prev *http.Cookie, name string) (*http.Cookie, *http.Cookie) {
		t.Helper()
		cookies := post("login", `{"pin":"0000"}`, prev, 204).Result().Cookies()
		var session, tag *http.Cookie
		for _, cookie := range cookies {
			switch cookie.Name {
			case "airtoss":
				session = cookie
			case "airtoss-visitor":
				tag = cookie
			}
		}
		if tag == nil || tag.MaxAge <= 0 || !tag.HttpOnly || session == nil || s.sessions[session.Value].Name != name {
			t.Fatal("wrong visitor assignment", name)
		}
		return session, tag
	}
	start()
	a, tagA := login(nil, "iPhone")
	b, tagB := login(nil, "iPhone 2")
	for _, cookie := range []*http.Cookie{a, b} {
		post("upload?sub=旅行&name=照片.jpg", "abcd", cookie, 200)
	}
	s.close()
	start()
	defer s.close()
	post("login", `{"pin":"1234"}`, tagB, 401)
	post("upload?name=x.txt", "x", tagB, 401)
	b, _ = login(tagB, "iPhone 2")
	a, _ = login(tagA, "iPhone")
	reply := post("upload?dir=iPhone%202/旅行&name=副本.jpg", "abcd", b, 200)
	path, _ := url.PathUnescape(reply.Header().Get("X-AirToss-Dir"))
	if path != "iPhone 2/旅行" || reply.Header().Get("X-AirToss-Duplicate") != "1" || !strings.Contains(reply.Body.String(), "照片.jpg") {
		t.Fatal(path, reply.Body.String())
	}
	post("folder?dir=旅行&sub=子目录/空目录", "", a, 204)
	if !isDirectory(filepath.Join(dir, "iPhone/旅行/子目录/空目录")) {
		t.Fatal("empty directory lost")
	}
	entries := s.log.items
	if len(entries) != 3 || entries[0].FileID == "" || entries[0].FileID != entries[1].FileID || entries[0].FileID == entries[2].FileID || entries[0].Dir != path {
		t.Fatalf("wrong original: %+v", entries)
	}
	login(nil, "iPhone 3")
	if err := os.Mkdir(filepath.Join(dir, "iPhone 4"), 0700); err != nil {
		t.Fatal(err)
	}
	login(nil, "iPhone 5")
}

func TestTargetIdentityRenameAndCleanup(t *testing.T) {
	base := t.TempDir()
	d := Desktop{cfg: Config{Folder: base}, log: openTransferLog(t.TempDir(), nil)}
	if err := createFolder(base, "a/b"); err != nil {
		t.Fatal(err)
	}
	put := func(name string, old bool) string {
		t.Helper()
		path := filepath.Join(base, "a/b", name)
		if err := os.WriteFile(path, []byte(name), 0600); err != nil {
			t.Fatal(err)
		}
		if old {
			at := time.Now().Add(-25 * time.Hour)
			if err := os.Chtimes(path, at, at); err != nil {
				t.Fatal(err)
			}
		}
		return path
	}
	put("first.txt", true)
	put("taken.txt", false)
	target, err := d.FileTarget("a/b", "first.txt")
	if err != nil {
		t.Fatal(err)
	}
	d.log.saved("导入", "本机", target.Name, target, 9, nil)
	for _, invalid := range []string{"taken.txt", "../bad.txt", ".hidden", "bad?.txt"} {
		if _, err := d.FileAction(target, "rename", invalid); err == nil {
			t.Fatal("invalid destination accepted", invalid)
		}
	}
	if _, err := d.FileAction(target, "rename", "renamed.txt"); err != nil {
		t.Fatal(err)
	}
	if d.log.items[0].Name != "renamed.txt" {
		t.Fatal("lost history after rename")
	}
	target.Name = "renamed.txt"
	if path, err := d.FileAction(target, "path", ""); err != nil || path != filepath.Join(base, "a/b/renamed.txt") {
		t.Fatal(path, err)
	}
	if err := os.Rename(filepath.Join(base, "a/b/renamed.txt"), filepath.Join(base, "a/b/original.txt")); err != nil {
		t.Fatal(err)
	}
	put("renamed.txt", false)
	if _, err := d.FileAction(target, "path", ""); err == nil {
		t.Fatal("replaced file matched stale ID")
	}
	if _, err := d.FileTarget("../a", "first.txt"); err == nil {
		t.Fatal("invalid path accepted")
	}
	part := func() string { return ".airtoss-" + rand.Text() + ".part" }
	old := put(part(), true)
	active := part()
	activeParts.Store(active, true)
	defer activeParts.Delete(active)
	kept := []string{put(active, true), put(part(), false), put(".airtoss-not-ours.part", true), put("personal.part", true)}
	cleanTransfers(base)
	if _, err := os.Stat(old); !os.IsNotExist(err) {
		t.Fatal("stale temp file not removed", old, err)
	}
	for _, path := range kept {
		if _, err := os.Stat(path); err != nil {
			t.Fatal(err)
		}
	}
}

func TestVideoDuration(t *testing.T) {
	for _, version := range []byte{0, 1} {
		data := make([]byte, 48)
		binary.BigEndian.PutUint32(data, 48)
		copy(data[4:], "moov")
		binary.BigEndian.PutUint32(data[8:], 40)
		copy(data[12:], "mvhd")
		data[16] = version
		if version == 0 {
			binary.BigEndian.PutUint32(data[28:], 600)
			binary.BigEndian.PutUint32(data[32:], 11400)
		} else {
			binary.BigEndian.PutUint32(data[36:], 600)
			binary.BigEndian.PutUint64(data[40:], 11400)
		}
		if movieDuration(bytes.NewReader(data), 48) != 19 || movieDuration(bytes.NewReader(data), 12) != 0 {
			t.Fatal("invalid duration", version)
		}
	}
}

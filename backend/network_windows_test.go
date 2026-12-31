package main

import (
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

func TestLANVisitFromRoutedNetwork(t *testing.T) {
	const addr = "192.168.1.10:53721"
	s := newShare(Config{PINMode: pinRandom}, "PC", func() {}, func(string) {})
	defer s.close()
	var visit string
	s.pageVisit = func(address, ip string) { visit = address + " " + ip }
	handler := s.handler(assets, addr)
	for _, ip := range []string{"192.168.2.21", "10.0.1.22"} {
		req := httptest.NewRequest("GET", "http://"+addr+"/", nil)
		req.RemoteAddr = ip + ":51123"
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != 200 || visit != addr+" "+ip {
			t.Fatalf("homepage request from another subnet was not seen: %s, %d", visit, w.Code)
		}
		req.URL.Path = "/api/files"
		w = httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != 401 {
			t.Fatalf("the connection check must not sign in a device: %d", w.Code)
		}
	}
}

func TestLANAddressChanges(t *testing.T) {
	freeAddress := func(ip string) string {
		t.Helper()
		ln, err := net.Listen("tcp4", ip+":0")
		if err != nil {
			t.Fatal(err)
		}
		defer ln.Close()
		return ln.Addr().String()
	}
	a, b := freeAddress("127.0.0.1"), freeAddress("127.0.0.2")
	cfg := Config{Folder: t.TempDir(), PINMode: pinRandom}
	s := newShare(cfg, "PC", func() {}, func(string) {})
	s.sessions["test"] = Device{"phone", "Android"}
	d := Desktop{active: s, cfg: cfg, expires: time.Now().Add(time.Hour).UnixMilli()}
	defer d.Stop()
	if !s.updateAddresses([]string{a, b}) || s.updateAddresses([]string{a, b, a}) {
		t.Fatal("unexpected change notification for the same set of listeners")
	}
	state := d.State()
	if len(state.Addresses) != 2 || state.Addresses[0].QR == state.Addresses[1].QR || state.NetworkIssue != "" {
		t.Fatal("expected a distinct QR per available address")
	}
	check := func(addr, host, origin string, want int) {
		t.Helper()
		req, _ := http.NewRequest("GET", "http://"+addr+"/api/state", nil)
		req.Host = host
		req.Header.Set("Origin", "http://"+origin)
		req.AddCookie(&http.Cookie{Name: "airtoss", Value: "test"})
		client := http.Client{Timeout: 2 * time.Second, Transport: &http.Transport{DisableKeepAlives: true}}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != want || !strings.Contains(resp.Header.Get("Content-Security-Policy"), "ws://"+addr+";") {
			t.Fatalf("wrong Host/Origin or websocket policy for %s: %s", addr, resp.Status)
		}
	}
	check(a, a, a, 200)
	check(b, b, b, 200)
	check(a, b, b, 403)
	check(b, b, a, 403)
	connect := func(addr string) *websocket.Conn {
		t.Helper()
		dial := websocket.Dialer{HandshakeTimeout: 2 * time.Second}
		conn, _, err := dial.Dial("ws://"+addr+"/api/live", http.Header{"Cookie": {"airtoss=test"}, "Origin": {"http://" + addr}})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { conn.Close() })
		conn.SetReadDeadline(time.Now().Add(3 * time.Second))
		if _, msg, err := conn.ReadMessage(); err != nil || string(msg) != "state" {
			t.Fatalf("no initial WS state: %v", err)
		}
		return conn
	}
	first, second := connect(a), connect(b)
	s.updateAddresses([]string{b})
	if _, _, err := first.ReadMessage(); err == nil || errors.Is(err, os.ErrDeadlineExceeded) {
		t.Fatalf("removed listener's websocket was not closed: %v", err)
	}
	s.broadcast("files", "all")
	if _, msg, err := second.ReadMessage(); err != nil || string(msg) != "files" {
		t.Fatalf("lost the unaffected socket: %v", err)
	}
	s.updateAddresses(nil)
	if offline := d.State(); !offline.Running || len(offline.Addresses) != 0 || offline.NetworkIssue == "" {
		t.Fatal("offline share should be stoppable without displaying a stale QR")
	}
	s.updateAddresses([]string{a})
	check(a, a, a, 200)
	if next := d.State(); next.Code != state.Code || next.Expires != state.Expires || len(next.Addresses) != 1 {
		t.Fatal("network recovery reset the PIN or expiry")
	}
	d.Stop()
	if s.updateAddresses([]string{a}) || d.State().Running {
		t.Fatal("a stale network poll revived the share")
	}
}

package main

import (
	"encoding/base64"
	"fmt"
	"net"
	"net/http"
	"slices"
	"sync/atomic"
	"time"

	qrcode "github.com/skip2/go-qrcode"
	"golang.org/x/sys/windows"
)

type AccessPoint struct {
	URL string `json:"url"`
	QR  string `json:"qr"`
}

type endpoint struct {
	point  AccessPoint
	server *http.Server
	ended  atomic.Bool
}

// Bind each physical LAN address separately. Never listen on a wildcard,
// a public IP, or a virtual interface just to support a second LAN.
func lanAddresses() ([]string, error) {
	const hardwareInterface = 1 // MIB_IF_ROW2.HardwareInterface
	interfaces, err := net.Interfaces()
	if err != nil {
		return nil, err
	}
	var wifi, wired []string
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
		addrs, err := nic.Addrs()
		if err != nil {
			continue
		}
		for _, addr := range addrs {
			v, ok := addr.(*net.IPNet)
			if !ok || v.IP.To4() == nil || !v.IP.IsPrivate() {
				continue
			}
			address := fmt.Sprintf("%s:%d", v.IP, sharePort)
			if row.Type == windows.IF_TYPE_IEEE80211 {
				wifi = append(wifi, address)
			} else {
				wired = append(wired, address)
			}
		}
	}
	slices.Sort(wifi)
	slices.Sort(wired)
	return append(wifi, wired...), nil
}

func (s *share) networkState() ([]AccessPoint, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.addresses, s.networkIssue
}

func (s *share) watchNetwork() {
	ticker := time.NewTicker(3 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-s.done:
			return
		case <-ticker.C:
			if addrs, err := lanAddresses(); err == nil && s.updateAddresses(addrs) {
				s.notify()
			}
		}
	}
}

func (s *share) listen(addr string) (*endpoint, error) {
	ln, err := net.Listen("tcp4", addr)
	if err != nil {
		return nil, err
	}
	ep := &endpoint{
		point: accessPoint("http://" + addr + "/"),
		server: &http.Server{Handler: s.handler(assets, addr), ReadHeaderTimeout: 8 * time.Second,
			IdleTimeout: 90 * time.Second, MaxHeaderBytes: 32768},
	}
	go func() {
		_ = ep.server.Serve(ln)
		ep.ended.Store(true)
	}()
	return ep, nil
}

func accessPoint(url string) AccessPoint {
	code, _ := qrcode.New(url, qrcode.Medium)
	code.DisableBorder = true
	png, _ := code.PNG(-10)
	return AccessPoint{URL: url, QR: "data:image/png;base64," + base64.StdEncoding.EncodeToString(png)}
}

// Keep unaffected transfers and the share's PIN, sessions and expiry intact.
func (s *share) updateAddresses(addrs []string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return false
	}
	if s.endpoints == nil {
		s.endpoints = make(map[string]*endpoint)
	}
	for addr, ep := range s.endpoints {
		if !ep.ended.Load() && slices.Contains(addrs, addr) {
			continue
		}
		delete(s.endpoints, addr)
		ep.server.Close()
		// HTTP Server.Close does not close upgraded WebSockets.
		for c := range s.clients {
			if c.LocalAddr().String() == addr {
				c.Close()
			}
		}
	}
	var points []AccessPoint
	issue := ""
	seen := make(map[string]bool)
	for _, addr := range addrs {
		if seen[addr] {
			continue
		}
		seen[addr] = true
		ep := s.endpoints[addr]
		if ep == nil {
			var err error
			ep, err = s.listen(addr)
			if err != nil {
				issue = fmt.Sprintf("暂时无法监听 %s，请检查网络或端口占用", addr)
				continue
			}
			s.endpoints[addr] = ep
		}
		points = append(points, ep.point)
	}
	if len(addrs) == 0 {
		issue = "网络恢复后会自动更新地址和二维码"
	}
	changed := !slices.Equal(points, s.addresses) || issue != s.networkIssue
	s.addresses, s.networkIssue = points, issue
	return changed
}

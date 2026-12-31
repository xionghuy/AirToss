package main

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"math/big"
	"net"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

type Device struct {
	ID   string `json:"id"`
	Name string `json:"name"`
}
type OnlineDevice struct {
	Device
	IP string `json:"ip"`
}
type session struct {
	Device
	ctx    context.Context
	cancel context.CancelFunc
}

func newSession(d Device) *session {
	ctx, cancel := context.WithCancel(context.Background())
	return &session{d, ctx, cancel}
}

type Message struct {
	RequestID string `json:"-"`
	From      string `json:"from"`
	To        string `json:"to"`
	Name      string `json:"name"`
	Text      string `json:"text"`
	Time      int64  `json:"time"`
}
type Snapshot struct {
	Draining   bool           `json:"draining,omitempty"`
	Host       string         `json:"host"`
	Dark       bool           `json:"dark"`
	ReadOnly   bool           `json:"readOnly"`
	UploadOnly bool           `json:"uploadOnly"`
	Me         string         `json:"me"`
	Devices    []OnlineDevice `json:"devices"`
	Messages   []Message      `json:"messages"`
}
type peer struct {
	Device
	state, files chan struct{}
}
type attempts struct {
	count int
	until time.Time
}
type share struct {
	draining        bool
	tasks           map[*activity]bool
	shortages       map[string]*DiskInfo
	mu              sync.Mutex
	base, host, pin string
	endpoints       map[string]*endpoint
	addresses       []AccessPoint
	networkIssue    string
	done            chan struct{}
	clients         map[*websocket.Conn]peer
	sessions        map[string]*session
	visitors        visitorBook
	log             *transferLog
	failed          map[string]attempts
	history         []Message
	closed          bool
	dark            bool
	notify          func()
	received        func(string)
	fileUpdate      func()
	uploaded        func(string)
	archives        map[string]archiveRequest
	uploads         map[uploadKey]*uploadResult
	downloads       map[downloadKey]*downloadGroup
	writes          *writeAccess
	reads           context.Context
	cancelReads     context.CancelFunc
}

func newShare(cfg Config, host string, notify func(), received func(string)) *share {
	s := &share{tasks: make(map[*activity]bool), shortages: make(map[string]*DiskInfo), base: cfg.Folder, host: host, dark: cfg.Dark, notify: notify, received: received, done: make(chan struct{}),
		clients: make(map[*websocket.Conn]peer), sessions: make(map[string]*session), failed: make(map[string]attempts),
		archives: make(map[string]archiveRequest), uploads: make(map[uploadKey]*uploadResult)}
	s.setReadOnly(cfg.ReadOnly)
	s.setUploadOnly(cfg.UploadOnly)
	switch cfg.PINMode {
	case pinNone:
	case pinFixed:
		s.pin = "0000"
	default:
		n, err := rand.Int(rand.Reader, big.NewInt(10_000))
		if err != nil {
			panic(err)
		}
		s.pin = fmt.Sprintf("%04d", n.Int64())
	}
	return s
}

// Each readable period owns its requests and ZIP tickets. Revoking access
// also cancels requests that were already streaming before the switch.
func (s *share) setUploadOnly(enabled bool) {
	if enabled && s.reads != nil {
		s.cancelReads()
		s.reads, s.cancelReads = nil, nil
		clear(s.archives)
		s.finishIdleDownloads("")
	} else if !enabled && s.reads == nil {
		s.reads, s.cancelReads = context.WithCancel(context.Background())
	}
}

func (s *share) close() {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return
	}
	s.closed = true
	for a := range s.tasks {
		s.finishLocked(a)
	}
	for _, session := range s.sessions {
		session.cancel()
	}
	s.setReadOnly(true)
	s.setUploadOnly(true)
	close(s.done)
	endpoints := s.endpoints
	s.endpoints, s.addresses = nil, nil
	for c := range s.clients {
		c.Close()
	}
	s.mu.Unlock()
	for _, ep := range endpoints {
		ep.server.Close()
	}
}

func (s *share) snapshot(id string) Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := Snapshot{Draining: s.draining, Host: s.host, Dark: s.dark, ReadOnly: s.writes == nil, UploadOnly: s.reads == nil, Me: id, Devices: []OnlineDevice{}, Messages: []Message{}}
	if id == "host" {
		seen := map[string]bool{}
		for c, p := range s.clients {
			if !seen[p.ID] {
				ip, _, _ := net.SplitHostPort(c.RemoteAddr().String())
				out.Devices = append(out.Devices, OnlineDevice{p.Device, ip})
				seen[p.ID] = true
			}
		}
		sort.Slice(out.Devices, func(i, j int) bool { return out.Devices[i].Name < out.Devices[j].Name })
	}
	for _, m := range s.history {
		if id == "host" || m.To == "all" || m.To == id || m.From == id {
			out.Messages = append(out.Messages, m)
		}
	}
	return out
}

func (d *Desktop) Disconnect(id string) error {
	d.mu.Lock()
	s := d.active
	d.mu.Unlock()
	if s == nil {
		return errors.New("共享已停止")
	}
	s.mu.Lock()
	var sockets []*websocket.Conn
	for c, p := range s.clients {
		if p.ID == id {
			sockets = append(sockets, c)
			delete(s.clients, c)
		}
	}
	if len(sockets) == 0 {
		s.mu.Unlock()
		return errors.New("设备已离线")
	}
	s.dropPaused(id)
	s.finishIdleDownloads(id)
	delete(s.shortages, id)
	for _, session := range s.sessions {
		if session.ID == id {
			session.cancel()
		}
	}
	s.mu.Unlock()
	deadline := time.Now().Add(time.Second)
	for _, c := range sockets {
		_ = c.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(4001, "disconnected"), deadline)
		c.Close()
	}
	s.notify()
	return nil
}

func (s *share) broadcast(kind, target string) {
	s.mu.Lock()
	if kind == "files" && s.reads == nil {
		s.mu.Unlock()
		return
	}
	for _, p := range s.clients {
		if target != "all" && p.ID != target {
			continue
		}
		ch := p.state
		if kind == "files" {
			ch = p.files
		}
		select {
		case ch <- struct{}{}:
		default:
		}
	}
	s.mu.Unlock()
}

func (s *share) filesChanged() {
	if s.fileUpdate != nil {
		s.fileUpdate()
	} else {
		s.broadcast("files", "all")
	}
}

func (s *share) send(from Device, to, text, id string) error {
	if len(id) > 80 {
		return errors.New("消息编号无效")
	}
	if strings.TrimSpace(text) == "" || len(text) > 65536 {
		return errors.New("请输入不超过 64 KB 的文字")
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return errors.New("共享已停止")
	}
	if id != "" {
		for _, m := range s.history {
			if m.From == from.ID && m.RequestID == id {
				s.mu.Unlock()
				return nil
			}
		}
	}
	if from.ID != "host" {
		to = "host"
	} else {
		found := false
		for _, p := range s.clients {
			if p.ID == to || to == "all" {
				found = true
				break
			}
		}
		if !found {
			s.mu.Unlock()
			return errors.New("暂时没有连接的设备")
		}
	}
	s.history = append(s.history, Message{id, from.ID, to, from.Name, text, time.Now().UnixMilli()})
	if len(s.history) > 100 {
		s.history = s.history[1:]
	}
	s.mu.Unlock()
	if from.ID != "host" {
		s.received(text)
		s.broadcast("state", from.ID)
	} else {
		s.broadcast("state", to)
	}
	s.notify()
	return nil
}

func (s *share) live(w http.ResponseWriter, r *http.Request, session *session) {
	c, err := (&websocket.Upgrader{HandshakeTimeout: 5 * time.Second}).Upgrade(w, r, nil)
	if err != nil {
		return
	}
	defer c.Close()
	p := peer{session.Device, make(chan struct{}, 1), make(chan struct{}, 1)}
	p.state <- struct{}{}
	s.mu.Lock()
	// An address may have been removed while the upgrade was in progress.
	ep := s.endpoints[r.Host]
	if s.closed || session.ctx.Err() != nil || (s.endpoints != nil && (ep == nil || ep.server != r.Context().Value(http.ServerContextKey))) {
		s.mu.Unlock()
		return
	}
	s.clients[c] = p
	s.mu.Unlock()
	s.notify()
	defer func() { s.mu.Lock(); delete(s.clients, c); s.mu.Unlock(); s.notify() }()
	done := make(chan struct{})
	c.SetReadLimit(1024)
	c.SetReadDeadline(time.Now().Add(45 * time.Second))
	c.SetPongHandler(func(string) error { return c.SetReadDeadline(time.Now().Add(45 * time.Second)) })
	go func() {
		defer close(done)
		for {
			if _, _, err := c.ReadMessage(); err != nil {
				return
			}
		}
	}()
	timer := time.NewTicker(15 * time.Second)
	defer timer.Stop()
	for {
		var kind string
		select {
		case <-done:
			return
		case <-p.state:
			kind = "state"
		case <-p.files:
			kind = "files"
		case <-timer.C:
			if c.WriteControl(websocket.PingMessage, nil, time.Now().Add(5*time.Second)) != nil {
				return
			}
			continue
		}
		c.SetWriteDeadline(time.Now().Add(5 * time.Second))
		if c.WriteMessage(websocket.TextMessage, []byte(kind)) != nil {
			return
		}
	}
}

func deviceName(ua string) string {
	for _, name := range []string{"iPhone", "iPad", "Android", "Windows", "Macintosh", "Linux"} {
		if strings.Contains(ua, name) {
			if name == "Macintosh" {
				return "Mac"
			}
			return name
		}
	}
	return "浏览器"
}
func (s *share) login(w http.ResponseWriter, r *http.Request) {
	var req struct {
		PIN string `json:"pin"`
	}
	if json.NewDecoder(http.MaxBytesReader(w, r.Body, 1024)).Decode(&req) != nil {
		http.Error(w, "请求格式错误", 400)
		return
	}
	ip, _, _ := net.SplitHostPort(r.RemoteAddr)
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.pin != "" {
		a := s.failed[ip]
		if time.Now().After(a.until) {
			a = attempts{until: time.Now().Add(time.Minute)}
		}
		if a.count >= 6 {
			http.Error(w, "尝试次数过多，请稍后再试", 429)
			return
		}
		if req.PIN != s.pin {
			if req.PIN != "" {
				a.count++
				s.failed[ip] = a
			}
			http.Error(w, "请输入电脑上显示的 PIN 码", 401)
			return
		}
		delete(s.failed, ip)
	}
	if cookie, err := r.Cookie("airtoss"); err == nil {
		if prev := s.sessions[cookie.Value]; prev != nil && prev.ctx.Err() != nil {
			delete(s.sessions, cookie.Value)
		}
	}
	if len(s.sessions) >= 2048 {
		http.Error(w, "连接数量已达上限，请重新开启共享", 503)
		return
	}
	name, visitorID := s.visitorName(r)
	token := rand.Text()
	s.sessions[token] = newSession(Device{rand.Text(), name})
	http.SetCookie(w, &http.Cookie{Name: "airtoss", Value: token, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode})
	http.SetCookie(w, &http.Cookie{Name: "airtoss-visitor", Value: visitorID, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode, MaxAge: 365 * 24 * 3600})
	w.WriteHeader(204)
}

func reply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	json.NewEncoder(w).Encode(v)
}

func (s *share) handler(assets fs.FS, addr string) http.Handler {
	static := http.FileServerFS(assets)
	// Deliver the host theme before the first paint, including the PIN screen.
	index, _ := fs.ReadFile(assets, "index.html")
	darkIndex := strings.NewReplacer(
		`data-theme="light"`, `data-theme="dark"`,
		`content="only light"`, `content="only dark"`,
		`content="#ffffff"`, `content="#000000"`,
	).Replace(string(index))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data: blob:; style-src 'self' 'unsafe-inline'; connect-src 'self' ws://"+addr+"; object-src 'none'; base-uri 'none'; frame-ancestors 'none'")
		if r.Host != addr || (r.Header.Get("Origin") != "" && r.Header.Get("Origin") != "http://"+addr) {
			http.Error(w, "请使用电脑上显示的地址", 403)
			return
		}
		if r.Method == "POST" && r.Header.Get("X-AirToss") != "1" {
			http.Error(w, "禁止访问", 403)
			return
		}
		if !strings.HasPrefix(r.URL.Path, "/api/") {
			if r.Method == "GET" && r.URL.Path == "/" && len(index) != 0 {
				s.mu.Lock()
				dark := s.dark
				s.mu.Unlock()
				if dark {
					w.Header().Set("Content-Type", "text/html; charset=utf-8")
					_, _ = w.Write([]byte(darkIndex))
					return
				}
			}
			static.ServeHTTP(w, r)
			return
		}
		if r.URL.Path == "/api/login" && r.Method == "POST" {
			s.mu.Lock()
			blocked := s.draining || s.closed
			s.mu.Unlock()
			if blocked {
				expiredRequest(w)
				return
			}
			s.login(w, r)
			return
		}
		cookie, _ := r.Cookie("airtoss")
		var visitor *session
		if cookie != nil {
			s.mu.Lock()
			visitor = s.sessions[cookie.Value]
			s.mu.Unlock()
		}
		if visitor == nil {
			http.Error(w, "请重新连接", 401)
			return
		}
		// A revoked cookie is distinct from a new visit: even without a PIN,
		// background retries must wait for the user to explicitly reconnect.
		if visitor.ctx.Err() != nil {
			http.Error(w, "电脑已断开此设备", http.StatusGone)
			return
		}
		d := visitor.Device
		s.mu.Lock()
		draining := s.draining || s.closed
		s.mu.Unlock()
		if draining {
			switch r.URL.Path {
			case "/api/state", "/api/live", "/api/upload", "/api/upload-progress", "/api/cancel":
			case "/api/file":
				// Only a range belonging to an admitted download may continue.
				q := r.URL.Query()
				if r.Method != "GET" || q.Get("dl") == "" || q.Get("preview") == "1" || q.Get("thumb") == "1" || !validName(q.Get("name")) {
					expiredRequest(w)
					return
				}
			default:
				expiredRequest(w)
				return
			}
		}
		if r.URL.Path != "/api/live" {
			ctx, cancel := context.WithCancel(r.Context())
			defer cancel()
			r = r.WithContext(ctx)
			abort := sync.OnceFunc(func() {
				cancel()
				controller := http.NewResponseController(w)
				_ = controller.SetReadDeadline(time.Now())
				_ = controller.SetWriteDeadline(time.Now())
			})
			var stopRead func() bool
			switch r.URL.Path {
			case "/api/files", "/api/file", "/api/archive":
				s.mu.Lock()
				reads := s.reads
				s.mu.Unlock()
				if reads == nil {
					http.Error(w, "当前仅允许上传文件", http.StatusForbidden)
					return
				}
				stopRead = context.AfterFunc(reads, abort)
			}
			stop := context.AfterFunc(visitor.ctx, abort)
			defer func() {
				peerStopped := !stop()
				readStopped := stopRead != nil && !stopRead()
				if peerStopped || readStopped {
					abort() // Wait for the interrupt before releasing the response writer.
				}
			}()
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /api/state":
			reply(w, s.snapshot(d.ID))
		case "GET /api/live":
			s.live(w, r, visitor)
		case "POST /api/message":
			var body struct {
				Text string `json:"text"`
				ID   string `json:"id"`
			}
			if json.NewDecoder(http.MaxBytesReader(w, r.Body, 400000)).Decode(&body) != nil {
				http.Error(w, "消息过长或无效", 400)
				return
			}
			if r.Context().Err() != nil {
				return
			}
			if err := s.send(d, "host", body.Text, body.ID); err != nil {
				http.Error(w, err.Error(), 400)
				return
			}
			w.WriteHeader(204)
		case "GET /api/files":
			items, err := listing(s.base, r.URL.Query().Get("dir"))
			if err != nil {
				http.Error(w, err.Error(), 404)
				return
			}
			reply(w, items)
		case "GET /api/file", "HEAD /api/file":
			q := r.URL.Query()
			if q.Get("preview") == "1" || q.Get("thumb") == "1" || !validName(q.Get("name")) {
				serveFile(s.base, w, r)
				return
			}
			s.downloadFile(w, r, d)
		case "POST /api/archive":
			s.prepareArchive(w, r, d.ID)
		case "GET /api/archive":
			s.downloadArchive(w, r, d)
		case "POST /api/space":
			s.preflight(w, r, d)
		case "GET /api/upload-progress":
			s.uploadProgress(w, r, d)
		case "POST /api/cancel":
			s.cancelUpload(w, r, d)
		case "POST /api/folder", "POST /api/upload":
			s.mu.Lock()
			access := s.writes
			s.mu.Unlock()
			if access == nil {
				http.Error(w, errReadOnly.Error(), http.StatusForbidden)
				return
			}
			if r.URL.Path == "/api/upload" {
				s.upload(w, r, visitor, access)
				return
			}
			q := r.URL.Query()
			if err := access.createFolder(s.base, uploadDirectory(d.Name, q.Get("dir"), q.Get("sub"))); err != nil {
				writeError(w, err)
				return
			}
			s.filesChanged()
			w.WriteHeader(204)
		default:
			http.NotFound(w, r)
		}
	})
}

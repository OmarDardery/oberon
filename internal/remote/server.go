// Package remote serves Oberon's HTTP API, the phone remote and the home
// screen page.
package remote

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/OmarDardery/oberon/internal/daemon"
	"github.com/OmarDardery/oberon/web"
)

// Level is how much a caller may do.
type Level int

// Levels, lowest first.
const (
	None   Level = iota
	Remote       // a paired phone
	Home         // the home screen page on the TV
	Local        // the local socket: CLI and idle hooks
)

type levelKey struct{}

// Server is the HTTP side of Oberon.
type Server struct {
	d      *daemon.Daemon
	tokens *Tokens
	log    *slog.Logger
	mux    *http.ServeMux
	hosts  map[string]bool // allowed host names besides IP literals

	liveMu sync.Mutex
	live   map[*liveConn]struct{}
}

// liveConn is an open event stream or input socket of a paired phone.
type liveConn struct {
	token string
	close func()
}

// keepLive registers a phone's long-lived connection, so that forgetting the
// phone closes it. The returned function ends the registration.
func (s *Server) keepLive(r *http.Request, close func()) func() {
	if s.level(r) != Remote {
		return func() {}
	}
	c := &liveConn{token: requestToken(r), close: close}
	s.liveMu.Lock()
	s.live[c] = struct{}{}
	s.liveMu.Unlock()
	// Forgotten between the check at the door and now.
	if !s.tokens.Valid(c.token) {
		close()
	}
	return func() {
		s.liveMu.Lock()
		delete(s.live, c)
		s.liveMu.Unlock()
	}
}

// dropForgotten closes the connections of phones that are no longer paired.
func (s *Server) dropForgotten() {
	s.liveMu.Lock()
	defer s.liveMu.Unlock()
	for c := range s.live {
		if !s.tokens.Valid(c.token) {
			c.close()
		}
	}
}

// New builds the handler.
func New(d *daemon.Daemon, tokens *Tokens, log *slog.Logger) *Server {
	s := &Server{d: d, tokens: tokens, log: log, mux: http.NewServeMux(), hosts: allowedHosts(d), live: map[*liveConn]struct{}{}}
	s.routes()
	return s
}

// allowedHosts lists the host names the remote answers to: localhost, this
// machine's name (also .local and .lan), the publicURL host and the config's
// allowedHosts. IP literals are always allowed.
func allowedHosts(d *daemon.Daemon) map[string]bool {
	cfg := d.Config()
	hosts := map[string]bool{"localhost": true}
	if name, err := os.Hostname(); err == nil && name != "" {
		name = strings.ToLower(name)
		hosts[name] = true
		short, _, _ := strings.Cut(name, ".")
		hosts[short+".local"] = true
		hosts[short+".lan"] = true
	}
	if cfg.PublicURL != "" {
		if u, err := url.Parse(cfg.PublicURL); err == nil && u.Hostname() != "" {
			hosts[strings.ToLower(u.Hostname())] = true
		}
	}
	for _, h := range cfg.AllowedHosts {
		hosts[strings.ToLower(h)] = true
	}
	return hosts
}

// hostAllowed checks the Host header. A web page that rebinds its own name
// to this machine's address still sends its own name, so it is refused. An
// IP literal can't be rebound, so any is fine.
func (s *Server) hostAllowed(host string) bool {
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.TrimSuffix(strings.Trim(strings.ToLower(host), "[]"), ".")
	if net.ParseIP(host) != nil {
		return true
	}
	return s.hosts[host]
}

// ServeHTTP implements http.Handler.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	if _, local := r.Context().Value(levelKey{}).(Level); !local && !s.hostAllowed(r.Host) {
		writeErr(w, http.StatusMisdirectedRequest, fmt.Errorf("unknown host %q: add it to Oberon's allowedHosts", r.Host))
		return
	}
	if !strings.HasPrefix(r.URL.Path, "/api/") {
		w.Header().Set("Content-Security-Policy", csp(r.Host))
		w.Header().Set("X-Frame-Options", "DENY")
	}
	s.mux.ServeHTTP(w, r)
}

// csp keeps the pages to their own scripts and their own server.
func csp(host string) string {
	return "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; " +
		"img-src 'self' data: blob:; font-src 'self'; connect-src 'self' ws://" + host + " wss://" + host + "; " +
		"object-src 'none'; base-uri 'none'; form-action 'self'; frame-ancestors 'none'"
}

// clientAddr is the caller's address, for pairing limits. Behind a reverse
// proxy on this machine it is the proxy's X-Real-IP.
func clientAddr(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		if real := strings.TrimSpace(r.Header.Get("X-Real-IP")); real != "" {
			return real
		}
	}
	return host
}

func fromLoopback(r *http.Request) bool {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return false
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback() && r.Header.Get("X-Real-IP") == "" && r.Header.Get("X-Forwarded-For") == ""
}

// LocalHandler wraps the server for the Unix socket: every caller is Local.
func (s *Server) LocalHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), levelKey{}, Local)))
	})
}

func requestToken(r *http.Request) string {
	if h := r.Header.Get("Authorization"); strings.HasPrefix(h, "Bearer ") {
		return strings.TrimPrefix(h, "Bearer ")
	}
	if p := r.URL.Path; r.Method == http.MethodGet && (p == "/api/events" || p == "/api/ws" || p == "/api/wallpaper" ||
		strings.HasPrefix(p, "/api/store/icon/") || (strings.HasPrefix(p, "/api/apps/") && strings.HasSuffix(p, "/icon"))) {
		// EventSource, WebSocket and pictures can't set headers in browsers.
		return r.URL.Query().Get("token")
	}
	return ""
}

func (s *Server) level(r *http.Request) Level {
	if l, ok := r.Context().Value(levelKey{}).(Level); ok {
		return l
	}
	tok := requestToken(r)
	if tok == "" {
		return None
	}
	// The home screen runs on this machine; its token is only good there.
	if ht := s.d.HomeToken(); ht != "" && fromLoopback(r) && subtle.ConstantTimeCompare([]byte(tok), []byte(ht)) == 1 {
		return Home
	}
	if s.tokens.Valid(tok) {
		return Remote
	}
	return None
}

func (s *Server) need(l Level, h func(http.ResponseWriter, *http.Request)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		got := s.level(r)
		if got < l {
			if got == None {
				w.Header().Set("WWW-Authenticate", "Bearer")
				writeErr(w, http.StatusUnauthorized, errors.New("pair this device first"))
				return
			}
			writeErr(w, http.StatusForbidden, errors.New("only allowed on the local socket"))
			return
		}
		h(w, r)
	}
}

func (s *Server) routes() {
	remoteFS, _ := fs.Sub(web.FS, "remote")
	tvFS, _ := fs.Sub(web.FS, "tv")
	s.mux.Handle("GET /", http.FileServer(http.FS(remoteFS)))
	s.mux.Handle("GET /tv/", http.StripPrefix("/tv/", http.FileServer(http.FS(tvFS))))

	fontFS, _ := fs.Sub(web.FS, "fonts")
	s.mux.Handle("GET /fonts/", http.StripPrefix("/fonts/", http.FileServer(http.FS(fontFS))))
	s.mux.HandleFunc("GET /theme.css", s.theme)

	s.mux.HandleFunc("GET /api/state", s.need(Remote, s.state))
	s.mux.HandleFunc("GET /api/events", s.need(Remote, s.events))
	s.mux.HandleFunc("GET /api/ws", s.need(Remote, s.ws))
	s.mux.HandleFunc("POST /api/apps/{id}/{action}", s.need(Remote, s.appAction))
	s.storeRoutes()
	s.mux.HandleFunc("POST /api/shortcuts", s.need(Remote, s.addShortcut))
	s.mux.HandleFunc("DELETE /api/shortcuts/{id}", s.need(Remote, s.removeShortcut))
	s.mux.HandleFunc("GET /api/style", s.need(Remote, s.style))
	s.mux.HandleFunc("PATCH /api/style", s.need(Remote, s.setStyle))
	s.mux.HandleFunc("DELETE /api/style", s.need(Remote, s.resetStyle))
	s.mux.HandleFunc("GET /api/wallpaper", s.need(Remote, s.wallpaper))
	s.mux.HandleFunc("PUT /api/wallpaper", s.need(Remote, s.setWallpaper))
	s.mux.HandleFunc("POST /api/home", s.need(Remote, s.simple(s.d.UserHome)))
	s.mux.HandleFunc("POST /api/overview", s.need(Remote, s.simple(s.d.Overview)))
	s.mux.HandleFunc("POST /api/key", s.need(Remote, s.key))
	s.mux.HandleFunc("POST /api/text", s.need(Remote, s.text))
	s.mux.HandleFunc("POST /api/pointer", s.need(Remote, s.pointer))
	s.mux.HandleFunc("POST /api/screen", s.need(Remote, s.screen))
	s.mux.HandleFunc("POST /api/screen/hold", s.need(Local, s.hold))
	s.mux.HandleFunc("POST /api/screensaver", s.need(Local, s.screensaver))
	s.mux.HandleFunc("POST /api/pair/start", s.pairStart)
	s.mux.HandleFunc("DELETE /api/pair/start", s.need(Home, s.pairCancel))
	s.mux.HandleFunc("POST /api/pair", s.pair)
	s.mux.HandleFunc("DELETE /api/pair", s.need(Remote, s.unpair))
	s.mux.HandleFunc("GET /api/devices", s.need(Remote, s.devices))
	s.mux.HandleFunc("DELETE /api/devices/{id}", s.need(Remote, s.forgetDevice))
	s.mux.HandleFunc("POST /api/home/session", s.homeSession)
	s.mux.HandleFunc("GET /api/health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"ok": true})
	})
}

func (s *Server) state(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, s.d.Snapshot(s.level(r) >= Home))
}

// events streams the state as Server-Sent Events on every change.
func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	fl, ok := w.(http.Flusher)
	if !ok {
		writeErr(w, http.StatusInternalServerError, errors.New("streaming unsupported"))
		return
	}
	withCode := s.level(r) >= Home
	ctx, stop := context.WithCancel(r.Context())
	defer stop()
	defer s.keepLive(r, stop)()
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	ch, cancel := s.d.Subscribe()
	defer cancel()
	ping := time.NewTicker(25 * time.Second)
	defer ping.Stop()
	var last []byte
	send := func() bool {
		b, _ := json.Marshal(s.d.Snapshot(withCode))
		if string(b) == string(last) {
			return true
		}
		last = b
		if _, err := fmt.Fprintf(w, "event: state\ndata: %s\n\n", b); err != nil {
			return false
		}
		fl.Flush()
		return true
	}
	if !send() {
		return
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-ch:
			// Coalesce bursts (window snapshots come up to every 16 ms).
			time.Sleep(30 * time.Millisecond)
			if !send() {
				return
			}
		case <-ping.C:
			if _, err := io.WriteString(w, ": ping\n\n"); err != nil {
				return
			}
			fl.Flush()
		}
	}
}

// wsMessage is one message on the input WebSocket.
type wsMessage struct {
	T    string  `json:"t"` // key, combo, text, move, click, rclick, mclick, down, up, scroll, scrollend, home, open
	Key  string  `json:"k,omitempty"`
	Text string  `json:"s,omitempty"`
	DX   float64 `json:"dx,omitempty"`
	DY   float64 `json:"dy,omitempty"`
	ID   string  `json:"id,omitempty"`
}

// wsPingEvery keeps the input socket alive: browsers don't ping, and the
// server drops a socket it hears nothing on for two minutes.
var wsPingEvery = 30 * time.Second

func (s *Server) ws(w http.ResponseWriter, r *http.Request) {
	lvl := s.level(r)
	conn, err := upgrade(w, r)
	if err != nil {
		return
	}
	defer conn.Close()
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	defer s.keepLive(r, func() { cancel(); conn.Close() })()
	// A drag cut off by a lost connection must not leave the button down.
	dragging := false
	defer func() {
		if dragging {
			_ = s.d.PointerEvent(context.WithoutCancel(ctx), daemon.Pointer{Type: "up"})
		}
	}()
	go func() {
		t := time.NewTicker(wsPingEvery)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if conn.Ping() != nil {
					conn.Close()
					return
				}
			}
		}
	}()
	reply := func(v any) {
		b, _ := json.Marshal(v)
		_ = conn.WriteText(b)
	}
	// Opening an app takes up to 15 s; it runs beside the input, at most
	// one at a time per app, and answers on the socket.
	var openMu sync.Mutex
	opening := map[string]bool{}
	for {
		b, err := conn.Read()
		if err != nil {
			return
		}
		var m wsMessage
		if json.Unmarshal(b, &m) != nil {
			continue
		}
		if m.T == "open" {
			openMu.Lock()
			busy := opening[m.ID]
			opening[m.ID] = true
			openMu.Unlock()
			if busy {
				continue
			}
			go func(id string) {
				defer func() {
					openMu.Lock()
					delete(opening, id)
					openMu.Unlock()
				}()
				c, cancel := context.WithTimeout(ctx, 20*time.Second)
				defer cancel()
				if err := s.d.UserOpen(c, id); err != nil {
					s.log.Warn("open", "app", id, "err", err)
					reply(map[string]string{"error": err.Error(), "id": id})
					return
				}
				reply(map[string]string{"ok": "open", "id": id})
			}(m.ID)
			continue
		}
		switch m.T {
		case "down":
			dragging = true
		case "up":
			dragging = false
		}
		if err := s.handleInput(ctx, lvl, m); err != nil {
			reply(map[string]string{"error": err.Error()})
		}
	}
}

func (s *Server) handleInput(ctx context.Context, lvl Level, m wsMessage) error {
	switch m.T {
	case "key":
		return s.d.Key(ctx, m.Key)
	case "combo":
		return s.combo(ctx, lvl, m.Key)
	case "text":
		return s.d.Text(ctx, m.Text)
	default:
		return s.d.PointerEvent(ctx, daemon.Pointer{Type: m.T, DX: m.DX, DY: m.DY})
	}
}

// combo sends a key combo. Only the local socket may send compositor
// shortcuts unless the config allows them.
func (s *Server) combo(ctx context.Context, lvl Level, combo string) error {
	if lvl >= Local {
		return s.d.Combo(ctx, combo)
	}
	return s.d.RemoteCombo(ctx, combo)
}

func (s *Server) appAction(w http.ResponseWriter, r *http.Request) {
	id, action := r.PathValue("id"), r.PathValue("action")
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	var err error
	switch action {
	case "open":
		err = s.d.UserOpen(ctx, id)
	case "restart":
		err = s.d.Restart(ctx, id)
	case "stop":
		err = s.d.Stop(ctx, id)
	default:
		writeErr(w, http.StatusNotFound, fmt.Errorf("unknown action %q", action))
		return
	}
	respond(w, err)
}

func (s *Server) addShortcut(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Name string `json:"name"`
		URL  string `json:"url"`
		Icon string `json:"icon"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	id, err := s.d.AddShortcut(body.Name, body.URL, body.Icon)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, map[string]string{"id": id})
}

func (s *Server) removeShortcut(w http.ResponseWriter, r *http.Request) {
	respond(w, s.d.RemoveShortcut(r.Context(), r.PathValue("id")))
}

func (s *Server) simple(fn func(context.Context) error) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, r *http.Request) { respond(w, fn(r.Context())) }
}

func (s *Server) key(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Key   string `json:"key"`
		Combo string `json:"combo"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	if body.Combo != "" {
		respond(w, s.combo(r.Context(), s.level(r), body.Combo))
		return
	}
	respond(w, s.d.Key(r.Context(), body.Key))
}

func (s *Server) text(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Text string `json:"text"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	respond(w, s.d.Text(r.Context(), body.Text))
}

func (s *Server) pointer(w http.ResponseWriter, r *http.Request) {
	var p daemon.Pointer
	if !readJSON(w, r, &p) {
		return
	}
	respond(w, s.d.PointerEvent(r.Context(), p))
}

func (s *Server) screen(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Action string `json:"action"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	switch body.Action {
	case "wake", "on":
		respond(w, s.d.ScreenWake(r.Context()))
	case "off":
		respond(w, s.d.ScreenOff(r.Context()))
	case "idle":
		if s.level(r) < Local {
			writeErr(w, http.StatusForbidden, errors.New("only allowed on the local socket"))
			return
		}
		respond(w, s.d.IdleScreenOff(r.Context()))
	default:
		writeErr(w, http.StatusBadRequest, errors.New("action must be wake, off or idle"))
	}
}

func (s *Server) hold(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Reason string `json:"reason"`
		TTL    int    `json:"ttl"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	if body.Reason == "" || len(body.Reason) > 64 {
		writeErr(w, http.StatusBadRequest, errors.New("reason must be 1 to 64 characters"))
		return
	}
	if body.TTL < 0 || body.TTL > 24*3600 {
		writeErr(w, http.StatusBadRequest, errors.New("ttl must be 0 to 86400 seconds"))
		return
	}
	s.d.Hold(body.Reason, time.Duration(body.TTL)*time.Second)
	respond(w, nil)
}

func (s *Server) screensaver(w http.ResponseWriter, r *http.Request) {
	var body struct {
		On bool `json:"on"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	respond(w, s.d.Screensaver(r.Context(), body.On))
}

// sameOrigin rejects browser requests sent from another site. Requests
// without an Origin header (curl, the CLI) pass.
func sameOrigin(w http.ResponseWriter, r *http.Request) bool {
	o := r.Header.Get("Origin")
	if o == "" {
		return true
	}
	u, err := url.Parse(o)
	if err != nil || u.Host != r.Host {
		writeErr(w, http.StatusForbidden, errors.New("cross-site request refused"))
		return false
	}
	return true
}

func (s *Server) pairStart(w http.ResponseWriter, r *http.Request) {
	if !sameOrigin(w, r) {
		return
	}
	local := s.level(r) == Local
	addr := ""
	if !local {
		addr = clientAddr(r)
	}
	code, expires, fresh, err := s.tokens.StartPairing(addr)
	if err != nil {
		writeErr(w, http.StatusTooManyRequests, err)
		return
	}
	if fresh {
		s.d.StartPairing(r.Context(), code, expires)
	}
	out := map[string]any{"ok": true, "expiresIn": int(time.Until(expires).Seconds())}
	if local {
		out["code"] = code
	}
	writeJSON(w, out)
}

// pairCancel takes the code off the TV.
func (s *Server) pairCancel(w http.ResponseWriter, r *http.Request) {
	s.tokens.CancelPairing()
	s.d.StopPairing()
	respond(w, nil)
}

func (s *Server) pair(w http.ResponseWriter, r *http.Request) {
	if !sameOrigin(w, r) {
		return
	}
	var body struct {
		Code   string `json:"code"`
		Device string `json:"device"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	token, err := s.tokens.Pair(strings.TrimSpace(body.Code), body.Device, clientAddr(r))
	if err != nil {
		if !s.tokens.PairingActive() {
			s.d.StopPairing()
		}
		code := http.StatusForbidden
		var locked ErrLocked
		if errors.As(err, &locked) {
			code = http.StatusTooManyRequests
		}
		writeErr(w, code, err)
		return
	}
	s.d.StopPairing()
	s.log.Info("paired a device", "device", CleanName(body.Device))
	writeJSON(w, map[string]string{"token": token})
}

// unpair revokes the caller's own token; on the local socket, ?all=1 revokes all.
func (s *Server) unpair(w http.ResponseWriter, r *http.Request) {
	if s.level(r) == Local {
		if r.URL.Query().Get("all") == "" {
			writeErr(w, http.StatusBadRequest, errors.New("use ?all=1 to revoke every device"))
			return
		}
		n, err := s.tokens.Revoke("")
		s.dropForgotten()
		if err != nil {
			respond(w, err)
			return
		}
		writeJSON(w, map[string]int{"revoked": n})
		return
	}
	tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	n, err := s.tokens.Revoke(tok)
	s.dropForgotten()
	if err != nil {
		respond(w, err)
		return
	}
	writeJSON(w, map[string]int{"revoked": n})
}

// devices lists paired phones. "this" marks the caller's own.
func (s *Server) devices(w http.ResponseWriter, r *http.Request) {
	type dev struct {
		ID      string    `json:"id"`
		Name    string    `json:"name"`
		Created time.Time `json:"created"`
		This    bool      `json:"this,omitempty"`
	}
	mine := ""
	if tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "); tok != "" && s.level(r) == Remote {
		mine = s.tokens.IDFor(tok)
	}
	out := []dev{}
	for _, e := range s.tokens.List() {
		out = append(out, dev{e.ID(), e.Name, e.Created, e.ID() == mine})
	}
	writeJSON(w, out)
}

// forgetDevice unpairs one phone by its ID from the device list.
func (s *Server) forgetDevice(w http.ResponseWriter, r *http.Request) {
	n, err := s.tokens.RevokeID(r.PathValue("id"))
	s.dropForgotten()
	if err != nil {
		respond(w, err)
		return
	}
	if n == 0 {
		writeErr(w, http.StatusNotFound, errors.New("no such device"))
		return
	}
	writeJSON(w, map[string]int{"revoked": n})
}

// homeSession swaps the home screen's one-time boot token for its session
// token. Only the browser on this machine can do this.
func (s *Server) homeSession(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Boot string `json:"boot"`
	}
	if !readJSON(w, r, &body) {
		return
	}
	if !fromLoopback(r) {
		writeErr(w, http.StatusForbidden, errors.New("only the home screen on this machine can do this"))
		return
	}
	tok, ok := s.d.ExchangeHomeBoot(body.Boot)
	if !ok {
		writeErr(w, http.StatusForbidden, errors.New("this boot token was already used; restart the home screen"))
		return
	}
	writeJSON(w, map[string]string{"token": tok})
}

func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(io.LimitReader(r.Body, 64*1024))
	if err := dec.Decode(v); err != nil {
		writeErr(w, http.StatusBadRequest, fmt.Errorf("bad JSON body: %w", err))
		return false
	}
	return true
}

func respond(w http.ResponseWriter, err error) {
	if err != nil {
		code := http.StatusBadGateway
		switch {
		case errors.Is(err, daemon.ErrNotFound):
			code = http.StatusNotFound
		case errors.Is(err, daemon.ErrInvalid):
			code = http.StatusBadRequest
		case errors.Is(err, daemon.ErrNotAllowed):
			code = http.StatusForbidden
		case errors.Is(err, context.DeadlineExceeded):
			code = http.StatusGatewayTimeout
		}
		writeErr(w, code, err)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, err error) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
}

// Listen serves on a TCP address and a Unix socket until ctx ends.
func (s *Server) Listen(ctx context.Context, tcpAddr, unixPath string) error {
	tl, err := net.Listen("tcp", tcpAddr)
	if err != nil {
		return err
	}
	ul, err := listenUnix(unixPath)
	if err != nil {
		tl.Close()
		return err
	}
	tcpSrv := &http.Server{Handler: s, ReadHeaderTimeout: 10 * time.Second}
	unixSrv := &http.Server{Handler: s.LocalHandler(), ReadHeaderTimeout: 10 * time.Second}
	errc := make(chan error, 2)
	go func() { errc <- tcpSrv.Serve(tl) }()
	go func() { errc <- unixSrv.Serve(ul) }()
	s.log.Info("listening", "http", tl.Addr().String(), "socket", unixPath)
	select {
	case <-ctx.Done():
	case err = <-errc:
	}
	sctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = tcpSrv.Shutdown(sctx)
	_ = unixSrv.Shutdown(sctx)
	if errors.Is(err, http.ErrServerClosed) {
		err = nil
	}
	return err
}

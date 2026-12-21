// Package remote serves Oberon's HTTP API, the phone remote and the home
// screen page.
package remote

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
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
}

// New builds the handler.
func New(d *daemon.Daemon, tokens *Tokens, log *slog.Logger) *Server {
	s := &Server{d: d, tokens: tokens, log: log, mux: http.NewServeMux()}
	s.routes()
	return s
}

// ServeHTTP implements http.Handler.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("Referrer-Policy", "no-referrer")
	s.mux.ServeHTTP(w, r)
}

// LocalHandler wraps the server for the Unix socket: every caller is Local.
func (s *Server) LocalHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), levelKey{}, Local)))
	})
}

func (s *Server) level(r *http.Request) Level {
	if l, ok := r.Context().Value(levelKey{}).(Level); ok {
		return l
	}
	tok := ""
	if h := r.Header.Get("Authorization"); strings.HasPrefix(h, "Bearer ") {
		tok = strings.TrimPrefix(h, "Bearer ")
	} else if r.Method == http.MethodGet && (r.URL.Path == "/api/events" || r.URL.Path == "/api/ws") {
		// EventSource and WebSocket can't set headers in browsers.
		tok = r.URL.Query().Get("token")
	}
	if tok == "" {
		return None
	}
	if tok == s.d.HomeToken() {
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

	s.mux.HandleFunc("GET /api/state", s.need(Remote, s.state))
	s.mux.HandleFunc("GET /api/events", s.need(Remote, s.events))
	s.mux.HandleFunc("GET /api/ws", s.need(Remote, s.ws))
	s.mux.HandleFunc("POST /api/apps/{id}/{action}", s.need(Remote, s.appAction))
	s.mux.HandleFunc("POST /api/shortcuts", s.need(Remote, s.addShortcut))
	s.mux.HandleFunc("DELETE /api/shortcuts/{id}", s.need(Remote, s.removeShortcut))
	s.mux.HandleFunc("POST /api/home", s.need(Remote, s.simple(s.d.Home)))
	s.mux.HandleFunc("POST /api/overview", s.need(Remote, s.simple(s.d.Overview)))
	s.mux.HandleFunc("POST /api/key", s.need(Remote, s.key))
	s.mux.HandleFunc("POST /api/text", s.need(Remote, s.text))
	s.mux.HandleFunc("POST /api/pointer", s.need(Remote, s.pointer))
	s.mux.HandleFunc("POST /api/screen", s.need(Remote, s.screen))
	s.mux.HandleFunc("POST /api/screen/hold", s.need(Local, s.hold))
	s.mux.HandleFunc("POST /api/screensaver", s.need(Local, s.screensaver))
	s.mux.HandleFunc("POST /api/pair/start", s.pairStart)
	s.mux.HandleFunc("POST /api/pair", s.pair)
	s.mux.HandleFunc("DELETE /api/pair", s.need(Remote, s.unpair))
	s.mux.HandleFunc("GET /api/devices", s.need(Local, s.devices))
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
		case <-r.Context().Done():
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

func (s *Server) ws(w http.ResponseWriter, r *http.Request) {
	conn, err := upgrade(w, r)
	if err != nil {
		return
	}
	defer conn.Close()
	ctx := r.Context()
	for {
		b, err := conn.Read()
		if err != nil {
			return
		}
		var m wsMessage
		if json.Unmarshal(b, &m) != nil {
			continue
		}
		if err := s.handleInput(ctx, m); err != nil {
			reply, _ := json.Marshal(map[string]string{"error": err.Error()})
			_ = conn.WriteText(reply)
		}
	}
}

func (s *Server) handleInput(ctx context.Context, m wsMessage) error {
	switch m.T {
	case "key":
		return s.d.Key(ctx, m.Key)
	case "combo":
		return s.d.Combo(ctx, m.Key)
	case "text":
		return s.d.Text(ctx, m.Text)
	case "open":
		go func() {
			c, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			if err := s.d.Open(c, m.ID); err != nil {
				s.log.Warn("open", "app", m.ID, "err", err)
			}
		}()
		return nil
	default:
		return s.d.PointerEvent(ctx, daemon.Pointer{Type: m.T, DX: m.DX, DY: m.DY})
	}
}

func (s *Server) appAction(w http.ResponseWriter, r *http.Request) {
	id, action := r.PathValue("id"), r.PathValue("action")
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	var err error
	switch action {
	case "open":
		err = s.d.Open(ctx, id)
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
		respond(w, s.d.Combo(r.Context(), body.Combo))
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
	default:
		writeErr(w, http.StatusBadRequest, fmt.Errorf("action must be wake or off"))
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
	code, err := s.tokens.StartPairing()
	if err != nil {
		writeErr(w, http.StatusTooManyRequests, err)
		return
	}
	s.d.StartPairing(r.Context(), code)
	out := map[string]any{"ok": true, "expiresIn": int(CodeLifetime.Seconds())}
	if s.level(r) == Local {
		out["code"] = code
	}
	writeJSON(w, out)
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
	token, err := s.tokens.Pair(strings.TrimSpace(body.Code), body.Device)
	if err != nil {
		if !s.tokens.PairingActive() {
			s.d.StopPairing()
		}
		writeErr(w, http.StatusForbidden, err)
		return
	}
	s.d.StopPairing()
	s.log.Info("paired a device", "device", body.Device)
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
		if err != nil {
			respond(w, err)
			return
		}
		writeJSON(w, map[string]int{"revoked": n})
		return
	}
	tok := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	n, err := s.tokens.Revoke(tok)
	if err != nil {
		respond(w, err)
		return
	}
	writeJSON(w, map[string]int{"revoked": n})
}

func (s *Server) devices(w http.ResponseWriter, r *http.Request) {
	type dev struct {
		Name    string    `json:"name"`
		Created time.Time `json:"created"`
	}
	var out []dev
	for _, e := range s.tokens.List() {
		out = append(out, dev{e.Name, e.Created})
	}
	writeJSON(w, out)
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
		writeErr(w, http.StatusBadGateway, err)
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

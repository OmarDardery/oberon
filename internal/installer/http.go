package installer

import (
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"

	"github.com/OmarDardery/oberon/internal/network"
	"github.com/OmarDardery/oberon/internal/store"
	"github.com/OmarDardery/oberon/internal/style"
	"github.com/OmarDardery/oberon/web"
)

// Handler serves the installer's page and its API. It only answers this
// computer, and only the page itself: a website can't send the header.
func (in *Installer) Handler() http.Handler {
	mux := http.NewServeMux()
	page, _ := fs.Sub(web.FS, "installer")
	fonts, _ := fs.Sub(web.FS, "fonts")
	mux.Handle("GET /", http.FileServer(http.FS(page)))
	mux.HandleFunc("GET /qr.js", func(w http.ResponseWriter, r *http.Request) { http.ServeFileFS(w, r, web.FS, "remote/qr.js") })
	mux.Handle("GET /fonts/", http.StripPrefix("/fonts/", http.FileServer(http.FS(fonts))))
	look, err := style.NewManager(style.Config{}, "")
	mux.HandleFunc("GET /theme.css", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		if err == nil {
			_, _ = io.WriteString(w, look.CSS())
		}
	})
	mux.HandleFunc("GET /api/choices", func(w http.ResponseWriter, r *http.Request) {
		keys, err := keyboards(in.XKB)
		zones, err2 := timezones(in.Zoneinfo)
		answer(w, map[string]any{"languages": Languages, "keyboards": keys, "timezones": zones}, errors.Join(err, err2))
	})
	mux.HandleFunc("GET /api/disks", func(w http.ResponseWriter, r *http.Request) {
		disks, err := Disks(r.Context())
		answer(w, disks, err)
	})
	mux.HandleFunc("GET /api/network", network.Handle)
	mux.HandleFunc("POST /api/network", network.Handle)
	mux.HandleFunc("GET /api/github", func(w http.ResponseWriter, r *http.Request) { answer(w, in.Access.State(), nil) })
	mux.HandleFunc("POST /api/github/{action}", func(w http.ResponseWriter, r *http.Request) {
		var c RepoChoice
		if !read(w, r, &c) {
			return
		}
		var out any = struct{}{}
		var err error
		switch r.PathValue("action") {
		case "signin":
			err = in.Access.SignIn(r.Context())
		case "stop":
			in.Access.StopSignIn()
		case "signout":
			err = in.Access.SignOut()
		case "repos":
			out, err = in.Access.Repos(r.Context())
		case "key":
			out, err = in.Access.MakeKey(r.Context())
		case "look":
			out, err = store.Look(r.Context(), in.Sys, in.Access, c.Repo, c.Key)
		case "check":
			var host string
			host, err = in.CheckRepo(r.Context(), c)
			out = map[string]any{"host": host}
		default:
			err = errors.New("unknown request")
		}
		answer(w, out, err)
	})
	mux.HandleFunc("GET /api/job", func(w http.ResponseWriter, r *http.Request) { answer(w, in.Job(), nil) })
	mux.HandleFunc("POST /api/keyboard", func(w http.ResponseWriter, r *http.Request) {
		var b struct{ Keyboard string }
		if read(w, r, &b) {
			answer(w, struct{}{}, in.UseKeyboard(b.Keyboard))
		}
	})
	mux.HandleFunc("POST /api/check", func(w http.ResponseWriter, r *http.Request) {
		var a Answers
		if read(w, r, &a) {
			answer(w, struct{}{}, in.check(a))
		}
	})
	mux.HandleFunc("POST /api/install", func(w http.ResponseWriter, r *http.Request) {
		var a Answers
		if read(w, r, &a) {
			answer(w, struct{}{}, in.Start(a))
		}
	})
	mux.HandleFunc("POST /api/reboot", func(w http.ResponseWriter, r *http.Request) {
		if p := in.Job().Phase; p != "" && p != "done" && p != "failed" {
			answer(w, nil, errors.New("the installation is still running"))
			return
		}
		in.Reboot()
		answer(w, struct{}{}, nil)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host, _, err := net.SplitHostPort(r.Host)
		if err != nil {
			host = r.Host
		}
		if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() || (r.Method != http.MethodGet && r.Header.Get("X-Oberon") != "installer") {
			http.Error(w, "only for the installer's own page", http.StatusForbidden)
			return
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; object-src 'none'; base-uri 'none'; frame-ancestors 'none'")
		mux.ServeHTTP(w, r)
	})
}

func read(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(io.LimitReader(r.Body, 16<<10)).Decode(v); err != nil {
		answer(w, nil, err)
		return false
	}
	return true
}

func answer(w http.ResponseWriter, v any, err error) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	if err != nil {
		slog.Warn("failed", "err", err)
		w.WriteHeader(http.StatusBadRequest)
		v = map[string]string{"error": err.Error()}
	}
	_ = json.NewEncoder(w).Encode(v)
}

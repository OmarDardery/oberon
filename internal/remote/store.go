package remote

import (
	"errors"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/OmarDardery/oberon/internal/network"
	"github.com/OmarDardery/oberon/internal/store"
)

func (s *Server) storeRoutes() {
	s.mux.HandleFunc("GET /api/store", s.need(Remote, s.storeSearch))
	s.mux.HandleFunc("GET /api/store/icon/{id}", s.need(Remote, s.storeIcon))
	s.mux.HandleFunc("GET /api/apps/{id}/icon", s.need(Remote, s.appIcon))
	s.mux.HandleFunc("POST /api/store/install", s.need(Remote, s.storeInstall))
	s.mux.HandleFunc("POST /api/store/remove", s.need(Remote, s.storeRemove))
	s.mux.HandleFunc("POST /api/store/update", s.need(Remote, s.storeUpdate))
	s.mux.HandleFunc("POST /api/store/restart", s.need(Remote, s.simple(s.d.RestartSystem)))
	s.mux.HandleFunc("POST /api/store/poweroff", s.need(Home, s.simple(s.d.PowerOff)))
	// Only from the TV itself: a phone could cut itself off.
	s.mux.HandleFunc("GET /api/network", s.need(Home, network.Handle))
	s.mux.HandleFunc("POST /api/network", s.need(Home, network.Handle))
}

// storeSearch answers with the apps that match ?q= and ?category=, 60 at a time
// from ?offset=. Without either it gives the ones that suit a TV.
func (s *Server) storeSearch(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	offset, _ := strconv.Atoi(q.Get("offset"))
	query := q.Get("q")
	if len(query) > 100 {
		query = query[:100]
	}
	list, total, err := s.d.StoreSearch(query, q.Get("category"), offset)
	if err != nil {
		respond(w, err)
		return
	}
	writeJSON(w, map[string]any{"apps": list, "total": total, "categories": store.Categories()})
}

type storeRequest struct {
	Package string `json:"package"`
	App     string `json:"app"`
	Unfree  bool   `json:"unfree"`
	PIN     string `json:"pin"`
}

func (s *Server) storeInstall(w http.ResponseWriter, r *http.Request) {
	var b storeRequest
	if readJSON(w, r, &b) {
		respond(w, s.d.Install(r.Context(), b.Package, b.Unfree, b.PIN))
	}
}

func (s *Server) storeRemove(w http.ResponseWriter, r *http.Request) {
	var b storeRequest
	if readJSON(w, r, &b) {
		respond(w, s.d.Uninstall(r.Context(), b.App, b.PIN))
	}
}

func (s *Server) storeUpdate(w http.ResponseWriter, r *http.Request) {
	var b storeRequest
	if readJSON(w, r, &b) {
		respond(w, s.d.UpdateSystem(r.Context(), b.PIN))
	}
}

// storeIcon serves the picture of an app that can be installed.
func (s *Server) storeIcon(w http.ResponseWriter, r *http.Request) {
	name := s.d.StoreIcon(r.PathValue("id"))
	dir := s.d.Config().Store.Icons
	if name == "" || dir == "" || !filepath.IsLocal(name) {
		writeErr(w, http.StatusNotFound, errors.New("no picture"))
		return
	}
	picture(w, r, filepath.Join(dir, name))
}

// appIcon serves the picture that came with an app on the home screen.
func (s *Server) appIcon(w http.ResponseWriter, r *http.Request) {
	a, ok := s.d.Config().App(r.PathValue("id"))
	if !ok || a.IconFile == "" {
		writeErr(w, http.StatusNotFound, errors.New("no picture"))
		return
	}
	picture(w, r, a.IconFile)
}

func picture(w http.ResponseWriter, r *http.Request, path string) {
	f, err := os.Open(path)
	if err != nil {
		writeErr(w, http.StatusNotFound, errors.New("no picture"))
		return
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		writeErr(w, http.StatusNotFound, errors.New("no picture"))
		return
	}
	w.Header().Set("Content-Type", mime.TypeByExtension(filepath.Ext(path)))
	// An SVG can hold scripts, which would run if someone opened its address.
	w.Header().Set("Content-Security-Policy", "default-src 'none'; style-src 'unsafe-inline'; sandbox")
	w.Header().Set("Cache-Control", "private, max-age=86400")
	// Every file in the Nix store has the same date, so it says nothing.
	http.ServeContent(w, r, "", time.Time{}, f)
}

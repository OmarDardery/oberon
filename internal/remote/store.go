package remote

import (
	"errors"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/OmarDardery/oberon/internal/backup"
	"github.com/OmarDardery/oberon/internal/network"
	"github.com/OmarDardery/oberon/internal/store"
)

func (s *Server) storeRoutes() {
	s.mux.HandleFunc("GET /api/store", s.need(Remote, s.storeSearch))
	s.mux.HandleFunc("GET /api/store/icon/{id}", s.need(Remote, s.storeIcon))
	s.mux.HandleFunc("GET /api/apps/{id}/icon", s.need(Remote, s.appIcon))
	s.mux.HandleFunc("POST /api/store/install", s.need(Remote, s.storeInstall))
	s.mux.HandleFunc("POST /api/store/remove", s.need(Remote, s.storeRemove))
	for _, action := range []string{"update", "look", "connect", "disconnect", "back", "signin", "signin-stop", "signout", "repos", "deploy-key"} {
		s.mux.HandleFunc("POST /api/store/"+action, s.need(Remote, s.storeAsk(action)))
	}
	s.mux.HandleFunc("GET /api/env", s.need(Remote, func(w http.ResponseWriter, r *http.Request) {
		vars, err := s.d.Vars()
		if err != nil {
			respond(w, err)
			return
		}
		writeJSON(w, vars)
	}))
	s.mux.HandleFunc("POST /api/env", s.need(Remote, func(w http.ResponseWriter, r *http.Request) {
		var b struct{ App, Name, Value, PIN string }
		if readJSON(w, r, &b) {
			respond(w, s.d.SetVar(r.Context(), b.App, b.Name, b.Value, b.PIN))
		}
	}))
	s.mux.HandleFunc("POST /api/backup", s.need(Remote, s.backup))
	s.mux.HandleFunc("POST /api/backup/{action}", s.need(Remote, s.restore))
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

// storeAsk passes a request on to the service that has the rights. It checks
// the PIN.
func (s *Server) storeAsk(action string) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var q store.Request
		if !readJSON(w, r, &q) {
			return
		}
		out, err := s.d.Ask(r.Context(), action, q)
		if err != nil {
			respond(w, err)
			return
		}
		writeJSON(w, out)
	}
}

// backup answers with the backup file.
func (s *Server) backup(w http.ResponseWriter, r *http.Request) {
	var b struct{ PIN, Password string }
	if !readJSON(w, r, &b) {
		return
	}
	file, name, err := s.d.Backup(r.Context(), b.PIN, b.Password)
	if err != nil {
		respond(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", mime.FormatMediaType("attachment", map[string]string{"filename": name}))
	_, _ = w.Write(file)
}

// restore takes a backup file: "look" says what is in it, "import" uses it.
func (s *Server) restore(w http.ResponseWriter, r *http.Request) {
	action := r.PathValue("action")
	if action != "look" && action != "import" {
		writeErr(w, http.StatusNotFound, errors.New("no such thing"))
		return
	}
	// The whole form stays in memory: the limits are the same.
	r.Body = http.MaxBytesReader(w, r.Body, backup.MaxBytes)
	if err := r.ParseMultipartForm(backup.MaxBytes); err != nil {
		writeErr(w, http.StatusBadRequest, errors.New("the file is too large, or it didn’t arrive whole"))
		return
	}
	f, _, err := r.FormFile("file")
	if err != nil {
		writeErr(w, http.StatusBadRequest, errors.New("choose the backup file"))
		return
	}
	defer f.Close()
	data, err := io.ReadAll(f)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	out, err := s.d.Restore(r.Context(), r.PostFormValue("pin"), r.PostFormValue("password"), data, action == "look")
	if err != nil {
		respond(w, err)
		return
	}
	writeJSON(w, out)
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

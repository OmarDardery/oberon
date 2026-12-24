package remote

import (
	"context"
	"net/http"

	"github.com/OmarDardery/oberon/internal/scripts"
)

// scriptRoutes: a paired phone may run and stop the scripts that are there. It
// takes the PIN to see their text or to change them.
func (s *Server) scriptRoutes() {
	type which struct{ ID, PIN string }
	s.mux.HandleFunc("GET /api/scripts/{id}/output", s.need(Remote, func(w http.ResponseWriter, r *http.Request) {
		out, err := s.d.ScriptOutput(r.PathValue("id"))
		answer(w, map[string]string{"output": out}, err)
	}))
	s.mux.HandleFunc("POST /api/scripts/run", s.need(Remote, func(w http.ResponseWriter, r *http.Request) {
		var b which
		if readJSON(w, r, &b) {
			respond(w, s.d.RunScript(b.ID, s.tokens.Name(requestToken(r))))
		}
	}))
	s.mux.HandleFunc("POST /api/scripts/stop", s.need(Remote, asks(func(_ context.Context, b which) error { return s.d.StopScript(b.ID) })))
	s.mux.HandleFunc("POST /api/scripts/read", s.need(Remote, func(w http.ResponseWriter, r *http.Request) {
		var b which
		if readJSON(w, r, &b) {
			out, err := s.d.Script(r.Context(), b.ID, b.PIN)
			answer(w, out, err)
		}
	}))
	s.mux.HandleFunc("POST /api/scripts/save", s.need(Remote, asks(func(ctx context.Context, b struct {
		scripts.Script
		PIN string
	}) error {
		return s.d.SetScript(ctx, b.Script, b.PIN)
	})))
	s.mux.HandleFunc("POST /api/scripts/remove", s.need(Remote, asks(func(ctx context.Context, b which) error { return s.d.RemoveScript(ctx, b.ID, b.PIN) })))
}

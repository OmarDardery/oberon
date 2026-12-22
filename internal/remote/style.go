package remote

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/OmarDardery/oberon/internal/style"
)

// theme is the stylesheet with the colours of the style in use. It is served
// without a token, so both pages have their colours before they are paired.
func (s *Server) theme(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/css; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = io.WriteString(w, s.d.Look().CSS())
}

func (s *Server) style(w http.ResponseWriter, r *http.Request) { writeJSON(w, s.d.Look().Settings()) }

// setStyle changes the settings that are in the body and answers with all of
// them. null takes one back to the config's value.
func (s *Server) setStyle(w http.ResponseWriter, r *http.Request) {
	var c style.Change
	if !readJSON(w, r, &c) {
		return
	}
	s.styled(w, r, s.d.SetStyle(c))
}

func (s *Server) resetStyle(w http.ResponseWriter, r *http.Request) { s.styled(w, r, s.d.ResetStyle()) }

func (s *Server) styled(w http.ResponseWriter, r *http.Request, err error) {
	if err != nil {
		respond(w, err)
		return
	}
	s.style(w, r)
}

// wallpaper serves the picture in use, or a small version with ?small=1. It
// may be a private photo, so it needs a token, unlike the rest of the look.
func (s *Server) wallpaper(w http.ResponseWriter, r *http.Request) {
	data, mime, ok := s.d.Look().Picture(r.URL.Query().Get("small") != "")
	if !ok {
		writeErr(w, http.StatusNotFound, errors.New("no wallpaper is set"))
		return
	}
	w.Header().Set("Content-Type", mime)
	// The pages add the style's revision to the address.
	w.Header().Set("Cache-Control", "private, max-age=86400")
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(data))
}

// setWallpaper takes a PNG or JPEG file as the body.
func (s *Server) setWallpaper(w http.ResponseWriter, r *http.Request) {
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, style.MaxWallpaperBytes))
	if err != nil {
		writeErr(w, http.StatusRequestEntityTooLarge, fmt.Errorf("the picture is larger than %d MB", style.MaxWallpaperBytes>>20))
		return
	}
	s.styled(w, r, s.d.SetWallpaper(data))
}

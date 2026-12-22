package remote

import (
	"bytes"
	"image"
	"image/png"
	"io"
	"net/http"
	"strings"
	"testing"
)

func (e *env) raw(method, path, token string, body io.Reader) (int, http.Header, []byte) {
	e.t.Helper()
	req, _ := http.NewRequest(method, e.srv.URL+path, body)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, resp.Header, b
}

func TestStyleAPI(t *testing.T) {
	e := setup(t)
	tok := e.pair()

	// The colours are open to all, the settings and the picture are not.
	st, hdr, css := e.raw("GET", "/theme.css", "", nil)
	if st != 200 || !strings.HasPrefix(hdr.Get("Content-Type"), "text/css") || !strings.Contains(string(css), "#15162E") {
		t.Fatalf("theme.css: %d %v %s", st, hdr, css)
	}
	for _, r := range [][2]string{{"GET", "/api/style"}, {"PATCH", "/api/style"}, {"DELETE", "/api/style"}, {"GET", "/api/wallpaper"}, {"PUT", "/api/wallpaper"}, {"PUT", "/api/wallpaper?token=" + tok}} {
		if st, _, _ := e.raw(r[0], r[1], "", strings.NewReader("{}")); st != 401 {
			t.Errorf("%s %s without a token: %d", r[0], r[1], st)
		}
	}
	for _, f := range []string{"fonts.css", "geist.woff2", "geist-ext.woff2", "geist-mono.woff2", "newsreader.woff2", "newsreader-ext.woff2", "OFL-geist.txt"} {
		if st, _, _ := e.raw("GET", "/fonts/"+f, "", nil); st != 200 {
			t.Errorf("/fonts/%s: %d", f, st)
		}
	}

	st, out := e.do("PATCH", "/api/style", tok, map[string]any{"style": "claude"})
	if st != 200 || out["style"] != "claude" || out["configStyle"] != "noctalia" || out["overridden"] != true {
		t.Fatalf("patch: %d %v", st, out)
	}
	if _, _, css := e.raw("GET", "/theme.css", "", nil); !strings.Contains(string(css), "#D97757") {
		t.Error("theme.css did not change")
	}
	if s := e.d.Snapshot(false).Style; s.ID != "claude" || !s.Overridden {
		t.Errorf("state: %+v", s)
	}
	if st, _ = e.do("PATCH", "/api/style", tok, map[string]any{"style": "kde"}); st != 400 {
		t.Errorf("an unknown style: %d", st)
	}
	if st, _ = e.do("PATCH", "/api/style", e.home, map[string]any{"style": "vercel"}); st != 200 {
		t.Errorf("from the home screen: %d", st)
	}

	if st, _, _ := e.raw("GET", "/api/wallpaper", tok, nil); st != 404 {
		t.Errorf("no wallpaper yet: %d", st)
	}
	var pic bytes.Buffer
	png.Encode(&pic, image.NewRGBA(image.Rect(0, 0, 640, 360)))
	if st, _, b := e.raw("PUT", "/api/wallpaper", tok, bytes.NewReader(pic.Bytes())); st != 200 {
		t.Fatalf("upload: %d %s", st, b)
	}
	st, hdr, got := e.raw("GET", "/api/wallpaper?token="+tok, "", nil)
	if st != 200 || hdr.Get("Content-Type") != "image/png" || !bytes.Equal(got, pic.Bytes()) {
		t.Errorf("wallpaper: %d %v, %d bytes", st, hdr, len(got))
	}
	if st, _, _ := e.raw("PUT", "/api/wallpaper", tok, strings.NewReader("<svg/>")); st != 400 {
		t.Errorf("not a picture: %d", st)
	}
	if st, _, _ := e.raw("PUT", "/api/wallpaper", tok, bytes.NewReader(make([]byte, 11<<20))); st != 413 {
		t.Errorf("too large: %d", st)
	}
	if st, out = e.do("DELETE", "/api/style", tok, nil); st != 200 || out["style"] != "noctalia" || out["overridden"] != false {
		t.Errorf("reset: %d %v", st, out)
	}
	if st, _, _ := e.raw("GET", "/api/wallpaper", tok, nil); st != 404 {
		t.Errorf("the picture is still served after a reset: %d", st)
	}
}

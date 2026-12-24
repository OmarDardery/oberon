package remote

import (
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/OmarDardery/oberon/internal/terminal/fake"
)

func setupTerminal(t *testing.T) *env {
	sock := filepath.Join(t.TempDir(), "t.sock")
	l, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	sv := fake.Service(t)
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go sv.Serve(c)
		}
	}()
	return setupWith(t, `"terminal":{"socket":`+jsonString(sock)+`,"users":["omar"]},`)
}

func TestTerminalNeedsAPhone(t *testing.T) {
	e := setupTerminal(t)
	phone := e.pair()
	for name, c := range map[string]struct {
		token  string
		origin string
		want   int
	}{
		"nobody":       {"", "", http.StatusUnauthorized},
		"the TV":       {e.home, "", http.StatusForbidden},
		"another site": {phone, "http://evil.example", http.StatusForbidden},
		"a phone":      {phone, "", http.StatusBadRequest}, // no WebSocket
	} {
		h := map[string]string{}
		if c.origin != "" {
			h["Origin"] = c.origin
		}
		if code, _ := e.doWith("GET", "/api/terminal", c.token, nil, h); code != c.want {
			t.Errorf("%s: %d, want %d", name, code, c.want)
		}
	}
	if s := e.d.Snapshot(false).Terminal; s == nil || len(s.Users) != 1 {
		t.Errorf("state: %+v", s)
	}
	off := setup(t)
	if code, _ := off.do("GET", "/api/terminal", off.pair(), nil); code != http.StatusNotFound || off.d.Snapshot(false).Terminal != nil {
		t.Errorf("it isn't off by default: %d", code)
	}
}

// TestTerminalPage logs in on the phone page and uses the shell, in a real
// Chromium, see TestPhonePage.
func TestTerminalPage(t *testing.T) {
	chromium := os.Getenv("OBERON_CHROMIUM")
	if chromium == "" {
		t.Skip("OBERON_CHROMIUM is not set")
	}
	e := setupTerminal(t)
	tok := e.pair()
	step := runPage(t, e, chromium, "terminal.mjs", tok, fake.Password)
	step("shell")
	step("typed")
	step("closed")
	if n, err := e.tokens.Revoke(tok); n != 1 || err != nil {
		t.Fatal(n, err)
	}
	if got := step("again"); got != "" {
		t.Errorf("the TV got %q", got)
	}
}

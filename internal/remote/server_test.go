package remote

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/OmarDardery/oberon/internal/config"
	"github.com/OmarDardery/oberon/internal/daemon"
	"github.com/OmarDardery/oberon/internal/umbriel"
)

type fakeUmb struct {
	mu      sync.Mutex
	actions []string
	events  chan umbriel.Event
}

func (f *fakeUmb) Action(_ context.Context, name string, fields map[string]any) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.actions = append(f.actions, fmt.Sprintf("%s %v", name, fields))
	return nil
}
func (f *fakeUmb) SwitchWorkspace(ctx context.Context, name string) error {
	return f.Action(ctx, "workspace-switch", map[string]any{"workspace": name})
}
func (f *fakeUmb) Subscribe(ctx context.Context, _ []string, fn func(umbriel.Event)) error {
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case e := <-f.events:
			fn(e)
		}
	}
}
func (f *fakeUmb) log() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.actions...)
}

type fakeInput struct {
	mu  sync.Mutex
	got []string
}

func (f *fakeInput) rec(s string) error {
	f.mu.Lock()
	f.got = append(f.got, s)
	f.mu.Unlock()
	return nil
}
func (f *fakeInput) Tap(m uint32, k string) error  { return f.rec(fmt.Sprintf("tap %d %s", m, k)) }
func (f *fakeInput) Type(s string) error           { return f.rec("type " + s) }
func (f *fakeInput) Move(dx, dy float64) error     { return f.rec(fmt.Sprintf("move %g %g", dx, dy)) }
func (f *fakeInput) Click(b uint32) error          { return f.rec(fmt.Sprintf("click %d", b)) }
func (f *fakeInput) Button(b uint32, p bool) error { return f.rec(fmt.Sprintf("button %d %v", b, p)) }
func (f *fakeInput) Scroll(dx, dy float64) error   { return f.rec(fmt.Sprintf("scroll %g %g", dx, dy)) }
func (f *fakeInput) ScrollStop() error             { return f.rec("scrollstop") }
func (f *fakeInput) HasPointer() bool              { return true }
func (f *fakeInput) last() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.got) == 0 {
		return ""
	}
	return f.got[len(f.got)-1]
}

type env struct {
	t      *testing.T
	srv    *httptest.Server
	local  http.Handler
	d      *daemon.Daemon
	umb    *fakeUmb
	in     *fakeInput
	tokens *Tokens
}

func setup(t *testing.T) *env {
	dir := t.TempDir()
	cfg, err := config.Parse([]byte(`{"fragmentPath":"-","stateDir":"` + dir + `","apps":{
		"web":{"name":"Web","url":"http://127.0.0.1:1/","backKey":"alt+left","startOnBoot":false},
		"term":{"name":"Term","command":["true"]}}}`))
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	umb := &fakeUmb{events: make(chan umbriel.Event, 8)}
	d := daemon.New(cfg, log, umb)
	in := &fakeInput{}
	d.SetInput(in)
	tokens, err := LoadTokens(filepath.Join(dir, "tokens.json"))
	if err != nil {
		t.Fatal(err)
	}
	s := New(d, tokens, log)
	srv := httptest.NewServer(s)
	t.Cleanup(srv.Close)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() {
		// Follow events only; don't start browsers in tests.
		_ = umb.Subscribe(ctx, nil, func(e umbriel.Event) { injectEvent(d, e) })
	}()
	return &env{t: t, srv: srv, local: s.LocalHandler(), d: d, umb: umb, in: in, tokens: tokens}
}

// injectEvent feeds an event through the daemon's public path.
func injectEvent(d *daemon.Daemon, e umbriel.Event) { daemon.InjectEvent(d, e) }

func (e *env) do(method, path, token string, body any) (int, map[string]any) {
	var r io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = strings.NewReader(string(b))
	}
	req, _ := http.NewRequest(method, e.srv.URL+path, r)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		e.t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	json.NewDecoder(resp.Body).Decode(&out)
	return resp.StatusCode, out
}

func (e *env) pair() string {
	code, st := e.startPairing()
	if st != 200 {
		e.t.Fatalf("pair start %d", st)
	}
	st2, out := e.do("POST", "/api/pair", "", map[string]string{"code": code, "device": "test phone"})
	if st2 != 200 {
		e.t.Fatalf("pair %d %v", st2, out)
	}
	return out["token"].(string)
}

func (e *env) startPairing() (string, int) {
	st, _ := e.do("POST", "/api/pair/start", "", struct{}{})
	// The code is only visible on the TV; read it the way the home screen does.
	return e.d.Snapshot(true).Pairing.Code, st
}

func TestAuthLevels(t *testing.T) {
	e := setup(t)
	if st, _ := e.do("GET", "/api/state", "", nil); st != 401 {
		t.Fatalf("no token: %d", st)
	}
	if st, _ := e.do("GET", "/api/state", "nope", nil); st != 401 {
		t.Fatalf("bad token: %d", st)
	}
	tok := e.pair()
	st, state := e.do("GET", "/api/state", tok, nil)
	if st != 200 || len(state["apps"].([]any)) != 2 {
		t.Fatalf("state %d %v", st, state)
	}
	if st, _ := e.do("POST", "/api/screen/hold", tok, map[string]any{"reason": "x", "ttl": 5}); st != 403 {
		t.Fatalf("remote hold should be forbidden: %d", st)
	}
	if st, _ := e.do("GET", "/api/state", e.d.HomeToken(), nil); st != 200 {
		t.Fatalf("home token: %d", st)
	}
	// Revoking its own token locks the phone out.
	e.do("DELETE", "/api/pair", tok, nil)
	if st, _ := e.do("GET", "/api/state", tok, nil); st != 401 {
		t.Fatalf("revoked token still works: %d", st)
	}
}

func TestPairingCodeHiddenFromPhone(t *testing.T) {
	e := setup(t)
	tok := e.pair()
	e.startPairing()
	_, state := e.do("GET", "/api/state", tok, nil)
	p := state["pairing"].(map[string]any)
	if _, has := p["code"]; has {
		t.Fatal("phone can read the pairing code")
	}
	_, state = e.do("GET", "/api/state", e.d.HomeToken(), nil)
	if state["pairing"].(map[string]any)["code"] == "" {
		t.Fatal("home screen can't read the code")
	}
}

func TestCrossSitePairingRefused(t *testing.T) {
	e := setup(t)
	req, _ := http.NewRequest("POST", e.srv.URL+"/api/pair/start", strings.NewReader("{}"))
	req.Header.Set("Origin", "https://evil.example")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 403 {
		t.Fatalf("cross-site pair start: %d", resp.StatusCode)
	}
}

func TestPairingLockout(t *testing.T) {
	e := setup(t)
	e.startPairing()
	for i := 0; i < MaxFailures; i++ {
		e.do("POST", "/api/pair", "", map[string]string{"code": "000000x"})
	}
	if st, _ := e.do("POST", "/api/pair/start", "", struct{}{}); st != 429 {
		t.Fatalf("pairing not locked: %d", st)
	}
}

func TestKeysAndBack(t *testing.T) {
	e := setup(t)
	tok := e.pair()
	e.do("POST", "/api/key", tok, map[string]string{"key": "select"})
	if got := e.in.last(); got != "tap 0 enter" {
		t.Fatalf("select -> %q", got)
	}
	e.do("POST", "/api/key", tok, map[string]string{"key": "back"})
	if got := e.in.last(); got != "tap 0 escape" {
		t.Fatalf("back on home -> %q", got)
	}
	// Show the web app: its back key is alt+left.
	e.umb.events <- umbriel.Event{Family: "workspaces", Data: json.RawMessage(`[{"id":"9","name":"app-web","active":true,"focused":true,"output":"X"}]`)}
	waitFor(t, func() bool { return e.d.View() == "web" })
	e.do("POST", "/api/key", tok, map[string]string{"key": "back"})
	if got := e.in.last(); got != "tap 8 left" {
		t.Fatalf("back in web app -> %q", got)
	}
	e.do("POST", "/api/key", tok, map[string]string{"key": "home"})
	if l := e.umb.log(); !strings.Contains(l[len(l)-1], "workspace-switch map[workspace:home]") {
		t.Fatalf("home -> %v", l)
	}
	if st, _ := e.do("POST", "/api/key", tok, map[string]string{"key": "rm -rf"}); st == 200 {
		t.Fatal("unknown key accepted")
	}
	e.do("POST", "/api/text", tok, map[string]string{"text": "héllo"})
	if got := e.in.last(); got != "type héllo" {
		t.Fatalf("text -> %q", got)
	}
}

func TestWebSocketInput(t *testing.T) {
	e := setup(t)
	tok := e.pair()
	conn, err := net.Dial("tcp", strings.TrimPrefix(e.srv.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	keyb := make([]byte, 16)
	rand.Read(keyb)
	key := base64.StdEncoding.EncodeToString(keyb)
	fmt.Fprintf(conn, "GET /api/ws?token=%s HTTP/1.1\r\nHost: x\r\nConnection: Upgrade\r\nUpgrade: websocket\r\nSec-WebSocket-Version: 13\r\nSec-WebSocket-Key: %s\r\n\r\n", tok, key)
	br := bufio.NewReader(conn)
	resp, err := http.ReadResponse(br, nil)
	if err != nil || resp.StatusCode != 101 || resp.Header.Get("Sec-WebSocket-Accept") != wsAccept(key) {
		t.Fatalf("handshake: %v %v", resp, err)
	}
	send := func(s string) {
		mask := []byte{1, 2, 3, 4}
		frame := []byte{0x81, 0x80 | byte(len(s))}
		frame = append(frame, mask...)
		for i := 0; i < len(s); i++ {
			frame = append(frame, s[i]^mask[i%4])
		}
		conn.Write(frame)
	}
	send(`{"t":"move","dx":3,"dy":-4}`)
	waitFor(t, func() bool { return e.in.last() == "move 3 -4" })
	send(`{"t":"click"}`)
	waitFor(t, func() bool { return e.in.last() == "click 272" })
	send(`{"t":"combo","k":"ctrl+v"}`)
	waitFor(t, func() bool { return e.in.last() == "tap 4 v" })
}

func TestMisplacedWindowIsMoved(t *testing.T) {
	e := setup(t)
	e.umb.events <- umbriel.Event{Family: "workspaces", Data: json.RawMessage(`[{"id":"1","name":"1","active":true,"focused":true}]`)}
	e.umb.events <- umbriel.Event{Family: "windows", Data: json.RawMessage(`[{"id":"w7","app_id":"oberon.web","pid":0,"workspace":"1"}]`)}
	waitFor(t, func() bool {
		for _, a := range e.umb.log() {
			if strings.HasPrefix(a, "window-move-to-workspace-silent map[create:true workspace:app-web]") {
				return true
			}
		}
		return false
	})
}

func TestShortcuts(t *testing.T) {
	e := setup(t)
	tok := e.pair()
	st, out := e.do("POST", "/api/shortcuts", tok, map[string]string{"name": "YouTube TV", "url": "youtube.com/tv"})
	if st != 200 || out["id"] != "web-youtube-tv" {
		t.Fatalf("add: %d %v", st, out)
	}
	if st, _ := e.do("POST", "/api/shortcuts", tok, map[string]string{"url": "javascript:alert(1)"}); st != 400 {
		t.Fatalf("bad URL accepted: %d", st)
	}
	_, state := e.do("GET", "/api/state", tok, nil)
	found := false
	for _, a := range state["apps"].([]any) {
		m := a.(map[string]any)
		if m["id"] == "web-youtube-tv" && m["shortcut"] == true && m["url"] == "https://youtube.com/tv" {
			found = true
		}
	}
	if !found {
		t.Fatalf("shortcut not in state: %v", state["apps"])
	}
	// Saved, and its window rule is in the shortcut fragment (fragmentPath is "-").
	cfg := e.d.Config()
	if data, err := os.ReadFile(cfg.ShortcutsPath()); err != nil || !strings.Contains(string(data), "youtube.com/tv") {
		t.Fatalf("not saved: %v %s", err, data)
	}
	if frag, err := os.ReadFile(cfg.ShortcutFragmentPath()); err != nil || !strings.Contains(string(frag), `'^oberon\.web-youtube-tv$'`) {
		t.Fatalf("no rule: %v %s", err, frag)
	}
	// Config apps can't be removed from the remote; shortcuts can.
	if st, _ := e.do("DELETE", "/api/shortcuts/web", tok, nil); st == 200 {
		t.Fatal("removed a config app")
	}
	if st, _ := e.do("DELETE", "/api/shortcuts/web-youtube-tv", tok, nil); st != 200 {
		t.Fatalf("remove: %d", st)
	}
	if _, ok := cfg.App("web-youtube-tv"); ok {
		t.Fatal("still there")
	}
}

func waitFor(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("timed out")
		}
		time.Sleep(10 * time.Millisecond)
	}
}

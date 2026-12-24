package remote

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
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
	react   func(name string, fields map[string]any) // what an action changes
}

func (f *fakeUmb) Action(_ context.Context, name string, fields map[string]any) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.actions = append(f.actions, fmt.Sprintf("%s %v", name, fields))
	if f.react != nil {
		f.react(name, fields)
	}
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
	home   string // the home screen's session token
}

func setup(t *testing.T) *env { return setupWith(t, "") }

// setupWith adds more settings to the config, each with a comma after it.
func setupWith(t *testing.T, more string) *env {
	dir := t.TempDir()
	cfg, err := config.Parse([]byte(`{` + more + `"fragmentPath":"-","stateDir":"` + dir + `","apps":{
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
		_ = umb.Subscribe(ctx, nil, func(e umbriel.Event) { daemon.InjectEvent(d, e) })
	}()
	boot, _ := d.NewHomeBoot()
	home, _ := d.ExchangeHomeBoot(boot)
	return &env{t: t, srv: srv, local: s.LocalHandler(), d: d, umb: umb, in: in, tokens: tokens, home: home}
}

func (e *env) do(method, path, token string, body any) (int, map[string]any) {
	return e.doWith(method, path, token, body, nil)
}

// doWith sends a request with extra headers ("Host" sets the Host header).
func (e *env) doWith(method, path, token string, body any, hdr map[string]string) (int, map[string]any) {
	var r io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		r = strings.NewReader(string(b))
	}
	req, _ := http.NewRequest(method, e.srv.URL+path, r)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range hdr {
		if k == "Host" {
			req.Host = v
			continue
		}
		req.Header.Set(k, v)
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
	if st, _ := e.do("GET", "/api/state", e.home, nil); st != 200 {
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
	// A second phone asks for a code.
	if st, _ := e.doWith("POST", "/api/pair/start", "", struct{}{}, map[string]string{"X-Real-IP": "10.0.0.7"}); st != 200 {
		t.Fatalf("second pair start: %d", st)
	}
	_, state := e.do("GET", "/api/state", tok, nil)
	p := state["pairing"].(map[string]any)
	if _, has := p["code"]; has {
		t.Fatal("phone can read the pairing code")
	}
	_, state = e.do("GET", "/api/state", e.home, nil)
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

// Wrong codes lock out the device that sent them, not everyone.
func TestPairingLockout(t *testing.T) {
	e := setup(t)
	code, _ := e.startPairing()
	for i := 0; i < MaxFailures; i++ {
		e.do("POST", "/api/pair", "", map[string]string{"code": "000000x"})
	}
	if st, _ := e.do("POST", "/api/pair/start", "", struct{}{}); st != 429 {
		t.Fatalf("guessing device not locked: %d", st)
	}
	if st, _ := e.do("POST", "/api/pair", "", map[string]string{"code": code}); st != 429 {
		t.Fatalf("locked device paired: %d", st)
	}
	// Another phone (behind the local proxy) still pairs with the same code.
	other := map[string]string{"X-Real-IP": "192.168.1.50"}
	if st, out := e.doWith("POST", "/api/pair", "", map[string]string{"code": code, "device": "other"}, other); st != 200 {
		t.Fatalf("other device: %d %v", st, out)
	}
}

// Guesses while no code is showing don't count.
func TestGuessWithoutCodeNotCounted(t *testing.T) {
	e := setup(t)
	for i := 0; i < 3*MaxFailures; i++ {
		if st, _ := e.do("POST", "/api/pair", "", map[string]string{"code": "000000"}); st != 403 {
			t.Fatalf("guess with no code: %d", st)
		}
	}
	if _, st := e.startPairing(); st != 200 {
		t.Fatalf("pairing locked by blind guesses: %d", st)
	}
}

// Many addresses together get at most MaxGlobalFailures guesses an hour.
func TestGlobalGuessLimit(t *testing.T) {
	tk := &Tokens{path: filepath.Join(t.TempDir(), "t.json"), now: time.Now}
	if _, _, _, err := tk.StartPairing(""); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < MaxGlobalFailures; i++ {
		if i%MaxCodeFailures == 0 {
			tk.StartPairing("")
		}
		_, _ = tk.Pair("x", "", fmt.Sprintf("10.0.%d.1", i))
	}
	if _, _, _, err := tk.StartPairing(""); err != nil {
		t.Fatal("the local socket should not be locked out:", err)
	}
	if _, err := tk.Pair("x", "", "10.9.9.9"); !errors.As(err, new(ErrLocked)) {
		t.Fatalf("after %d guesses from many addresses: %v", MaxGlobalFailures, err)
	}
}

// Waiting out a lock doesn't start the count over.
func TestGlobalGuessLimitHoldsForAnHour(t *testing.T) {
	now := time.Now()
	tk := &Tokens{path: filepath.Join(t.TempDir(), "t.json"), now: func() time.Time { return now }}
	guesses := 0
	for i, end := 0, now.Add(time.Hour-time.Minute); now.Before(end); i, now = i+1, now.Add(time.Second) {
		tk.StartPairing("")
		if _, err := tk.Pair("x", "", fmt.Sprintf("10.%d.%d.1", i/250, i%250)); errors.Is(err, ErrBadCode) {
			guesses++
		}
	}
	if guesses > MaxGlobalFailures {
		t.Fatalf("%d guesses in an hour", guesses)
	}
}

// A damaged list of phones doesn't keep the TV from starting.
func TestDamagedTokens(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tokens.json")
	os.WriteFile(path, []byte("[{\"hash\":"), 0o600)
	tk, err := LoadTokens(path)
	if err != nil || len(tk.List()) != 0 {
		t.Fatal(tk, err)
	}
	if data, err := os.ReadFile(path + ".damaged"); err != nil || len(data) == 0 {
		t.Fatal("the old file is gone", err)
	}
}

// One device can't keep pulling the TV to the home screen, and
// the app the code interrupted comes back when pairing ends.
func TestPairStartLimitsAndReturns(t *testing.T) {
	e := setup(t)
	e.umb.events <- umbriel.Event{Family: "workspaces", Data: json.RawMessage(`[{"id":"9","name":"app-web","active":true,"focused":true}]`)}
	waitFor(t, func() bool { return e.d.View() == "web" })
	code, _ := e.startPairing()
	switches := func() int {
		n := 0
		for _, a := range e.umb.log() {
			if strings.HasPrefix(a, "workspace-switch map[workspace:home]") {
				n++
			}
		}
		return n
	}
	if switches() != 1 {
		t.Fatalf("pair start did not show the home screen: %v", e.umb.log())
	}
	e.do("POST", "/api/pair/start", "", struct{}{})
	e.do("POST", "/api/pair/start", "", struct{}{})
	if switches() != 1 {
		t.Fatalf("repeated pair starts switched again: %v", e.umb.log())
	}
	e.umb.events <- umbriel.Event{Family: "workspaces", Data: json.RawMessage(`[{"id":"1","name":"home","active":true,"focused":true}]`)}
	waitFor(t, func() bool { return e.d.View() == "home" })
	e.do("POST", "/api/pair", "", map[string]string{"code": code})
	waitFor(t, func() bool {
		l := e.umb.log()
		return strings.HasPrefix(l[len(l)-1], "workspace-switch map[workspace:app-web]")
	})
}

// A web page that rebinds its own name to this machine is refused.
func TestHostCheck(t *testing.T) {
	e := setup(t)
	if st, _ := e.doWith("POST", "/api/pair/start", "", struct{}{}, map[string]string{"Host": "evil.example:8095", "Origin": "http://evil.example:8095"}); st != 421 {
		t.Fatalf("rebinding host: %d", st)
	}
	if st, _ := e.doWith("GET", "/", "", nil, map[string]string{"Host": "evil.example"}); st != 421 {
		t.Fatalf("page on a foreign host: %d", st)
	}
	for _, h := range []string{"192.168.1.240:8095", "[fd00::1]:8095", "localhost:8095"} {
		if st, _ := e.doWith("GET", "/api/health", "", nil, map[string]string{"Host": h}); st != 200 {
			t.Fatalf("host %s: %d", h, st)
		}
	}
	// The local socket has no Host to check.
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/api/health", nil)
	req.Host = "anything"
	e.local.ServeHTTP(rec, req)
	if rec.Code != 200 {
		t.Fatalf("local socket: %d", rec.Code)
	}
}

func TestAllowedHostsFromConfig(t *testing.T) {
	cfg, err := config.Parse([]byte(`{"fragmentPath":"-","stateDir":"` + t.TempDir() + `","publicURL":"https://tv.example.com","allowedHosts":["tv.home.arpa"]}`))
	if err != nil {
		t.Fatal(err)
	}
	s := New(daemon.New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), &fakeUmb{}), &Tokens{now: time.Now}, nil)
	for h, want := range map[string]bool{"tv.example.com": true, "TV.Home.Arpa:443": true, "tv.home.arpa.": true, "evil.example": false, "10.0.0.2": true} {
		if got := s.hostAllowed(h); got != want {
			t.Errorf("hostAllowed(%q) = %v", h, got)
		}
	}
}

// A paired phone can't send compositor shortcuts unless the config allows
// it; the local socket can.
func TestRemoteComboLimits(t *testing.T) {
	e := setup(t)
	tok := e.pair()
	for _, c := range []string{"super+enter", "super+q", "ctrl+alt+t", "ctrl+alt+delete"} {
		before := e.in.last()
		if st, _ := e.do("POST", "/api/key", tok, map[string]string{"combo": c}); st != 403 {
			t.Errorf("phone combo %s: %d", c, st)
		}
		if e.in.last() != before {
			t.Errorf("phone combo %s reached the keyboard", c)
		}
	}
	for c, want := range map[string]string{"ctrl+v": "tap 4 v", "alt+left": "tap 8 left", "shift+tab": "tap 1 tab"} {
		if st, _ := e.do("POST", "/api/key", tok, map[string]string{"combo": c}); st != 200 || e.in.last() != want {
			t.Errorf("phone combo %s: %d %q", c, st, e.in.last())
		}
	}
	rec := httptest.NewRecorder()
	e.local.ServeHTTP(rec, httptest.NewRequest("POST", "/api/key", strings.NewReader(`{"combo":"super+enter"}`)))
	if rec.Code != 200 || e.in.last() != "tap 64 enter" {
		t.Fatalf("local super+enter: %d %q", rec.Code, e.in.last())
	}
}

func TestRemoteComboAllowedByConfig(t *testing.T) {
	cfg, err := config.Parse([]byte(`{"fragmentPath":"-","stateDir":"` + t.TempDir() + `","remote":{"compositorKeys":true}}`))
	if err != nil {
		t.Fatal(err)
	}
	d := daemon.New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), &fakeUmb{})
	in := &fakeInput{}
	d.SetInput(in)
	if err := d.RemoteCombo(context.Background(), "super+enter"); err != nil || in.last() != "tap 64 enter" {
		t.Fatalf("allowed super combo: %v %q", err, in.last())
	}
}

// The home screen's boot token works once, and only from this machine.
func TestHomeSession(t *testing.T) {
	e := setup(t)
	boot, _ := e.d.NewHomeBoot()
	if st, _ := e.doWith("POST", "/api/home/session", "", map[string]string{"boot": boot}, map[string]string{"X-Real-IP": "192.168.1.9"}); st != 403 {
		t.Fatalf("session through the proxy: %d", st)
	}
	st, out := e.do("POST", "/api/home/session", "", map[string]string{"boot": boot})
	if st != 200 {
		t.Fatalf("session: %d %v", st, out)
	}
	tok := out["token"].(string)
	if tok == boot || tok == e.home {
		t.Fatal("session token is not new")
	}
	if st, _ := e.do("POST", "/api/home/session", "", map[string]string{"boot": boot}); st != 403 {
		t.Fatalf("boot token reused: %d", st)
	}
	if st, _ := e.do("GET", "/api/state", e.home, nil); st != 401 {
		t.Fatalf("old session token still works: %d", st)
	}
	if st, _ := e.do("GET", "/api/state", tok, nil); st != 200 {
		t.Fatalf("new session token: %d", st)
	}
	if st, _ := e.doWith("GET", "/api/state", tok, nil, map[string]string{"X-Real-IP": "192.168.1.9"}); st != 401 {
		t.Fatalf("home token through the proxy: %d", st)
	}
}

// Errors carry the right status.
func TestErrorStatus(t *testing.T) {
	e := setup(t)
	tok := e.pair()
	if st, _ := e.do("POST", "/api/apps/nope/open", tok, struct{}{}); st != 404 {
		t.Errorf("unknown app: %d", st)
	}
	if st, _ := e.do("POST", "/api/key", tok, map[string]string{"key": "nope"}); st != 400 {
		t.Errorf("unknown key: %d", st)
	}
	if st, _ := e.do("POST", "/api/key", tok, map[string]string{"combo": "hyper+x"}); st != 400 {
		t.Errorf("bad combo: %d", st)
	}
}

// Phones can list paired devices and forget one.
func TestDevices(t *testing.T) {
	e := setup(t)
	a := e.pairAs("Phone A\u202e", "10.0.0.1")
	b := e.pairAs("Phone B", "10.0.0.2")
	req, _ := http.NewRequest("GET", e.srv.URL+"/api/devices", nil)
	req.Header.Set("Authorization", "Bearer "+a)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	var devs []struct {
		ID, Name string
		This     bool
	}
	json.NewDecoder(resp.Body).Decode(&devs)
	resp.Body.Close()
	if len(devs) != 2 || devs[0].Name != "Phone A" || !devs[0].This || devs[1].This {
		t.Fatalf("devices: %+v", devs)
	}
	if st, _ := e.do("DELETE", "/api/devices/"+devs[1].ID, a, nil); st != 200 {
		t.Fatalf("forget: %d", st)
	}
	if st, _ := e.do("GET", "/api/state", b, nil); st != 401 {
		t.Fatalf("forgotten phone still works: %d", st)
	}
	if st, _ := e.do("DELETE", "/api/devices/abc", a, nil); st != 404 {
		t.Fatalf("short ID: %d", st)
	}
}

func (e *env) pairAs(name, addr string) string {
	hdr := map[string]string{"X-Real-IP": addr}
	if st, _ := e.doWith("POST", "/api/pair/start", "", struct{}{}, hdr); st != 200 {
		e.t.Fatalf("pair start %d", st)
	}
	code := e.d.Snapshot(true).Pairing.Code
	st, out := e.doWith("POST", "/api/pair", "", map[string]string{"code": code, "device": name}, hdr)
	if st != 200 {
		e.t.Fatalf("pair %d %v", st, out)
	}
	return out["token"].(string)
}

func TestCleanName(t *testing.T) {
	for in, want := range map[string]string{
		"Pixel\n\x1b[31m":       "Pixel[31m",
		"  ":                    "phone",
		"a\u202eb":              "ab",
		strings.Repeat("x", 80): strings.Repeat("x", 64),
	} {
		if got := CleanName(in); got != want {
			t.Errorf("CleanName(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestPagesHaveCSP(t *testing.T) {
	e := setup(t)
	resp, err := http.Get(e.srv.URL + "/")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if c := resp.Header.Get("Content-Security-Policy"); !strings.Contains(c, "script-src 'self'") || !strings.Contains(c, "frame-ancestors 'none'") {
		t.Fatalf("CSP: %q", c)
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
	fmt.Fprintf(conn, "GET /api/ws?token=%s HTTP/1.1\r\nHost: 127.0.0.1\r\nConnection: Upgrade\r\nUpgrade: websocket\r\nSec-WebSocket-Version: 13\r\nSec-WebSocket-Key: %s\r\n\r\n", tok, key)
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
	readFrame := func() (byte, string) {
		conn.SetReadDeadline(time.Now().Add(3 * time.Second))
		var h [2]byte
		if _, err := io.ReadFull(br, h[:]); err != nil {
			t.Fatal(err)
		}
		p := make([]byte, h[1]&0x7f)
		io.ReadFull(br, p)
		return h[0] & 0x0f, string(p)
	}
	// Compositor shortcuts are refused on the socket too.
	send(`{"t":"combo","k":"super+enter"}`)
	if op, msg := readFrame(); op != 1 || !strings.Contains(msg, "compositor shortcut") {
		t.Fatalf("super combo over ws: %d %s", op, msg)
	}
	// Opening an unknown app answers with an error.
	send(`{"t":"open","id":"nope"}`)
	if op, msg := readFrame(); op != 1 || !strings.Contains(msg, `"id":"nope"`) || !strings.Contains(msg, "error") {
		t.Fatalf("open reply: %d %s", op, msg)
	}
}

// The server pings an idle socket.
func TestWebSocketPing(t *testing.T) {
	old := wsPingEvery
	wsPingEvery = 50 * time.Millisecond
	defer func() { wsPingEvery = old }()
	e := setup(t)
	tok := e.pair()
	conn, err := net.Dial("tcp", strings.TrimPrefix(e.srv.URL, "http://"))
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	fmt.Fprintf(conn, "GET /api/ws?token=%s HTTP/1.1\r\nHost: 127.0.0.1\r\nConnection: Upgrade\r\nUpgrade: websocket\r\nSec-WebSocket-Version: 13\r\nSec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\n\r\n", tok)
	br := bufio.NewReader(conn)
	if resp, err := http.ReadResponse(br, nil); err != nil || resp.StatusCode != 101 {
		t.Fatalf("handshake: %v", err)
	}
	conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	var h [2]byte
	if _, err := io.ReadFull(br, h[:]); err != nil || h[0]&0x0f != 0x9 {
		t.Fatalf("no ping: %v %x", err, h)
	}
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
	if frag, err := os.ReadFile(cfg.ShortcutFragmentPath()); err != nil || !strings.Contains(string(frag), `'^oberon-site\.web-youtube-tv$'`) {
		t.Fatalf("no rule: %v %s", err, frag)
	}
	// Config apps can't be removed from the remote; shortcuts can.
	if st, _ := e.do("DELETE", "/api/shortcuts/web", tok, nil); st != 400 {
		t.Fatalf("removing a config app: %d", st)
	}
	if st, _ := e.do("DELETE", "/api/shortcuts/nope", tok, nil); st != 404 {
		t.Fatalf("removing a missing shortcut: %d", st)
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

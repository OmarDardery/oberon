package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/OmarDardery/oberon/internal/config"
	"github.com/OmarDardery/oberon/internal/umbriel"
)

// goneUmb is a compositor whose subscription ends with err every time.
type goneUmb struct {
	fakeUmb
	err error
}

func (g *goneUmb) Subscribe(context.Context, []string, func(umbriel.Event)) error { return g.err }

// The daemon stops when its compositor is gone, so that a fresh one starts
// with the next session.
func TestRunEndsWithTheCompositor(t *testing.T) {
	old := umbrielGrace
	umbrielGrace = 200 * time.Millisecond
	defer func() { umbrielGrace = old }()
	for _, cause := range []error{umbriel.ErrReplaced, errors.New("connection refused")} {
		cfg, err := config.Parse([]byte(`{"fragmentPath":"-","browserCommand":"true","stateDir":"` + t.TempDir() + `"}`))
		if err != nil {
			t.Fatal(err)
		}
		d := New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), &goneUmb{err: cause})
		done := make(chan error, 1)
		go func() { done <- d.Run(context.Background(), "http://127.0.0.1/tv/") }()
		select {
		case err := <-done:
			if !errors.Is(err, cause) {
				t.Fatalf("%v: %v", cause, err)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("still running after %v", cause)
		}
	}
}

// The TV starts on the home workspace without waiting for the browser, whose
// window then gets the keyboard.
func TestHomeShowsAtOnceAndGetsFocus(t *testing.T) {
	d, umb := newTest(t, "")
	d.showHomeAtStart(context.Background())
	if umb.last() != "switch map[to:home]" {
		t.Fatalf("%v", umb.log())
	}
	show(d, "home")
	umb.reset()
	event(d, "windows", `[{"id":"h1","app_id":"oberon.home","pid":0,"workspace":"1","fullscreen":true}]`)
	event(d, "windows", `[{"id":"h1","app_id":"oberon.home","pid":0,"workspace":"1","fullscreen":true,"title":"x"}]`)
	time.Sleep(50 * time.Millisecond)
	if l := umb.log(); len(l) != 1 || l[0] != "window-focus map[window:h1]" {
		t.Fatalf("focus: %v", l)
	}
}

// Boot apps start one by one, after the home page.
func TestBootAppsStartInTurn(t *testing.T) {
	cfg, err := config.Parse([]byte(`{"fragmentPath":"-","stateDir":"` + t.TempDir() + `","apps":{
		"a":{"command":["sleep","30"],"startOnBoot":true,"order":1},
		"b":{"command":["sleep","30"],"startOnBoot":true,"order":2},
		"c":{"command":["sleep","30"],"order":3}}}`))
	if err != nil {
		t.Fatal(err)
	}
	d := New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), &fakeUmb{})
	defer d.apps.StopAll()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go d.startBootApps(ctx)
	time.Sleep(200 * time.Millisecond)
	if d.apps.Running("a") {
		t.Fatal("started before the home page loaded")
	}
	boot, _ := d.NewHomeBoot()
	d.ExchangeHomeBoot(boot)
	eventually(t, func() bool { return d.apps.Running("a") })
	time.Sleep(200 * time.Millisecond)
	if d.apps.Running("b") {
		t.Fatal("b started before a had a window")
	}
	event(d, "windows", `[{"id":"w1","app_id":"oberon.a","pid":0,"workspace":"1","title":"Untitled - Chromium"}]`)
	time.Sleep(200 * time.Millisecond)
	if d.apps.Running("b") {
		t.Fatal("b started before a's page loaded")
	}
	event(d, "windows", `[{"id":"w1","app_id":"oberon.a","pid":0,"workspace":"1","title":"A - Chromium"}]`)
	eventually(t, func() bool { return d.apps.Running("b") })
	if d.apps.Running("c") {
		t.Fatal("c doesn't start at boot")
	}
}

func eventually(t *testing.T, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatal("timed out")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// Home addresses get http, everything else https.
func TestCheckURLScheme(t *testing.T) {
	for in, want := range map[string]string{
		"192.168.1.240:3000":    "http://192.168.1.240:3000",
		"[fd00::1]:8080/x":      "http://[fd00::1]:8080/x",
		"localhost:9090":        "http://localhost:9090",
		"nas":                   "http://nas",
		"printer.local":         "http://printer.local",
		"Printer.Home.Arpa/a":   "http://Printer.Home.Arpa/a",
		"tv.lan":                "http://tv.lan",
		"youtube.com/tv":        "https://youtube.com/tv",
		"example.com:8443":      "https://example.com:8443",
		"http://youtube.com":    "http://youtube.com",
		"https://192.168.1.1/a": "https://192.168.1.1/a",
	} {
		got, err := CheckURL(in)
		if err != nil || got != want {
			t.Errorf("%s: got %s (%v), want %s", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "javascript:alert(1)", "file:///etc/passwd", "ftp://x/"} {
		if got, err := CheckURL(bad); err == nil {
			t.Errorf("%q accepted as %s", bad, got)
		}
	}
}

// A saved website survives an app in the config taking its ID, and their
// workspaces never share a name.
func TestShortcutIDTakenByConfig(t *testing.T) {
	dir := t.TempDir()
	data, _ := json.Marshal([]shortcut{{ID: "web-x", Name: "X", URL: "https://x.example"}})
	if err := os.WriteFile(filepath.Join(dir, "shortcuts.json"), data, 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Parse([]byte(`{"fragmentPath":"-","stateDir":"` + dir + `","apps":{"web-x":{"url":"http://a/"}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if err := LoadShortcuts(cfg); err != nil {
		t.Fatal(err)
	}
	a, ok := cfg.App("web-x-2")
	if !ok || a.URL != "https://x.example" {
		t.Fatalf("the website is gone: %v", cfg.Sorted())
	}
	mine, _ := cfg.App("web-x")
	if a.Workspace() == mine.Workspace() || strings.HasPrefix(a.Workspace(), "app-") {
		t.Fatalf("workspaces %q and %q", a.Workspace(), mine.Workspace())
	}
}

// An app that leaves the config doesn't leave an empty screen, and one that
// stays isn't disturbed.
func TestReloadLeavesNoEmptyScreen(t *testing.T) {
	for showing, home := range map[string]bool{"app-gone": true, "5": true, "home": true, "app-stays": false} {
		dir := t.TempDir()
		parse := func(apps string) *config.Config {
			cfg, err := config.Parse([]byte(`{"fragmentPath":"-","stateDir":"` + dir + `","apps":{"stays":{"command":["true"]}` + apps + `}}`))
			if err != nil {
				t.Fatal(err)
			}
			return cfg
		}
		umb := &fakeUmb{}
		d := New(parse(`,"gone":{"url":"http://x/"}`), slog.New(slog.NewTextHandler(io.Discard, nil)), umb)
		show(d, showing)
		if err := d.Reload(t.Context(), parse("")); err != nil {
			t.Fatal(err)
		}
		if got := strings.Contains(strings.Join(umb.log(), "\n"), "to:home"); got != home {
			t.Errorf("showing %s: went home %v, want %v", showing, got, home)
		}
	}
}

// A website that went into the config with an export isn't there twice, and is
// forgotten here only when the new config stays.
func TestWebsiteMovesIntoTheConfig(t *testing.T) {
	dir := t.TempDir()
	load := func(apps string) *Daemon {
		t.Helper()
		cfg, err := config.Parse([]byte(`{"fragmentPath":"-","stateDir":"` + dir + `","store":{"socket":"/none"},"apps":{` + apps + `}}`))
		if err != nil {
			t.Fatal(err)
		}
		if err := LoadShortcuts(cfg); err != nil {
			t.Fatal(err)
		}
		return New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), &fakeUmb{})
	}
	d := load("")
	for _, n := range []string{"x", "y"} {
		if _, err := d.AddShortcut(n, "https://"+n+".example", ""); err != nil {
			t.Fatal(err)
		}
	}
	const x = `"web-x":{"url":"https://x.example","order":1000}`
	next, _ := config.Parse([]byte(`{"fragmentPath":"-","stateDir":"` + dir + `","store":{"socket":"/none"},"apps":{` + x + `}}`))
	if err := d.Reload(t.Context(), next); err != nil {
		t.Fatal(err)
	}
	for name, d := range map[string]*Daemon{"reloaded": d, "started": load(x)} {
		list := d.cfg.Sorted()
		if len(list) != 2 || list[0].ID != "web-x" || list[0].Shortcut || list[1].ID != "web-y" || list[1].Order <= 1000 {
			t.Errorf("%s: %+v", name, list)
		}
	}
	if d := load(""); len(d.cfg.Sorted()) != 2 {
		t.Error("the website was lost before the config was kept")
	}
	load(x).settle()
	if d := load(""); len(d.cfg.Sorted()) != 1 {
		t.Error("the website is back after it left the config")
	}
}

// A web app that stays blank gets a new browser, a few times at most, and an
// app that isn't a website never does.
func TestBlankPageIsRestarted(t *testing.T) {
	cfg, err := config.Parse([]byte(`{"fragmentPath":"-","stateDir":"` + t.TempDir() + `","apps":{
		"web":{"url":"http://x/"}, "term":{"command":["true"]}}}`))
	if err != nil {
		t.Fatal(err)
	}
	d := New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), &fakeUmb{})
	windows := func(title string) {
		event(d, "windows", `[
			{"id":"w1","app_id":"oberon.web","pid":0,"workspace":"1","title":"`+title+`"},
			{"id":"w2","app_id":"oberon.term","pid":0,"workspace":"2","title":""}]`)
	}
	stuck := func(now time.Time) string {
		d.mu.Lock()
		defer d.mu.Unlock()
		return strings.Join(d.stuckPagesLocked(now), " ")
	}
	windows("Untitled - Chromium")
	now := time.Now()
	restarts := 0
	for i := 0; i < 30; i++ {
		if got := stuck(now.Add(time.Duration(i) * 30 * time.Second)); got == "web" {
			restarts++
			if i < 2 {
				t.Fatal("restarted too soon")
			}
		} else if got != "" {
			t.Fatalf("restarted %q", got)
		}
	}
	if restarts != maxRestarts {
		t.Fatalf("%d restarts", restarts)
	}
	windows("Web - Chromium")
	if stuck(now); len(d.blank) != 0 {
		t.Fatalf("still blank: %v", d.blank)
	}
}

// Two phones add websites at once: both stay.
func TestAddShortcutsAtOnce(t *testing.T) {
	d, _ := newTest(t, "")
	var wg sync.WaitGroup
	for range 20 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := d.AddShortcut("News", "https://news.example", ""); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if list, err := readShortcuts(d.cfg); err != nil || len(list) != 20 {
		t.Fatal(len(list), err)
	}
}

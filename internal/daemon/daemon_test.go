package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/OmarDardery/oberon/internal/config"
	"github.com/OmarDardery/oberon/internal/umbriel"
)

type fakeUmb struct {
	mu      sync.Mutex
	actions []string
}

func (f *fakeUmb) Action(_ context.Context, name string, fields map[string]any) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.actions = append(f.actions, fmt.Sprintf("%s %v", name, fields))
	return nil
}
func (f *fakeUmb) SwitchWorkspace(ctx context.Context, name string) error {
	return f.Action(ctx, "switch", map[string]any{"to": name})
}
func (f *fakeUmb) Subscribe(ctx context.Context, _ []string, _ func(umbriel.Event)) error {
	<-ctx.Done()
	return ctx.Err()
}
func (f *fakeUmb) log() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.actions...)
}
func (f *fakeUmb) last() string {
	l := f.log()
	if len(l) == 0 {
		return ""
	}
	return l[len(l)-1]
}
func (f *fakeUmb) reset() {
	f.mu.Lock()
	f.actions = nil
	f.mu.Unlock()
}

func newTest(t *testing.T, extra string) (*Daemon, *fakeUmb) {
	t.Helper()
	cfg, err := config.Parse([]byte(`{"fragmentPath":"-","stateDir":"` + t.TempDir() + `"` + extra + `,"apps":{
		"tv":{"name":"TV","command":["true"]},
		"clock":{"name":"Clock","command":["true"],"keepOnIdle":true}}}`))
	if err != nil {
		t.Fatal(err)
	}
	umb := &fakeUmb{}
	d := New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), umb)
	t.Cleanup(d.apps.StopAll)
	return d, umb
}

func event(d *Daemon, family, data string) {
	d.onEvent(umbriel.Event{Family: family, Data: json.RawMessage(data)})
}

// show puts an app's workspace on screen.
func show(d *Daemon, ws string) {
	event(d, "workspaces", `[{"id":"1","name":"`+ws+`","active":true,"focused":true,"output":"HDMI-A-1"}]`)
}

func TestScreensaverSavesAndRestoresView(t *testing.T) {
	d, umb := newTest(t, "")
	event(d, "windows", `[{"id":"w1","app_id":"oberon.tv","pid":0,"workspace":"1","fullscreen":true}]`)
	show(d, "app-tv")
	if d.View() != "tv" {
		t.Fatalf("view %q", d.View())
	}
	ctx := context.Background()
	if err := d.Screensaver(ctx, true); err != nil {
		t.Fatal(err)
	}
	if !d.Snapshot(false).Screensaver || umb.last() != "switch map[to:home]" {
		t.Fatalf("screensaver on: %v", umb.log())
	}
	show(d, "home")
	// A second "on" does nothing.
	umb.reset()
	d.Screensaver(ctx, true)
	if len(umb.log()) != 0 {
		t.Fatalf("second on: %v", umb.log())
	}
	if err := d.Screensaver(ctx, false); err != nil {
		t.Fatal(err)
	}
	if d.Snapshot(false).Screensaver || umb.last() != "switch map[to:app-tv]" {
		t.Fatalf("screensaver off: %v", umb.log())
	}
}

func TestKeepOnIdleSkipsScreensaver(t *testing.T) {
	d, umb := newTest(t, "")
	show(d, "app-clock")
	d.Screensaver(context.Background(), true)
	if d.Snapshot(false).Screensaver || len(umb.log()) != 0 {
		t.Fatalf("screensaver over a keepOnIdle app: %v", umb.log())
	}
}

func TestHoldDimsInsteadOfOff(t *testing.T) {
	d, umb := newTest(t, `,"output":"HDMI-A-1"`)
	ctx := context.Background()
	d.Hold("printing", time.Minute)
	if err := d.ScreenOff(ctx); err != nil {
		t.Fatal(err)
	}
	if !d.Snapshot(false).Dimmed || len(umb.log()) != 0 {
		t.Fatalf("off during a hold: dimmed=%v %v", d.Snapshot(false).Dimmed, umb.log())
	}
	d.ScreenWake(ctx)
	if d.Snapshot(false).Dimmed || umb.last() != "dpms-on map[output:HDMI-A-1]" {
		t.Fatalf("wake: %v", umb.log())
	}
	d.Hold("printing", 0)
	d.ScreenOff(ctx)
	if umb.last() != "dpms-off map[output:HDMI-A-1]" {
		t.Fatalf("off without a hold: %v", umb.log())
	}
}

func TestViewFollowsConfiguredOutput(t *testing.T) {
	d, _ := newTest(t, `,"output":"HDMI-A-1"`)
	event(d, "workspaces", `[
		{"id":"1","name":"app-tv","active":true,"focused":true,"output":"eDP-1"},
		{"id":"2","name":"home","active":true,"focused":false,"output":"HDMI-A-1"}]`)
	if v := d.View(); v != "home" {
		t.Fatalf("view on HDMI-A-1: %q", v)
	}
	d2, _ := newTest(t, "")
	event(d2, "workspaces", `[
		{"id":"1","name":"app-tv","active":true,"focused":true,"output":"eDP-1"},
		{"id":"2","name":"home","active":true,"focused":false,"output":"HDMI-A-1"}]`)
	if v := d2.View(); v != "tv" {
		t.Fatalf("view with no output set: %q", v)
	}
	event(d2, "workspaces", `[{"id":"3","name":"7","active":true,"focused":true}]`)
	if v := d2.View(); v != "" {
		t.Fatalf("view on a foreign workspace: %q", v)
	}
}

func TestOpenWaitsForWindow(t *testing.T) {
	d, umb := newTest(t, "")
	done := make(chan error, 1)
	go func() { done <- d.Open(context.Background(), "tv") }()
	time.Sleep(200 * time.Millisecond)
	event(d, "windows", `[{"id":"w9","app_id":"oberon.tv","pid":0,"workspace":"4"}]`)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Open did not see the window")
	}
	log := strings.Join(umb.log(), "\n")
	for _, want := range []string{"switch map[to:app-tv]", "window-focus map[window:w9]", "window-toggle-fullscreen"} {
		if !strings.Contains(log, want) {
			t.Fatalf("missing %q in %s", want, log)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	event(d, "windows", `[]`)
	if err := d.Open(ctx, "tv"); err == nil {
		t.Fatal("Open without a window succeeded")
	}
	if err := d.Open(context.Background(), "nope"); err == nil || !strings.Contains(err.Error(), "no app") {
		t.Fatalf("unknown app: %v", err)
	}
}

func TestStopShowingAppGoesHome(t *testing.T) {
	d, umb := newTest(t, "")
	show(d, "app-tv")
	if err := d.Stop(context.Background(), "tv"); err != nil {
		t.Fatal(err)
	}
	if umb.last() != "switch map[to:home]" {
		t.Fatalf("stop: %v", umb.log())
	}
	umb.reset()
	show(d, "home")
	d.Stop(context.Background(), "tv")
	if len(umb.log()) != 0 {
		t.Fatalf("stopping a hidden app moved the view: %v", umb.log())
	}
}

func TestOwnerCacheIsPruned(t *testing.T) {
	d, _ := newTest(t, "")
	event(d, "windows", `[{"id":"w1","app_id":"oberon.tv","pid":0,"workspace":"1"}]`)
	if _, ok := d.windowFor("tv"); !ok {
		t.Fatal("window not found")
	}
	d.mu.Lock()
	n := len(d.owners)
	d.mu.Unlock()
	if n != 1 {
		t.Fatalf("owners cached: %d", n)
	}
	event(d, "windows", `[]`)
	d.mu.Lock()
	n = len(d.owners)
	d.mu.Unlock()
	if n != 0 {
		t.Fatalf("owners after the window closed: %d", n)
	}
}

func TestCompositorCombo(t *testing.T) {
	for combo, want := range map[string]bool{
		"super+enter": true, "ctrl+alt+t": true, "alt+ctrl+delete": true, "ctrl+super+q": true,
		"ctrl+v": false, "alt+left": false, "shift+tab": false, "f11": false,
	} {
		c, err := config.ParseCombo(combo)
		if err != nil {
			t.Fatal(err)
		}
		if got := CompositorCombo(c); got != want {
			t.Errorf("%s: %v", combo, got)
		}
	}
}

func TestHomeBootOnce(t *testing.T) {
	d, _ := newTest(t, "")
	if d.HomeToken() != "" {
		t.Fatal("home token before the page asked for one")
	}
	boot := d.NewHomeBoot()
	tok, ok := d.ExchangeHomeBoot(boot)
	if !ok || tok == "" || d.HomeToken() != tok {
		t.Fatal("exchange failed")
	}
	if _, ok := d.ExchangeHomeBoot(boot); ok {
		t.Fatal("boot token worked twice")
	}
	if _, ok := d.ExchangeHomeBoot(""); ok {
		t.Fatal("empty boot token worked")
	}
}

func TestCommandsTimeOut(t *testing.T) {
	old := commandTimeout
	commandTimeout = 200 * time.Millisecond
	defer func() { commandTimeout = old }()
	d, _ := newTest(t, "")
	start := time.Now()
	if err := d.run([]string{"sleep", "5"}); err == nil {
		t.Fatal("sleep 5 finished in 200 ms")
	}
	if time.Since(start) > 2*time.Second {
		t.Fatal("command was not stopped")
	}
}

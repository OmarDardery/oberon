package daemon

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"
)

const screenOn = `[{"name":"HDMI-A-1","enabled":true,"powered":true}]`
const screenDark = `[{"name":"HDMI-A-1","enabled":true,"powered":false}]`

type recInput struct {
	mu  sync.Mutex
	got []string
}

func (r *recInput) rec(s string) error {
	r.mu.Lock()
	r.got = append(r.got, s)
	r.mu.Unlock()
	return nil
}
func (r *recInput) log() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return strings.Join(r.got, " ")
}
func (r *recInput) Tap(_ uint32, k string) error { return r.rec(k) }
func (r *recInput) Type(s string) error          { return r.rec("type:" + s) }
func (r *recInput) Move(_, _ float64) error      { return r.rec("move") }
func (r *recInput) Click(uint32) error           { return r.rec("click") }
func (r *recInput) Button(_ uint32, p bool) error {
	return r.rec(map[bool]string{true: "down", false: "up"}[p])
}
func (r *recInput) Scroll(_, _ float64) error { return r.rec("scroll") }
func (r *recInput) ScrollStop() error         { return r.rec("scrollstop") }
func (r *recInput) HasPointer() bool          { return true }

const idleConf = `,"idle":{"screensaverAfter":300,"screenOffAfter":1800}`

// idleTest is a TV showing the "tv" app, with the config's idle timers.
func idleTest(t *testing.T, extra string) (*Daemon, *fakeUmb, *recInput) {
	d, umb := newTest(t, idleConf+extra)
	in := &recInput{}
	d.SetInput(in)
	event(d, "outputs", screenOn)
	event(d, "windows", `[{"id":"w1","app_id":"oberon.tv","pid":0,"workspace":"1","fullscreen":true}]`)
	// The daemon moves the window to its workspace on the side; let it finish,
	// so its commands don't mix with the test's.
	for deadline := time.Now().Add(2 * time.Second); !umb.has("window-move-to-workspace-silent"); time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("window not placed: %v", umb.log())
		}
	}
	show(d, "app-tv")
	return d, umb, in
}

func (f *fakeUmb) has(want string) bool {
	return strings.Contains(strings.Join(f.log(), "\n"), want)
}

// The power button works during a print (review 2, M7).
func TestPowerButtonIgnoresHolds(t *testing.T) {
	d, umb, _ := idleTest(t, "")
	d.Hold("printing", time.Minute)
	if err := d.ScreenOff(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !umb.has("dpms-off") || d.Snapshot(false).ScreenOn {
		t.Fatalf("off during a hold: %v", umb.log())
	}
}

// A hold delays the idle timer's screen off, it doesn't cancel it (review 2, M8).
func TestScreenGoesOffWhenHoldEnds(t *testing.T) {
	d, umb, _ := idleTest(t, "")
	ctx, now := context.Background(), time.Now()
	d.InputStopped(0)
	d.Hold("printing", 3*time.Hour)
	d.tick(ctx, now.Add(31*time.Minute))
	if umb.has("dpms-off") {
		t.Fatalf("screen off during a hold: %v", umb.log())
	}
	d.tick(ctx, now.Add(2*time.Hour))
	if umb.has("dpms-off") {
		t.Fatal("screen off during a hold")
	}
	d.tick(ctx, now.Add(3*time.Hour+time.Minute))
	if !umb.has("dpms-off") {
		t.Fatalf("screen still on after the hold: %v", umb.log())
	}
	// Someone used the TV during the hold: the timer starts over.
	d.wake(ctx, true)
	d.Hold("printing", time.Hour)
	if err := d.IdleScreenOff(ctx); err != nil {
		t.Fatal(err)
	}
	if err := d.Key(ctx, "up"); err != nil {
		t.Fatal(err)
	}
	umb.reset()
	d.Hold("printing", 0)
	d.tick(ctx, time.Now().Add(time.Second))
	if umb.has("dpms-off") {
		t.Fatal("screen off right after a key press")
	}
}

func TestDimCommandDuringHold(t *testing.T) {
	d, umb, _ := idleTest(t, `,"screen":{"dimCommand":["true"],"undimCommand":["true"]}`)
	ctx := context.Background()
	d.Hold("printing", time.Minute)
	if err := d.IdleScreenOff(ctx); err != nil {
		t.Fatal(err)
	}
	if !d.Snapshot(false).Dimmed || umb.has("dpms-off") {
		t.Fatalf("not dimmed: %v", umb.log())
	}
	d.wake(ctx, true)
	if d.Snapshot(false).Dimmed {
		t.Fatal("still dimmed")
	}
}

// What a phone does without a key press counts as activity (review 2, M6).
func TestPhoneActivityRestartsIdleTimers(t *testing.T) {
	d, umb, _ := idleTest(t, "")
	ctx := context.Background()
	d.InputStopped(290 * time.Second)
	if err := d.UserOpen(ctx, "tv"); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	d.tick(ctx, now.Add(20*time.Second))
	if d.Snapshot(false).Screensaver {
		t.Fatal("screensaver 20 s after opening an app")
	}
	d.tick(ctx, now.Add(301*time.Second))
	if !d.Snapshot(false).Screensaver {
		t.Fatal("no screensaver after 5 minutes")
	}
	show(d, "home")
	d.tick(ctx, now.Add(1801*time.Second))
	if !umb.has("dpms-off") {
		t.Fatalf("screen still on: %v", umb.log())
	}
	// Waking it without a key press starts both timers again.
	if err := d.UserHome(ctx); err != nil {
		t.Fatal(err)
	}
	umb.reset()
	now = time.Now()
	d.tick(ctx, now.Add(301*time.Second))
	d.tick(ctx, now.Add(1801*time.Second))
	if !umb.has("dpms-off") {
		t.Fatalf("timers did not start again: %v", umb.log())
	}
}

func TestIdleNeedsQuiet(t *testing.T) {
	d, umb, _ := idleTest(t, "")
	// No event from Umbriel: someone is typing, or a video plays.
	d.tick(context.Background(), time.Now().Add(3*time.Hour))
	d.InputStopped(0)
	d.InputResumed(context.Background())
	d.tick(context.Background(), time.Now().Add(3*time.Hour))
	if d.Snapshot(false).Screensaver || umb.has("dpms-off") {
		t.Fatalf("timers ran without quiet: %v", umb.log())
	}
}

// Opening a tile or going home on a dark TV turns it on (review 2, H5).
func TestOpenAndHomeWakeTheScreen(t *testing.T) {
	ctx := context.Background()
	for name, fn := range map[string]func(*Daemon) error{
		"open":     func(d *Daemon) error { return d.UserOpen(ctx, "tv") },
		"home":     func(d *Daemon) error { return d.UserHome(ctx) },
		"home key": func(d *Daemon) error { return d.Key(ctx, "home") },
		"overview": func(d *Daemon) error { return d.Overview(ctx) },
	} {
		d, umb, _ := idleTest(t, "")
		event(d, "outputs", screenDark)
		if err := fn(d); err != nil {
			t.Fatal(name, err)
		}
		if !umb.has("dpms-on") || !d.Snapshot(false).ScreenOn {
			t.Errorf("%s left the screen dark: %v", name, umb.log())
		}
	}
	// Boot and the screensaver use Open and Home too, and must not wake it.
	d, umb, _ := idleTest(t, "")
	event(d, "outputs", screenDark)
	_ = d.Home(ctx)
	_ = d.Open(ctx, "tv")
	if umb.has("dpms-on") {
		t.Errorf("an internal switch woke the screen: %v", umb.log())
	}
}

// The first key on a dark screen or the screensaver only wakes (review 2, L1).
func TestFirstKeyOnlyWakes(t *testing.T) {
	ctx := context.Background()
	d, _, in := idleTest(t, "")
	event(d, "outputs", screenDark)
	d.Key(ctx, "select")
	if got := in.log(); got != "" {
		t.Fatalf("a dark screen passed on %q", got)
	}
	d.Key(ctx, "select")
	if got := in.log(); got != "enter" {
		t.Fatalf("second OK: %q", got)
	}
	d.Screensaver(ctx, true)
	d.Key(ctx, "back")
	d.Screensaver(ctx, true)
	d.PointerEvent(ctx, Pointer{Type: "click"})
	if got := in.log(); got != "enter" {
		t.Fatalf("the screensaver passed on %q", got)
	}
	if d.Snapshot(false).Screensaver {
		t.Fatal("screensaver still on")
	}
	// Media keys, text and a button release are never lost.
	event(d, "outputs", screenDark)
	d.Key(ctx, "playpause")
	event(d, "outputs", screenDark)
	d.Text(ctx, "hi")
	event(d, "outputs", screenDark)
	d.PointerEvent(ctx, Pointer{Type: "up"})
	if got := in.log(); got != "enter playpause type:hi up" {
		t.Fatalf("got %q", got)
	}
	if err := d.Key(ctx, "nonsense"); err == nil {
		t.Fatal("unknown key accepted")
	}
}

// Umbriel reports no focused workspace while the screen is off (review 2, M13).
func TestViewWhileScreenIsOff(t *testing.T) {
	d, _, _ := idleTest(t, "")
	event(d, "workspaces", `[
		{"id":"1","name":"app-tv","active":false,"focused":false,"output":"HDMI-A-1"},
		{"id":"2","name":"app-clock","active":true,"focused":false,"output":"HDMI-A-1"},
		{"id":"3","name":"home","active":true,"focused":false,"output":"DP-9"}]`)
	if v := d.View(); v != "clock" {
		t.Fatalf("view %q", v)
	}
}

// Back and Home leave the overview (review 2, M4).
func TestOverview(t *testing.T) {
	ctx := context.Background()
	d, umb, in := idleTest(t, "")
	event(d, "overview", `{"open":true,"mode":"workspaces"}`)
	d.Key(ctx, "back")
	if in.log() != "escape" {
		t.Fatalf("back in the overview: %q", in.log())
	}
	umb.reset()
	go func() {
		for in.log() != "escape escape" {
			time.Sleep(5 * time.Millisecond)
		}
		if umb.has("switch") {
			t.Error("switched before the overview closed")
		}
		event(d, "overview", `{"open":false,"mode":"spread"}`)
	}()
	d.Key(ctx, "home")
	if umb.has("overview-close") || umb.last() != "switch map[to:home]" {
		t.Fatalf("home in the overview: %v", umb.log())
	}
	// Without a virtual keyboard it falls back to Umbriel's action.
	event(d, "overview", `{"open":true,"mode":"spread"}`)
	d.SetInput(nil)
	umb.reset()
	d.UserHome(ctx)
	if !umb.has("overview-close") || umb.last() != "switch map[to:home]" {
		t.Fatalf("home without a keyboard: %v", umb.log())
	}
}

// Home pressed while an app starts wins over the app (review 2, L2).
func TestHomeCancelsPendingOpen(t *testing.T) {
	d, umb := newTest(t, "")
	show(d, "home")
	done := make(chan error, 1)
	go func() { done <- d.UserOpen(context.Background(), "clock") }()
	time.Sleep(100 * time.Millisecond)
	d.UserHome(context.Background())
	event(d, "windows", `[{"id":"w1","app_id":"oberon.clock","pid":0,"workspace":"9","fullscreen":true}]`)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if umb.has("switch map[to:app-clock]") {
		t.Fatalf("the app took over: %v", umb.log())
	}
}

// Pairing from the screensaver returns to the app it covered (review 2, L3).
func TestPairFromScreensaverReturns(t *testing.T) {
	ctx := context.Background()
	d, umb, _ := idleTest(t, "")
	d.Screensaver(ctx, true)
	umb.reset()
	show(d, "home")
	// The window is still on the workspace shown, so it is moved once more.
	eventually(t, func() bool { return umb.has("window-move-to-workspace-silent") })
	d.StartPairing(ctx, "123456", time.Now().Add(time.Minute))
	if d.Snapshot(false).Screensaver || umb.last() != "switch map[to:home]" {
		t.Fatalf("code hidden: %v", umb.log())
	}
	umb.reset()
	d.StopPairing()
	deadline := time.Now().Add(2 * time.Second)
	for !umb.has("app-tv") {
		if time.Now().After(deadline) {
			t.Fatalf("did not return: %v", umb.log())
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestBackHome(t *testing.T) {
	cfg := `,"title":"x"`
	d, umb := newTest(t, cfg)
	a := d.cfg.Apps["tv"]
	a.BackKey = "@home"
	d.cfg.Apps["tv"] = a
	in := &recInput{}
	d.SetInput(in)
	show(d, "app-tv")
	if err := d.Key(context.Background(), "back"); err != nil {
		t.Fatal(err)
	}
	if in.log() != "" || umb.last() != "switch map[to:home]" {
		t.Fatalf("%q %v", in.log(), umb.log())
	}
}

// The view is right as soon as a switch succeeded, before Umbriel's event.
func TestViewAfterSwitch(t *testing.T) {
	d, _, _ := idleTest(t, "")
	event(d, "workspaces", `[
		{"id":"1","name":"app-tv","active":true,"focused":true,"output":"HDMI-A-1"},
		{"id":"2","name":"home","active":false,"focused":false,"output":"HDMI-A-1"},
		{"id":"3","name":"9","active":true,"focused":false,"output":"DP-9"}]`)
	d.Home(context.Background())
	if v := d.View(); v != "home" {
		t.Fatalf("view %q", v)
	}
	if n := len(d.workspaces); n != 3 || !d.workspaces[2].Active {
		t.Fatalf("%+v", d.workspaces)
	}
}

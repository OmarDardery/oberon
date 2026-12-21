// Package daemon holds Oberon's state and does what the remote and the CLI
// ask: open apps, go home, type keys, move the pointer, power the screen.
package daemon

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/OmarDardery/oberon/internal/apps"
	"github.com/OmarDardery/oberon/internal/config"
	"github.com/OmarDardery/oberon/internal/umbriel"
	"github.com/OmarDardery/oberon/internal/wl"
)

// Compositor is the part of the Umbriel client the daemon needs. Tests use a fake.
type Compositor interface {
	Action(ctx context.Context, name string, fields map[string]any) error
	SwitchWorkspace(ctx context.Context, name string) error
	Subscribe(ctx context.Context, families []string, fn func(umbriel.Event)) error
}

// Input is the virtual keyboard and pointer. Tests use a fake.
type Input interface {
	Tap(mods uint32, key string) error
	Type(text string) error
	Move(dx, dy float64) error
	Click(button uint32) error
	Button(button uint32, pressed bool) error
	Scroll(dx, dy float64) error
	ScrollStop() error
	HasPointer() bool
}

// Daemon is the running state.
type Daemon struct {
	cfg  *config.Config
	log  *slog.Logger
	umb  Compositor
	apps *apps.Manager

	inMu  sync.Mutex
	input Input // nil until connected

	mu          sync.Mutex
	windows     []umbriel.Window
	workspaces  []umbriel.Workspace
	outputs     []umbriel.Output
	theme       *umbriel.Theme
	placed      map[string]int // window ID -> placement tries
	holds       map[string]time.Time
	screensaver bool
	savedView   string
	dimmed      bool
	pairing     pairing
	homeURL     string
	homeToken   string
	remoteURLs  []string

	subMu sync.Mutex
	subs  map[chan struct{}]struct{}
}

type pairing struct {
	code    string
	expires time.Time
}

// New creates a daemon. Call Run to start it.
func New(cfg *config.Config, log *slog.Logger, umb Compositor) *Daemon {
	d := &Daemon{
		cfg:    cfg,
		log:    log,
		umb:    umb,
		placed: map[string]int{},
		holds:  map[string]time.Time{},
		subs:   map[chan struct{}]struct{}{},
	}
	d.apps = apps.New(cfg, log, d.changed)
	tok := make([]byte, 24)
	_, _ = rand.Read(tok)
	d.homeToken = hex.EncodeToString(tok)
	return d
}

// Config returns the config.
func (d *Daemon) Config() *config.Config { return d.cfg }

// HomeToken is the token the home screen page uses. It is handed to the
// browser in the URL fragment and never served over HTTP.
func (d *Daemon) HomeToken() string { return d.homeToken }

// SetRemoteURLs sets the addresses the home screen shows for the phone remote.
func (d *Daemon) SetRemoteURLs(urls []string) {
	d.mu.Lock()
	d.remoteURLs = urls
	d.mu.Unlock()
	d.changed()
}

// SetInput sets the virtual input devices.
func (d *Daemon) SetInput(in Input) {
	d.inMu.Lock()
	d.input = in
	d.inMu.Unlock()
	d.changed()
}

func (d *Daemon) in() (Input, error) {
	d.inMu.Lock()
	defer d.inMu.Unlock()
	if d.input == nil {
		return nil, errors.New("virtual keyboard is not connected")
	}
	return d.input, nil
}

// Run follows Umbriel's state, starts the home screen and the boot apps, and
// blocks until ctx ends. homeURL is the address the home screen loads.
func (d *Daemon) Run(ctx context.Context, homeURL string) error {
	d.mu.Lock()
	d.homeURL = homeURL
	d.mu.Unlock()

	go d.follow(ctx)
	go d.superviseHome(ctx)
	go d.showHomeAtStart(ctx)
	for _, a := range d.cfg.Sorted() {
		if a.Starts() {
			if err := d.apps.StartApp(a.ID); err != nil {
				d.log.Error("start app", "app", a.ID, "err", err)
			}
		}
	}
	go d.expireLoop(ctx)
	<-ctx.Done()
	d.apps.StopAll()
	return nil
}

// follow keeps a subscription to Umbriel open, reconnecting if it drops.
func (d *Daemon) follow(ctx context.Context) {
	families := []string{"windows", "workspaces", "outputs", "theme"}
	for ctx.Err() == nil {
		err := d.umb.Subscribe(ctx, families, d.onEvent)
		if ctx.Err() != nil {
			return
		}
		d.log.Warn("umbriel subscription ended, retrying", "err", err)
		select {
		case <-ctx.Done():
		case <-time.After(2 * time.Second):
		}
	}
}

func (d *Daemon) onEvent(ev umbriel.Event) {
	d.mu.Lock()
	switch ev.Family {
	case "windows":
		var w []umbriel.Window
		if json.Unmarshal(ev.Data, &w) == nil {
			d.windows = w
		}
	case "workspaces":
		var w []umbriel.Workspace
		if json.Unmarshal(ev.Data, &w) == nil {
			d.workspaces = w
		}
	case "outputs":
		var o []umbriel.Output
		if json.Unmarshal(ev.Data, &o) == nil {
			d.outputs = o
		}
	case "theme":
		var t umbriel.Theme
		if json.Unmarshal(ev.Data, &t) == nil {
			d.theme = &t
		}
	}
	var toPlace []umbriel.Window
	if ev.Family == "windows" || ev.Family == "workspaces" {
		toPlace = d.misplacedLocked()
	}
	d.mu.Unlock()
	for _, w := range toPlace {
		go d.place(w)
	}
	d.changed()
}

// misplacedLocked finds Oberon windows that are not on their workspace. This
// happens when an app's window does not use the app_id the window rule
// expects, so the rule never matched.
func (d *Daemon) misplacedLocked() []umbriel.Window {
	names := map[string]string{} // workspace ID -> name
	for _, ws := range d.workspaces {
		names[ws.ID] = ws.Name
	}
	var out []umbriel.Window
	for _, w := range d.windows {
		if w.Scratchpad != "" || w.Workspace == "" {
			continue
		}
		owner := d.apps.Owner(w.AppID, w.PID)
		if owner == "" {
			continue
		}
		want := config.HomeWorkspace
		if owner != "home" {
			a, _ := d.cfg.App(owner)
			want = a.Workspace()
		}
		if names[w.Workspace] == want {
			continue
		}
		if d.placed[w.ID] >= 3 {
			continue
		}
		d.placed[w.ID]++
		out = append(out, w)
	}
	return out
}

// place moves one window to its app's workspace. Umbriel's move actions act
// on the focused window, so focus it first.
func (d *Daemon) place(w umbriel.Window) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	owner := d.apps.Owner(w.AppID, w.PID)
	want := config.HomeWorkspace
	if owner != "home" {
		a, _ := d.cfg.App(owner)
		want = a.Workspace()
	}
	d.log.Info("moving window to its workspace", "window", w.ID, "app_id", w.AppID, "workspace", want)
	if err := d.umb.Action(ctx, "window-focus", map[string]any{"window": w.ID}); err != nil {
		d.log.Warn("focus window", "err", err)
		return
	}
	if err := d.umb.Action(ctx, "window-move-to-workspace-silent", map[string]any{"workspace": want, "create": true}); err != nil {
		d.log.Warn("move window", "err", err)
	}
}

// showHomeAtStart switches to the home screen once its window exists, so the
// TV starts on it.
func (d *Daemon) showHomeAtStart(ctx context.Context) {
	deadline := time.Now().Add(60 * time.Second)
	for time.Now().Before(deadline) {
		if _, ok := d.windowFor("home"); ok {
			if err := d.Home(ctx); err != nil {
				d.log.Warn("show home screen", "err", err)
			}
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(250 * time.Millisecond):
		}
	}
	d.log.Warn("the home screen window did not appear within 60 s")
}

// superviseHome keeps the home screen browser running.
func (d *Daemon) superviseHome(ctx context.Context) {
	backoff := time.Second
	for ctx.Err() == nil {
		d.mu.Lock()
		url := d.homeURL
		d.mu.Unlock()
		args := apps.BrowserCommand(d.cfg, config.HomeAppID, url+"#token="+d.homeToken,
			d.cfg.StateDir+"/profiles/home")
		started := time.Now()
		if err := d.startHome(args); err != nil {
			d.log.Error("start home screen", "err", err)
		} else if ch := d.apps.Exited("home"); ch != nil {
			select {
			case <-ctx.Done():
				return
			case <-ch:
			}
		}
		if time.Since(started) > time.Minute {
			backoff = time.Second
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(backoff):
		}
		backoff = min(backoff*2, time.Minute)
	}
}

func (d *Daemon) startHome(args []string) error {
	if err := mkdirAll(d.cfg.StateDir + "/profiles/home"); err != nil {
		return err
	}
	return d.apps.Start("home", args, nil)
}

// View is "home", an app ID, or "" when the TV output shows something else.
func (d *Daemon) View() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.viewLocked()
}

func (d *Daemon) viewLocked() string {
	for _, ws := range d.workspaces {
		if !ws.Active {
			continue
		}
		if d.cfg.Output != "" && ws.Output != d.cfg.Output {
			continue
		}
		if d.cfg.Output == "" && !ws.Focused {
			continue
		}
		if ws.Name == config.HomeWorkspace {
			return "home"
		}
		if id, ok := strings.CutPrefix(ws.Name, "app-"); ok {
			if _, known := d.cfg.App(id); known {
				return id
			}
		}
		return ""
	}
	return ""
}

func (d *Daemon) windowFor(id string) (umbriel.Window, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, w := range d.windows {
		if d.apps.Owner(w.AppID, w.PID) == id && w.Scratchpad == "" {
			return w, true
		}
	}
	return umbriel.Window{}, false
}

// Open shows an app fullscreen, starting it if needed.
func (d *Daemon) Open(ctx context.Context, id string) error {
	a, ok := d.cfg.App(id)
	if !ok {
		return fmt.Errorf("no app %q", id)
	}
	if err := d.apps.StartApp(id); err != nil {
		return err
	}
	// Wait up to 15 s for its window.
	deadline := time.Now().Add(15 * time.Second)
	var w umbriel.Window
	for {
		var found bool
		w, found = d.windowFor(id)
		if found {
			break
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%s started but no window appeared within 15 s", a.Name)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(150 * time.Millisecond):
		}
	}
	d.endScreensaverFor(id)
	if err := d.umb.SwitchWorkspace(ctx, a.Workspace()); err != nil {
		return err
	}
	if !w.Fullscreen {
		// window-toggle-fullscreen acts on the focused window; focus it first.
		if err := d.umb.Action(ctx, "window-focus", map[string]any{"window": w.ID}); err == nil {
			_ = d.umb.Action(ctx, "window-toggle-fullscreen", nil)
		}
	}
	return nil
}

// Home shows the home screen.
func (d *Daemon) Home(ctx context.Context) error {
	return d.umb.SwitchWorkspace(ctx, config.HomeWorkspace)
}

// Restart restarts an app.
func (d *Daemon) Restart(ctx context.Context, id string) error {
	if _, ok := d.cfg.App(id); !ok {
		return fmt.Errorf("no app %q", id)
	}
	showing := d.View() == id
	_ = d.apps.Stop(id)
	if showing {
		return d.Open(ctx, id)
	}
	return d.apps.StartApp(id)
}

// Stop stops an app and goes home if it was showing.
func (d *Daemon) Stop(ctx context.Context, id string) error {
	if _, ok := d.cfg.App(id); !ok {
		return fmt.Errorf("no app %q", id)
	}
	showing := d.View() == id
	if err := d.apps.Stop(id); err != nil {
		return err
	}
	if showing {
		return d.Home(ctx)
	}
	return nil
}

// Overview toggles Umbriel's workspace overview.
func (d *Daemon) Overview(ctx context.Context) error {
	return d.umb.Action(ctx, "overview-toggle", nil)
}

// RemoteKeys are the keys the remote's buttons send.
var RemoteKeys = []string{"up", "down", "left", "right", "select", "back", "home", "playpause",
	"backspace", "enter", "tab", "escape", "space", "volup", "voldown", "mute", "next", "previous", "menu"}

// Key handles one remote key.
func (d *Daemon) Key(ctx context.Context, key string) error {
	d.activity(ctx)
	switch key {
	case "home":
		return d.Home(ctx)
	case "volup":
		return d.run(d.cfg.Volume.Up)
	case "voldown":
		return d.run(d.cfg.Volume.Down)
	case "mute":
		return d.run(d.cfg.Volume.Mute)
	}
	in, err := d.in()
	if err != nil {
		return err
	}
	switch key {
	case "select":
		return in.Tap(0, "enter")
	case "back":
		combo := config.Combo{Key: "escape"}
		if a, ok := d.cfg.App(d.View()); ok {
			combo, _ = config.ParseCombo(a.Back())
		}
		return in.Tap(modMask(combo.Mods), combo.Key)
	}
	if _, ok := wl.NamedKeys[key]; !ok {
		return fmt.Errorf("unknown key %q", key)
	}
	return in.Tap(0, key)
}

// Combo presses a key combo such as "ctrl+v".
func (d *Daemon) Combo(ctx context.Context, combo string) error {
	c, err := config.ParseCombo(combo)
	if err != nil {
		return err
	}
	d.activity(ctx)
	in, err := d.in()
	if err != nil {
		return err
	}
	return in.Tap(modMask(c.Mods), c.Key)
}

func modMask(mods []string) uint32 {
	var m uint32
	for _, s := range mods {
		switch s {
		case "ctrl":
			m |= wl.ModCtrl
		case "alt":
			m |= wl.ModAlt
		case "shift":
			m |= wl.ModShift
		case "super":
			m |= wl.ModSuper
		}
	}
	return m
}

// Text types text into the focused window.
func (d *Daemon) Text(ctx context.Context, text string) error {
	if len(text) > 4096 {
		return errors.New("text is longer than 4096 bytes")
	}
	d.activity(ctx)
	in, err := d.in()
	if err != nil {
		return err
	}
	return in.Type(text)
}

// Pointer is one touchpad event from the remote.
type Pointer struct {
	Type   string  `json:"t"` // move, click, rclick, mclick, down, up, scroll, scrollend
	DX     float64 `json:"dx"`
	DY     float64 `json:"dy"`
	Button string  `json:"b"`
}

// PointerEvent applies one touchpad event.
func (d *Daemon) PointerEvent(ctx context.Context, p Pointer) error {
	in, err := d.in()
	if err != nil {
		return err
	}
	if !in.HasPointer() {
		return errors.New("Umbriel offers no virtual pointer")
	}
	if p.Type != "move" {
		d.activity(ctx)
	}
	clamp := func(v float64) float64 { return max(-2000, min(2000, v)) }
	switch p.Type {
	case "move":
		d.activity(ctx)
		return in.Move(clamp(p.DX), clamp(p.DY))
	case "click":
		return in.Click(wl.BtnLeft)
	case "rclick":
		return in.Click(wl.BtnRight)
	case "mclick":
		return in.Click(wl.BtnMiddle)
	case "down":
		return in.Button(wl.BtnLeft, true)
	case "up":
		return in.Button(wl.BtnLeft, false)
	case "scroll":
		return in.Scroll(clamp(p.DX), clamp(p.DY))
	case "scrollend":
		return in.ScrollStop()
	}
	return fmt.Errorf("unknown pointer event %q", p.Type)
}

// activity wakes the screen and ends the screensaver on remote input.
func (d *Daemon) activity(ctx context.Context) {
	d.mu.Lock()
	off := false
	for _, o := range d.outputs {
		if o.Enabled && !o.Powered && (d.cfg.Output == "" || o.Name == d.cfg.Output) {
			off = true
		}
	}
	dimmed := d.dimmed
	saver := d.screensaver
	d.mu.Unlock()
	if off || dimmed {
		_ = d.ScreenWake(ctx)
	}
	if saver {
		_ = d.Screensaver(ctx, false)
	}
}

// ScreenWake turns the screen on and undims it.
func (d *Daemon) ScreenWake(ctx context.Context) error {
	d.mu.Lock()
	wasDim := d.dimmed
	d.dimmed = false
	d.mu.Unlock()
	if wasDim && len(d.cfg.Screen.UndimCommand) > 0 {
		_ = d.run(d.cfg.Screen.UndimCommand)
	}
	return d.umb.Action(ctx, "dpms-on", d.outputField())
}

// ScreenOff turns the screen off, or dims it while a hold is active.
func (d *Daemon) ScreenOff(ctx context.Context) error {
	if len(d.Holds()) > 0 {
		d.mu.Lock()
		d.dimmed = true
		d.mu.Unlock()
		d.changed()
		if len(d.cfg.Screen.DimCommand) == 0 {
			return nil
		}
		return d.run(d.cfg.Screen.DimCommand)
	}
	return d.umb.Action(ctx, "dpms-off", d.outputField())
}

func (d *Daemon) outputField() map[string]any {
	if d.cfg.Output == "" {
		return nil
	}
	return map[string]any{"output": d.cfg.Output}
}

// Hold keeps the screen on for ttl. A zero ttl releases the hold.
func (d *Daemon) Hold(reason string, ttl time.Duration) {
	d.mu.Lock()
	if ttl <= 0 {
		delete(d.holds, reason)
	} else {
		d.holds[reason] = time.Now().Add(ttl)
	}
	d.mu.Unlock()
	d.changed()
}

// Holds lists active holds.
func (d *Daemon) Holds() map[string]time.Time {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := map[string]time.Time{}
	now := time.Now()
	for r, t := range d.holds {
		if t.After(now) {
			out[r] = t
		}
	}
	return out
}

// Screensaver turns the screensaver on or off.
func (d *Daemon) Screensaver(ctx context.Context, on bool) error {
	d.mu.Lock()
	view := d.viewLocked()
	if on {
		if d.screensaver {
			d.mu.Unlock()
			return nil
		}
		if a, ok := d.cfg.App(view); ok && a.KeepOnIdle {
			d.mu.Unlock()
			return nil
		}
		d.screensaver = true
		d.savedView = view
		d.mu.Unlock()
		d.changed()
		if d.cfg.Screensaver.App != "" {
			return d.Open(ctx, d.cfg.Screensaver.App)
		}
		return d.Home(ctx)
	}
	if !d.screensaver {
		d.mu.Unlock()
		return nil
	}
	d.screensaver = false
	saved := d.savedView
	d.mu.Unlock()
	d.changed()
	if saved != "" && saved != "home" {
		return d.Open(ctx, saved)
	}
	return d.Home(ctx)
}

func (d *Daemon) endScreensaverFor(id string) {
	d.mu.Lock()
	if d.screensaver && id != d.cfg.Screensaver.App {
		d.screensaver = false
		d.mu.Unlock()
		d.changed()
		return
	}
	d.mu.Unlock()
}

// StartPairing shows a 6-digit code on the home screen for 2 minutes.
func (d *Daemon) StartPairing(ctx context.Context, code string) {
	d.mu.Lock()
	d.pairing = pairing{code: code, expires: time.Now().Add(2 * time.Minute)}
	d.mu.Unlock()
	d.activity(ctx)
	_ = d.Home(ctx)
	d.changed()
}

// StopPairing hides the code.
func (d *Daemon) StopPairing() {
	d.mu.Lock()
	d.pairing = pairing{}
	d.mu.Unlock()
	d.changed()
}

func (d *Daemon) run(argv []string) error {
	if len(argv) == 0 {
		return nil
	}
	cmd := exec.Command(argv[0], argv[1:]...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s: %w: %s", argv[0], err, strings.TrimSpace(string(out)))
	}
	return nil
}

func (d *Daemon) expireLoop(ctx context.Context) {
	t := time.NewTicker(5 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		d.mu.Lock()
		changed := false
		now := time.Now()
		for r, exp := range d.holds {
			if !exp.After(now) {
				delete(d.holds, r)
				changed = true
			}
		}
		if d.pairing.code != "" && !d.pairing.expires.After(now) {
			d.pairing = pairing{}
			changed = true
		}
		d.mu.Unlock()
		if changed {
			d.changed()
		}
	}
}

// Subscribe returns a channel that gets a value whenever the state changes.
func (d *Daemon) Subscribe() (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	d.subMu.Lock()
	d.subs[ch] = struct{}{}
	d.subMu.Unlock()
	return ch, func() {
		d.subMu.Lock()
		delete(d.subs, ch)
		d.subMu.Unlock()
	}
}

func (d *Daemon) changed() {
	d.subMu.Lock()
	defer d.subMu.Unlock()
	for ch := range d.subs {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
}

// AppState is one app in the state.
type AppState struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Icon     string `json:"icon"`
	Color    string `json:"color,omitempty"`
	Web      bool   `json:"web"`
	Hidden   bool   `json:"hidden,omitempty"`
	Shortcut bool   `json:"shortcut,omitempty"`
	URL      string `json:"url,omitempty"`
	Running  bool   `json:"running"`
	Showing  bool   `json:"showing"`
}

// State is what /api/state returns.
type State struct {
	Title       string            `json:"title"`
	View        string            `json:"view"`
	Apps        []AppState        `json:"apps"`
	ScreenOn    bool              `json:"screenOn"`
	Dimmed      bool              `json:"dimmed"`
	Holds       map[string]string `json:"holds"`
	Screensaver bool              `json:"screensaver"`
	Pairing     *PairingState     `json:"pairing"`
	Keyboard    bool              `json:"keyboard"`
	Pointer     bool              `json:"pointer"`
	Theme       *umbriel.Theme    `json:"theme"`
	Connected   bool              `json:"connected"`
	RemoteURLs  []string          `json:"remoteURLs,omitempty"`
}

// PairingState is shown on the home screen. Code is only sent to the home
// screen and local clients, never to the phone.
type PairingState struct {
	Code    string    `json:"code,omitempty"`
	Expires time.Time `json:"expires"`
}

// Snapshot returns the state. withCode includes the pairing code.
func (d *Daemon) Snapshot(withCode bool) State {
	in, _ := d.in()
	d.mu.Lock()
	defer d.mu.Unlock()
	view := d.viewLocked()
	s := State{
		Title:       d.cfg.Title,
		View:        view,
		ScreenOn:    true,
		Dimmed:      d.dimmed,
		Holds:       map[string]string{},
		Screensaver: d.screensaver,
		Keyboard:    in != nil,
		Pointer:     in != nil && in.HasPointer(),
		Theme:       d.theme,
		Connected:   d.workspaces != nil,
	}
	for _, o := range d.outputs {
		if o.Enabled && (d.cfg.Output == "" || o.Name == d.cfg.Output) && !o.Powered {
			s.ScreenOn = false
		}
	}
	now := time.Now()
	for r, t := range d.holds {
		if t.After(now) {
			s.Holds[r] = t.UTC().Format(time.RFC3339)
		}
	}
	if d.pairing.code != "" && d.pairing.expires.After(now) {
		p := &PairingState{Expires: d.pairing.expires}
		if withCode {
			p.Code = d.pairing.code
		}
		s.Pairing = p
	}
	if withCode {
		s.RemoteURLs = d.remoteURLs
	}
	for _, a := range d.cfg.Sorted() {
		s.Apps = append(s.Apps, AppState{
			ID: a.ID, Name: a.Name, Icon: a.Icon, Color: a.Color, Web: a.IsWeb(),
			Hidden: a.Hidden, Shortcut: a.Shortcut, URL: shortcutURL(a), Running: d.apps.Running(a.ID), Showing: view == a.ID,
		})
	}
	return s
}

func mkdirAll(p string) error { return os.MkdirAll(p, 0o700) }

// InjectEvent feeds an Umbriel event to the daemon, for tests.
func InjectEvent(d *Daemon, ev umbriel.Event) { d.onEvent(ev) }

// shortcutURL shows a shortcut's address so the remote can show it; other
// apps' addresses stay out of the state.
func shortcutURL(a config.App) string {
	if a.Shortcut {
		return a.URL
	}
	return ""
}

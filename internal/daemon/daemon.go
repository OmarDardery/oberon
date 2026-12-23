// Package daemon holds Oberon's state and does what the remote and the CLI
// ask: open apps, go home, type keys, move the pointer, power the screen.
package daemon

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/OmarDardery/oberon/internal/apps"
	"github.com/OmarDardery/oberon/internal/config"
	"github.com/OmarDardery/oberon/internal/env"
	"github.com/OmarDardery/oberon/internal/scripts"
	"github.com/OmarDardery/oberon/internal/style"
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
	look *style.Manager
	// store is nil when installing apps is turned off.
	store   *storeSide
	vars    *env.Added
	scripts *scripts.Manager
	screens screens
	// settled is false until what the config has taken over is forgotten here.
	settled atomic.Bool
	// listMu keeps one change of the websites at a time, list and file.
	listMu sync.Mutex
	// ReadConfig reads the config again, with the installed apps.
	ReadConfig func() (*config.Config, error)

	inMu  sync.Mutex
	input Input // nil until connected

	mu          sync.Mutex
	windows     []umbriel.Window
	workspaces  []umbriel.Workspace
	outputs     []umbriel.Output
	placed      map[string]int // window ID -> placement tries
	holds       map[string]time.Time
	screensaver bool
	savedView   string
	dimmed      bool
	pairing     pairing
	homeURL     string
	remoteURLs  []string
	owners      map[ownerKey]string // window -> owning app, "" for none
	overview    bool                // Umbriel's overview is open
	lastOutput  string              // the output that last had focus
	homeFocused string              // home window that was given the focus
	idle        idleState
	// nav counts requests to show something. An Open that is still waiting
	// for its window gives up when a newer request came in.
	nav   uint64
	homes int                  // how often Home was pressed
	blank map[string]blankPage // web apps whose page hasn't loaded, by app ID

	// The home screen page gets a one-time boot token on its command line
	// (readable in /proc by local users) and swaps it for a session token
	// that never appears there.
	tokMu     sync.Mutex
	homeBoot  string
	homeToken string
	homeReady chan struct{} // closed when the page used the current boot token

	subMu sync.Mutex
	subs  map[chan struct{}]struct{}
}

type pairing struct {
	code    string
	expires time.Time
	// returnTo is the view to go back to when the code goes away, if
	// showing the code switched the TV to the home screen.
	returnTo string
}

type ownerKey struct {
	id, appID string
	pid       int
}

// Errors the HTTP side maps to status codes.
var (
	// ErrNotFound: no such app.
	ErrNotFound = errors.New("not found")
	// ErrInvalid: a bad key, combo or value.
	ErrInvalid = errors.New("invalid request")
	// ErrNotAllowed: not allowed from a paired phone.
	ErrNotAllowed = errors.New("not allowed")
)

// kindError carries a message and a kind for errors.Is.
type kindError struct {
	kind error
	msg  string
}

func (e *kindError) Error() string        { return e.msg }
func (e *kindError) Is(target error) bool { return target == e.kind }

func errorf(kind error, format string, args ...any) error {
	return &kindError{kind: kind, msg: fmt.Sprintf(format, args...)}
}

func noApp(id string) error { return errorf(ErrNotFound, "no app %q", id) }

// New creates a daemon. Call Run to start it.
func New(cfg *config.Config, log *slog.Logger, umb Compositor) *Daemon {
	d := &Daemon{
		cfg:    cfg,
		log:    log,
		umb:    umb,
		placed: map[string]int{},
		owners: map[ownerKey]string{},
		holds:  map[string]time.Time{},
		blank:  map[string]blankPage{},
		subs:   map[chan struct{}]struct{}{},
	}
	d.apps = apps.New(cfg, log, d.changed)
	d.vars = &env.Added{Path: filepath.Join(cfg.StateDir, "env.json")}
	d.apps.Env = d.envOf
	d.scripts = &scripts.Manager{
		Dir: cfg.StateDir, Log: log, Changed: d.changed,
		Env: func() map[string]string { return d.envOf(config.App{}) },
	}
	if err := d.scripts.Use(cfg.Scripts); err != nil {
		log.Error("read the scripts", "err", err)
	}
	d.initScreens()
	d.store = newStoreSide(cfg)
	for _, w := range cfg.Warnings {
		log.Warn(w)
	}
	var err error
	if d.look, err = style.NewManager(cfg.StyleConfig(), cfg.StateDir); err != nil {
		log.Warn("some style settings were left out", "err", err)
	}
	if d.store == nil {
		d.settle()
	}
	return d
}

func randomToken() string {
	tok := make([]byte, 24)
	_, _ = rand.Read(tok)
	return hex.EncodeToString(tok)
}

// Config returns the config.
func (d *Daemon) Config() *config.Config { return d.cfg }

// HomeToken is the home screen page's session token, or "" before the page
// has swapped its boot token for one.
func (d *Daemon) HomeToken() string {
	d.tokMu.Lock()
	defer d.tokMu.Unlock()
	return d.homeToken
}

// NewHomeBoot makes a one-time boot token for a new home screen browser. It
// goes in the page's URL fragment, so it is on the browser's command line. The
// channel closes once the page has loaded and swapped the token.
func (d *Daemon) NewHomeBoot() (string, <-chan struct{}) {
	d.tokMu.Lock()
	defer d.tokMu.Unlock()
	d.homeBoot = randomToken()
	d.homeToken = "" // the page that had it is gone
	d.homeReady = make(chan struct{})
	return d.homeBoot, d.homeReady
}

// ExchangeHomeBoot swaps a boot token for a new session token. The boot
// token works once; the previous session token stops working.
func (d *Daemon) ExchangeHomeBoot(boot string) (string, bool) {
	d.tokMu.Lock()
	defer d.tokMu.Unlock()
	if boot == "" || d.homeBoot == "" || subtle.ConstantTimeCompare([]byte(boot), []byte(d.homeBoot)) != 1 {
		return "", false
	}
	d.homeBoot = ""
	close(d.homeReady)
	d.homeToken = randomToken()
	defer d.changed()
	return d.homeToken, true
}

// SetRemoteURLs sets the addresses the home screen shows for the phone remote.
func (d *Daemon) SetRemoteURLs(urls []string) {
	d.mu.Lock()
	same := slices.Equal(d.remoteURLs, urls)
	d.remoteURLs = urls
	d.mu.Unlock()
	if !same {
		d.changed()
	}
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
// blocks until ctx ends or Umbriel is gone. homeURL is the address the home
// screen loads. An error means the compositor went away: every window died
// with it, so the caller should exit and be started again in the new session.
func (d *Daemon) Run(ctx context.Context, homeURL string) error {
	d.mu.Lock()
	d.homeURL = homeURL
	d.mu.Unlock()

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	lost := make(chan error, 1)
	go func() { lost <- d.follow(ctx) }()
	go d.superviseHome(ctx)
	go d.showHomeAtStart(ctx)
	go d.startBootApps(ctx)
	go d.tickLoop(ctx)
	arranged := make(chan struct{})
	go func() { defer close(arranged); d.arrangeLoop(ctx) }()
	go d.FollowStore(ctx)
	var err error
	select {
	case <-ctx.Done():
	case err = <-lost:
		cancel()
	}
	cancel()
	<-arranged
	d.scripts.StopAll()
	d.apps.StopAll()
	return err
}

// umbrielGrace is how long Umbriel may be unreachable before the daemon
// takes it for gone.
var umbrielGrace = 10 * time.Second

// follow keeps a subscription to Umbriel open, reconnecting if it drops. It
// returns an error when Umbriel is gone or was replaced by a new process, and
// nil when ctx ends.
func (d *Daemon) follow(ctx context.Context) error {
	families := []string{"windows", "workspaces", "outputs", "overview"}
	lastOK := time.Now()
	for {
		got := false
		err := d.umb.Subscribe(ctx, families, func(ev umbriel.Event) {
			got = true
			d.onEvent(ev)
		})
		if ctx.Err() != nil {
			return nil
		}
		if errors.Is(err, umbriel.ErrReplaced) {
			return err
		}
		if got {
			lastOK = time.Now()
		}
		if time.Since(lastOK) > umbrielGrace {
			return fmt.Errorf("umbriel is gone: %w", err)
		}
		d.log.Warn("umbriel subscription ended, retrying", "err", err)
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(umbrielGrace / 10):
		}
	}
}

// homePatience is how long the home page may take to load before its browser
// is restarted. It is long, because a first start on a slow machine takes a
// while and a restart begins from nothing, and it doubles every time.
const homePatience = time.Minute

// startBootApps starts the boot apps one after the other once the home page
// has loaded. Browsers that all start at once compete for the machine, and
// may then stay blank, see blankPage. An app opened before its turn starts at once.
func (d *Daemon) startBootApps(ctx context.Context) {
	d.waitFor(ctx, 3*homePatience, func() bool { return d.HomeToken() != "" })
	for _, a := range d.cfg.Sorted() {
		if ctx.Err() != nil {
			return
		}
		if !a.Starts() || d.apps.Running(a.ID) {
			continue
		}
		if err := d.apps.StartApp(a.ID); err != nil {
			d.log.Error("start app", "app", a.ID, "err", err)
			continue
		}
		if !d.waitFor(ctx, 15*time.Second, func() bool {
			w, ok := d.windowFor(a.ID)
			return ok && !blankTitle(w.Title)
		}) && ctx.Err() == nil {
			d.log.Warn("app is slow to load", "app", a.ID)
		}
	}
}

// waitFor polls cond until it holds. It returns false after limit or when
// ctx ends.
func (d *Daemon) waitFor(ctx context.Context, limit time.Duration, cond func() bool) bool {
	deadline := time.Now().Add(limit)
	for !cond() {
		if time.Now().After(deadline) {
			return false
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(100 * time.Millisecond):
		}
	}
	return true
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
			for _, ws := range w {
				if ws.Active && ws.Focused {
					d.lastOutput = ws.Output
				}
			}
			d.followScreensLocked()
		}
	case "outputs":
		var o []umbriel.Output
		if json.Unmarshal(ev.Data, &o) == nil {
			if !slices.EqualFunc(d.outputs, o, func(a, b umbriel.Output) bool { return a.Name == b.Name && a.Enabled == b.Enabled }) {
				d.kickScreens()
			}
			d.outputs = o
			if d.litLocked() {
				d.screens.dark = !d.screenOnLocked()
			}
		}
	case "overview":
		var o struct {
			Open bool `json:"open"`
		}
		if json.Unmarshal(ev.Data, &o) == nil {
			d.overview = o.Open
		}
	}
	if ev.Family == "windows" {
		d.pruneOwnersLocked()
	}
	var toPlace []umbriel.Window
	if ev.Family == "windows" || ev.Family == "workspaces" {
		toPlace = d.misplacedLocked()
	}
	focus := d.homeToFocusLocked()
	d.mu.Unlock()
	for _, w := range toPlace {
		go d.place(w)
	}
	if focus != "" {
		go d.focusHome(focus)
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
		owner := d.ownerLocked(w)
		if owner == "" {
			continue
		}
		if names[w.Workspace] == d.workspaceOf(owner) || d.placed[w.ID] >= 3 {
			continue
		}
		d.placed[w.ID]++
		out = append(out, w)
	}
	return out
}

// workspaceOf is the workspace for the windows of an app, or of "home".
func (d *Daemon) workspaceOf(owner string) string {
	if owner == "home" {
		return config.HomeWorkspace
	}
	a, _ := d.cfg.App(owner)
	return a.Workspace()
}

// ownerLocked returns the app that owns a window, cached per window: finding
// it can walk /proc, and windows events come many times a second.
func (d *Daemon) ownerLocked(w umbriel.Window) string {
	k := ownerKey{w.ID, w.AppID, w.PID}
	if o, ok := d.owners[k]; ok {
		return o
	}
	o := d.apps.Owner(w.AppID, w.PID)
	// A window whose owner isn't known yet may belong to an app that is
	// still starting, so only remember hits.
	if o != "" {
		d.owners[k] = o
	}
	return o
}

// pruneOwnersLocked forgets windows that are gone.
func (d *Daemon) pruneOwnersLocked() {
	live := make(map[string]bool, len(d.windows))
	for _, w := range d.windows {
		live[w.ID] = true
	}
	for k := range d.owners {
		if !live[k.id] {
			delete(d.owners, k)
		}
	}
	for id := range d.placed {
		if !live[id] {
			delete(d.placed, id)
		}
	}
}

// place moves one window to its app's workspace. Umbriel's move actions act
// on the focused window, so focus it first.
func (d *Daemon) place(w umbriel.Window) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	d.mu.Lock()
	owner := d.ownerLocked(w)
	d.mu.Unlock()
	want := d.workspaceOf(owner)
	d.log.Info("moving window to its workspace", "window", w.ID, "app_id", w.AppID, "workspace", want)
	if err := d.umb.Action(ctx, "window-focus", map[string]any{"window": w.ID}); err != nil {
		d.log.Warn("focus window", "err", err)
		return
	}
	if err := d.umb.Action(ctx, "window-move-to-workspace-silent", map[string]any{"workspace": want, "create": true}); err != nil {
		d.log.Warn("move window", "err", err)
	}
}

// homeToFocusLocked returns the home screen's window if it opened while the
// home workspace was already showing. The window rule opens it without focus,
// so keys would go nowhere.
func (d *Daemon) homeToFocusLocked() string {
	if d.viewLocked() != "home" {
		return ""
	}
	for _, w := range d.windows {
		if w.Scratchpad == "" && d.ownerLocked(w) == "home" {
			if w.ID == d.homeFocused {
				return ""
			}
			d.homeFocused = w.ID
			return w.ID
		}
	}
	return ""
}

func (d *Daemon) focusHome(window string) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := d.umb.Action(ctx, "window-focus", map[string]any{"window": window}); err != nil {
		d.log.Warn("focus the home screen", "err", err)
	}
}

// showHomeAtStart switches to the home workspace, so the TV starts there
// however long the home screen's browser takes.
func (d *Daemon) showHomeAtStart(ctx context.Context) {
	for ctx.Err() == nil {
		err := d.Home(ctx)
		if err == nil {
			return
		}
		d.log.Warn("show home screen, retrying", "err", err)
		select {
		case <-ctx.Done():
		case <-time.After(time.Second):
		}
	}
}

// superviseHome keeps the home screen browser running, and restarts it when
// its page doesn't load.
func (d *Daemon) superviseHome(ctx context.Context) {
	backoff := time.Second
	patience := homePatience
	for ctx.Err() == nil {
		d.mu.Lock()
		url := d.homeURL
		d.mu.Unlock()
		boot, ready := d.NewHomeBoot()
		args := apps.BrowserCommand(d.cfg, config.HomeAppID, url+"#boot="+boot, d.cfg.StateDir+"/profiles/home")
		started := time.Now()
		if err := d.startHome(args); err != nil {
			d.log.Error("start home screen", "err", err)
		} else if exited := d.apps.Exited("home"); exited != nil {
			slow := time.NewTimer(patience)
			select {
			case <-ready:
				select {
				case <-ctx.Done():
				case <-exited:
				}
			case <-ctx.Done():
			case <-exited:
			case <-slow.C:
				d.log.Warn("the home page did not load; restarting its browser", "after", patience)
				patience *= 2
				_ = d.apps.Stop("home")
			}
			slow.Stop()
			if ctx.Err() != nil {
				return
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
	if err := os.MkdirAll(d.cfg.StateDir+"/profiles/home", 0o700); err != nil {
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
	ws, ok := d.workspaceLocked()
	if !ok {
		return ""
	}
	return d.viewOf(ws.Name)
}

// viewOf is what a workspace shows: "home", an app ID or "".
func (d *Daemon) viewOf(workspace string) string {
	if workspace == config.HomeWorkspace {
		return "home"
	}
	for _, a := range d.cfg.Sorted() {
		if a.Workspace() == workspace {
			return a.ID
		}
	}
	return ""
}

// workspaceLocked is the workspace on the TV's screen.
func (d *Daemon) workspaceLocked() (umbriel.Workspace, bool) {
	want := d.cfg.Output
	if want == "" {
		want = d.screens.target
	}
	if want == "" {
		for _, ws := range d.workspaces {
			if ws.Active && ws.Focused {
				return ws, true
			}
		}
		// Umbriel reports no focus while the screen is off. The workspace
		// that is active on the screen used last is still the right one.
		want = d.lastOutput
	}
	for _, ws := range d.workspaces {
		if ws.Active && ws.Output == want {
			return ws, true
		}
	}
	return umbriel.Workspace{}, false
}

func (d *Daemon) windowFor(id string) (umbriel.Window, bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, w := range d.windows {
		if w.Scratchpad == "" && d.ownerLocked(w) == id {
			return w, true
		}
	}
	return umbriel.Window{}, false
}

// newNav starts a new request to show something, which cancels older ones.
func (d *Daemon) newNav() uint64 {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.nav++
	return d.nav
}

func (d *Daemon) navIs(n uint64) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.nav == n
}

// Open shows an app fullscreen, starting it if needed. If something else is
// asked for while the app starts, that wins and the app stays in the
// background.
func (d *Daemon) Open(ctx context.Context, id string) error {
	a, ok := d.cfg.App(id)
	if !ok {
		return noApp(id)
	}
	nav := d.newNav()
	if err := d.apps.StartApp(id); err != nil {
		return err
	}
	var w umbriel.Window
	var found bool
	d.waitFor(ctx, 15*time.Second, func() bool {
		w, found = d.windowFor(id)
		return found || !d.navIs(nav)
	})
	switch {
	case !d.navIs(nav):
		return nil
	case !found && ctx.Err() != nil:
		return ctx.Err()
	case !found:
		return fmt.Errorf("%s started but no window appeared within 15 s", a.Name)
	}
	d.endScreensaverFor(id)
	if err := d.switchTo(ctx, a.Workspace()); err != nil {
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
	d.newNav()
	d.mu.Lock()
	d.homes++
	d.mu.Unlock()
	return d.switchTo(ctx, config.HomeWorkspace)
}

// switchTo shows a workspace, closing Umbriel's overview first if it's open:
// a switch alone would leave the overview up.
func (d *Daemon) switchTo(ctx context.Context, workspace string) error {
	d.closeOverview(ctx)
	d.mu.Lock()
	to := d.screens.target
	away := to != "" && slices.ContainsFunc(d.workspaces, func(ws umbriel.Workspace) bool {
		return ws.Name == workspace && ws.Output != "" && ws.Output != to
	})
	d.mu.Unlock()
	if away {
		if err := d.umb.Action(ctx, "workspace-move-to-output", map[string]any{"destination": to, "workspace": workspace}); err != nil {
			return err
		}
	}
	if err := d.umb.SwitchWorkspace(ctx, workspace); err != nil {
		return err
	}
	// Umbriel has switched; don't wait for its event to know it.
	d.mu.Lock()
	d.setActiveLocked(workspace)
	if to != "" {
		d.screens.shown[to] = workspace
	}
	d.mu.Unlock()
	d.warp(ctx, workspace)
	d.changed()
	return nil
}

func (d *Daemon) setActiveLocked(workspace string) {
	list := slices.Clone(d.workspaces)
	i := slices.IndexFunc(list, func(ws umbriel.Workspace) bool { return ws.Name == workspace })
	if i < 0 {
		return
	}
	if to := d.screens.target; to != "" {
		list[i].Output = to
	}
	for j := range list {
		if j != i && list[j].Output == list[i].Output && list[j].Active {
			list[i].Focused = list[j].Focused
			list[j].Active, list[j].Focused = false, false
		}
	}
	list[i].Active = true
	d.workspaces = list
}

func (d *Daemon) overviewOpen() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.overview
}

// closeOverview closes the overview with Escape. Umbriel's overview-close
// would show the highlighted window once the closing animation ends, over
// whatever was switched to in the meantime.
func (d *Daemon) closeOverview(ctx context.Context) {
	if !d.overviewOpen() {
		return
	}
	closed := func() bool { return !d.overviewOpen() }
	if in, err := d.in(); err == nil && in.Tap(0, "escape") == nil && d.waitFor(ctx, time.Second, closed) {
		return
	}
	if err := d.umb.Action(ctx, "overview-close", nil); err != nil {
		d.log.Warn("close the overview", "err", err)
		return
	}
	d.waitFor(ctx, time.Second, closed)
}

// UserOpen is Open for a person: it wakes the screen first.
func (d *Daemon) UserOpen(ctx context.Context, id string) error {
	if _, ok := d.cfg.App(id); !ok {
		return noApp(id)
	}
	d.wake(ctx, false)
	return d.Open(ctx, id)
}

// UserHome is Home for a person: it wakes the screen first.
func (d *Daemon) UserHome(ctx context.Context) error {
	d.wake(ctx, false)
	return d.Home(ctx)
}

// Restart restarts an app.
func (d *Daemon) Restart(ctx context.Context, id string) error {
	if _, ok := d.cfg.App(id); !ok {
		return noApp(id)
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
		return noApp(id)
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

// Overview wakes the screen and toggles Umbriel's overview of all windows.
// Closing it this way shows the highlighted one.
func (d *Daemon) Overview(ctx context.Context) error {
	d.wake(ctx, true)
	d.newNav()
	// The spread shows all windows in one grid, which suits a d-pad.
	return d.umb.Action(ctx, "overview-toggle", map[string]any{"mode": "spread"})
}

// Key handles one remote key. On a dark screen or the screensaver, the first
// key only wakes the TV: whatever it would press can't be seen. Home, volume
// and media keys still do their job.
func (d *Daemon) Key(ctx context.Context, key string) error {
	_, named := wl.NamedKeys[key]
	switch key {
	case "home":
		return d.UserHome(ctx)
	case "volup", "voldown", "mute":
		d.wake(ctx, true)
		return d.run(map[string][]string{
			"volup": d.cfg.Volume.Up, "voldown": d.cfg.Volume.Down, "mute": d.cfg.Volume.Mute,
		}[key])
	case "select", "back":
	default:
		if !named {
			return errorf(ErrInvalid, "unknown key %q", key)
		}
	}
	asleep := d.wake(ctx, true)
	media := key == "playpause" || key == "next" || key == "previous"
	if asleep && !media {
		return nil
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
		if a, ok := d.cfg.App(d.View()); ok && !d.overviewOpen() {
			if a.Back() == config.BackHome {
				return d.Home(ctx)
			}
			combo, _ = config.ParseCombo(a.Back())
		}
		return in.Tap(modMask(combo.Mods), combo.Key)
	}
	return in.Tap(0, key)
}

// Combo presses a key combo such as "ctrl+v".
func (d *Daemon) Combo(ctx context.Context, combo string) error {
	c, err := config.ParseCombo(combo)
	if err != nil {
		return errorf(ErrInvalid, "%v", err)
	}
	return d.tap(ctx, c)
}

// RemoteCombo is Combo for a paired phone. Unless the config sets
// remote.compositorKeys, it refuses combos with Super, or with Ctrl and Alt
// together: those reach Umbriel's own shortcuts, which can start a terminal.
func (d *Daemon) RemoteCombo(ctx context.Context, combo string) error {
	c, err := config.ParseCombo(combo)
	if err != nil {
		return errorf(ErrInvalid, "%v", err)
	}
	if !d.cfg.Remote.CompositorKeys && CompositorCombo(c) {
		return errorf(ErrNotAllowed, "%s is a compositor shortcut; the remote can't send it (set remote.compositorKeys to allow)", combo)
	}
	return d.tap(ctx, c)
}

// CompositorCombo reports whether a combo uses Super, or Ctrl and Alt
// together, the modifiers compositor shortcuts use.
func CompositorCombo(c config.Combo) bool {
	var ctrl, alt bool
	for _, m := range c.Mods {
		switch m {
		case "super":
			return true
		case "ctrl":
			ctrl = true
		case "alt":
			alt = true
		}
	}
	return ctrl && alt
}

func (d *Daemon) tap(ctx context.Context, c config.Combo) error {
	d.wake(ctx, true)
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
		return errorf(ErrInvalid, "text is longer than 4096 bytes")
	}
	d.wake(ctx, true)
	in, err := d.in()
	if err != nil {
		return err
	}
	return in.Type(text)
}

// Pointer is one touchpad event from the remote.
type Pointer struct {
	Type string  `json:"t"` // move, click, rclick, down, up, scroll, scrollend
	DX   float64 `json:"dx"`
	DY   float64 `json:"dy"`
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
	// Like a key, a tap on a dark screen only wakes it. A release always
	// goes through, so no button stays down.
	if asleep := d.wake(ctx, true); asleep && p.Type != "up" && p.Type != "scrollend" {
		return nil
	}
	clamp := func(v float64) float64 { return max(-2000, min(2000, v)) }
	switch p.Type {
	case "move":
		return in.Move(clamp(p.DX), clamp(p.DY))
	case "click":
		return in.Click(wl.BtnLeft)
	case "rclick":
		return in.Click(wl.BtnRight)
	case "down":
		return in.Button(wl.BtnLeft, true)
	case "up":
		return in.Button(wl.BtnLeft, false)
	case "scroll":
		return in.Scroll(clamp(p.DX), clamp(p.DY))
	case "scrollend":
		return in.ScrollStop()
	}
	return errorf(ErrInvalid, "unknown pointer event %q", p.Type)
}

// wake counts as activity: it restarts the idle timers, turns the screen on
// and ends the screensaver. With restore, what the screensaver covered comes
// back; without, the caller shows something else. It reports whether the TV
// was dark or showing the screensaver.
func (d *Daemon) wake(ctx context.Context, restore bool) (asleep bool) {
	d.mu.Lock()
	d.touchLocked()
	off := !d.screenOnLocked()
	dimmed := d.dimmed
	saver := d.screensaver
	if saver && !restore {
		d.screensaver = false
	}
	d.mu.Unlock()
	if off || dimmed {
		if err := d.ScreenWake(ctx); err != nil {
			d.log.Warn("wake the screen", "err", err)
		}
	}
	if saver {
		if restore {
			_ = d.Screensaver(ctx, false)
		} else {
			d.changed()
		}
	}
	return off || saver
}

func (d *Daemon) screenOnLocked() bool {
	for _, o := range d.outputs {
		if o.Enabled && !o.Powered && (d.cfg.Output == "" || o.Name == d.cfg.Output) {
			return false
		}
	}
	return true
}

// setPoweredLocked records a power change Umbriel accepted, so the next key
// doesn't have to wait for its event.
func (d *Daemon) setPoweredLocked(on bool) {
	outs := slices.Clone(d.outputs)
	for i := range outs {
		if outs[i].Enabled && (d.cfg.Output == "" || outs[i].Name == d.cfg.Output) {
			outs[i].Powered = on
		}
	}
	d.outputs = outs
	d.screens.dark = !on
}

// ScreenWake turns the screen on and undims it.
func (d *Daemon) ScreenWake(ctx context.Context) error {
	d.mu.Lock()
	d.touchLocked()
	wasDim := d.dimmed
	d.dimmed = false
	d.mu.Unlock()
	if wasDim && len(d.cfg.Screen.UndimCommand) > 0 {
		_ = d.run(d.cfg.Screen.UndimCommand)
	}
	return d.setPower(ctx, true)
}

// ScreenOff turns the screen off. This is a person's request, so holds don't
// stop it; see IdleScreenOff.
func (d *Daemon) ScreenOff(ctx context.Context) error { return d.setPower(ctx, false) }

func (d *Daemon) setPower(ctx context.Context, on bool) error {
	action := "dpms-off"
	if on {
		action = "dpms-on"
	}
	if err := d.umb.Action(ctx, action, d.outputField()); err != nil {
		return err
	}
	d.mu.Lock()
	d.setPoweredLocked(on)
	d.mu.Unlock()
	d.changed()
	return nil
}

// IdleScreenOff is what an idle timer asks for: the screen goes off, unless a
// hold is active. Then it dims, if there is a dim command, and goes off when
// the last hold ends.
func (d *Daemon) IdleScreenOff(ctx context.Context) error {
	d.mu.Lock()
	held := d.heldLocked(time.Now())
	d.idle.offWanted = held
	dim := held && !d.dimmed && len(d.cfg.Screen.DimCommand) > 0
	if dim {
		d.dimmed = true
	}
	d.mu.Unlock()
	if !held {
		return d.ScreenOff(ctx)
	}
	if !dim {
		return nil
	}
	d.changed()
	return d.run(d.cfg.Screen.DimCommand)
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

func (d *Daemon) heldLocked(now time.Time) bool {
	for _, t := range d.holds {
		if t.After(now) {
			return true
		}
	}
	return false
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
	ends := d.screensaver && id != d.cfg.Screensaver.App
	if ends {
		d.screensaver = false
	}
	d.mu.Unlock()
	if ends {
		d.changed()
	}
}

// StartPairing shows a 6-digit code on the home screen until expires. If
// that takes the TV away from an app, the app comes back when the code goes.
func (d *Daemon) StartPairing(ctx context.Context, code string, expires time.Time) {
	d.mu.Lock()
	same := d.pairing.code == code && d.pairing.code != ""
	returnTo := d.pairing.returnTo
	if !same {
		returnTo = d.viewLocked()
		if d.screensaver {
			returnTo = d.savedView
		}
		if returnTo == "home" {
			returnTo = ""
		}
	}
	d.pairing = pairing{code: code, expires: expires, returnTo: returnTo}
	d.mu.Unlock()
	d.wake(ctx, false)
	if !same {
		_ = d.Home(ctx)
	}
	d.changed()
}

// StopPairing hides the code.
func (d *Daemon) StopPairing() {
	d.mu.Lock()
	p := d.pairing
	d.pairing = pairing{}
	view := d.viewLocked()
	d.mu.Unlock()
	d.changed()
	d.returnFromPairing(p, view)
}

// returnFromPairing shows the app the code interrupted, if the TV is still on
// the home screen.
func (d *Daemon) returnFromPairing(p pairing, view string) {
	if p.returnTo == "" || view != "home" {
		return
	}
	a, ok := d.cfg.App(p.returnTo)
	if !ok {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := d.switchTo(ctx, a.Workspace()); err != nil {
			d.log.Warn("return after pairing", "err", err)
		}
	}()
}

// commandTimeout bounds the volume and dim commands, which run inside an
// HTTP request.
var commandTimeout = 5 * time.Second

func (d *Daemon) run(argv []string) error {
	if len(argv) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), commandTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, argv[0], argv[1:]...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("%s: %w: %s", argv[0], err, strings.TrimSpace(string(out)))
	}
	return nil
}

// tickLoop runs the idle timers and drops expired holds and pairing codes.
func (d *Daemon) tickLoop(ctx context.Context) {
	t := time.NewTicker(time.Second)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			d.tick(ctx, time.Now())
		}
	}
}

func (d *Daemon) tick(ctx context.Context, now time.Time) {
	d.mu.Lock()
	changed := false
	for r, exp := range d.holds {
		if !exp.After(now) {
			delete(d.holds, r)
			changed = true
		}
	}
	var expired pairing
	if d.pairing.code != "" && !d.pairing.expires.After(now) {
		expired = d.pairing
		d.pairing = pairing{}
		changed = true
	}
	view := d.viewLocked()
	saver, off := d.idleDueLocked(now)
	stuck := d.stuckPagesLocked(now)
	d.mu.Unlock()
	for _, id := range stuck {
		d.log.Warn("the page did not load; restarting its browser", "app", id)
		go func() {
			c, cancel := context.WithTimeout(ctx, 30*time.Second)
			defer cancel()
			if err := d.Restart(c, id); err != nil {
				d.log.Warn("restart app", "app", id, "err", err)
			}
		}()
	}
	if changed {
		d.changed()
	}
	d.returnFromPairing(expired, view)
	if saver {
		if err := d.Screensaver(ctx, true); err != nil {
			d.log.Warn("screensaver on", "err", err)
		}
	}
	if off {
		if err := d.IdleScreenOff(ctx); err != nil {
			d.log.Warn("screen off", "err", err)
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
	// Installed is the package of an app that was added on the TV, which can
	// be removed from the TV and the remote. Others are in the Nix config.
	Installed string `json:"installed,omitempty"`
	// Picture means that /api/apps/ID/icon has the app's own icon.
	Picture bool   `json:"picture,omitempty"`
	URL     string `json:"url,omitempty"`
	Running bool   `json:"running"`
	Showing bool   `json:"showing"`
}

// State is what /api/state returns.
type State struct {
	Title string `json:"title"`
	View  string `json:"view"`
	// Homes counts presses of Home, so the home screen goes back to its tiles
	// from its own pages too.
	Homes       int               `json:"homes"`
	Apps        []AppState        `json:"apps"`
	ScreenOn    bool              `json:"screenOn"`
	Dimmed      bool              `json:"dimmed"`
	Holds       map[string]string `json:"holds"`
	Screensaver bool              `json:"screensaver"`
	Pairing     *PairingState     `json:"pairing"`
	Keyboard    bool              `json:"keyboard"`
	Pointer     bool              `json:"pointer"`
	// Style is the look the pages use; its colours are in /theme.css.
	Style      style.State `json:"style"`
	Connected  bool        `json:"connected"`
	HomeLoaded bool        `json:"homeLoaded"`
	RemoteURLs []string    `json:"remoteURLs,omitempty"`
	// Store is there when apps can be installed.
	Store *StoreState `json:"store,omitempty"`
	// Terminal is there when a phone can open a shell.
	Terminal *TerminalState  `json:"terminal,omitempty"`
	Scripts  []scripts.State `json:"scripts,omitempty"`
	Screens  *ScreensState   `json:"screens,omitempty"`
}

// TerminalState names who may log in.
type TerminalState struct {
	Users []string `json:"users"`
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
	loaded := d.HomeToken() != ""
	look := d.look.State()
	buttons := d.scripts.States()
	d.mu.Lock()
	defer d.mu.Unlock()
	view := d.viewLocked()
	s := State{
		Homes:       d.homes,
		Title:       d.cfg.Title,
		View:        view,
		ScreenOn:    d.screenOnLocked(),
		Dimmed:      d.dimmed,
		Holds:       map[string]string{},
		Screensaver: d.screensaver,
		Keyboard:    in != nil,
		Pointer:     in != nil && in.HasPointer(),
		Style:       look,
		Connected:   d.workspaces != nil,
		HomeLoaded:  loaded,
		Store:       d.storeStateLocked(),
		Scripts:     buttons,
		Screens:     d.screensStateLocked(),
	}
	if d.cfg.Terminal.Socket != "" {
		s.Terminal = &TerminalState{Users: d.cfg.Terminal.Users}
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
			Hidden: a.Hidden, Shortcut: a.Shortcut, Installed: a.Installed, Picture: a.IconFile != "" && a.Icon == "", URL: shortcutURL(a), Running: d.apps.Running(a.ID), Showing: view == a.ID,
		})
	}
	return s
}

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

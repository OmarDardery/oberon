package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/OmarDardery/oberon/internal/config"
	"github.com/OmarDardery/oberon/internal/file"
	"github.com/OmarDardery/oberon/internal/sound"
	"github.com/OmarDardery/oberon/internal/umbriel"
)

// screens decides what is on which screen when there are two or more, such as
// a laptop's own and a TV.
//
// Umbriel moves the workspaces of a screen that goes away to another one, and
// back when it returns. On top of that, arrange turns screens on and off,
// moves what is still in the wrong place and shows again what was showing.
type screens struct {
	// one arrange at a time
	arranging sync.Mutex
	kick      chan struct{}

	sound         sound.Control
	soundPatience time.Duration  // how long a TV may take to offer its sound
	soundMu       sync.Mutex     // one move of the sound at a time
	soundDone     sync.WaitGroup // moves under way

	// The rest is under the daemon's mu.

	saved savedScreens
	// now is what was arranged last, and target the screen that the remote
	// controls. It is empty while Oberon follows Umbriel's focus.
	now    layout
	target string
	shown  map[string]string // screen -> the workspace of ours it showed last
	busy   bool              // arrange is moving things, so events mean little
	warped string            // the screen that the pointer was put on
	seen   []string          // screens at the last arrange
	dark   bool              // turned off, also while there is no screen
	mirror map[string]*mirror
}

// savedScreens is kept in screens.json.
type savedScreens struct {
	Mode string `json:"mode,omitempty"`
	TV   string `json:"tv,omitempty"`
	// Sound is where it was before it went to the TV.
	Sound *sound.Was `json:"sound,omitempty"`
}

// layout is a plan for the screens. The zero value leaves them alone.
type layout struct {
	mode   string
	tv     string
	others string // names, separated by newlines
	laptop bool   // there is a built-in screen and a TV
}

func (l layout) rest() []string {
	if l.others == "" {
		return nil
	}
	return strings.Split(l.others, "\n")
}

// builtIn reports whether a connector is that of a laptop's own screen.
func builtIn(name string) bool {
	return strings.HasPrefix(name, "eDP") || strings.HasPrefix(name, "LVDS") || strings.HasPrefix(name, "DSI")
}

func (d *Daemon) screensPath() string { return filepath.Join(d.cfg.StateDir, "screens.json") }

func (d *Daemon) initScreens() {
	d.screens.kick = make(chan struct{}, 1)
	d.screens.shown = map[string]string{}
	d.screens.mirror = map[string]*mirror{}
	d.screens.soundPatience = 15 * time.Second
	d.screens.sound.Run = func(ctx context.Context, argv ...string) ([]byte, error) {
		ctx, cancel := context.WithTimeout(ctx, commandTimeout)
		defer cancel()
		out, err := exec.CommandContext(ctx, argv[0], argv[1:]...).Output()
		if err != nil {
			err = fmt.Errorf("%s: %w", strings.Join(argv, " "), err)
		}
		return out, err
	}
	data, err := os.ReadFile(d.screensPath())
	if err == nil {
		err = json.Unmarshal(data, &d.screens.saved)
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		d.log.Error("read the screen settings", "err", err)
	}
}

// saveScreens changes screens.json.
func (d *Daemon) saveScreens(change func(*savedScreens)) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	next := d.screens.saved
	change(&next)
	data, _ := json.Marshal(next)
	if err := file.Write(d.screensPath(), data, 0o600); err != nil {
		return err
	}
	d.screens.saved = next
	return nil
}

func (d *Daemon) canMirror() bool {
	if len(d.cfg.MirrorCommand) == 0 {
		return false
	}
	_, err := exec.LookPath(d.cfg.MirrorCommand[0])
	return err == nil
}

func (d *Daemon) layoutLocked() layout {
	if d.cfg.Output != "" || len(d.outputs) == 0 {
		return layout{}
	}
	var names, tvs []string
	for _, o := range d.outputs {
		names = append(names, o.Name)
		if !builtIn(o.Name) {
			tvs = append(tvs, o.Name)
		}
	}
	if len(names) == 1 {
		return layout{mode: config.ScreensTV, tv: names[0]}
	}
	laptop := len(tvs) > 0 && len(tvs) < len(names)
	mode := d.screens.saved.Mode
	if mode == "" {
		mode = d.cfg.Screens
	}
	if mode == "" && laptop {
		mode = config.ScreensTV
	}
	if mode == "" {
		return layout{}
	}
	if mode == config.ScreensSame && !d.canMirror() {
		mode = config.ScreensTV
	}
	if len(tvs) == 0 {
		tvs = names
	}
	slices.Sort(names)
	tv := slices.Min(tvs)
	for _, want := range []string{d.screens.now.tv, d.screens.saved.TV} {
		if slices.Contains(tvs, want) {
			tv = want
		}
	}
	rest := slices.DeleteFunc(names, func(n string) bool { return n == tv })
	return layout{mode: mode, tv: tv, others: strings.Join(rest, "\n"), laptop: laptop}
}

func (d *Daemon) outputIsLocked(name string, enabled bool) bool {
	return slices.ContainsFunc(d.outputs, func(o umbriel.Output) bool { return o.Name == name && o.Enabled == enabled })
}

func (d *Daemon) outputIs(name string, enabled bool) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.outputIsLocked(name, enabled)
}

// litLocked reports whether some screen is enabled, though it may be asleep.
func (d *Daemon) litLocked() bool {
	return slices.ContainsFunc(d.outputs, func(o umbriel.Output) bool { return o.Enabled })
}

// ours reports whether a workspace is the home screen's or an app's.
func (d *Daemon) ours(name string) bool {
	return name == config.HomeWorkspace || slices.ContainsFunc(d.cfg.Sorted(), func(a config.App) bool { return a.Workspace() == name })
}

// ourSpaces are the home screen's and the apps' workspaces.
func (d *Daemon) ourSpaces() []umbriel.Workspace {
	d.mu.Lock()
	defer d.mu.Unlock()
	return slices.DeleteFunc(slices.Clone(d.workspaces), func(ws umbriel.Workspace) bool { return !d.ours(ws.Name) })
}

// followScreensLocked takes in new events: what the screens show, and with a
// different app on each, which one somebody uses.
func (d *Daemon) followScreensLocked() {
	s := &d.screens
	if s.busy || s.target == "" {
		return
	}
	// When a screen came or went, Umbriel has moved things, and arrange is about
	// to put them right. Until then this isn't what somebody chose to see.
	on := map[string]bool{}
	for _, ws := range d.workspaces {
		if !d.outputIsLocked(ws.Output, false) {
			on[ws.Output] = true
		}
	}
	want := []string{s.now.tv}
	if s.now.mode != config.ScreensTV {
		want = append(want, s.now.rest()...)
	}
	if len(on) != len(want) || slices.ContainsFunc(want, func(n string) bool { return !on[n] }) {
		return
	}
	for _, ws := range d.workspaces {
		if !ws.Active || !on[ws.Output] {
			continue
		}
		if ws.Focused && s.now.mode == config.ScreensEach {
			s.target = ws.Output
		}
		if d.ours(ws.Name) {
			s.shown[ws.Output] = ws.Name
		}
	}
}

func (d *Daemon) kickScreens() {
	select {
	case d.screens.kick <- struct{}{}:
	default:
	}
}

// settleTime lets a cable that is being plugged in make its contact.
const settleTime = 500 * time.Millisecond

// arrangeLoop arranges the screens when one comes or goes.
func (d *Daemon) arrangeLoop(ctx context.Context) {
	defer d.stopMirrors()
	tries := 0
	for {
		wait := settleTime
		d.mu.Lock()
		if !d.litLocked() {
			wait = 0
		}
		d.mu.Unlock()
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		if err := d.arrange(ctx); err != nil && ctx.Err() == nil {
			d.log.Warn("arrange the screens", "err", err)
			if tries++; tries < 5 {
				time.AfterFunc(2*time.Second, d.kickScreens)
			}
		} else {
			tries = 0
		}
		select {
		case <-ctx.Done():
			return
		case <-d.screens.kick:
		}
	}
}

// arrange brings the screens into the state they should have. When they have
// it, it does nothing.
func (d *Daemon) arrange(ctx context.Context) error {
	s := &d.screens
	s.arranging.Lock()
	defer s.arranging.Unlock()
	d.mu.Lock()
	l := d.layoutLocked()
	fresh := l != s.now
	first := s.now.mode == ""
	dark := s.dark
	var names []string
	for _, o := range d.outputs {
		names = append(names, o.Name)
	}
	added := slices.ContainsFunc(names, func(n string) bool { return !slices.Contains(s.seen, n) }) && s.seen != nil
	space := s.shown[s.target]
	if space == "" {
		space = config.HomeWorkspace
		if ws, ok := d.workspaceLocked(); ok && d.ours(ws.Name) {
			space = ws.Name
		}
	}
	if l.mode == "" {
		s.now, s.target, s.seen = l, "", names
	} else {
		s.busy = true
	}
	d.mu.Unlock()
	if l.mode == "" {
		d.stopMirrors()
		return nil
	}
	did, err := d.apply(ctx, l, fresh, first, space)
	if err == nil && did {
		// A screen that turns on again is lit.
		if added || dark {
			err = d.setPower(ctx, added)
		}
	}
	d.mu.Lock()
	s.busy = false
	if err == nil {
		s.now, s.seen = l, names
	}
	d.followScreensLocked()
	d.mu.Unlock()
	d.changed()
	if err == nil {
		d.moveSound(ctx, l.laptop)
	}
	return err
}

// apply does the work of arrange, and reports whether there was any. space is
// what the screen that the remote controls should show. The plan is fresh when it
// isn't the one that was arranged last, and first when there was none.
func (d *Daemon) apply(ctx context.Context, l layout, fresh, first bool, space string) (did bool, err error) {
	act := func(name string, fields map[string]any) error {
		did = true
		return d.umb.Action(ctx, name, fields)
	}
	power := func(name string, on bool) error {
		if d.outputIs(name, on) {
			return nil
		}
		what := "output-disable"
		if on {
			what = "output-enable"
		}
		if err := act(what, map[string]any{"output": name}); err != nil {
			return err
		}
		if !d.waitFor(ctx, 3*time.Second, func() bool { return d.outputIs(name, on) }) {
			return fmt.Errorf("%s %s had no effect", what, name)
		}
		return nil
	}
	if len(l.rest()) > 0 && l.mode != config.ScreensTV {
		if err := d.writeGap(l); err != nil {
			d.log.Warn("keep the pointer on one screen", "err", err)
		}
	}
	// First the TV: the others only go off once it works.
	if err := power(l.tv, true); err != nil {
		return did, err
	}
	d.mirrorTo(l)
	for _, n := range l.rest() {
		if err := power(n, l.mode != config.ScreensTV); err != nil {
			return did, err
		}
	}
	if did {
		// Every workspace is on some screen again.
		d.waitFor(ctx, 2*time.Second, func() bool {
			return !slices.ContainsFunc(d.ourSpaces(), func(ws umbriel.Workspace) bool { return ws.Output == "" })
		})
	}
	if l.mode != config.ScreensEach || fresh {
		for _, ws := range d.ourSpaces() {
			to := l.tv
			if l.mode == config.ScreensEach && ws.Name == config.HomeWorkspace && space != config.HomeWorkspace {
				to = l.rest()[0] // rather than nothing
			}
			if ws.Output != to {
				if err := act("workspace-move-to-output", map[string]any{"destination": to, "workspace": ws.Name}); err != nil {
					return did, err
				}
			}
		}
	}
	if !fresh && !did {
		return false, nil
	}
	if fresh || l.mode != config.ScreensEach {
		d.mu.Lock()
		d.screens.target = l.tv
		d.mu.Unlock()
	}
	if first && !did && len(l.rest()) == 0 {
		return false, nil // one screen, as it was
	}
	if l.mode == config.ScreensEach && fresh && space != config.HomeWorkspace {
		if err := d.umb.SwitchWorkspace(ctx, config.HomeWorkspace); err != nil {
			return true, err
		}
	}
	return true, d.switchTo(ctx, space)
}

// gap is far enough for no swipe on the touchpad to reach the other screen,
// see PointerEvent, and near enough for X11, which stops at 32767.
const gap = 10000

// writeGap puts the screens apart, so the pointer stays on the one that the
// remote controls. Umbriel reads the file with the config of the NixOS module.
// When it changes, Umbriel also turns on screens that are off, so it isn't
// written while one should be.
func (d *Daemon) writeGap(l layout) error {
	if d.cfg.FragmentPath != "-" {
		return nil
	}
	at := map[string]int{l.tv: 0}
	for i, n := range l.rest() {
		at[n] = (i + 1) * gap
	}
	return umbriel.WritePositions(d.cfg.ScreensFragmentPath(), at)
}

// warp brings the pointer to the screen that the remote controls.
func (d *Daemon) warp(ctx context.Context, workspace string) {
	d.mu.Lock()
	s := &d.screens
	to, window := s.target, ""
	if to != "" && to != s.warped && len(s.now.rest()) > 0 {
		for _, ws := range d.workspaces {
			for _, w := range d.windows {
				if ws.Name == workspace && w.Workspace == ws.ID && w.Scratchpad == "" {
					window = w.ID
				}
			}
		}
	}
	if window != "" {
		s.warped = to
	}
	d.mu.Unlock()
	if window != "" {
		if err := d.umb.Action(ctx, "window-focus-warp", map[string]any{"window": window}); err != nil {
			d.log.Warn("bring the pointer", "err", err)
		}
	}
}

// moveSound sends the sound to the TV of a laptop, and brings it back when
// the TV is gone. It does so once each time, so another choice stays.
func (d *Daemon) moveSound(ctx context.Context, tv bool) {
	s := &d.screens
	d.mu.Lock()
	was := s.saved.Sound
	d.mu.Unlock()
	if tv == (was != nil) {
		return
	}
	s.soundDone.Add(1)
	go func() {
		defer s.soundDone.Done()
		s.soundMu.Lock()
		defer s.soundMu.Unlock()
		for end := time.Now().Add(s.soundPatience); ; {
			d.mu.Lock()
			was, now := s.saved.Sound, s.now.laptop
			d.mu.Unlock()
			if now != tv || tv == (was != nil) {
				return // the TV came or went in the meantime
			}
			var err error
			var next *sound.Was
			if tv {
				var w sound.Was
				w, err = s.sound.ToTV(ctx)
				next = &w
			} else {
				err = s.sound.Back(ctx, *was)
			}
			if errors.Is(err, sound.ErrNone) && time.Now().Before(end) {
				select {
				case <-ctx.Done():
					return
				case <-time.After(time.Second):
				}
				continue
			}
			if err != nil {
				d.log.Warn("move the sound", "to the TV", tv, "err", err)
			}
			if next == nil || next.TV != "" || next.Card != "" {
				if err := d.saveScreens(func(s *savedScreens) { s.Sound = next }); err != nil {
					d.log.Error("save the screen settings", "err", err)
				}
			}
			return
		}
	}()
}

// mirror is a program that shows the TV's picture on another screen.
type mirror struct {
	of     string
	cancel context.CancelFunc
	done   chan struct{}
}

// mirrorTo starts and stops mirrors to fit a layout.
func (d *Daemon) mirrorTo(l layout) {
	want := map[string]string{}
	if l.mode == config.ScreensSame {
		for _, n := range l.rest() {
			want[n] = l.tv
		}
	}
	var ended []*mirror
	d.mu.Lock()
	for on, m := range d.screens.mirror {
		if want[on] != m.of {
			m.cancel()
			ended = append(ended, m)
			delete(d.screens.mirror, on)
		}
	}
	d.mu.Unlock()
	for _, m := range ended {
		<-m.done // it may need the lock to end
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	for on, of := range want {
		if d.screens.mirror[on] == nil {
			ctx, cancel := context.WithCancel(context.Background())
			m := &mirror{of: of, cancel: cancel, done: make(chan struct{})}
			d.screens.mirror[on] = m
			go func() { defer close(m.done); d.runMirror(ctx, of, on) }()
		}
	}
}

func (d *Daemon) stopMirrors() { d.mirrorTo(layout{}) }

// mirrored are the screens with a mirror.
func (d *Daemon) mirrored() []string {
	d.mu.Lock()
	defer d.mu.Unlock()
	var out []string
	for on := range d.screens.mirror {
		out = append(out, on)
	}
	return out
}

// runMirror keeps a mirror running until ctx ends.
func (d *Daemon) runMirror(ctx context.Context, of, on string) {
	for ctx.Err() == nil {
		// The screen may only be turning on.
		d.waitFor(ctx, 10*time.Second, func() bool { return d.outputIs(on, true) })
		argv := append(slices.Clone(d.cfg.MirrorCommand), "--fullscreen-output", on, of)
		out, err := exec.CommandContext(ctx, argv[0], argv[1:]...).CombinedOutput()
		if ctx.Err() == nil {
			d.log.Warn("the mirror ended; starting it again", "err", err, "output", strings.TrimSpace(string(out)))
		}
		select {
		case <-ctx.Done():
		case <-time.After(3 * time.Second):
		}
	}
}

// ScreensRequest changes the settings for two screens. What is empty stays.
type ScreensRequest struct {
	Mode    string `json:"mode"`
	TV      string `json:"tv"`
	Control string `json:"control"`
}

// SetScreens chooses what the screens show, which one is the TV, and which one
// the remote controls.
func (d *Daemon) SetScreens(ctx context.Context, q ScreensRequest) error {
	st := d.screensState()
	if st == nil {
		return errorf(ErrInvalid, "there is one screen, or the config names one (output)")
	}
	known := func(n string) bool {
		return slices.ContainsFunc(st.List, func(s ScreenState) bool { return s.ID == n })
	}
	switch {
	case q.Mode == config.ScreensSame && !d.canMirror():
		return errorf(ErrInvalid, "the same picture on both screens needs wl-mirror")
	case q.Mode != "" && !slices.Contains(config.ScreenModes, q.Mode):
		return errorf(ErrInvalid, "the mode must be tv, same or each")
	case q.TV != "" && !known(q.TV), q.Control != "" && !known(q.Control):
		return errorf(ErrInvalid, "no such screen")
	case q.TV != "" && builtIn(q.TV):
		return errorf(ErrInvalid, "%s is this computer's own screen", q.TV)
	case q.Control != "" && (q.Mode != "" && q.Mode != config.ScreensEach || q.Mode == "" && st.Mode != config.ScreensEach):
		return errorf(ErrInvalid, "the remote controls the TV, unless each screen has its own app")
	}
	d.wake(ctx, true)
	if q.Mode != "" || q.TV != "" {
		if err := d.saveScreens(func(s *savedScreens) {
			if q.Mode != "" {
				s.Mode = q.Mode
			}
			if q.TV != "" {
				s.TV = q.TV
			}
		}); err != nil {
			return err
		}
		if err := d.arrange(ctx); err != nil {
			return err
		}
	}
	if q.Control != "" {
		return d.control(ctx, q.Control)
	}
	return nil
}

// control gives a screen the focus.
func (d *Daemon) control(ctx context.Context, screen string) error {
	d.closeOverview(ctx)
	d.newNav()
	d.mu.Lock()
	i := slices.IndexFunc(d.workspaces, func(ws umbriel.Workspace) bool { return ws.Active && ws.Output == screen })
	if i < 0 {
		d.mu.Unlock()
		return errorf(ErrInvalid, "%s is off", screen)
	}
	ws := d.workspaces[i]
	d.mu.Unlock()
	if err := d.umb.Action(ctx, "workspace-switch", map[string]any{"workspace": ws.Index, "output": screen}); err != nil {
		return err
	}
	d.mu.Lock()
	d.screens.target = screen
	d.mu.Unlock()
	d.warp(ctx, ws.Name)
	d.changed()
	return nil
}

// ScreensState is there when there are two screens or more to choose from.
type ScreensState struct {
	Mode    string        `json:"mode"` // "" while Oberon leaves them alone
	Modes   []string      `json:"modes"`
	TV      string        `json:"tv"`
	Control string        `json:"control"` // the screen that the remote controls
	List    []ScreenState `json:"list"`
}

// ScreenState is one screen.
type ScreenState struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	BuiltIn bool   `json:"builtIn,omitempty"`
	On      bool   `json:"on"`
	Shows   string `json:"shows,omitempty"` // "home" or an app
}

func (d *Daemon) screensState() *ScreensState {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.screensStateLocked()
}

func (d *Daemon) screensStateLocked() *ScreensState {
	if d.cfg.Output != "" || len(d.outputs) < 2 {
		return nil
	}
	l := d.layoutLocked()
	st := &ScreensState{Mode: l.mode, TV: l.tv, Control: d.screens.target, Modes: []string{}}
	for _, m := range config.ScreenModes {
		if m != config.ScreensSame || d.canMirror() {
			st.Modes = append(st.Modes, m)
		}
	}
	for _, o := range d.outputs {
		s := ScreenState{ID: o.Name, Name: o.Model, BuiltIn: builtIn(o.Name), On: o.Enabled}
		if s.Name == "" || s.Name == "Unknown" {
			s.Name = o.Name
		}
		for _, ws := range d.workspaces {
			if ws.Active && ws.Output == o.Name && o.Enabled {
				s.Shows = d.viewOf(ws.Name)
			}
		}
		st.List = append(st.List, s)
	}
	for i := range st.List {
		if slices.ContainsFunc(st.List, func(o ScreenState) bool { return o.ID != st.List[i].ID && o.Name == st.List[i].Name }) {
			st.List[i].Name += " (" + st.List[i].ID + ")"
		}
	}
	return st
}

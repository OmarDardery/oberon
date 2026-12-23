package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/OmarDardery/oberon/internal/config"
	"github.com/OmarDardery/oberon/internal/umbriel"
)

// desk is a compositor with screens, which does what Umbriel 1.1 was seen to do:
// workspaces leave a screen that goes away and come back with it, and focus
// follows a workspace that is moved.
type desk struct {
	mu      sync.Mutex
	d       *Daemon
	screens []umbriel.Output
	spaces  []*space
	shows   map[string]string // screen -> workspace
	focus   string            // screen
	refuse  string            // an action that fails
	log     []string
}
type space struct{ name, on, home string }

func newDesk(t *testing.T, extra string) *desk {
	t.Helper()
	cfg, err := config.Parse([]byte(`{"fragmentPath":"-","stateDir":"` + t.TempDir() + `","mirrorCommand":["sleep","1000"]` + extra + `,"apps":{
		"tv":{"name":"TV","command":["true"]},"clock":{"name":"Clock","command":["true"]}}}`))
	if err != nil {
		t.Fatal(err)
	}
	k := &desk{shows: map[string]string{}}
	k.start(t, cfg)
	return k
}

// start is a new daemon in the same session.
func (k *desk) start(t *testing.T, cfg *config.Config) {
	k.d = New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), k)
	k.d.screens.sound.Run = func(context.Context, ...string) ([]byte, error) { return []byte("[]"), nil }
	k.d.screens.soundPatience = 0
	d := k.d
	t.Cleanup(func() { d.stopMirrors(); d.apps.StopAll() })
}

func (k *desk) plug(names ...string) {
	k.mu.Lock()
	for _, n := range names {
		k.screens = append(k.screens, umbriel.Output{Name: n, Model: "Model " + n, Enabled: true, Powered: true})
		k.appear(n)
	}
	if k.spaces == nil {
		for _, n := range []string{"home", "app-tv", "app-clock"} {
			k.spaces = append(k.spaces, &space{n, names[0], names[0]})
		}
		k.shows[names[0]] = "home"
	}
	k.mu.Unlock()
	k.tell()
}

func (k *desk) appear(n string) {
	k.shows[n] = "1"
	for _, s := range k.spaces {
		if s.home == n || s.on == "" {
			k.leave(s, n)
			k.shows[n] = s.name
		}
	}
	if k.focus == "" {
		k.focus = n
	}
}

// leave moves a workspace. The screen it was on shows another one it has.
func (k *desk) leave(s *space, to string) {
	from := s.on
	s.on = to
	if from == to || k.shows[from] != s.name {
		return
	}
	k.shows[from] = "1"
	for _, o := range k.spaces {
		if o.on == from {
			k.shows[from] = o.name
		}
	}
}

func (k *desk) vanish(n string) {
	delete(k.shows, n)
	to := ""
	for _, o := range k.screens {
		if o.Enabled && o.Name != n {
			to = o.Name
			break
		}
	}
	for _, s := range k.spaces {
		if s.on == n {
			s.on = to
		}
	}
	if k.focus == n {
		k.focus = to
	}
}

func (k *desk) unplug(n string) {
	k.mu.Lock()
	k.screens = slices.DeleteFunc(k.screens, func(o umbriel.Output) bool { return o.Name == n })
	k.vanish(n)
	k.mu.Unlock()
	k.tell()
}

// tell sends the events, workspaces first: Umbriel promises no order.
func (k *desk) tell() {
	k.mu.Lock()
	ws := []umbriel.Workspace{}
	for i, s := range k.spaces {
		on := s.on != "" && k.shows[s.on] == s.name
		ws = append(ws, umbriel.Workspace{ID: s.name, Name: s.name, Index: i + 1, Output: s.on, Active: on, Focused: on && k.focus == s.on})
	}
	for o, n := range k.shows {
		if n == "1" {
			ws = append(ws, umbriel.Workspace{ID: "1" + o, Name: "1", Index: 9, Output: o, Active: true, Focused: k.focus == o})
		}
	}
	a, _ := json.Marshal(ws)
	b, _ := json.Marshal(k.screens)
	k.mu.Unlock()
	event(k.d, "workspaces", string(a))
	event(k.d, "outputs", string(b))
}

func (k *desk) Action(_ context.Context, name string, f map[string]any) error {
	k.mu.Lock()
	k.log = append(k.log, fmt.Sprintf("%s %v", name, f))
	if name == k.refuse {
		k.mu.Unlock()
		return errors.New("refused")
	}
	at := func(n any) *umbriel.Output {
		i := slices.IndexFunc(k.screens, func(o umbriel.Output) bool { return o.Name == n })
		if i < 0 {
			return &umbriel.Output{}
		}
		return &k.screens[i]
	}
	switch name {
	case "output-enable":
		if o := at(f["output"]); !o.Enabled {
			o.Enabled, o.Powered = true, true
			k.appear(o.Name)
		}
	case "output-disable":
		if o := at(f["output"]); o.Enabled {
			o.Enabled, o.Powered = false, false
			k.vanish(o.Name)
		}
	case "workspace-move-to-output":
		for _, s := range k.spaces {
			if s.name == f["workspace"] {
				k.leave(s, f["destination"].(string))
				s.home = s.on
				k.shows[s.on], k.focus = s.name, s.on
			}
		}
	case "workspace-switch":
		if o, ok := f["output"].(string); ok {
			k.focus = o
		}
		for _, s := range k.spaces {
			if s.name == f["workspace"] && s.on != "" {
				k.shows[s.on], k.focus = s.name, s.on
			}
		}
	case "dpms-off", "dpms-on":
		for i := range k.screens {
			if k.screens[i].Enabled {
				k.screens[i].Powered = name == "dpms-on"
			}
		}
	}
	k.mu.Unlock()
	k.tell()
	return nil
}
func (k *desk) SwitchWorkspace(ctx context.Context, name string) error {
	return k.Action(ctx, "workspace-switch", map[string]any{"workspace": name})
}
func (k *desk) Subscribe(ctx context.Context, _ []string, _ func(umbriel.Event)) error {
	<-ctx.Done()
	return ctx.Err()
}

func (k *desk) arrange(t *testing.T) {
	t.Helper()
	if err := k.d.arrange(t.Context()); err != nil {
		t.Fatal(err)
	}
}

// is checks which screens are on, what they show, and which one has the focus:
// "eDP-1:home HDMI-A-1:app-tv*".
func (k *desk) is(t *testing.T, want string) {
	t.Helper()
	k.mu.Lock()
	var got []string
	for _, o := range k.screens {
		if o.Enabled {
			s := o.Name + ":" + k.shows[o.Name]
			if !o.Powered {
				s += "(dark)"
			}
			if k.focus == o.Name {
				s += "*"
			}
			got = append(got, s)
		}
	}
	k.mu.Unlock()
	if s := strings.Join(got, " "); s != want {
		t.Fatalf("screens: %s, want %s\n%s", s, want, strings.Join(k.log, "\n"))
	}
}

func (k *desk) show(t *testing.T, ws string) {
	t.Helper()
	if err := k.d.switchTo(t.Context(), ws); err != nil {
		t.Fatal(err)
	}
}

func (k *desk) mode(t *testing.T, mode string) {
	t.Helper()
	if err := k.d.SetScreens(t.Context(), ScreensRequest{Mode: mode}); err != nil {
		t.Fatal(err)
	}
}

func TestTVTakesOverAndGivesBack(t *testing.T) {
	k := newDesk(t, "")
	k.plug("eDP-1")
	k.arrange(t)
	k.show(t, "app-tv")
	k.is(t, "eDP-1:app-tv*")
	if k.d.Snapshot(false).Screens != nil {
		t.Error("settings for a second screen, with one")
	}
	k.plug("HDMI-A-1")
	k.arrange(t)
	k.is(t, "HDMI-A-1:app-tv*")
	k.show(t, "app-clock")
	k.unplug("HDMI-A-1")
	k.is(t, "")
	k.arrange(t)
	k.is(t, "eDP-1:app-clock*")
	if k.d.View() != "clock" {
		t.Error(k.d.View())
	}
	for _, s := range k.spaces {
		if s.on != "eDP-1" {
			t.Errorf("%s is on %q", s.name, s.on)
		}
	}
}

func TestStartWithTheTVPluggedIn(t *testing.T) {
	k := newDesk(t, "")
	k.plug("eDP-1", "DP-2")
	k.arrange(t)
	k.is(t, "DP-2:home*")
	// Oberon was updated while the TV was unplugged and every screen off.
	k.unplug("DP-2")
	k.start(t, k.d.cfg)
	k.tell()
	k.arrange(t)
	k.is(t, "eDP-1:home*")
}

func TestLaptopStaysOnWithoutAWorkingTV(t *testing.T) {
	k := newDesk(t, "")
	k.plug("eDP-1", "HDMI-A-1")
	k.screens[1].Enabled = false
	k.vanish("HDMI-A-1")
	k.tell()
	k.refuse = "output-enable"
	if k.d.arrange(t.Context()) == nil {
		t.Error("no error")
	}
	k.is(t, "eDP-1:home*")
}

func TestNothingToArrange(t *testing.T) {
	for name, tt := range map[string]struct {
		extra   string
		screens []string
	}{
		"output is set":         {`,"output":"eDP-1"`, []string{"eDP-1", "HDMI-A-1"}},
		"no built-in screen":    {"", []string{"DP-1", "HDMI-A-1"}},
		"only built-in screens": {"", []string{"eDP-1", "eDP-2"}},
	} {
		t.Run(name, func(t *testing.T) {
			k := newDesk(t, tt.extra)
			k.plug(tt.screens...)
			k.arrange(t)
			if len(k.log) != 0 {
				t.Errorf("did %q", k.log)
			}
		})
	}
	k := newDesk(t, `,"output":"eDP-1"`)
	k.plug("eDP-1", "HDMI-A-1")
	if err := k.d.SetScreens(t.Context(), ScreensRequest{Mode: "same"}); !errors.Is(err, ErrInvalid) {
		t.Error(err)
	}
}

func TestDifferentAppsOnEach(t *testing.T) {
	k := newDesk(t, "")
	k.plug("eDP-1", "HDMI-A-1")
	k.arrange(t)
	k.show(t, "app-tv")
	k.mode(t, "each")
	// The app stays on the TV, and the laptop gets the home screen.
	k.is(t, "eDP-1:home HDMI-A-1:app-tv*")
	if err := k.d.SetScreens(t.Context(), ScreensRequest{Control: "eDP-1"}); err != nil {
		t.Fatal(err)
	}
	k.is(t, "eDP-1:home* HDMI-A-1:app-tv")
	k.show(t, "app-clock")
	k.is(t, "eDP-1:app-clock* HDMI-A-1:app-tv")
	s := k.d.Snapshot(false).Screens
	if s.Control != "eDP-1" || s.List[0].Shows != "clock" || s.List[1].Shows != "tv" || k.d.View() != "clock" {
		t.Errorf("%+v", s)
	}
	// Something from the other screen comes to this one.
	k.show(t, "app-tv")
	k.is(t, "eDP-1:app-tv* HDMI-A-1:1")
	// Arranging again moves nothing.
	k.arrange(t)
	k.is(t, "eDP-1:app-tv* HDMI-A-1:1")
	if err := k.d.SetScreens(t.Context(), ScreensRequest{Control: "HDMI-A-1"}); err != nil {
		t.Fatal(err)
	}
	k.is(t, "eDP-1:app-tv HDMI-A-1:1*")
	k.show(t, "app-clock")
	k.is(t, "eDP-1:app-tv HDMI-A-1:app-clock*")
	k.unplug("HDMI-A-1")
	k.arrange(t)
	k.is(t, "eDP-1:app-clock*")
	// The choice is kept.
	k.plug("HDMI-A-1")
	k.arrange(t)
	k.is(t, "eDP-1:home HDMI-A-1:app-clock*")
}

func TestControlFollowsAMouseAtTheOtherScreen(t *testing.T) {
	k := newDesk(t, `,"screens":"each"`)
	k.plug("eDP-1", "HDMI-A-1")
	k.arrange(t)
	k.mu.Lock()
	k.focus = "eDP-1"
	k.mu.Unlock()
	k.tell()
	if c := k.d.Snapshot(false).Screens.Control; c != "eDP-1" {
		t.Error(c)
	}
}

func TestSamePictureOnBoth(t *testing.T) {
	k := newDesk(t, "")
	k.plug("eDP-1", "HDMI-A-1")
	k.arrange(t)
	k.show(t, "app-tv")
	k.mode(t, "same")
	k.is(t, "eDP-1:1 HDMI-A-1:app-tv*")
	if m := k.d.mirrored(); !slices.Equal(m, []string{"eDP-1"}) {
		t.Errorf("mirrors %q", m)
	}
	k.unplug("HDMI-A-1")
	k.arrange(t)
	if m := k.d.mirrored(); len(m) != 0 {
		t.Errorf("still mirrors %q", m)
	}
	k.is(t, "eDP-1:app-tv*")
	k.plug("HDMI-A-1")
	k.arrange(t)
	if len(k.d.mirrored()) != 1 {
		t.Error("no mirror")
	}
	k.mode(t, "tv")
	k.is(t, "HDMI-A-1:app-tv*")
	if len(k.d.mirrored()) != 0 {
		t.Error("the mirror stayed")
	}
}

func TestSamePictureNeedsItsProgram(t *testing.T) {
	k := newDesk(t, `,"screens":"same"`)
	k.d.cfg.MirrorCommand = []string{"/nowhere/wl-mirror"}
	k.plug("eDP-1", "HDMI-A-1")
	k.arrange(t)
	k.is(t, "HDMI-A-1:home*")
	if s := k.d.Snapshot(false).Screens; s.Mode != "tv" || slices.Contains(s.Modes, "same") {
		t.Errorf("%+v", s)
	}
	if err := k.d.SetScreens(t.Context(), ScreensRequest{Mode: "same"}); !errors.Is(err, ErrInvalid) {
		t.Error(err)
	}
}

func TestChooseWhichScreenIsTheTV(t *testing.T) {
	k := newDesk(t, "")
	k.plug("DP-1", "HDMI-A-1")
	k.arrange(t)
	k.is(t, "DP-1:home* HDMI-A-1:1")
	if err := k.d.SetScreens(t.Context(), ScreensRequest{Mode: "tv", TV: "HDMI-A-1"}); err != nil {
		t.Fatal(err)
	}
	k.is(t, "HDMI-A-1:home*")
	for _, bad := range []ScreensRequest{{Mode: "both"}, {TV: "DP-9"}, {Control: "DP-1"}} {
		if err := k.d.SetScreens(t.Context(), bad); !errors.Is(err, ErrInvalid) {
			t.Errorf("%+v: %v", bad, err)
		}
	}
}

func TestDarkTVThatDisappearsLightsNothing(t *testing.T) {
	k := newDesk(t, "")
	k.plug("eDP-1", "HDMI-A-1")
	k.arrange(t)
	if err := k.d.ScreenOff(t.Context()); err != nil {
		t.Fatal(err)
	}
	// Some TVs seem unplugged when they go to sleep.
	k.unplug("HDMI-A-1")
	k.arrange(t)
	k.is(t, "eDP-1:home(dark)*")
	k.plug("HDMI-A-1")
	k.arrange(t)
	k.is(t, "HDMI-A-1:home*")
}

func TestScreensHaveAGap(t *testing.T) {
	k := newDesk(t, "")
	k.plug("eDP-1", "HDMI-A-1")
	k.arrange(t)
	// Umbriel reads its config again for this, and then turns on what is off.
	if _, err := os.Stat(k.d.cfg.ScreensFragmentPath()); err == nil {
		t.Error("written for one screen")
	}
	k.mode(t, "each")
	b, err := os.ReadFile(k.d.cfg.StateDir + "/umbriel-screens.toml")
	if err != nil || !strings.Contains(string(b), "[output.\"HDMI-A-1\"]\nposition = [0, 0]\n") || !strings.Contains(string(b), "[output.\"eDP-1\"]\nposition = [0, 10000]\n") {
		t.Errorf("%s %v", b, err)
	}
}

func TestSoundFollowsTheTV(t *testing.T) {
	k := newDesk(t, "")
	var mu sync.Mutex
	var ran []string
	tv := `[{"id":40,"type":"x","metadata":[{"key":"default.configured.audio.sink","value":{"name":"%s"}}]},
		{"id":60,"type":"n","info":{"props":{"media.class":"Audio/Sink","node.name":"speakers"}}}%s]`
	hdmi := `,{"id":61,"type":"n","info":{"props":{"media.class":"Audio/Sink","node.name":"hdmi-stereo"}}}`
	chosen := "speakers"
	run := func(_ context.Context, argv ...string) ([]byte, error) {
		mu.Lock()
		defer mu.Unlock()
		if argv[0] == "pw-dump" {
			return fmt.Appendf(nil, tv, chosen, hdmi), nil
		}
		ran = append(ran, strings.Join(argv, " "))
		chosen = map[string]string{"60": "speakers", "61": "hdmi-stereo"}[argv[2]]
		return nil, nil
	}
	is := func(want ...string) {
		t.Helper()
		k.d.screens.soundDone.Wait()
		mu.Lock()
		defer mu.Unlock()
		if !slices.Equal(ran, want) {
			t.Errorf("ran %q", ran)
		}
		ran = nil
	}
	k.d.screens.sound.Run = run
	k.plug("eDP-1")
	k.arrange(t)
	is()
	k.plug("HDMI-A-1")
	k.arrange(t)
	is("wpctl set-default 61")
	k.mode(t, "each")
	is()
	// A new daemon knows what it did, and brings it back.
	k.start(t, k.d.cfg)
	k.d.screens.sound.Run = run
	k.tell()
	k.arrange(t)
	is()
	k.unplug("HDMI-A-1")
	k.arrange(t)
	is("wpctl set-default 60")
	if _, err := os.Stat(k.d.cfg.StateDir + "/screens.json"); err != nil {
		t.Error(err)
	}
}

func TestArrangeLoopWaitsForEventsToSettle(t *testing.T) {
	k := newDesk(t, "")
	k.plug("eDP-1")
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); k.d.arrangeLoop(ctx) }()
	defer func() { cancel(); <-done }()
	time.Sleep(20 * time.Millisecond)
	k.plug("HDMI-A-1")
	eventually(t, func() bool { k.mu.Lock(); defer k.mu.Unlock(); return !k.screens[0].Enabled })
	k.unplug("HDMI-A-1")
	eventually(t, func() bool { k.mu.Lock(); defer k.mu.Unlock(); return k.screens[0].Enabled })
}

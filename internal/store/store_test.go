package store

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/OmarDardery/oberon/internal/config"
)

// fakeSys stands for a machine. Its systems are the text of the apps file they
// were built from.
type fakeSys struct {
	current, next string
	built         string
	preview       Preview
	left          map[string]string
	evalErr       error
	activateErr   error
	onBuild       func()
	activated     []string
}

func (f *fakeSys) Evaluate(_ context.Context, dir string) (Plan, error) {
	data, err := os.ReadFile(filepath.Join(dir, "apps.json"))
	f.built = string(data)
	lock, _ := os.ReadFile(filepath.Join(dir, "flake.lock"))
	f.built += "|" + string(lock)
	return Plan{Drv: "x", Left: f.left, Packages: map[string]string{"vlc": "/nix/store/vlc.drv"}}, errors.Join(err, f.evalErr)
}
func (f *fakeSys) Preview(context.Context, Plan) (Preview, error) { return f.preview, nil }
func (f *fakeSys) Build(_ context.Context, _ Plan, _ int64, p func(float64)) (string, error) {
	if f.onBuild != nil {
		f.onBuild()
	}
	p(0.5)
	return f.built, nil
}
func (f *fakeSys) Apps(system string) (*config.Config, error) {
	c := &config.Config{Apps: map[string]config.App{}}
	apps, _, _ := strings.Cut(system, "|")
	file, err := parseApps([]byte(apps))
	for id := range file.apps {
		c.Apps[id] = config.App{ID: id, Name: strings.ToUpper(id), Installed: true}
	}
	return c, err
}
func (f *fakeSys) UpdateLock(_ context.Context, dir string) error {
	return os.WriteFile(filepath.Join(dir, "flake.lock"), []byte("new"), 0o600)
}
func (f *fakeSys) Current() string                                { return f.current }
func (f *fakeSys) Next() string                                   { return f.next }
func (f *fakeSys) SetNext(_ context.Context, system string) error { f.next = system; return nil }
func (f *fakeSys) Activate(_ context.Context, system string, boot bool) error {
	f.activated = append(f.activated, system)
	if err := f.activateErr; err != nil {
		f.activateErr = nil
		return err
	}
	if !boot {
		f.current = system
	}
	return nil
}
func (f *fakeSys) Restart(bool) error { return nil }

const byHand = `{
  "comment": "mine",
  "apps": {
    "kate": { "package": "kdePackages.kate", "name": "Editor", "order": 7 }
  }
}
`

func setup(t *testing.T) (*Service, *fakeSys) {
	t.Helper()
	dir := t.TempDir()
	flake := filepath.Join(dir, "nixos")
	os.Mkdir(flake, 0o755)
	os.WriteFile(flake+"/apps.json", []byte(byHand), 0o644)
	os.WriteFile(flake+"/flake.lock", []byte("old"), 0o644)
	sys := &fakeSys{current: byHand + "|old", next: byHand + "|old"}
	s := &Service{
		Flake: flake, File: flake + "/apps.json", State: dir + "/state", Sys: sys,
		Catalog: newCatalog([]CatalogApp{{ID: "vlc", Name: "VLC"}, {ID: "spotify", Name: "Spotify", Unfree: true}, {ID: "kdePackages.kate", Name: "Kate"}}, "x86_64-linux"),
		Log:     slog.New(slog.NewTextHandler(io.Discard, nil)),
		Free:    func() int64 { return 100 << 30 },
	}
	if err := s.Start(); err != nil {
		t.Fatal(err)
	}
	return s, sys
}

func wait(t *testing.T, s *Service) Job {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var rev int64
	for {
		st := s.Status(ctx, rev)
		if st.Job != nil && st.Job.Over() {
			return *st.Job
		}
		if ctx.Err() != nil {
			t.Fatalf("still running: %+v", st.Job)
		}
		rev = st.Rev
	}
}

func file(t *testing.T, s *Service, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(s.Flake, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// An installation adds one entry and keeps what a person wrote.
func TestInstallAndRemove(t *testing.T) {
	s, sys := setup(t)
	if _, err := s.Install("vlc", false); err != nil {
		t.Fatal(err)
	}
	if j := wait(t, s); j.Phase != "done" || j.App != "vlc" {
		t.Fatalf("%+v", j)
	}
	var got struct {
		Comment string                    `json:"comment"`
		Apps    map[string]map[string]any `json:"apps"`
	}
	if err := json.Unmarshal([]byte(file(t, s, "apps.json")), &got); err != nil {
		t.Fatal(err)
	}
	if got.Comment != "mine" || got.Apps["kate"]["name"] != "Editor" || got.Apps["kate"]["order"] != 7.0 || got.Apps["vlc"]["package"] != "vlc" {
		t.Fatalf("%+v", got)
	}
	if sys.current != sys.next || !strings.Contains(sys.current, "vlc") {
		t.Fatalf("not switched: %q", sys.current)
	}
	if st := s.Status(context.Background(), 0); st.Installed["vlc"] != "vlc" || st.Restart {
		t.Fatalf("%+v", st)
	}
	s.Install("vlc", false)
	if j := wait(t, s); !strings.Contains(j.Error, "already installed") {
		t.Fatalf("%+v", j)
	}
	if _, err := s.Remove("vlc"); err != nil {
		t.Fatal(err)
	}
	if j := wait(t, s); j.Phase != "done" || j.Name != "VLC" {
		t.Fatalf("%+v", j)
	}
	if strings.Contains(file(t, s, "apps.json"), "vlc") || !strings.Contains(file(t, s, "apps.json"), "Editor") {
		t.Fatal(file(t, s, "apps.json"))
	}
}

// Whatever goes wrong, the files and the system stay as they were.
func TestFailuresChangeNothing(t *testing.T) {
	for name, tc := range map[string]struct {
		prepare func(*Service, *fakeSys)
		want    string
	}{
		"evaluation": {func(_ *Service, f *fakeSys) { f.evalErr = failf("", "The configuration has an error") }, "has an error"},
		"compile":    {func(_ *Service, f *fakeSys) { f.preview.Build = []string{"/nix/store/vlc.drv"} }, "compile"},
		"space":      {func(_ *Service, f *fakeSys) { f.preview.Unpacked = 100 << 30 }, "enough space"},
		"left out":   {func(_ *Service, f *fakeSys) { f.left = map[string]string{"vlc": "it is marked as broken"} }, "broken"},
		"switch":     {func(_ *Service, f *fakeSys) { f.activateErr = errors.New("switch broke") }, "switch broke"},
	} {
		s, sys := setup(t)
		tc.prepare(s, sys)
		was := sys.current
		s.Install("vlc", false)
		if j := wait(t, s); j.Phase != "failed" || !strings.Contains(j.Error, tc.want) {
			t.Errorf("%s: %+v", name, j)
		}
		if file(t, s, "apps.json") != byHand || sys.current != was || sys.next != was {
			t.Errorf("%s: something changed: %q %q", name, sys.next, file(t, s, "apps.json"))
		}
		if _, err := os.Stat(s.pendingPath()); err == nil {
			t.Errorf("%s: pending.json is still there", name)
		}
	}
}

// A person who edits the file during a build keeps their edit.
func TestEditDuringBuildWins(t *testing.T) {
	s, sys := setup(t)
	sys.onBuild = func() { os.WriteFile(s.File, []byte(`{"apps":{}}`), 0o644) }
	s.Install("vlc", false)
	if j := wait(t, s); !strings.Contains(j.Error, "changed while") {
		t.Fatalf("%+v", j)
	}
	if file(t, s, "apps.json") != `{"apps":{}}` {
		t.Fatal(file(t, s, "apps.json"))
	}
}

func TestBrokenFileIsReported(t *testing.T) {
	s, _ := setup(t)
	os.WriteFile(s.File, []byte(`{"apps": {,}}`), 0o644)
	s.Install("vlc", false)
	if j := wait(t, s); !strings.Contains(j.Error, "has a mistake") {
		t.Fatalf("%+v", j)
	}
}

func TestOnlyTheCatalogCanBeInstalled(t *testing.T) {
	s, _ := setup(t)
	for _, pkg := range []string{"nope", "", "vlc; reboot", "../vlc", `"${builtins.fetchurl "x"}"`} {
		if _, err := s.Install(pkg, true); !errors.Is(err, ErrUnknown) {
			t.Errorf("%q: %v", pkg, err)
		}
	}
	if _, err := s.Install("spotify", false); err == nil || !strings.Contains(err.Error(), "licence") {
		t.Errorf("unfree without a word: %v", err)
	}
	if _, err := s.Install("spotify", true); err != nil {
		t.Fatal(err)
	}
	wait(t, s)
	if !strings.Contains(file(t, s, "apps.json"), `"allowUnfree": true`) {
		t.Error(file(t, s, "apps.json"))
	}
}

// An update changes the lock file and waits for a restart.
func TestUpdate(t *testing.T) {
	s, sys := setup(t)
	s.Update()
	if j := wait(t, s); j.Phase != "done" || !strings.Contains(j.Note, "Restart") {
		t.Fatalf("%+v", j)
	}
	if file(t, s, "flake.lock") != "new" || !s.Status(context.Background(), 0).Restart || sys.current == sys.next {
		t.Fatalf("%q %q", sys.current, sys.next)
	}
	s.Update()
	if j := wait(t, s); j.Note != "Everything is up to date." {
		t.Fatalf("%+v", j)
	}
}

// After a power cut between setting the system and writing the files, the
// files follow; before that, nothing happened.
func TestPowerCut(t *testing.T) {
	for _, reached := range []bool{true, false} {
		s, sys := setup(t)
		data, _ := json.Marshal(pending{System: "new system", Files: map[string][]byte{s.File: []byte(`{"apps":{"new":{}}}`)}})
		os.WriteFile(s.pendingPath(), data, 0o600)
		if reached {
			sys.next = "new system"
		}
		if err := s.Start(); err != nil {
			t.Fatal(err)
		}
		if got := file(t, s, "apps.json"); strings.Contains(got, "new") != reached {
			t.Errorf("reached %v: %s", reached, got)
		}
	}
}

func TestPIN(t *testing.T) {
	now := time.Now()
	p := NewPIN(filepath.Join(t.TempDir(), "s", "pin.json"))
	p.now = func() time.Time { return now }
	if p.IsSet() || p.Check("1234") == nil {
		t.Fatal("no PIN is set")
	}
	for _, bad := range []string{"123", "123456789", "12a4", ""} {
		if p.Set(bad) == nil {
			t.Errorf("accepted %q", bad)
		}
	}
	if err := p.Set("1234"); err != nil {
		t.Fatal(err)
	}
	for range pinTries {
		if err := p.Check("9999"); !errors.Is(err, ErrPIN) {
			t.Fatal(err)
		}
	}
	// Locked, also for the right one and after a restart.
	if err := NewPIN(p.path).Check("1234"); !errors.Is(err, ErrPIN) {
		t.Fatal("not locked")
	}
	now = now.Add(pinLock + time.Second)
	if err := p.Check("1234"); err != nil {
		t.Fatal(err)
	}
}

// The socket takes only its users, and needs the PIN from all but root.
func TestSocket(t *testing.T) {
	s, _ := setup(t)
	s.pin.Set("2468")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	serve := func(name string, uids ...int) *Client {
		path := filepath.Join(t.TempDir(), name)
		go s.Serve(ctx, path, uids)
		for i := 0; i < 100; i++ {
			if _, err := os.Stat(path); err == nil {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		return NewClient(path)
	}
	me := os.Getuid()
	if me == 0 {
		t.Skip("root passes both checks")
	}
	if _, err := serve("other", me+1).Status(ctx, 0); err == nil {
		t.Error("a stranger got in")
	}
	c := serve("mine", me)
	if st, err := c.Status(ctx, 0); err != nil || !st.PinSet {
		t.Fatalf("%+v %v", st, err)
	}
	var e *StatusError
	if _, err := c.Install(ctx, "vlc", false, "0000"); !errors.As(err, &e) || e.Code != 403 {
		t.Errorf("wrong PIN: %v", err)
	}
	if j, err := c.Install(ctx, "vlc", false, "2468"); err != nil || j.Name != "VLC" {
		t.Errorf("%+v %v", j, err)
	}
	wait(t, s)
}

func TestPreviewAndMeter(t *testing.T) {
	p := parsePreview(`warning: something
these 2 derivations will be built:
  /nix/store/aaa-config.drv
  /nix/store/bbb-system.drv
these 3 paths will be fetched (10.5 MiB download, 1.0 GiB unpacked):
  /nix/store/ccc-vlc
`)
	if len(p.Build) != 2 || p.Download != 11010048 || p.Unpacked != 1<<30 {
		t.Fatalf("%+v", p)
	}
	if p := parsePreview("this path will be fetched (0.0 KiB download, 5.0 KiB unpacked):\n  /nix/store/x\n"); p.Unpacked != 5120 {
		t.Fatalf("%+v", p)
	}
	m := newMeter(100 << 20)
	for _, l := range []string{
		`@nix {"action":"start","id":1,"type":101,"text":"downloading"}`,
		`@nix {"action":"start","id":2,"type":104}`,
		`@nix {"action":"result","id":1,"type":105,"fields":[52428800,104857600,0,0]}`,
		`@nix {"action":"result","id":2,"type":105,"fields":[1,2,0,0]}`,
		`@nix {"action":"msg","level":0,"msg":"error: it broke"}`,
		`noise`,
	} {
		m.line(l)
	}
	if f := m.fraction(); f < 0.499 || f > 0.501 {
		t.Errorf("fraction %v", f)
	}
	if lastError(m.log.String()) != "it broke" {
		t.Errorf("log %q", m.log.String())
	}
}

func TestCatalog(t *testing.T) {
	c := NewCatalog("x86_64-linux")
	if c.Len() < 1000 {
		t.Fatalf("only %d apps", c.Len())
	}
	top := func(q, cat string) string {
		list, _ := c.Search(q, cat, 0, 5)
		if len(list) == 0 {
			return ""
		}
		return list[0].ID
	}
	for q, want := range map[string]string{"vlc": "vlc", "VLC media": "vlc", "steam": "steam", "firefox": "firefox", "zzzz": ""} {
		if got := top(q, ""); got != want {
			t.Errorf("%q: %q", q, got)
		}
	}
	list, n := c.Search("", "", 0, 100)
	if n != len(Featured()) {
		have := map[string]bool{}
		for _, a := range list {
			have[a.ID] = true
		}
		for _, id := range Featured() {
			if !have[id] {
				t.Errorf("featured app %s is not in the catalog", id)
			}
		}
	}
	if _, n := c.Search("", Games, 0, 10); n < 100 {
		t.Errorf("%d games", n)
	}
	for _, a := range c.apps {
		if !packagePattern.MatchString(a.ID) {
			t.Errorf("ID %q", a.ID)
		}
	}
	for pkg, want := range map[string]string{"kdePackages.kate": "kate", "home": "app-home", "jellyfin-desktop": "jellyfin-desktop", "0ad": "0ad", "Foo_Bar+": "foo-bar"} {
		if got := AppID(pkg); got != want {
			t.Errorf("AppID(%q) = %q", pkg, got)
		}
	}
}

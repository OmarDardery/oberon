package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/OmarDardery/oberon/internal/config"
	"github.com/OmarDardery/oberon/internal/profile"
	"github.com/OmarDardery/oberon/internal/sock"
	"github.com/OmarDardery/oberon/internal/source"
	"github.com/OmarDardery/oberon/internal/tries"
)

// fakeSys stands for a machine. Its systems are the text of the files they
// were built from.
type fakeSys struct {
	mu            sync.Mutex // the state is read while a job runs
	current, next string
	built         string
	preview       Preview
	evalErr       error
	buildErr      error
	activateErr   error
	onBuild       func()
	activated     []string
	booted        []string // activated for the next start only
	restarts      int
	onActivate    func()
	apps          []profile.App
	pkg           string // a folder with a menu entry
	nixpkgs       string
	// The repository's newest commit, and what its config is like.
	commit  string
	plan    Plan
	offers  Offers
	lockErr error
	online  func(system string) bool
}

func (f *fakeSys) Evaluate(_ context.Context, dir string, _ []string) (Plan, error) {
	conf, err := os.ReadFile(filepath.Join(dir, "configuration.nix"))
	lock, _ := os.ReadFile(filepath.Join(dir, "flake.lock"))
	f.built = string(conf) + "|" + string(lock)
	if flake, _ := source.Read(dir); flake != nil {
		f.built = flake.Output + " at " + flake.Commit
	}
	f.plan.Drv = "x"
	return f.plan, errors.Join(err, f.evalErr)
}
func (f *fakeSys) Preview(_ context.Context, t Target) (Preview, error) { return f.preview, nil }
func (f *fakeSys) Build(_ context.Context, t Target, _ int64, p func(float64)) ([]string, error) {
	if f.onBuild != nil {
		f.onBuild()
	}
	p(0.5)
	if strings.HasPrefix(t.What, "nixpkgs#") {
		return []string{f.pkg}, f.buildErr
	}
	return []string{f.built}, f.buildErr
}
func (f *fakeSys) Apps(system string) (*config.Config, error) {
	c := &config.Config{Apps: map[string]config.App{}}
	c.Store.Nixpkgs = f.nixpkgs
	if strings.Contains(system, "vlc") {
		c.Apps["vlc"] = config.App{ID: "vlc", Package: "/nix/store/vlc"}
	}
	return c, nil
}
func (f *fakeSys) Installed() ([]profile.App, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.apps), nil
}
func (f *fakeSys) AppsVersion() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return fmt.Sprint(f.apps)
}
func (f *fakeSys) AddApp(_ context.Context, t Target, priority int) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	pkg := strings.TrimPrefix(t.What, "nixpkgs#")
	f.apps = append(f.apps, profile.App{Name: profile.ID(pkg), Package: pkg, From: "path:" + t.Nixpkgs + "?x", Priority: priority})
	return nil
}
func (f *fakeSys) RemoveApp(_ context.Context, name string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.apps = slices.DeleteFunc(f.apps, func(a profile.App) bool { return a.Name == name })
	return nil
}
func (f *fakeSys) UpgradeApps(_ context.Context, t Target, names []string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for i, a := range f.apps {
		if slices.Contains(names, a.Name) {
			f.apps[i].From = "path:" + t.Nixpkgs + "?x"
		}
	}
	return nil
}
func (f *fakeSys) UpdateLock(_ context.Context, dir string, _ []string) error {
	lock := "new"
	if text, _ := os.ReadFile(filepath.Join(dir, "flake.nix")); strings.Contains(string(text), "github:me/tv") {
		lock = `{"root":"root","nodes":{"root":{"inputs":{"config":"config"}},"config":{"original":{"type":"github","owner":"me","repo":"tv"},"locked":{"rev":"` + f.commit + `","lastModified":5}}}}`
	}
	return errors.Join(f.lockErr, os.WriteFile(filepath.Join(dir, "flake.lock"), []byte(lock), 0o600))
}
func (f *fakeSys) Offers(context.Context, string, []string) (Offers, error) { return f.offers, nil }
func (f *fakeSys) Newest(context.Context, string, []string) (string, error) {
	return f.commit, f.lockErr
}
func (f *fakeSys) Online(context.Context) bool {
	return f.online == nil || f.online(f.current)
}
func (f *fakeSys) Current() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.current
}
func (f *fakeSys) Next() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.next
}
func (f *fakeSys) SetNext(_ context.Context, system string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.next = system
	return nil
}
func (f *fakeSys) Activate(_ context.Context, system string, boot bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.activated = append(f.activated, system)
	if boot {
		f.booted = append(f.booted, system)
	}
	if f.onActivate != nil && !boot {
		f.onActivate()
	}
	if err := f.activateErr; err != nil {
		f.activateErr = nil
		return err
	}
	if !boot {
		f.current = system
	}
	return nil
}
func (f *fakeSys) Restart(bool) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.restarts++
	return nil
}
func (f *fakeSys) restarted() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.restarts
}

func setup(t *testing.T) (*Service, *fakeSys) {
	t.Helper()
	dir := t.TempDir()
	flake := filepath.Join(dir, "nixos")
	os.Mkdir(flake, 0o755)
	os.WriteFile(flake+"/configuration.nix", []byte("mine"), 0o644)
	os.WriteFile(flake+"/flake.nix", []byte("my flake"), 0o644)
	os.WriteFile(flake+"/machine.nix", []byte("my disks"), 0o644)
	os.WriteFile(flake+"/flake.lock", []byte("old"), 0o644)
	os.MkdirAll(dir+"/pkg/share/applications", 0o755)
	os.WriteFile(dir+"/pkg/share/applications/app.desktop", []byte("[Desktop Entry]\nName=App\nExec=app\n"), 0o644)
	sys := &fakeSys{current: "mine|old", next: "mine|old", pkg: dir + "/pkg", nixpkgs: "/nix/store/one-source", plan: Plan{Oberon: true}}
	s := &Service{
		Flake: flake, State: dir + "/state", Sys: sys,
		Catalog: newCatalog([]CatalogApp{{ID: "vlc", Name: "VLC"}, {ID: "spotify", Name: "Spotify", Unfree: true}, {ID: "kdePackages.kate", Name: "Kate"}, {ID: "steam", Name: "Steam", Unfree: true}}, "x86_64-linux"),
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

func configFile(t *testing.T, s *Service, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(s.Flake, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

// Apps go into the profile, and neither the config nor the system changes.
func TestInstallAndRemove(t *testing.T) {
	s, sys := setup(t)
	before := s.Status(context.Background(), 0).Apps
	for _, pkg := range []string{"vlc", "kdePackages.kate"} {
		if _, err := s.Install(pkg, false); err != nil {
			t.Fatal(err)
		}
		if j := wait(t, s); j.Phase != "done" {
			t.Fatalf("%+v", j)
		}
	}
	if len(sys.apps) != 2 || sys.apps[1].Package != "kdePackages.kate" || sys.apps[0].Priority == sys.apps[1].Priority {
		t.Fatalf("%+v", sys.apps)
	}
	if st := s.Status(context.Background(), 0); st.Apps == before || st.Restart || len(sys.activated) != 0 {
		t.Fatalf("%+v %v", st, sys.activated)
	}
	s.Install("vlc", false)
	if j := wait(t, s); !strings.Contains(j.Error, "already installed") {
		t.Fatalf("%+v", j)
	}
	if _, err := s.Remove("vlc"); err != nil {
		t.Fatal(err)
	}
	if j := wait(t, s); j.Phase != "done" || j.Name != "VLC" || len(sys.apps) != 1 {
		t.Fatalf("%+v %+v", j, sys.apps)
	}
	if _, err := s.Remove("vlc"); !errors.Is(err, ErrUnknown) {
		t.Fatal(err)
	}
	if configFile(t, s, "configuration.nix") != "mine" || configFile(t, s, "flake.lock") != "old" {
		t.Fatal("the config changed")
	}
}

// One app of a backup that can't be had doesn't keep the others away.
func TestRestore(t *testing.T) {
	s, sys := setup(t)
	if _, err := s.Restore([]string{"vlc", "nope"}); !errors.Is(err, ErrUnknown) {
		t.Fatal(err)
	}
	s.Install("vlc", false)
	wait(t, s)
	if _, err := s.Restore([]string{"spotify", "vlc", "kdePackages.kate"}); err != nil {
		t.Fatal(err)
	}
	if j := wait(t, s); j.Phase != "failed" || j.Error != "VLC is missing: VLC is already installed." || len(sys.apps) != 3 {
		t.Fatalf("%+v %+v", j, sys.apps)
	}
}

func TestInstallFailures(t *testing.T) {
	for name, tc := range map[string]struct {
		prepare func(*fakeSys)
		want    string
	}{
		"compile":   {func(f *fakeSys) { f.preview = Preview{Drv: "/a.drv", Build: []string{"/a.drv"}} }, "compile"},
		"space":     {func(f *fakeSys) { f.preview.Unpacked = 100 << 30 }, "enough space"},
		"build":     {func(f *fakeSys) { f.buildErr = errors.New("it broke") }, "it broke"},
		"no window": {func(f *fakeSys) { f.pkg = "/nowhere" }, "no window"},
		"no flake":  {func(f *fakeSys) { f.nixpkgs = "" }, "nixpkgs"},
	} {
		s, sys := setup(t)
		tc.prepare(sys)
		s.Install("vlc", false)
		if j := wait(t, s); j.Phase != "failed" || !strings.Contains(j.Error, tc.want) || len(sys.apps) != 0 {
			t.Errorf("%s: %+v %v", name, j, sys.apps)
		}
	}
}

// Whatever goes wrong with a change of the system, the files and the system
// stay as they were.
func TestFailedUpdateChangesNothing(t *testing.T) {
	for name, tc := range map[string]struct {
		prepare func(*Service, *fakeSys)
		want    string
	}{
		"evaluation": {func(_ *Service, f *fakeSys) { f.evalErr = failf("", "The configuration has an error") }, "has an error"},
		"build":      {func(_ *Service, f *fakeSys) { f.buildErr = errors.New("it broke") }, "it broke"},
		"space":      {func(_ *Service, f *fakeSys) { f.preview.Unpacked = 100 << 30 }, "enough space"},
		"switch":     {func(_ *Service, f *fakeSys) { f.activateErr = errors.New("switch broke") }, "switch broke"},
		"edited": {func(s *Service, f *fakeSys) {
			f.onBuild = func() { os.WriteFile(s.Flake+"/flake.lock", []byte("edited"), 0o644) }
		}, "changed while"},
	} {
		s, sys := setup(t)
		tc.prepare(s, sys)
		s.Update(false)
		if j := wait(t, s); j.Phase != "failed" || !strings.Contains(j.Error, tc.want) {
			t.Errorf("%s: %+v", name, j)
		}
		if got := configFile(t, s, "flake.lock"); (got != "old" && got != "edited") || sys.current != "mine|old" || sys.next != "mine|old" {
			t.Errorf("%s: something changed: %q %q", name, sys.next, got)
		}
		if _, err := os.Stat(s.pendingPath()); err == nil {
			t.Errorf("%s: pending.json is still there", name)
		}
	}
}

func TestOnlyTheCatalogCanBeInstalled(t *testing.T) {
	s, sys := setup(t)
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
	if len(sys.apps) != 1 {
		t.Error(sys.apps)
	}
	if _, err := s.Install("steam", true); err == nil || !strings.Contains(err.Error(), "programs.steam.enable") {
		t.Errorf("steam: %v", err)
	}
}

// An update changes the lock file and waits for a restart. The apps follow to
// the new nixpkgs, and one that nobody has built yet stays.
func TestUpdate(t *testing.T) {
	s, sys := setup(t)
	sys.apps = []profile.App{{Name: "kate", Package: "kdePackages.kate", From: "path:/nix/store/one-source?x"}}
	sys.onBuild = func() { sys.nixpkgs = "/nix/store/two-source" }
	s.Update(false)
	if j := wait(t, s); j.Phase != "done" || !strings.Contains(j.Note, "Restart") {
		t.Fatalf("%+v", j)
	}
	if configFile(t, s, "flake.lock") != "new" || !s.Status(context.Background(), 0).Restart || sys.current == sys.next {
		t.Fatalf("%q %q", sys.current, sys.next)
	}
	if sys.apps[0].From != "path:/nix/store/two-source?x" {
		t.Fatalf("%+v", sys.apps)
	}
	s.Update(false)
	if j := wait(t, s); j.Note != "Everything is up to date." {
		t.Fatalf("%+v", j)
	}
	sys.nixpkgs = "/nix/store/three-source"
	sys.onBuild = nil
	sys.preview = Preview{Drv: "/a.drv", Build: []string{"/a.drv"}}
	s.Update(false)
	if j := wait(t, s); !strings.Contains(j.Note, "old version: Kate") || len(sys.apps) != 1 {
		t.Fatalf("%+v", j)
	}
}

// An app that the config brings by now leaves the profile.
func TestConfigTakesOver(t *testing.T) {
	s, sys := setup(t)
	sys.apps = []profile.App{{Name: "vlc", Package: "vlc", From: "path:/nix/store/one-source?x"}}
	if s.refreshApps(context.Background(), "with vlc", true); len(sys.apps) != 1 {
		t.Fatal("too early")
	}
	if s.refreshApps(context.Background(), "with vlc", false); len(sys.apps) != 0 {
		t.Fatal(sys.apps)
	}
}

// After a power cut between setting the system and writing the files, the
// files follow; before that, nothing happened.
func TestPowerCut(t *testing.T) {
	for _, reached := range []bool{true, false} {
		s, sys := setup(t)
		data, _ := json.Marshal(pending{System: "new system", Files: map[string][]byte{s.Flake + "/flake.lock": []byte("new")}})
		os.WriteFile(s.pendingPath(), data, 0o600)
		if reached {
			sys.next = "new system"
		}
		if err := s.Start(); err != nil {
			t.Fatal(err)
		}
		if got := configFile(t, s, "flake.lock"); strings.Contains(got, "new") != reached {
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
	for range tries.Most {
		if err := p.Check("9999"); !errors.Is(err, ErrPIN) {
			t.Fatal(err)
		}
	}
	// Locked, also for the right one and after a restart.
	if err := NewPIN(p.path).Check("1234"); !errors.Is(err, ErrPIN) {
		t.Fatal("not locked")
	}
	now = now.Add(tries.Wait + time.Second)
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
	var e *sock.StatusError
	if _, err := false, c.Do(ctx, "install", Request{Package: "vlc", PIN: "0000"}, nil); !errors.As(err, &e) || e.Code != 403 {
		t.Errorf("wrong PIN: %v", err)
	}
	var j Job
	if err := c.Do(ctx, "install", Request{Package: "vlc", PIN: "2468"}, &j); err != nil || j.Name != "VLC" {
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
	if len(c.apps) < 1000 {
		t.Fatalf("only %d apps", len(c.apps))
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
}

func TestOffline(t *testing.T) {
	const lost = "https://cache.example: Could not resolve host: cache.example"
	for log, want := range map[string]bool{
		"error: unable to download '" + lost:                                              true,
		"warning: unable to download '" + lost + "\nerror: unable to download " + lost:    true,
		"\x1b[35;1mwarning:\x1b[0m unable to download '" + lost + "\nerror: syntax error": false,
		"error: unable to download 'https://github.com/x': HTTP error 404 (Not Found)":    false,
	} {
		if offline(log) != want {
			t.Errorf("offline(%q) = %v", log, !want)
		}
	}
}

func TestStale(t *testing.T) {
	for out, want := range map[string]string{
		"warning: unable to download 'https://api.github.com/x': HTTP error 401\n\n  response body:\n\n  Bad credentials; using cached version": "failed",
		"\x1b[35;1mwarning:\x1b[0m unable to download 'https://api.github.com/x': Could not resolve host; using cached version\nupdated":        "The TV can’t reach the internet.",
		"warning: could not update local clone of Git repository 'ssh://x'; continuing with the most recent version":                            "failed",
		"warning: unable to download 'https://cache.example': Could not resolve host":                                                           "",
	} {
		log, old := stale(out)
		if old != (want != "") || old && offline(log) != strings.HasPrefix(want, "The TV") || old && lastError(log) == "" {
			t.Errorf("stale(%q) = %q, %v", out, log, old)
		}
	}
}

func TestPINWaitGrows(t *testing.T) {
	now := time.Now()
	p := NewPIN(filepath.Join(t.TempDir(), "pin.json"))
	p.now = func() time.Time { return now }
	if err := p.Set("1234"); err != nil {
		t.Fatal(err)
	}
	lock := func(wait time.Duration) {
		t.Helper()
		for range tries.Most {
			p.Check("0000")
		}
		now = now.Add(wait - time.Minute)
		if err := p.Check("1234"); err == nil {
			t.Fatalf("open before %s", wait)
		}
		now = now.Add(time.Minute + time.Second)
	}
	lock(10 * time.Minute)
	lock(20 * time.Minute)
	lock(40 * time.Minute)
	// The wait never gets longer than a day.
	f, _ := p.read()
	f.Locks = 100
	p.write(f)
	for range tries.Most {
		p.Check("0000")
	}
	now = now.Add(tries.WaitMost + time.Second)
	if err := p.Check("1234"); err != nil {
		t.Fatal("more than a day", err)
	}
	lock(10 * time.Minute) // the right PIN starts over
}

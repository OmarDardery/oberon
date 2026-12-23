package store

import (
	"context"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/OmarDardery/oberon/internal/source"
)

// connected is a TV that follows me/tv at commit one. Its systems exist as
// folders, so there is something to go back to.
func connected(t *testing.T) (*Service, *fakeSys) {
	t.Helper()
	s, sys := setup(t)
	s.Patience = 200 * time.Millisecond
	sys.commit = "one"
	if _, err := s.Connect("me/tv", false, "nixosConfigurations.tv", "one"); err != nil {
		t.Fatal(err)
	}
	if j := wait(t, s); j.Phase != "done" {
		t.Fatalf("%+v", j)
	}
	return s, sys
}

func failed(t *testing.T, s *Service, want string) {
	t.Helper()
	if j := wait(t, s); j.Phase != "failed" || !strings.Contains(j.Error, want) {
		t.Fatalf("want %q: %+v", want, j)
	}
}

func TestLook(t *testing.T) {
	s, sys := setup(t)
	sys.commit = "one"
	sys.offers = Offers{Configurations: []string{"test", "default", `ev"il`}, Modules: []string{"default"}}
	in, err := s.Look(t.Context(), "https://github.com/me/tv", false)
	if err != nil || in.Repo != "me/tv" || in.Commit != "one" || in.Best != "nixosConfigurations.default" || len(in.Outputs) != 3 {
		t.Fatalf("%+v %v", in, err)
	}
	sys.offers = Offers{}
	if _, err := s.Look(t.Context(), "me/tv", false); err == nil || !strings.Contains(err.Error(), "no NixOS config") {
		t.Fatal(err)
	}
	for log, want := range map[string]string{
		"unable to download 'https://api.github.com/x': HTTP error 404": "If it is private",
		"HTTP error 401": "Sign in again", "API rate limit exceeded": "wait",
		"error: path '«github:me/tv»/flake.nix' does not exist": "no flake.nix",
	} {
		sys.lockErr = failf(log, "it failed")
		if _, err := s.Look(t.Context(), "me/tv", false); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", log, err)
		}
	}
}

func TestConnectSyncAndDisconnect(t *testing.T) {
	s, sys := connected(t)
	if sys.current != "nixosConfigurations.tv at one" || configFile(t, s, "local/flake.nix") != "my flake" || configFile(t, s, "local/flake.lock") != "old" || configFile(t, s, "machine.nix") != "my disks" {
		t.Fatal(sys.current)
	}
	st := s.Status(t.Context(), 0)
	if st.Source == nil || st.Source.String() != "me/tv" || st.Source.Commit != "one" || !st.Local {
		t.Fatalf("%+v", st)
	}
	// Nothing new.
	if ran, err := s.SyncIfNew(t.Context()); ran || err != nil {
		t.Fatal(ran, err)
	}
	s.Update(false)
	if j := wait(t, s); j.Note != "Everything is up to date." {
		t.Fatalf("%+v", j)
	}
	// A new commit, prepared at night and then taken at once.
	sys.commit = "two"
	s.Update(true)
	if j := wait(t, s); !strings.Contains(j.Note, "Restart") || !strings.HasSuffix(sys.current, "one") || !strings.HasSuffix(sys.next, "two") {
		t.Fatalf("%+v %q %q", j, sys.current, sys.next)
	}
	if ran, err := s.SyncIfNew(t.Context()); !ran || err != nil {
		t.Fatal(ran, err)
	}
	if j := wait(t, s); j.Phase != "done" || !strings.HasSuffix(sys.current, "two") || j.Kind != "sync" {
		t.Fatalf("%+v %q", j, sys.current)
	}
	if _, err := s.Disconnect(); err != nil {
		t.Fatal(err)
	}
	if j := wait(t, s); j.Phase != "done" || sys.current != "mine|old" || configFile(t, s, "flake.nix") != "my flake" || s.Status(t.Context(), 0).Source != nil {
		t.Fatalf("%+v %q", j, sys.current)
	}
	if _, err := os.Stat(s.Flake + "/local/flake.nix"); err == nil {
		t.Error("local/flake.nix is still there")
	}
	if _, err := s.Disconnect(); err == nil {
		t.Error("disconnected twice")
	}
}

func TestConnectRefuses(t *testing.T) {
	for name, tc := range map[string]struct {
		prepare func(*Service, *fakeSys)
		want    string
	}{
		"no oberon":  {func(_ *Service, f *fakeSys) { f.plan.Oberon = false }, "screen away"},
		"disk":       {func(_ *Service, f *fakeSys) { f.plan.Devices = []string{"/dev/null", "/dev/disk/by-uuid/none"} }, "wouldn’t start: /dev/disk/by-uuid/none"},
		"newer":      {func(_ *Service, f *fakeSys) { f.commit = "two" }, "newer commit"},
		"git":        {func(s *Service, _ *fakeSys) { os.Mkdir(s.Flake+"/.git", 0o755) }, "Git repository itself"},
		"no machine": {func(s *Service, _ *fakeSys) { os.Remove(s.Flake + "/machine.nix") }, "machine.nix first"},
		"eval":       {func(_ *Service, f *fakeSys) { f.evalErr = failf("", "The configuration has an error") }, "has an error"},
	} {
		t.Run(name, func(t *testing.T) {
			s, sys := setup(t)
			sys.commit = "one"
			tc.prepare(s, sys)
			s.Connect("me/tv", false, "nixosConfigurations.tv", "one")
			failed(t, s, tc.want)
			if configFile(t, s, "flake.nix") != "my flake" || sys.next != "mine|old" || len(sys.activated) != 0 {
				t.Error("something changed")
			}
		})
	}
	s, _ := setup(t)
	for _, bad := range [][2]string{{"me", "nixosConfigurations.tv"}, {`me/tv";x="`, "nixosConfigurations.tv"}, {"me/tv", "packages.x"}, {"me/tv", `nixosModules.a";b`}} {
		if _, err := s.Connect(bad[0], false, bad[1], ""); err == nil {
			t.Error(bad)
		}
	}
}

// A config that builds but breaks the network or the home screen is undone.
func TestUnconfirmedSyncIsUndone(t *testing.T) {
	s, sys := connected(t)
	sys.commit = "two"
	sys.online = func(system string) bool { return !strings.HasSuffix(system, "two") }
	lock := configFile(t, s, "flake.lock")
	s.Update(false)
	failed(t, s, "couldn’t reach the internet any more")
	if !strings.HasSuffix(sys.current, "one") || sys.current != sys.next || configFile(t, s, "flake.lock") != lock || s.Status(t.Context(), 0).Failed == "" {
		t.Fatal(sys.current, sys.next)
	}
	// Offline before means nothing about the config.
	sys.online = func(string) bool { return false }
	s.Update(false)
	if j := wait(t, s); j.Phase != "done" || s.Status(t.Context(), 0).Failed != "" {
		t.Fatalf("%+v", j)
	}
	// The home screen was there and stays away.
	sys.online = nil
	sys.commit = "three"
	s.mu.Lock()
	s.seen = time.Now()
	s.mu.Unlock()
	s.Update(false)
	failed(t, s, "home screen didn’t come back")
	// And one that asks again is fine.
	s.mu.Lock()
	s.seen = time.Now()
	s.mu.Unlock()
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	go func() {
		for ctx.Err() == nil {
			time.Sleep(5 * time.Millisecond)
			s.mu.Lock()
			s.seen = time.Now()
			s.mu.Unlock()
		}
	}()
	s.Update(false)
	if j := wait(t, s); j.Phase != "done" || !strings.HasSuffix(sys.current, "three") {
		t.Fatalf("%+v", j)
	}
}

func TestBack(t *testing.T) {
	s, sys := connected(t)
	// The systems of this test are no folders; make the old one real.
	was := t.TempDir()
	sys.current, sys.next = was, was
	sys.commit = "two"
	s.Update(false)
	if j := wait(t, s); j.Phase != "done" || !s.Status(t.Context(), 0).Back {
		t.Fatalf("%+v", j)
	}
	if _, err := s.Back(); err != nil {
		t.Fatal(err)
	}
	if j := wait(t, s); j.Phase != "done" || sys.current != was {
		t.Fatalf("%+v %q", j, sys.current)
	}
	if f, _ := source.Read(s.Flake); f.Commit != "one" {
		t.Fatalf("%+v", f)
	}
	// Neither timer brings the undone commit back; a person can.
	if ran, _ := s.SyncIfNew(t.Context()); ran {
		t.Fatal("the undone commit came back")
	}
	s.Update(true)
	if j := wait(t, s); !strings.Contains(j.Note, "undone") || sys.next != was {
		t.Fatalf("%+v", j)
	}
	sys.commit = "three"
	if ran, _ := s.SyncIfNew(t.Context()); !ran {
		t.Fatal("a newer commit was skipped too")
	}
	wait(t, s)
}

// A commit that was undone doesn't come back by itself, but a person can
// still ask for it.
func TestUnconfirmedCommitIsHeld(t *testing.T) {
	s, sys := connected(t)
	sys.commit = "two"
	sys.online = func(system string) bool { return !strings.HasSuffix(system, "two") }
	s.Update(false)
	failed(t, s, "internet")
	if ran, err := s.SyncIfNew(t.Context()); ran || err != nil {
		t.Fatal("the next look tried it again", ran, err)
	}
	s.Update(true)
	if j := wait(t, s); !strings.Contains(j.Note, "undone") || !strings.HasSuffix(sys.Next(), "one") {
		t.Fatalf("the night prepared it again: %+v %q", j, sys.Next())
	}
	s.Update(false) // Sync now
	failed(t, s, "internet")
}

// The old daemon, which answers while the switch runs, proves nothing.
func TestOldDaemonDoesNotConfirm(t *testing.T) {
	s, sys := connected(t)
	s.saw()
	sys.commit = "two"
	sys.onActivate = s.saw
	s.Update(false)
	failed(t, s, "home screen didn’t come back")
}

func TestUndoGoesToTheRunningSystem(t *testing.T) {
	s, sys := connected(t)
	lock := configFile(t, s, "flake.lock")
	sys.commit = "two"
	s.Update(true) // prepared, not running
	wait(t, s)
	sys.online = func(system string) bool { return !strings.HasSuffix(system, "two") }
	s.Update(false)
	failed(t, s, "internet")
	if !strings.HasSuffix(sys.Current(), "one") || !strings.HasSuffix(sys.Next(), "one") || configFile(t, s, "flake.lock") != lock {
		t.Fatal(sys.Current(), sys.Next(), configFile(t, s, "flake.lock"))
	}
}

// boot is the machine starting again: the next system runs, and so does a new
// service.
func boot(t *testing.T, old *Service, sys *fakeSys) *Service {
	t.Helper()
	sys.mu.Lock()
	sys.current = sys.next
	sys.mu.Unlock()
	s := &Service{Flake: old.Flake, State: old.State, Sys: sys, Catalog: old.Catalog, Log: old.Log, Free: old.Free, Patience: old.Patience}
	if err := s.Start(); err != nil {
		t.Fatal(err)
	}
	return s
}

// checked waits until the check after a start is over.
func checked(t *testing.T, s *Service) {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
		s.mu.Lock()
		running := s.running
		s.mu.Unlock()
		if !running {
			return
		}
		if time.Now().After(end) {
			t.Fatal("still checking")
		}
	}
}

// A system prepared at night is checked after it starts.
func TestNightSystemIsChecked(t *testing.T) {
	for name, tc := range map[string]struct {
		break_ func(*fakeSys)
		tv     bool // the home screen asks after the start
		kept   bool
	}{
		"fine":           {func(*fakeSys) {}, true, true},
		"no home screen": {func(*fakeSys) {}, false, false},
		"no internet": {func(f *fakeSys) {
			f.online = func(system string) bool { return !strings.HasSuffix(system, "two") }
		}, true, false},
	} {
		t.Run(name, func(t *testing.T) {
			s, sys := connected(t)
			lock := configFile(t, s, "flake.lock")
			s.saw()
			sys.commit = "two"
			s.Update(true)
			wait(t, s)
			tc.break_(sys)
			next := boot(t, s, sys)
			if tc.tv {
				time.Sleep(time.Millisecond)
				next.saw()
			}
			checked(t, next)
			if tc.kept {
				if sys.restarted() != 0 || !strings.HasSuffix(sys.Next(), "two") {
					t.Fatal(sys.restarted(), sys.Next())
				}
			} else {
				if sys.restarted() != 1 || !strings.HasSuffix(sys.Next(), "one") || configFile(t, s, "flake.lock") != lock {
					t.Fatal(sys.restarted(), sys.Next())
				}
				if ran, _ := next.SyncIfNew(t.Context()); ran {
					t.Fatal("the bad commit came back")
				}
			}
			// Once only.
			again := boot(t, next, sys)
			checked(t, again)
			if n := sys.restarted(); n > 1 {
				t.Fatal("restarted again", n)
			}
		})
	}
}

// The power went between setting the system and writing the start menu.
func TestRecoverWritesTheStartMenu(t *testing.T) {
	s, sys := setup(t)
	os.WriteFile(s.pendingPath(), []byte(`{"system":"new"}`), 0o600)
	sys.next = "new"
	if err := s.recover(); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(sys.booted, []string{"new"}) {
		t.Fatal(sys.booted)
	}
}

package store

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/OmarDardery/oberon/internal/desktop"
	"github.com/OmarDardery/oberon/internal/file"
	"github.com/OmarDardery/oberon/internal/github"
	"github.com/OmarDardery/oberon/internal/profile"
	"github.com/OmarDardery/oberon/internal/source"
)

// Service changes the machine's apps and system. It runs as root, takes only
// the few requests below, and installs only what is in the catalog.
//
// Apps go into a Nix profile of their own. The config folder is not theirs.
//
// The system changes only after a build has succeeded: the change is made in a
// copy of the config folder, the copy is built, and only then do the folder
// and the running system change. If the switch fails, both go back.
type Service struct {
	Flake   string // the config folder, such as /etc/nixos
	State   string // the service's own folder
	Catalog *Catalog
	Sys     System
	Log     *slog.Logger
	// Access is this computer's access to private repositories.
	Access *github.Access
	// Free tells the free space of the disk. Tests replace it.
	Free func() int64
	// Patience is how long the TV gets to come back after a switch.
	Patience time.Duration

	pin *PIN

	mu      sync.Mutex
	rev     int64
	job     *Job
	wake    chan struct{}
	running bool
	seen    time.Time // when the home screen last asked
	failed  string    // why the newest sync or update didn't work
}

// Job is an installation, a removal or an update, running or just finished.
type Job struct {
	ID      int64  `json:"id"`
	Kind    string `json:"kind"` // install, restore, remove, update, connect, sync, disconnect or back
	Package string `json:"package,omitempty"`
	Name    string `json:"name,omitempty"`
	// Phase is checking, downloading, applying, done or failed.
	Phase    string  `json:"phase"`
	Progress float64 `json:"progress"` // of the download, 0 to 1
	Download int64   `json:"download,omitempty"`
	// Note says in words how it ended.
	Note  string `json:"note,omitempty"`
	Error string `json:"error,omitempty"`
}

// Over reports whether the job has ended.
func (j *Job) Over() bool { return j.Phase == "done" || j.Phase == "failed" }

// Status is what the daemon shows.
type Status struct {
	Rev    int64 `json:"rev"`
	PinSet bool  `json:"pinSet"`
	Job    *Job  `json:"job,omitempty"`
	// Restart means that a new system waits for the next start.
	Restart bool `json:"restart"`
	// Apps changes when an app was installed, removed or updated.
	Apps string `json:"apps"`
	// Source is the repository that the config comes from, if it does.
	Source *source.Following `json:"source,omitempty"`
	// Local means that there is a config on this computer to go back to.
	Local bool `json:"local,omitempty"`
	// Back means that the newest change can be undone.
	Back bool `json:"back,omitempty"`
	// Failed says why the newest sync or update didn't work.
	Failed string       `json:"failed,omitempty"`
	GitHub github.State `json:"github"`
}

// Start prepares the service and finishes what a power cut interrupted.
func (s *Service) Start() error {
	s.pin = NewPIN(filepath.Join(s.State, "pin.json"))
	if s.Access == nil {
		s.Access = &github.Access{Dir: s.State}
	}
	s.Access.Changed = s.changed
	s.wake = make(chan struct{})
	s.rev = time.Now().UnixMilli() // so an old revision never looks current
	if s.Free == nil {
		s.Free = func() int64 { return freeSpace("/nix/store") }
	}
	if err := os.MkdirAll(s.State, 0o700); err != nil {
		return err
	}
	if err := s.recover(); err != nil {
		return err
	}
	s.checkStart()
	return nil
}

// Status returns the state. With since set to the last revision seen, it waits
// for a change until ctx ends.
func (s *Service) Status(ctx context.Context, since int64) Status {
	for {
		s.mu.Lock()
		rev, wake := s.rev, s.wake
		s.mu.Unlock()
		if rev != since {
			break
		}
		select {
		case <-wake:
			continue
		case <-ctx.Done():
		}
		break
	}
	s.mu.Lock()
	st := Status{Rev: s.rev}
	if s.job != nil {
		j := *s.job
		st.Job = &j
	}
	st.Failed = s.failed
	s.mu.Unlock()
	st.PinSet = s.pin.IsSet()
	st.Restart = s.Sys.Next() != s.Sys.Current()
	st.Apps = s.Sys.AppsVersion()
	st.GitHub = s.Access.State()
	st.Back = s.last() != nil
	if f, err := s.following(); err != nil {
		st.Failed = err.Error()
	} else if f != nil {
		st.Source = f
		_, err := os.Stat(filepath.Join(s.Flake, localDir, "flake.nix"))
		st.Local = err == nil
	}
	return st
}

func (s *Service) changed() {
	s.mu.Lock()
	s.changedLocked()
	s.mu.Unlock()
}

func (s *Service) changedLocked() {
	s.rev++
	close(s.wake)
	s.wake = make(chan struct{})
}

func (s *Service) update(fn func(j *Job)) {
	s.mu.Lock()
	fn(s.job)
	s.changedLocked()
	s.mu.Unlock()
}

// Errors for the HTTP side.
var (
	ErrBusy    = errors.New("another change is still running")
	ErrUnknown = errors.New("no such app in the catalog")
)

// Install starts installing an app from the catalog. unfree says that the
// person has seen that its licence is proprietary.
func (s *Service) Install(pkg string, unfree bool) (Job, error) {
	a, ok := s.Catalog.Get(pkg)
	if !ok || !packagePattern.MatchString(pkg) {
		return Job{}, ErrUnknown
	}
	if a.Config != "" {
		return Job{}, fmt.Errorf("%s changes the system itself, so it goes into the Nix config: %s", a.Name, strings.ReplaceAll(a.Config, "\n", " "))
	}
	if a.Unfree && !unfree {
		return Job{}, fmt.Errorf("%s has a proprietary licence; confirm that first", a.Name)
	}
	return s.start(Job{Kind: "install", Package: pkg, Name: a.Name}, func(ctx context.Context) (string, error) {
		return "It’s on the home screen.", s.add(ctx, a)
	})
}

// Restore starts installing several apps, for a backup. One that can't be had
// doesn't keep the others away.
func (s *Service) Restore(pkgs []string) (Job, error) {
	for _, p := range pkgs {
		if a, ok := s.Catalog.Get(p); !ok || a.Config != "" {
			return Job{}, ErrUnknown
		}
	}
	return s.start(Job{Kind: "restore", Name: "the apps"}, func(ctx context.Context) (string, error) {
		var bad []string
		for _, p := range pkgs {
			a, _ := s.Catalog.Get(p)
			s.update(func(j *Job) { j.Name, j.Phase = a.Name, "checking" })
			if err := s.add(ctx, a); err != nil {
				s.Log.Warn("an app from the backup is missing", "app", p, "err", err)
				bad = append(bad, a.Name+" is missing: "+err.Error())
			}
		}
		if len(bad) > 0 {
			return "", failf("", "%s", strings.Join(bad, " "))
		}
		return "The apps from the backup are on the home screen.", nil
	})
}

// add puts an app into the profile.
func (s *Service) add(ctx context.Context, a CatalogApp) error {
	have, err := s.Sys.Installed()
	if err != nil {
		return err
	}
	priority := 5
	for _, h := range have {
		if h.Package == a.ID {
			return failf("", "%s is already installed.", a.Name)
		}
		priority = max(priority, h.Priority)
	}
	nixpkgs, err := s.nixpkgs(s.Sys.Current())
	if err != nil {
		return err
	}
	t := Target{What: "nixpkgs#" + a.ID, Nixpkgs: nixpkgs, Unfree: a.Unfree}
	paths, err := s.fetch(ctx, t, a.Name, true)
	if err != nil {
		return err
	}
	window := false
	for _, p := range paths {
		_, err := desktop.Find(p, "")
		window = window || err == nil
	}
	if !window {
		return failf("", "%s has no window to show on a TV.", a.Name)
	}
	s.update(func(j *Job) { j.Phase, j.Progress = "applying", 1 })
	// Two apps may bring the same file. With a priority of its own each
	// can still be added: the newer one gives way.
	return s.Sys.AddApp(ctx, t, priority+1)
}

// nixpkgs is the nixpkgs that a system was built from. Apps come from the same
// one, so they share its libraries and little is downloaded.
func (s *Service) nixpkgs(system string) (string, error) {
	cfg, err := s.Sys.Apps(system)
	if err != nil {
		return "", failf(err.Error(), "This system has no Oberon in it.")
	}
	if cfg.Store.Nixpkgs == "" {
		return "", failf("", "This system isn’t built from a flake, so it isn’t clear which nixpkgs its apps come from.")
	}
	return cfg.Store.Nixpkgs, nil
}

// fetch downloads or builds a target, showing the progress in the job. With
// ready, it refuses an app that nobody has built yet: on a TV that can take
// hours, so it is not for a button to start. Unfree apps are only repacked.
func (s *Service) fetch(ctx context.Context, t Target, name string, ready bool) ([]string, error) {
	pre, err := s.Sys.Preview(ctx, t)
	if err != nil {
		var e *Error
		if errors.As(err, &e) && strings.Contains(e.Msg, "does not provide attribute") {
			return nil, failf(e.Log, "nixpkgs has no %s now.", name)
		}
		return nil, err
	}
	if ready && !t.Unfree && slices.Contains(pre.Build, pre.Drv) {
		return nil, failf("", "%s isn’t available ready-made right now, so the TV would have to compile it. Try again after the next update.", name)
	}
	if free := s.Free(); free < pre.Unpacked+1<<30 {
		return nil, failf("", "There isn’t enough space: it needs %s, and %s are free.", size(pre.Unpacked+1<<30), size(free))
	}
	s.update(func(j *Job) { j.Phase, j.Download, j.Progress = "downloading", pre.Download, 0 })
	last := 0.0
	return s.Sys.Build(ctx, t, pre.Download, func(f float64) {
		if f-last >= 0.01 || f < last {
			last = f
			s.update(func(j *Job) { j.Progress = f })
		}
	})
}

// Remove starts removing an app that was installed this way.
func (s *Service) Remove(pkg string) (Job, error) {
	have, err := s.Sys.Installed()
	if err != nil {
		return Job{}, err
	}
	i := slices.IndexFunc(have, func(a profile.App) bool { return a.Package == pkg })
	if i < 0 {
		return Job{}, ErrUnknown
	}
	return s.start(Job{Kind: "remove", Package: pkg, Name: s.nameOf(pkg)}, func(ctx context.Context) (string, error) {
		s.update(func(j *Job) { j.Phase = "applying" })
		return "Removed.", s.Sys.RemoveApp(ctx, have[i].Name)
	})
}

func (s *Service) nameOf(pkg string) string {
	if a, ok := s.Catalog.Get(pkg); ok {
		return a.Name
	}
	return pkg
}

// refreshApps brings the installed apps to the nixpkgs of a new system, so
// they go on fitting its graphics drivers. An app that can't follow stays as
// it is. It returns what to tell the person about that.
func (s *Service) refreshApps(ctx context.Context, system string, boot bool) string {
	have, err := s.Sys.Installed()
	if err != nil || len(have) == 0 {
		return ""
	}
	cfg, err := s.Sys.Apps(system)
	if err != nil {
		return ""
	}
	var up, stay []string
	unfree := false
	for _, a := range have {
		// The config brings this app itself now.
		if c, ok := cfg.App(profile.ID(a.Package)); ok && c.Package != "" {
			if boot {
				continue // not before the new system runs
			}
			if err := s.Sys.RemoveApp(ctx, a.Name); err != nil {
				s.Log.Warn("remove an app that the config brings now", "app", a.Name, "err", err)
			}
			continue
		}
		if cfg.Store.Nixpkgs == "" || strings.HasPrefix(a.From, "path:"+cfg.Store.Nixpkgs+"?") {
			continue
		}
		c, _ := s.Catalog.Get(a.Package)
		t := Target{What: "nixpkgs#" + a.Package, Nixpkgs: cfg.Store.Nixpkgs, Unfree: c.Unfree}
		if _, err := s.fetch(ctx, t, s.nameOf(a.Package), true); err != nil {
			s.Log.Warn("an app stays at its version", "app", a.Name, "err", err)
			stay = append(stay, s.nameOf(a.Package))
			continue
		}
		up = append(up, a.Name)
		unfree = unfree || c.Unfree
	}
	if len(up) > 0 {
		if err := s.Sys.UpgradeApps(ctx, Target{Nixpkgs: cfg.Store.Nixpkgs, Unfree: unfree}, up); err != nil {
			s.Log.Warn("update the apps", "err", err)
			return " The apps stay at their versions for now."
		}
	}
	if len(stay) > 0 {
		return " Still at its old version: " + strings.Join(stay, ", ") + "."
	}
	return ""
}

// Restart restarts the machine or turns it off, unless something is being
// changed.
func (s *Service) Restart(off bool) error {
	s.mu.Lock()
	busy := s.running
	s.mu.Unlock()
	if busy {
		return ErrBusy
	}
	return s.Sys.Restart(off)
}

// limit is how long one change may take.
const limit = 6 * time.Hour

func (s *Service) start(j Job, run func(context.Context) (string, error)) (Job, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.running {
		return Job{}, ErrBusy
	}
	s.running = true
	j.ID, j.Phase = time.Now().UnixMilli(), "checking"
	s.job = &j
	s.changedLocked()
	first := j
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), limit)
		defer cancel()
		s.Log.Info("started", "job", j.Kind, "package", j.Package)
		note, err := run(ctx)
		s.mu.Lock()
		s.running = false
		if err != nil {
			s.job.Phase, s.job.Error = "failed", err.Error()
			if j.Kind == "sync" || j.Kind == "update" {
				s.failed = err.Error()
			}
			var e *Error
			if errors.As(err, &e) && e.Log != "" {
				s.Log.Error("failed", "job", j.Kind, "err", err, "log", e.Log)
			} else {
				s.Log.Error("failed", "job", j.Kind, "err", err)
			}
		} else {
			s.job.Phase, s.job.Note = "done", note
			if !slices.Contains([]string{"install", "remove", "restore"}, j.Kind) {
				s.failed = ""
			}
			s.Log.Info("done", "job", j.Kind)
		}
		s.changedLocked()
		s.mu.Unlock()
	}()
	return first, nil
}

// pending says how to finish a change that was cut off between its steps.
type pending struct {
	System string            `json:"system"` // what the change leads to
	Files  map[string][]byte `json:"files"`  // what its files hold then, or null
}

func (s *Service) pendingPath() string { return filepath.Join(s.State, "pending.json") }

// recover runs at the start. If the machine starts with the new system, its
// files have to say so too.
func (s *Service) recover() error {
	_ = os.RemoveAll(filepath.Join(s.State, "work"))
	data, err := readOptional(s.pendingPath())
	if err != nil || data == nil {
		return err
	}
	var p pending
	if err := json.Unmarshal(data, &p); err == nil && p.System != "" && s.Sys.Next() == p.System {
		s.Log.Info("finishing an interrupted change")
		for path, text := range p.Files {
			if err := put(path, text); err != nil {
				return err
			}
		}
		// The start menu may not know the new system yet.
		if err := s.Sys.Activate(context.Background(), p.System, true); err != nil {
			s.Log.Error("write the start menu", "err", err)
			return nil // and try again at the next start
		}
	}
	return os.Remove(s.pendingPath())
}

// put makes a file hold data, or removes it when data is nil.
func put(path string, data []byte) error {
	if data == nil {
		if err := os.Remove(path); !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	return file.Write(path, data, 0o644)
}

// managed are the files in the config folder that the service may change.
var managed = []string{"flake.nix", "flake.lock", localDir + "/flake.nix", localDir + "/flake.lock"}

// change is one change of the system.
type change struct {
	edit func(ctx context.Context, dir string) error // edits a copy of the config folder
	env  []string                                    // for reading the repository
	repo bool                                        // it comes from outside, so check it more closely
	boot bool                                        // use the result from the next start on
	note string                                      // what to say when it worked
}

// change makes one change: edit a copy of the config folder, build it, check
// it, then put both in place.
func (s *Service) change(ctx context.Context, c change) (string, error) {
	flake, err := filepath.EvalSymlinks(s.Flake)
	if err != nil {
		return "", failf("", "There is no Nix config in %s.", s.Flake)
	}
	before, after := map[string][]byte{}, map[string][]byte{}
	for _, f := range managed {
		if before[filepath.Join(flake, f)], err = readOptional(filepath.Join(flake, f)); err != nil {
			return "", err
		}
	}
	work := filepath.Join(s.State, "work")
	if err := os.RemoveAll(work); err != nil {
		return "", err
	}
	defer os.RemoveAll(work)
	if err := copyTree(flake, work); err != nil {
		return "", err
	}
	if err := c.edit(ctx, work); err != nil {
		return "", err
	}
	plan, err := s.Sys.Evaluate(ctx, work, c.env)
	if err != nil {
		return "", err
	}
	if err := CheckPlan(plan, nil); err != nil {
		return "", err
	}
	paths, err := s.fetch(ctx, Target{What: plan.Drv + "^out"}, "The system", false)
	if err != nil {
		return "", err
	}
	system := paths[0]
	if _, err := s.Sys.Apps(system); err != nil {
		return "", failf(err.Error(), "The new system has no Oberon in it. Check the config in %s.", s.Flake)
	}

	// From here on the machine changes. Someone may have edited the files
	// meanwhile; their version wins.
	for _, name := range managed {
		f := filepath.Join(flake, name)
		if now, err := readOptional(f); err != nil || !bytes.Equal(now, before[f]) {
			return "", failf("", "%s changed while this was running. Try again.", name)
		}
		now, err := readOptional(filepath.Join(work, name))
		if err != nil {
			return "", err
		}
		if !bytes.Equal(now, before[f]) {
			after[f] = now
		}
	}
	s.update(func(j *Job) { j.Phase, j.Progress = "applying", 1 })
	if len(after) == 0 && system == s.Sys.Next() && (c.boot || system == s.Sys.Current()) {
		return "Everything is up to date." + s.refreshApps(ctx, system, c.boot), nil
	}
	note, err := s.apply(ctx, system, before, after, c)
	if err != nil {
		return "", err
	}
	return note + s.refreshApps(ctx, system, c.boot), nil
}

// apply puts a built system and its files in place, and takes both back if
// the machine can't switch to it.
func (s *Service) apply(ctx context.Context, system string, before, after map[string][]byte, c change) (string, error) {
	// Don't stop halfway because of the time limit.
	ctx = context.WithoutCancel(ctx)
	old := s.Sys.Current()
	var was proof
	if c.repo || c.boot {
		was = s.proof(ctx)
	}
	// The files that go with the running system, to go back to. After a
	// system was prepared for the next start, its trial has them.
	files := map[string][]byte{}
	for f := range after {
		files[f] = before[f]
	}
	if t := s.trial(); t != nil && t.Old == old {
		maps.Copy(files, t.Files)
	}
	since := time.Now()
	data, _ := json.Marshal(pending{System: system, Files: after})
	if err := file.Write(s.pendingPath(), data, 0o600); err != nil {
		return "", err
	}
	defer os.Remove(s.pendingPath())
	keep := false
	defer func() {
		if !keep {
			_ = os.Remove(s.trialPath())
		}
	}()
	if system != old {
		if err := s.saveTrial(trial{System: system, Old: old, Files: files, TV: was.tv, Online: was.online}); err != nil {
			return "", err
		}
	}
	if err := s.Sys.SetNext(ctx, system); err != nil {
		return "", err
	}
	for f, text := range after {
		if err := put(f, text); err != nil {
			return "", errors.Join(err, s.undo(ctx, old, files, false))
		}
	}
	err := s.Sys.Activate(ctx, system, c.boot)
	var units failedUnits
	if errors.As(err, &units) {
		s.Log.Warn("some units failed after the switch", "log", string(units))
		err = nil
	}
	if err == nil && c.repo && !c.boot {
		// The daemon from before the switch still answers for a moment.
		settle := min(10*time.Second, s.patience()/4)
		if err = s.confirm(ctx, was, time.Now().Add(settle)); err != nil {
			s.hold() // while the files still say which commit it was
		}
	}
	if err != nil {
		if undo := s.undo(ctx, old, files, false); undo != nil {
			s.Log.Error("undo", "err", undo)
		}
		return "", err
	}
	if data, err := json.Marshal(last{System: old, Files: files, Time: since}); err == nil && old != system {
		_ = file.Write(s.lastPath(), data, 0o600)
	}
	_ = os.Remove(s.heldPath())
	keep = c.boot && system != old
	return c.note, nil
}

// undo puts the files back and goes to the old system: now, or with boot from
// the next start.
func (s *Service) undo(ctx context.Context, old string, files map[string][]byte, boot bool) error {
	s.Log.Warn("going back to the system before the change")
	var errs []error
	for f, text := range files {
		errs = append(errs, put(f, text))
	}
	if old != "" {
		errs = append(errs, s.Sys.SetNext(ctx, old), s.Sys.Activate(ctx, old, boot))
	}
	return errors.Join(errs...)
}

func size(n int64) string {
	if n >= 1<<30 {
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	}
	return fmt.Sprintf("%d MB", n>>20)
}

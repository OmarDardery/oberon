package store

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/OmarDardery/oberon/internal/config"
)

// Service changes the machine's apps. It runs as root, takes only the few
// requests below, and installs only what is in the catalog.
//
// Nothing changes until a build has succeeded: the change is made in a copy of
// the config folder, the copy is built, and only then do the apps file, the
// lock file and the running system change. If the switch fails, all three go
// back.
type Service struct {
	Flake   string // the config folder, such as /etc/nixos
	File    string // the apps file in it
	State   string // the service's own folder
	Catalog *Catalog
	Sys     System
	Log     *slog.Logger
	// Free tells the free space of the disk. Tests replace it.
	Free func() int64

	pin *PIN

	mu      sync.Mutex
	rev     int64
	job     *Job
	wake    chan struct{}
	running bool
}

// Job is an installation, a removal or an update, running or just finished.
type Job struct {
	ID      int64  `json:"id"`
	Kind    string `json:"kind"` // install, remove or update
	Package string `json:"package,omitempty"`
	App     string `json:"app,omitempty"` // the home screen ID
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
	// Installed maps packages in the apps file to their home screen IDs.
	Installed map[string]string `json:"installed"`
}

// Start prepares the service and finishes what a power cut interrupted.
func (s *Service) Start() error {
	s.pin = NewPIN(filepath.Join(s.State, "pin.json"))
	s.wake = make(chan struct{})
	s.rev = time.Now().UnixMilli() // so an old revision never looks current
	if s.Free == nil {
		s.Free = func() int64 { return freeSpace("/nix/store") }
	}
	if err := os.MkdirAll(s.State, 0o700); err != nil {
		return err
	}
	return s.recover()
}

// PIN is the service's PIN.
func (s *Service) PIN() *PIN { return s.pin }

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
	s.mu.Unlock()
	st.PinSet = s.pin.IsSet()
	st.Restart = s.Sys.Next() != s.Sys.Current()
	st.Installed = map[string]string{}
	if data, err := readOptional(s.File); err == nil {
		if f, err := parseApps(data); err == nil {
			for id, a := range f.apps {
				if m, ok := a.(map[string]any); ok {
					if pkg, ok := m["package"].(string); ok {
						st.Installed[pkg] = id
					}
				}
			}
		}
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
	if a.Unfree && !unfree {
		return Job{}, fmt.Errorf("%s has a proprietary licence; confirm that first", a.Name)
	}
	return s.start(Job{Kind: "install", Package: pkg, Name: a.Name}, func(ctx context.Context) (string, error) {
		return s.change(ctx, false, func(f appsFile) error {
			if id, there := f.find(pkg); there {
				return failf("", "%s is already installed, as “%s” in %s.", a.Name, id, filepath.Base(s.File))
			}
			id := f.add(a, s.taken)
			s.update(func(j *Job) { j.App = id })
			return nil
		}, func(cfg *config.Config, p Plan) error {
			s.mu.Lock()
			id := s.job.App
			s.mu.Unlock()
			if why := p.Left[id]; why != "" {
				return failf("", "%s can’t be installed: %s.", a.Name, why)
			}
			if _, ok := cfg.App(id); !ok {
				return failf(fmt.Sprint(cfg.Warnings), "%s has no window to show on a TV.", a.Name)
			}
			return nil
		}, "It’s on the home screen.")
	})
}

// taken reports whether the running system already has an app with this ID,
// from the Nix config.
func (s *Service) taken(id string) bool {
	cfg, err := s.Sys.Apps(s.Sys.Current())
	if err != nil {
		return false
	}
	a, ok := cfg.App(id)
	return ok && !a.Installed
}

// Remove starts removing an app that is in the apps file.
func (s *Service) Remove(id string) (Job, error) {
	data, err := readOptional(s.File)
	if err != nil {
		return Job{}, err
	}
	f, err := parseApps(data)
	if err != nil {
		return Job{}, s.badFile(err)
	}
	if _, ok := f.apps[id]; !ok {
		return Job{}, ErrUnknown
	}
	name := id
	if cfg, err := s.Sys.Apps(s.Sys.Current()); err == nil {
		if a, ok := cfg.App(id); ok {
			name = a.Name
		}
	}
	return s.start(Job{Kind: "remove", App: id, Name: name}, func(ctx context.Context) (string, error) {
		return s.change(ctx, false, func(f appsFile) error {
			delete(f.apps, id)
			return nil
		}, nil, "Removed.")
	})
}

// Update starts fetching newer versions of everything. They are used from the
// next start on.
func (s *Service) Update() (Job, error) {
	return s.start(Job{Kind: "update", Name: "Updates"}, func(ctx context.Context) (string, error) {
		return s.change(ctx, true, nil, nil, "The update is ready. Restart the TV to use it.")
	})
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
		s.Log.Info("started", "job", j.Kind, "package", j.Package, "app", j.App)
		note, err := run(ctx)
		s.mu.Lock()
		s.running = false
		if err != nil {
			s.job.Phase, s.job.Error = "failed", err.Error()
			var e *Error
			if errors.As(err, &e) && e.Log != "" {
				s.Log.Error("failed", "job", j.Kind, "err", err, "log", e.Log)
			} else {
				s.Log.Error("failed", "job", j.Kind, "err", err)
			}
		} else {
			s.job.Phase, s.job.Note = "done", note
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
	Files  map[string][]byte `json:"files"`  // what its files hold then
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
			if err := writeFile(path, text, 0o644); err != nil {
				return err
			}
		}
	}
	return os.Remove(s.pendingPath())
}

func (s *Service) badFile(err error) error {
	return failf(err.Error(), "%s has a mistake: %v. Fix or remove it, then try again.", s.File, err)
}

// change makes one change: edit the apps file or, with lock, update the
// inputs; build; check; then put it in place.
func (s *Service) change(ctx context.Context, lock bool, edit func(appsFile) error, verify func(*config.Config, Plan) error, note string) (string, error) {
	flake, err := filepath.EvalSymlinks(s.Flake)
	if err != nil {
		return "", failf("", "There is no Nix config in %s.", s.Flake)
	}
	file := s.File
	if rel, err := filepath.Rel(s.Flake, s.File); err == nil && filepath.IsLocal(rel) {
		file = filepath.Join(flake, rel)
	}
	rel, err := filepath.Rel(flake, file)
	if err != nil || !filepath.IsLocal(rel) {
		return "", failf("", "%s must be inside %s.", s.File, s.Flake)
	}
	lockFile := filepath.Join(flake, "flake.lock")
	before := map[string][]byte{}
	for _, f := range []string{file, lockFile} {
		if before[f], err = readOptional(f); err != nil {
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
	if edit != nil {
		f, err := parseApps(before[file])
		if err != nil {
			return "", s.badFile(err)
		}
		if err := edit(f); err != nil {
			return "", err
		}
		if err := os.WriteFile(filepath.Join(work, rel), f.bytes(), 0o600); err != nil {
			return "", err
		}
	}
	if lock {
		if err := s.Sys.UpdateLock(ctx, work); err != nil {
			return "", err
		}
	}

	plan, err := s.Sys.Evaluate(ctx, work)
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	id, pkg := s.job.App, s.job.Package
	s.mu.Unlock()
	if why := plan.Left[id]; why != "" && pkg != "" {
		return "", failf("", "%s can’t be installed: %s.", s.name(), why)
	}
	pre, err := s.Sys.Preview(ctx, plan)
	if err != nil {
		return "", err
	}
	// Building a free app here means that nobody has built it yet. On a TV
	// that can take hours, so it is not for a button to start. Unfree apps
	// are only repacked.
	if a, _ := s.Catalog.Get(pkg); pkg != "" && !a.Unfree && slices.Contains(pre.Build, plan.Packages[id]) {
		return "", failf("", "%s isn’t available ready-made right now, so the TV would have to compile it. Try again after the next update.", a.Name)
	}
	if free := s.Free(); free < pre.Unpacked+1<<30 {
		return "", failf("", "There isn’t enough space: it needs %s, and %s are free.", size(pre.Unpacked+1<<30), size(free))
	}
	s.update(func(j *Job) { j.Phase, j.Download = "downloading", pre.Download })
	last := 0.0
	system, err := s.Sys.Build(ctx, plan, pre.Download, func(f float64) {
		if f-last >= 0.01 || f < last {
			last = f
			s.update(func(j *Job) { j.Progress = f })
		}
	})
	if err != nil {
		return "", err
	}
	cfg, err := s.Sys.Apps(system)
	if err != nil {
		return "", failf(err.Error(), "The new system has no Oberon in it. Check the config in %s.", s.Flake)
	}
	if verify != nil {
		if err := verify(cfg, plan); err != nil {
			return "", err
		}
	}

	// From here on the machine changes. Someone may have edited the files
	// meanwhile; their version wins.
	for f, old := range before {
		if now, err := readOptional(f); err != nil || !bytes.Equal(now, old) {
			return "", failf("", "%s changed while this was running. Try again.", filepath.Base(f))
		}
	}
	after := map[string][]byte{}
	for f, old := range before {
		r, _ := filepath.Rel(flake, f)
		if now, err := readOptional(filepath.Join(work, r)); err == nil && now != nil && !bytes.Equal(now, old) {
			after[f] = now
		}
	}
	s.update(func(j *Job) { j.Phase, j.Progress = "applying", 1 })
	if lock && system == s.Sys.Next() && len(after) == 0 {
		return "Everything is up to date.", nil
	}
	return s.apply(ctx, system, before, after, lock, note)
}

func (s *Service) name() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.job.Name
}

// apply puts a built system and its files in place, and takes both back if
// the machine can't switch to it.
func (s *Service) apply(ctx context.Context, system string, before, after map[string][]byte, boot bool, note string) (string, error) {
	// Don't stop halfway because of the time limit.
	ctx = context.WithoutCancel(ctx)
	old := s.Sys.Next()
	data, _ := json.Marshal(pending{System: system, Files: after})
	if err := writeFile(s.pendingPath(), data, 0o600); err != nil {
		return "", err
	}
	defer os.Remove(s.pendingPath())
	if err := s.Sys.SetNext(ctx, system); err != nil {
		return "", err
	}
	for f, text := range after {
		if err := writeFile(f, text, 0o644); err != nil {
			return "", errors.Join(err, s.undo(ctx, old, before, after))
		}
	}
	err := s.Sys.Activate(ctx, system, boot)
	var units failedUnits
	if errors.As(err, &units) {
		s.Log.Warn("some units failed after the switch", "log", string(units))
		return note, nil
	}
	if err != nil {
		if undo := s.undo(ctx, old, before, after); undo != nil {
			s.Log.Error("undo", "err", undo)
		}
		return "", err
	}
	return note, nil
}

func (s *Service) undo(ctx context.Context, old string, before, after map[string][]byte) error {
	s.Log.Warn("going back to the system before the change")
	var errs []error
	for f := range after {
		if before[f] == nil {
			errs = append(errs, os.Remove(f))
			continue
		}
		errs = append(errs, writeFile(f, before[f], 0o644))
	}
	if old != "" {
		errs = append(errs, s.Sys.SetNext(ctx, old), s.Sys.Activate(ctx, old, false))
	}
	return errors.Join(errs...)
}

func size(n int64) string {
	if n >= 1<<30 {
		return fmt.Sprintf("%.1f GB", float64(n)/(1<<30))
	}
	return fmt.Sprintf("%d MB", n>>20)
}

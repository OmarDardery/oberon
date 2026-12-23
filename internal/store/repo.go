package store

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/OmarDardery/oberon/internal/file"
	"github.com/OmarDardery/oberon/internal/github"
	"github.com/OmarDardery/oberon/internal/source"
)

// A computer can take its config from a repository on GitHub, see package
// source. This file connects it, keeps it current, and goes back when the new
// system doesn't do.

// Info says what a repository has to offer.
type Info struct {
	Repo    string   `json:"repo"`
	Ref     string   `json:"ref,omitempty"`
	Key     bool     `json:"key,omitempty"`
	Commit  string   `json:"commit"`
	Date    int64    `json:"date"`
	Outputs []string `json:"outputs"`
	// Best is the output to suggest.
	Best string `json:"best"`
}

// Look reads a repository without changing anything.
func Look(ctx context.Context, sys System, access *github.Access, repo string, key bool) (Info, error) {
	r, err := source.Parse(repo)
	if err != nil {
		return Info{}, err
	}
	r.Key = key
	env, err := access.Env(ctx, r.Owner, r.Key)
	if err != nil {
		return Info{}, err
	}
	dir, err := os.MkdirTemp("", "oberon-look")
	if err != nil {
		return Info{}, err
	}
	defer os.RemoveAll(dir)
	if err := os.WriteFile(filepath.Join(dir, "flake.nix"), []byte(source.LookFlake(r)), 0o600); err != nil {
		return Info{}, err
	}
	if err := sys.UpdateLock(ctx, dir, env); err != nil {
		return Info{}, Explain(err, r, access)
	}
	f, err := source.ReadLock(dir)
	if err != nil {
		return Info{}, err
	}
	has, err := sys.Offers(ctx, dir, env)
	if err != nil {
		return Info{}, Explain(err, r, access)
	}
	in := Info{Repo: r.String(), Ref: r.Ref, Key: r.Key, Commit: f.Commit, Date: f.Date}
	for _, n := range has.Configurations {
		in.Outputs = append(in.Outputs, "nixosConfigurations."+n)
	}
	for _, n := range has.Modules {
		in.Outputs = append(in.Outputs, "nixosModules."+n)
	}
	in.Outputs = slices.DeleteFunc(in.Outputs, func(o string) bool { return source.CheckOutput(o) != nil })
	if len(in.Outputs) == 0 {
		return in, failf("", "%s has no NixOS config in its flake.nix: neither nixosConfigurations nor nixosModules.", r)
	}
	in.Best = in.Outputs[0]
	if d := "nixosConfigurations.default"; slices.Contains(in.Outputs, d) {
		in.Best = d
	}
	return in, nil
}

// Explain says what GitHub's answers mean. Nix prints them as they come.
func Explain(err error, r source.Repo, access *github.Access) error {
	var e *Error
	if !errors.As(err, &e) {
		return err
	}
	has := func(parts ...string) bool {
		return slices.ContainsFunc(parts, func(p string) bool { return strings.Contains(e.Log, p) })
	}
	switch {
	case offline(e.Log):
	case r.Key && has("Host key verification failed"):
		return failf(e.Log, "The server that answered isn’t GitHub, so the TV stopped there.")
	case r.Key && !has("couldn't find remote ref", "revspec '") && has("Permission denied (publickey)", "Repository not found", "Failed to fetch git repository"):
		return failf(e.Log, "GitHub doesn’t let this TV’s key read %s. Add the key to that repository, under Settings › Deploy keys.", r)
	case has("HTTP error 401", "Bad credentials"):
		return failf(e.Log, "%s.", access.Ended())
	case has("rate limit"):
		return failf(e.Log, "GitHub asks the TV to wait: too many requests from this network. Try again in an hour, or sign in.")
	case has("HTTP error 404", "HTTP error 403") && access.State().User != "":
		return failf(e.Log, "GitHub finds no %s that this sign-in may read. Check the name, and that the repository is picked for the app on GitHub.", r)
	case has("HTTP error 404", "HTTP error 403"):
		return failf(e.Log, "GitHub finds no %s. Check the name. If it is private, sign in first.", r)
	case has("HTTP error 422", "couldn't find remote ref", "revspec '"):
		return failf(e.Log, "%s has no branch “%s”.", r, r.Ref)
	case has("flake.nix' does not exist", "flake.nix\" does not exist"):
		return failf(e.Log, "%s has no flake.nix.", r)
	}
	return err
}

func (s *Service) following() (*source.Following, error) {
	dir, err := filepath.EvalSymlinks(s.Flake)
	if err != nil {
		return nil, nil
	}
	return source.Read(dir)
}

func (s *Service) heldPath() string { return filepath.Join(s.State, "held") }

// Look reads a repository.
func (s *Service) Look(ctx context.Context, repo string, key bool) (Info, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	return Look(ctx, s.Sys, s.Access, repo, key)
}

const localDir = "local"

// Connect starts taking the config from a repository. commit is the one that the
// person saw, and must still be the newest.
func (s *Service) Connect(repo string, key bool, output, commit string) (Job, error) {
	r, err := source.Parse(repo)
	if err != nil {
		return Job{}, err
	}
	r.Key = key
	if err := source.CheckOutput(output); err != nil {
		return Job{}, err
	}
	return s.start(Job{Kind: "connect", Name: r.String()}, func(ctx context.Context) (string, error) {
		env, err := s.Access.Env(ctx, r.Owner, r.Key)
		if err != nil {
			return "", err
		}
		return s.change(ctx, change{
			edit: func(ctx context.Context, dir string) error {
				if _, err := os.Lstat(filepath.Join(s.Flake, ".git")); err == nil {
					return failf("", "%s is a Git repository itself, so the TV leaves its files alone. Pull there instead.", s.Flake)
				}
				if _, err := os.Stat(filepath.Join(dir, "machine.nix")); err != nil {
					return failf("", "Put what belongs only to this computer, such as its disks, into %s/machine.nix first. See docs/github.md.", s.Flake)
				}
				if old, err := source.Read(dir); err != nil || old == nil {
					// The way back to the config on this computer.
					if err := os.MkdirAll(filepath.Join(dir, localDir), 0o755); err != nil {
						return err
					}
					for _, f := range []string{"flake.nix", "flake.lock"} {
						if err := os.Rename(filepath.Join(dir, f), filepath.Join(dir, localDir, f)); err != nil && !errors.Is(err, os.ErrNotExist) {
							return err
						}
					}
				}
				if err := os.WriteFile(filepath.Join(dir, "flake.nix"), []byte(source.Flake(r, output)), 0o600); err != nil {
					return err
				}
				if err := s.Sys.UpdateLock(ctx, dir, env); err != nil {
					return Explain(err, r, s.Access)
				}
				f, err := source.ReadLock(dir)
				if err != nil {
					return err
				}
				if commit != "" && f.Commit != commit {
					return failf("", "%s has a newer commit than the one you looked at. Look again.", r)
				}
				return nil
			},
			env: env, repo: true,
			note: "The TV’s config comes from " + r.String() + " now.",
		})
	})
}

// Disconnect goes back to the config on this computer.
func (s *Service) Disconnect() (Job, error) {
	f, err := s.following()
	if err != nil {
		return Job{}, err
	}
	if f == nil {
		return Job{}, errors.New("this TV’s config doesn’t come from GitHub")
	}
	if _, err := os.Stat(filepath.Join(s.Flake, localDir, "flake.nix")); err != nil {
		return Job{}, fmt.Errorf("there is no config on this TV to go back to; %s/%s/flake.nix would be it", s.Flake, localDir)
	}
	return s.start(Job{Kind: "disconnect", Name: f.String()}, func(ctx context.Context) (string, error) {
		return s.change(ctx, change{
			edit: func(_ context.Context, dir string) error {
				for _, f := range []string{"flake.nix", "flake.lock"} {
					if err := os.Rename(filepath.Join(dir, localDir, f), filepath.Join(dir, f)); err != nil && !errors.Is(err, os.ErrNotExist) {
						return err
					}
				}
				return nil
			},
			repo: true, note: "The TV uses the config in " + s.Flake + " again.",
		})
	})
}

// Update starts fetching newer versions: of the repository when the config comes
// from there, and otherwise of everything. later leaves the result for the next
// start, as an update of everything always does.
func (s *Service) Update(later bool) (Job, error) {
	f, err := s.following()
	if err != nil {
		return Job{}, err
	}
	if f == nil {
		return s.start(Job{Kind: "update", Name: "Updates"}, func(ctx context.Context) (string, error) {
			return s.change(ctx, change{
				edit: func(ctx context.Context, dir string) error { return s.Sys.UpdateLock(ctx, dir, nil) },
				boot: true,
				note: "The update is ready. Restart the TV to use it.",
			})
		})
	}
	return s.start(Job{Kind: "sync", Name: f.String()}, func(ctx context.Context) (string, error) {
		env, err := s.Access.Env(ctx, f.Owner, f.Key)
		if err != nil {
			return "", err
		}
		c := change{
			edit: func(ctx context.Context, dir string) error {
				if err := s.Sys.UpdateLock(ctx, dir, env); err != nil {
					return Explain(err, f.Repo, s.Access)
				}
				if held, _ := os.ReadFile(s.heldPath()); later && len(held) > 0 {
					if now, err := source.ReadLock(dir); err == nil && now.Commit == string(held) {
						return errHeld
					}
				}
				return nil
			},
			env: env, repo: true, boot: later,
			note: "The TV uses the newest config from GitHub.",
		}
		if later {
			c.note = "The newest config from GitHub is ready. Restart the TV to use it."
		}
		note, err := s.change(ctx, c)
		if errors.Is(err, errHeld) {
			return "Nothing newer than the commit that was undone here.", nil
		}
		return note, err
	})
}

var errHeld = errors.New("this commit was undone here")

// SyncIfNew is for a timer that looks every few minutes: it starts a sync only
// when the repository has a commit that isn't in use, and says whether it did.
func (s *Service) SyncIfNew(ctx context.Context) (bool, error) {
	f, err := s.following()
	if err != nil || f == nil {
		return false, err
	}
	env, err := s.Access.Env(ctx, f.Owner, f.Key)
	if err != nil {
		return false, err
	}
	newest, err := s.Sys.Newest(ctx, f.URL(), env)
	if err != nil {
		return false, Explain(err, f.Repo, s.Access)
	}
	held, _ := os.ReadFile(s.heldPath())
	if newest == string(held) || (newest == f.Commit && s.Sys.Next() == s.Sys.Current()) {
		return false, nil
	}
	_, err = s.Update(false)
	return err == nil, err
}

// last is the state before the newest change, to go back to.
type last struct {
	System string            `json:"system"`
	Files  map[string][]byte `json:"files"`
	Time   time.Time         `json:"time"`
}

func (s *Service) lastPath() string { return filepath.Join(s.State, "last.json") }

func (s *Service) last() *last {
	data, err := os.ReadFile(s.lastPath())
	var l last
	if err != nil || json.Unmarshal(data, &l) != nil {
		return nil
	}
	if _, err := os.Stat(l.System); err != nil {
		return nil // cleaned up since
	}
	return &l
}

// Back starts going back to the system and the config files from before the
// newest change. Doing it twice undoes it.
func (s *Service) Back() (Job, error) {
	l := s.last()
	if l == nil {
		return Job{}, errors.New("there is no earlier version to go back to")
	}
	left, _ := s.following()
	return s.start(Job{Kind: "back", Name: "the version before"}, func(ctx context.Context) (string, error) {
		s.update(func(j *Job) { j.Phase = "applying" })
		before := map[string][]byte{}
		for f := range l.Files {
			var err error
			if before[f], err = readOptional(f); err != nil {
				return "", err
			}
		}
		note, err := s.apply(ctx, l.System, before, l.Files, change{repo: true, note: "The TV uses the version from before."})
		if err != nil {
			return "", err
		}
		if now, _ := s.following(); left != nil && (now == nil || now.Commit != left.Commit) {
			// Or the next automatic sync would bring it straight back.
			err = file.Write(s.heldPath(), []byte(left.Commit), 0o600)
		}
		return note, err
	})
}

// CheckPlan refuses a system that this computer couldn't start, or that would
// take the TV and this service away. ours are devices that the caller takes care
// of.
func CheckPlan(p Plan, ours []string) error {
	if !p.Oberon {
		return failf("", "This config would take the TV’s screen away: it has no Oberon in it, or has it or its app store turned off. Import oberon.nixosModules.default and set programs.oberon.enable = true.")
	}
	var missing []string
	for _, d := range p.Devices {
		if _, err := os.Stat(d); err != nil && !slices.Contains(ours, d) && !slices.Contains(missing, d) {
			missing = append(missing, d)
		}
	}
	if len(missing) > 0 {
		return failf("", "This config needs a disk that this computer doesn’t have, so it wouldn’t start: %s. Take it out of the config, or give it the option “nofail”.", strings.Join(missing, ", "))
	}
	return nil
}

// proof is what shows that the TV works.
type proof struct{ tv, online bool }

func (s *Service) proof(ctx context.Context) proof {
	s.mu.Lock()
	seen := s.seen
	s.mu.Unlock()
	return proof{tv: time.Since(seen) < time.Minute, online: s.Sys.Online(ctx)}
}

// patience is how long the TV gets to come back.
func (s *Service) patience() time.Duration { return cmp.Or(s.Patience, 3*time.Minute) }

// confirm waits until what worked before a switch works again: the home screen
// asks this service for news, and GitHub can be reached. A config that breaks
// either could not be mended from outside, so it is undone.
func (s *Service) confirm(ctx context.Context, was proof, since time.Time) error {
	patience := s.patience()
	for end := time.Now().Add(patience); ; {
		s.changed() // so the home screen asks again at once
		time.Sleep(min(2*time.Second, patience/10))
		s.mu.Lock()
		tv := !was.tv || s.seen.After(since)
		s.mu.Unlock()
		online := !was.online || s.Sys.Online(ctx)
		switch {
		case tv && online:
			return nil
		case time.Now().Before(end):
		case !tv:
			return failf("", "With the new config the home screen didn’t come back, so the TV went back to the one before.")
		default:
			return failf("", "With the new config the TV couldn’t reach the internet any more, so it went back to the one before.")
		}
	}
}

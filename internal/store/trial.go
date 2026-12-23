package store

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"time"

	"github.com/OmarDardery/oberon/internal/file"
)

// trial is a new system that hasn't shown yet that the TV works with it. It is
// kept on the disk, so that a system which the machine only starts later, or
// whose check was cut off, is checked after it has started.
type trial struct {
	System string            `json:"system"`
	Old    string            `json:"old"`   // the system that was running
	Files  map[string][]byte `json:"files"` // the config files that go with it
	TV     bool              `json:"tv"`    // what worked before
	Online bool              `json:"online"`
}

func (s *Service) trialPath() string { return filepath.Join(s.State, "trial.json") }

func (s *Service) trial() *trial {
	data, err := os.ReadFile(s.trialPath())
	var t trial
	if err != nil || json.Unmarshal(data, &t) != nil {
		return nil
	}
	return &t
}

func (s *Service) saveTrial(t trial) error {
	data, _ := json.Marshal(t)
	return file.Write(s.trialPath(), data, 0o600)
}

// hold keeps the automatic syncs away from the commit that the config folder
// is at, because the TV didn't work with it.
func (s *Service) hold() {
	if f, _ := s.following(); f != nil {
		if err := file.Write(s.heldPath(), []byte(f.Commit), 0o600); err != nil {
			s.Log.Error("hold the commit back", "err", err)
		}
	}
}

// checkStart runs at the start: if the machine has started with a system that
// is still on trial, it has a few minutes to show that it works.
func (s *Service) checkStart() {
	t := s.trial()
	switch {
	case t == nil:
	case s.Sys.Current() == t.System:
		s.running = true // nothing else changes the system meanwhile
		go s.tryOut(*t, time.Now())
	case s.Sys.Next() != t.System:
		_ = os.Remove(s.trialPath()) // something else took its place
	}
}

// tryOut goes back to the system from before, and restarts once, if the home
// screen or the internet doesn't come.
func (s *Service) tryOut(t trial, since time.Time) {
	ctx := context.Background()
	err := s.confirm(ctx, proof{tv: t.TV, online: t.Online}, since)
	if err != nil {
		s.Log.Error("the new system doesn't do", "err", err)
		s.hold()
		if err = s.undo(ctx, t.Old, t.Files, true); err != nil {
			s.Log.Error("undo", "err", err)
		} else {
			_ = os.Remove(s.lastPath())
			_ = os.Remove(s.trialPath())
			if err := s.Sys.Restart(false); err != nil {
				s.Log.Error("restart", "err", err)
			}
		}
	} else {
		_ = os.Remove(s.trialPath())
	}
	s.mu.Lock()
	s.running = false
	s.changedLocked()
	s.mu.Unlock()
}

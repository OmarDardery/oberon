package daemon

import (
	"context"
	"time"
)

// idleState decides when the screensaver and the screen-off timer fire.
//
// Umbriel knows about real input on the machine and about apps that keep the
// screen awake, such as a playing video. It doesn't see what a phone does
// without a key press: opening a tile, the volume, a screen wake. So Umbriel
// only says when input stops and starts, and the daemon counts the time from
// the last activity of either kind.
type idleState struct {
	quiet      bool      // no input at the machine, and nothing keeps it awake
	quietSince time.Time // when that input stopped
	last       time.Time // last activity through Oberon
	saverDone  bool      // the screensaver timer fired in this idle period
	offDone    bool      // the screen-off timer fired in this idle period
	offWanted  bool      // it fired during a hold: turn off when the hold ends
}

// touchLocked starts a new idle period.
func (d *Daemon) touchLocked() {
	d.idle.last = time.Now()
	d.idle.saverDone, d.idle.offDone, d.idle.offWanted = false, false, false
}

// InputStopped tells the daemon that Umbriel has seen no input for a while.
func (d *Daemon) InputStopped(ago time.Duration) {
	d.mu.Lock()
	d.idle.quiet = true
	d.idle.quietSince = time.Now().Add(-ago)
	d.mu.Unlock()
}

// InputResumed tells the daemon that there is input again, or that an app now
// keeps the screen awake. It wakes the TV.
func (d *Daemon) InputResumed(ctx context.Context) {
	d.mu.Lock()
	d.idle.quiet = false
	d.mu.Unlock()
	d.wake(ctx, true)
}

// idleDueLocked reports which timers are due, each once per idle period.
func (d *Daemon) idleDueLocked(now time.Time) (saver, off bool) {
	i := &d.idle
	if i.offWanted && !d.heldLocked(now) {
		i.offWanted = false
		return false, d.screenOnLocked()
	}
	if !i.quiet {
		return false, false
	}
	since := i.quietSince
	if i.last.After(since) {
		since = i.last
	}
	idle := now.Sub(since)
	after := func(s int) bool { return s > 0 && idle >= time.Duration(s)*time.Second }
	if !i.saverDone && after(d.cfg.Idle.ScreensaverAfter) {
		i.saverDone = true
		saver = d.screenOnLocked()
	}
	if !i.offDone && after(d.cfg.Idle.ScreenOffAfter) {
		i.offDone = true
		off = d.screenOnLocked()
	}
	return saver, off
}

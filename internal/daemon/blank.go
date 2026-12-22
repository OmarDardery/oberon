package daemon

import (
	"strings"
	"time"
)

// blankPage is a web app whose window has no page in it.
//
// On a busy machine Chromium can take so long to start its network process
// that it kills and restarts it. The page being opened at that moment is
// lost: the window stays white, and Chromium never tries again.
type blankPage struct {
	since    time.Time
	restarts int
}

const (
	blankPatience = time.Minute
	maxRestarts   = 3
)

// blankTitle reports whether a browser window's title says that it has not
// opened a page yet. A page without a title shows its address instead.
func blankTitle(title string) bool {
	return title == "" || strings.HasPrefix(title, "Untitled - ")
}

// stuckPagesLocked returns the web apps that have been blank for too long.
func (d *Daemon) stuckPagesLocked(now time.Time) []string {
	var stuck []string
	for _, w := range d.windows {
		id := d.ownerLocked(w)
		a, ok := d.cfg.App(id)
		if !ok || !a.IsWeb() || w.Scratchpad != "" {
			continue
		}
		if !blankTitle(w.Title) {
			delete(d.blank, id)
			continue
		}
		b, seen := d.blank[id]
		if !seen || b.since.IsZero() {
			b.since = now
		} else if now.Sub(b.since) > blankPatience && b.restarts < maxRestarts {
			b = blankPage{restarts: b.restarts + 1}
			stuck = append(stuck, id)
		}
		d.blank[id] = b
	}
	return stuck
}

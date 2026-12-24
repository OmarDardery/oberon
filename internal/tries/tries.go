// Package tries slows down guessing: after a few wrong tries nobody may try
// for a while, and each time that while is twice as long.
package tries

import "time"

const (
	// Most wrong tries in a row.
	Most = 5
	// Wait is the first one after that many wrong ones. Each further one is twice as
	// long, up to WaitMost.
	Wait     = 10 * time.Minute
	WaitMost = 24 * time.Hour
)

// Count is what to keep in a file, so that a restart doesn't give new tries.
type Count struct {
	Wrong int       `json:"wrong,omitempty"`
	Until time.Time `json:"lockedUntil,omitzero"`
	Locks int       `json:"locks,omitempty"` // waits since the right one
}

// Left is how long nobody may try yet.
func (c Count) Left(now time.Time) time.Duration { return max(0, c.Until.Sub(now)) }

// Take counts a try. Count it before looking at it and save that, so that
// cutting the power doesn't give it back; the right one sets Count to zero.
func (c *Count) Take(now time.Time) {
	c.Wrong++
	if c.Wrong >= Most {
		c.Wrong, c.Until = 0, now.Add(min(Wait<<min(c.Locks, 8), WaitMost))
		c.Locks++
	}
}

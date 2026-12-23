package store

import (
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"regexp"
	"sync"
	"time"

	"github.com/OmarDardery/oberon/internal/file"
)

// The PIN keeps people who only have the remote from installing software. It
// lives with the root service, so nothing that runs as the TV's user can
// read it, change it or go around it.

const (
	pinTries = 5
	// The first wait after pinTries wrong ones. Each further one is twice as
	// long, up to pinLockMost.
	pinLock     = 10 * time.Minute
	pinLockMost = 24 * time.Hour
	pinIter     = 300_000
)

var pinPattern = regexp.MustCompile(`^[0-9]{4,8}$`)

// ErrPIN is a missing or wrong PIN.
var ErrPIN = errors.New("wrong PIN")

type pinFile struct {
	Salt  []byte    `json:"salt"`
	Hash  []byte    `json:"hash"`
	Iter  int       `json:"iter"`
	Wrong int       `json:"wrong,omitempty"`
	Until time.Time `json:"lockedUntil,omitzero"`
	Locks int       `json:"locks,omitempty"` // waits since the right PIN
}

// PIN checks the PIN in one file. Wrong tries are counted in the file, so a
// restart doesn't give new ones.
type PIN struct {
	mu   sync.Mutex
	path string
	now  func() time.Time
}

// NewPIN uses a file that need not exist yet.
func NewPIN(path string) *PIN { return &PIN{path: path, now: time.Now} }

func (p *PIN) read() (pinFile, error) {
	var f pinFile
	data, err := os.ReadFile(p.path)
	if err != nil {
		return f, err
	}
	return f, json.Unmarshal(data, &f)
}

func (p *PIN) write(f pinFile) error {
	data, _ := json.Marshal(f)
	return file.Write(p.path, data, 0o600)
}

// IsSet reports whether there is a PIN.
func (p *PIN) IsSet() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	f, err := p.read()
	return err == nil && len(f.Hash) > 0
}

// Set changes the PIN.
func (p *PIN) Set(pin string) error {
	if !pinPattern.MatchString(pin) {
		return errors.New("a PIN has 4 to 8 digits")
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	f := pinFile{Salt: make([]byte, 16), Iter: pinIter}
	_, _ = rand.Read(f.Salt)
	var err error
	if f.Hash, err = pbkdf2.Key(sha256.New, pin, f.Salt, f.Iter, 32); err != nil {
		return err
	}
	return p.write(f)
}

// Check returns nil for the right PIN.
func (p *PIN) Check(pin string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	f, err := p.read()
	if err != nil || len(f.Hash) == 0 || f.Iter <= 0 {
		return errors.New("no PIN is set on this TV yet; set one on the machine with: sudo oberon store set-pin")
	}
	now := p.now()
	if f.Until.After(now) {
		return fmt.Errorf("%w too often. Try again in %d minutes", ErrPIN, int(math.Ceil(f.Until.Sub(now).Minutes())))
	}
	// Count the try before looking at it, so that cutting the power doesn't
	// give it back.
	f.Wrong++
	if f.Wrong >= pinTries {
		f.Wrong, f.Until = 0, now.Add(min(pinLock<<min(f.Locks, 8), pinLockMost))
		f.Locks++
	}
	if err := p.write(f); err != nil {
		return err
	}
	got, err := pbkdf2.Key(sha256.New, pin, f.Salt, f.Iter, len(f.Hash))
	if err != nil {
		return err
	}
	if subtle.ConstantTimeCompare(got, f.Hash) != 1 {
		return ErrPIN
	}
	f.Wrong, f.Until, f.Locks = 0, time.Time{}, 0
	return p.write(f)
}

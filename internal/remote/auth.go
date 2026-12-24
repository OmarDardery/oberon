package remote

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/big"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/OmarDardery/oberon/internal/file"
)

// Tokens stores paired phones. Only SHA-256 hashes of tokens are kept.
type Tokens struct {
	path string

	mu      sync.Mutex
	entries []TokenEntry

	// Pairing state.
	code         string
	expires      time.Time
	codeFailures int // wrong guesses at the current code
	lastStart    time.Time
	// Wrong guesses per client address, and when each address is locked
	// until. One device guessing wrong locks only itself out.
	clients map[string]*clientState
	// Wrong guesses from everyone in the last hour, which bounds how fast
	// many addresses together can guess.
	recent    []time.Time
	lockedTil time.Time // everyone, after MaxGlobalFailures in an hour
	now       func() time.Time
}

type clientState struct {
	failures  int
	lockedTil time.Time
	lastStart time.Time
}

// TokenEntry is one paired device.
type TokenEntry struct {
	Hash    string    `json:"hash"`
	Name    string    `json:"name"`
	Created time.Time `json:"created"`
}

// Pairing limits.
const (
	CodeLifetime = 2 * time.Minute
	// MaxFailures wrong codes lock that client address out for LockoutPeriod.
	MaxFailures   = 5
	LockoutPeriod = 10 * time.Minute
	// MaxCodeFailures wrong guesses throw the current code away.
	MaxCodeFailures = 10
	// MaxGlobalFailures wrong codes from all addresses within an hour lock
	// pairing for everyone until the oldest is an hour old, and for at least
	// LockoutPeriod: at most 30 guesses an hour at a 6-digit code.
	MaxGlobalFailures = 30
	// StartCooldown: a new code within this time returns the current one.
	StartCooldown = 5 * time.Second
	// ClientStartCooldown: one address gets a new code (which switches the
	// TV to the home screen) at most this often.
	ClientStartCooldown = 30 * time.Second
	maxDeviceNames      = 64
)

// ErrNoCode is returned when no pairing code is showing.
var ErrNoCode = errors.New("no pairing code is showing on the TV; tap Pair again")

// ErrLocked is returned during a lockout.
type ErrLocked struct{ Wait time.Duration }

func (e ErrLocked) Error() string {
	return fmt.Sprintf("too many wrong codes; try again in %s", e.Wait.Round(time.Second))
}

// LoadTokens reads the token file, or starts empty if it does not exist.
func LoadTokens(path string) (*Tokens, error) {
	t := &Tokens{path: path, now: time.Now}
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return t, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, &t.entries); err != nil {
		// The phones can pair again; a TV that doesn't start can't be
		// mended from the sofa.
		slog.Warn("the list of paired phones is damaged; starting without", "moved to", path+".damaged", "err", err)
		t.entries = nil
		return t, os.Rename(path, path+".damaged")
	}
	return t, nil
}

func hash(token string) string {
	h := sha256.Sum256([]byte(token))
	return hex.EncodeToString(h[:])
}

// Valid reports whether a token belongs to a paired device.
func (t *Tokens) Valid(token string) bool {
	if token == "" {
		return false
	}
	h := hash(token)
	t.mu.Lock()
	defer t.mu.Unlock()
	ok := false
	for _, e := range t.entries {
		if subtle.ConstantTimeCompare([]byte(e.Hash), []byte(h)) == 1 {
			ok = true
		}
	}
	return ok
}

func (t *Tokens) client(addr string) *clientState {
	if t.clients == nil {
		t.clients = map[string]*clientState{}
	}
	c := t.clients[addr]
	if c == nil {
		// Drop old entries so the map stays small.
		now := t.now()
		for a, old := range t.clients {
			if now.After(old.lockedTil) && now.Sub(old.lastStart) > ClientStartCooldown && old.failures == 0 {
				delete(t.clients, a)
			}
		}
		c = &clientState{}
		t.clients[addr] = c
	}
	return c
}

func (t *Tokens) lockedLocked(c *clientState, now time.Time) error {
	if now.Before(t.lockedTil) {
		return ErrLocked{t.lockedTil.Sub(now)}
	}
	if now.Before(c.lockedTil) {
		return ErrLocked{c.lockedTil.Sub(now)}
	}
	return nil
}

// StartPairing makes a new 6-digit code for a client address ("" for the
// local socket, which has no limits). It returns the current code if asked
// again within StartCooldown, or while the address's ClientStartCooldown
// runs. It fails during a lockout. fresh reports a new code.
func (t *Tokens) StartPairing(addr string) (code string, expires time.Time, fresh bool, err error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.now()
	active := t.code != "" && now.Before(t.expires)
	var c *clientState
	if addr != "" {
		c = t.client(addr)
		if err := t.lockedLocked(c, now); err != nil {
			return "", time.Time{}, false, err
		}
		if now.Sub(c.lastStart) < ClientStartCooldown {
			if active {
				return t.code, t.expires, false, nil
			}
			return "", time.Time{}, false, fmt.Errorf("wait %s before asking for a new code",
				(ClientStartCooldown - now.Sub(c.lastStart)).Round(time.Second))
		}
	}
	if active && now.Sub(t.lastStart) < StartCooldown {
		return t.code, t.expires, false, nil
	}
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return "", time.Time{}, false, err
	}
	t.code = fmt.Sprintf("%06d", n.Int64())
	t.expires = now.Add(CodeLifetime)
	t.codeFailures = 0
	t.lastStart = now
	if c != nil {
		c.lastStart = now
	}
	return t.code, t.expires, true, nil
}

// ErrBadCode is returned for a wrong or expired code.
var ErrBadCode = errors.New("wrong or expired code")

// Pair checks a code from a client address and, if right, returns a new
// token for the device. A guess while no code is showing is refused without
// counting as a failure.
func (t *Tokens) Pair(code, device, addr string) (string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.now()
	c := t.client(addr)
	if err := t.lockedLocked(c, now); err != nil {
		return "", err
	}
	if t.code == "" || !now.Before(t.expires) {
		return "", ErrNoCode
	}
	if subtle.ConstantTimeCompare([]byte(code), []byte(t.code)) != 1 {
		c.failures++
		if c.failures >= MaxFailures {
			c.lockedTil = now.Add(LockoutPeriod)
			c.failures = 0
		}
		t.codeFailures++
		if t.codeFailures >= MaxCodeFailures {
			t.code = ""
		}
		kept := t.recent[:0]
		for _, at := range t.recent {
			if now.Sub(at) < time.Hour {
				kept = append(kept, at)
			}
		}
		t.recent = append(kept, now)
		if n := len(t.recent) - MaxGlobalFailures; n >= 0 {
			// Until there are fewer than that in the hour again.
			t.lockedTil = now.Add(max(LockoutPeriod, t.recent[n].Add(time.Hour).Sub(now)))
		}
		return "", ErrBadCode
	}
	t.code = ""
	c.failures = 0
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	token := hex.EncodeToString(raw)
	device = CleanName(device)
	t.entries = append(t.entries, TokenEntry{Hash: hash(token), Name: device, Created: now.UTC()})
	if err := t.saveLocked(); err != nil {
		t.entries = t.entries[:len(t.entries)-1]
		return "", err
	}
	return token, nil
}

// CleanName makes a device name safe for logs and files: no control or
// formatting characters (such as bidi overrides), trimmed, at most 64
// characters, "phone" if empty.
func CleanName(name string) string {
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, name)
	name = strings.TrimSpace(name)
	if rs := []rune(name); len(rs) > maxDeviceNames {
		name = strings.TrimSpace(string(rs[:maxDeviceNames]))
	}
	if name == "" {
		name = "phone"
	}
	return name
}

// ID is a short, stable ID for a paired device: the start of its hash.
func (e TokenEntry) ID() string { return e.Hash[:12] }

// RevokeID removes the device with an ID from List.
func (t *Tokens) RevokeID(id string) (int, error) {
	return t.revoke(func(e TokenEntry) bool { return e.ID() == id })
}

// IDFor returns the ID of a token's device.
func (t *Tokens) IDFor(token string) string { return TokenEntry{Hash: hash(token)}.ID() }

// Name returns what a token's device is called.
func (t *Tokens) Name(token string) string {
	id := t.IDFor(token)
	for _, e := range t.List() {
		if e.ID() == id {
			return e.Name
		}
	}
	return ""
}

// PairingActive reports whether a code is waiting to be entered.
func (t *Tokens) PairingActive() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.code != "" && t.now().Before(t.expires)
}

// CancelPairing throws the current code away.
func (t *Tokens) CancelPairing() {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.code = ""
}

// Revoke removes one token.
func (t *Tokens) Revoke(token string) (int, error) { return t.RevokeID(t.IDFor(token)) }

// RevokeAll removes every device.
func (t *Tokens) RevokeAll() (int, error) {
	return t.revoke(func(TokenEntry) bool { return true })
}

func (t *Tokens) revoke(which func(TokenEntry) bool) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	before := len(t.entries)
	t.entries = slices.DeleteFunc(t.entries, which)
	n := before - len(t.entries)
	if n == 0 {
		return 0, nil
	}
	return n, t.saveLocked()
}

// List returns the paired devices.
func (t *Tokens) List() []TokenEntry {
	t.mu.Lock()
	defer t.mu.Unlock()
	return slices.Clone(t.entries)
}

func (t *Tokens) saveLocked() error {
	data, err := json.MarshalIndent(t.entries, "", "  ")
	if err != nil {
		return err
	}
	return file.Write(t.path, data, 0o600)
}

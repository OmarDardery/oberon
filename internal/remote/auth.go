package remote

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Tokens stores paired phones. Only SHA-256 hashes of tokens are kept.
type Tokens struct {
	path string

	mu      sync.Mutex
	entries []TokenEntry

	// Pairing state.
	code      string
	expires   time.Time
	failures  int
	lockedTil time.Time
	lastStart time.Time
	now       func() time.Time
}

// TokenEntry is one paired device.
type TokenEntry struct {
	Hash    string    `json:"hash"`
	Name    string    `json:"name"`
	Created time.Time `json:"created"`
}

// Pairing limits.
const (
	CodeLifetime   = 2 * time.Minute
	MaxFailures    = 5
	LockoutPeriod  = 10 * time.Minute
	StartCooldown  = 5 * time.Second
	maxDeviceNames = 64
)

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
		return nil, fmt.Errorf("%s: %w", path, err)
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

// StartPairing makes a new 6-digit code. It fails during a lockout, and
// returns the current code if asked again within StartCooldown.
func (t *Tokens) StartPairing() (string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.now()
	if now.Before(t.lockedTil) {
		return "", fmt.Errorf("pairing is locked after %d wrong codes; try again in %s", MaxFailures, t.lockedTil.Sub(now).Round(time.Second))
	}
	if t.code != "" && now.Sub(t.lastStart) < StartCooldown && now.Before(t.expires) {
		return t.code, nil
	}
	n, err := rand.Int(rand.Reader, big.NewInt(1_000_000))
	if err != nil {
		return "", err
	}
	t.code = fmt.Sprintf("%06d", n.Int64())
	t.expires = now.Add(CodeLifetime)
	t.lastStart = now
	return t.code, nil
}

// ErrBadCode is returned for a wrong or expired code.
var ErrBadCode = errors.New("wrong or expired code")

// Pair checks a code and, if right, returns a new token for the device.
func (t *Tokens) Pair(code, device string) (string, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	now := t.now()
	if now.Before(t.lockedTil) {
		return "", fmt.Errorf("pairing is locked; try again in %s", t.lockedTil.Sub(now).Round(time.Second))
	}
	if t.code == "" || now.After(t.expires) || subtle.ConstantTimeCompare([]byte(code), []byte(t.code)) != 1 {
		t.failures++
		if t.failures >= MaxFailures {
			t.lockedTil = now.Add(LockoutPeriod)
			t.failures = 0
			t.code = ""
		}
		return "", ErrBadCode
	}
	t.code = ""
	t.failures = 0
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return "", err
	}
	token := hex.EncodeToString(raw)
	if len([]rune(device)) > maxDeviceNames {
		device = string([]rune(device)[:maxDeviceNames])
	}
	if device == "" {
		device = "phone"
	}
	t.entries = append(t.entries, TokenEntry{Hash: hash(token), Name: device, Created: now.UTC()})
	if err := t.saveLocked(); err != nil {
		t.entries = t.entries[:len(t.entries)-1]
		return "", err
	}
	return token, nil
}

// PairingActive reports whether a code is waiting to be entered.
func (t *Tokens) PairingActive() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.code != "" && t.now().Before(t.expires)
}

// Revoke removes one token, or all with token == "".
func (t *Tokens) Revoke(token string) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	before := len(t.entries)
	if token == "" {
		t.entries = nil
	} else {
		h := hash(token)
		kept := t.entries[:0]
		for _, e := range t.entries {
			if e.Hash != h {
				kept = append(kept, e)
			}
		}
		t.entries = kept
	}
	return before - len(t.entries), t.saveLocked()
}

// List returns the paired devices.
func (t *Tokens) List() []TokenEntry {
	t.mu.Lock()
	defer t.mu.Unlock()
	return append([]TokenEntry(nil), t.entries...)
}

func (t *Tokens) saveLocked() error {
	if err := os.MkdirAll(filepath.Dir(t.path), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(t.entries, "", "  ")
	if err != nil {
		return err
	}
	tmp := t.path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, t.path)
}

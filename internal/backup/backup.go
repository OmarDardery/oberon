// Package backup keeps what was added to a TV outside its Nix config in one
// file, locked with a password: environment variables, apps, websites, scripts
// and the style. The file is in the format of age (age-encryption.org), so `age -d`
// opens it too.
package backup

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"runtime/debug"
	"time"
	"unicode/utf8"

	"filippo.io/age"

	"github.com/OmarDardery/oberon/internal/scripts"
)

// Backup is what is in the file.
type Backup struct {
	Version int       `json:"oberon"`
	Made    time.Time `json:"made"`
	// Host is the TV that made it, and Repo the repository that its config
	// came from.
	Host string `json:"host"`
	Repo string `json:"repo,omitempty"`
	// Vars are environment variables, by app and name. "" is for all apps.
	Vars map[string]map[string]string `json:"vars,omitempty"`
	// Apps are packages from nixpkgs.
	Apps  []string `json:"apps,omitempty"`
	Sites []Site   `json:"sites,omitempty"`
	// Scripts have a button on the remote.
	Scripts []scripts.Script `json:"scripts,omitempty"`
	// Style is what was changed from the config, and Wallpaper a picture.
	Style     json.RawMessage `json:"style,omitempty"`
	Wallpaper []byte          `json:"wallpaper,omitempty"`
}

// Site is a website with a tile.
type Site struct {
	Name string `json:"name"`
	URL  string `json:"url"`
	Icon string `json:"icon"`
}

const version = 1

// MaxBytes is how large a file may be.
const MaxBytes = 32 << 20

// ErrOpen means that a file can't be opened. age doesn't tell the two apart.
var ErrOpen = errors.New("the password is wrong, or the file is damaged")

// Seal locks a backup. It exists unlocked only in memory.
func Seal(b Backup, password string) ([]byte, error) {
	if utf8.RuneCountInString(password) < 8 {
		return nil, errors.New("the password needs at least 8 characters")
	}
	b.Version = version
	data, err := json.Marshal(b)
	if err != nil {
		return nil, err
	}
	to, err := age.NewScryptRecipient(password)
	if err != nil {
		return nil, err
	}
	defer debug.FreeOSMemory() // scrypt takes 256 MB on purpose
	var out bytes.Buffer
	w, err := age.Encrypt(&out, to)
	if err != nil {
		return nil, err
	}
	if _, err := w.Write(data); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// Open unlocks a backup.
func Open(file []byte, password string) (Backup, error) {
	var b Backup
	if !bytes.HasPrefix(file, []byte("age-encryption.org/v1\n")) {
		return b, errors.New("this isn’t a backup of a TV")
	}
	if password == "" {
		return b, errors.New("type the file’s password")
	}
	id, err := age.NewScryptIdentity(password)
	if err != nil {
		return b, err
	}
	id.SetMaxWorkFactor(18) // what Seal uses; a made-up file could ask for more memory than there is
	defer debug.FreeOSMemory()
	r, err := age.Decrypt(bytes.NewReader(file), id)
	if err != nil {
		return b, ErrOpen
	}
	data, err := io.ReadAll(r)
	if err != nil {
		return b, ErrOpen
	}
	if err := json.Unmarshal(data, &b); err != nil || b.Version == 0 {
		return Backup{}, errors.New("this isn’t a backup of a TV")
	}
	if b.Version > version {
		return Backup{}, errors.New("a newer Oberon made this file. Update this TV first")
	}
	return b, nil
}

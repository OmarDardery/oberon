// Package fake has a stand-in for su, for tests of the terminal. The boot test
// uses the real one.
package fake

import (
	"io"
	"log/slog"
	"os"
	"os/user"
	"path/filepath"
	"testing"
	"time"

	"github.com/OmarDardery/oberon/internal/terminal"
)

// Password is the right one for omar.
const Password = `pa ss@#\1é`

const su = `#!/bin/sh
stty -echo
printf 'Password: '
read -r p
stty echo
echo
[ "$p" = '` + Password + `' ] || { echo 'su: Authentication failure'; exit 1; }
: > "$0.in"
echo 'Welcome.'
export PS1='$ '
exec sh
`

// Service logs in omar and has never heard of others but root.
func Service(t *testing.T) *terminal.Service {
	dir := t.TempDir()
	path := filepath.Join(dir, "su")
	if err := os.WriteFile(path, []byte(su), 0o755); err != nil {
		t.Fatal(err)
	}
	return &terminal.Service{
		Users: []string{"omar", "root"}, State: dir, Su: path, Idle: time.Minute,
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Lookup: func(name string) (*user.User, error) {
			return &user.User{Uid: map[string]string{"omar": "1000", "root": "0"}[name]}, nil
		},
		LoggedIn: func(int, int) bool { return os.Remove(path+".in") == nil },
	}
}

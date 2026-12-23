package remote

import (
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"syscall"
)

// listenUnix listens on a Unix socket that only the owner can use. A stale
// socket file is removed; a live one is an error.
func listenUnix(path string) (net.Listener, error) {
	if c, err := net.Dial("unix", path); err == nil {
		c.Close()
		return nil, errors.New("another oberon daemon is already listening on " + path)
	}
	_ = os.Remove(path)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	// SocketPath's folder is private, so nobody else gets in before the chmod.
	// Don't narrow the umask instead: it is the whole process's, and an app
	// started at that moment would keep it and lock itself out of the folders
	// it makes.
	l, err := net.Listen("unix", path)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		l.Close()
		return nil, err
	}
	return l, nil
}

// SocketPath is the daemon's local socket, in $XDG_RUNTIME_DIR. Without it,
// a private directory in /tmp is used, after checking that it is ours and
// nobody else can enter it.
func SocketPath() (string, error) {
	if rt := os.Getenv("XDG_RUNTIME_DIR"); rt != "" {
		return filepath.Join(rt, "oberon.sock"), nil
	}
	dir := filepath.Join(os.TempDir(), fmt.Sprintf("oberon-%d", os.Getuid()))
	if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return "", err
	}
	fi, err := os.Lstat(dir)
	if err != nil {
		return "", err
	}
	st, ok := fi.Sys().(*syscall.Stat_t)
	if !fi.IsDir() || !ok || int(st.Uid) != os.Getuid() || fi.Mode().Perm() != 0o700 {
		return "", fmt.Errorf("%s is not a private directory owned by you; set XDG_RUNTIME_DIR", dir)
	}
	return filepath.Join(dir, "oberon.sock"), nil
}

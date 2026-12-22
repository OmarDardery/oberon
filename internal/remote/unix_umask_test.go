package remote

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

// The umask belongs to the whole process, and a program started meanwhile
// inherits it: narrowing it around Listen once left the first browser unable
// to enter the ~/.config it had just made.
func TestListenUnixLeavesUmaskAlone(t *testing.T) {
	dir := t.TempDir()
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; ; i++ {
			select {
			case <-stop:
				return
			default:
			}
			p := filepath.Join(dir, strconv.Itoa(i))
			if err := os.Mkdir(p, 0o700); err != nil {
				t.Error(err)
				return
			}
			fi, err := os.Stat(p)
			if err != nil || fi.Mode().Perm() != 0o700 {
				t.Errorf("a folder made while the socket was created: %v, %v", fi.Mode(), err)
				return
			}
			os.Remove(p)
		}
	}()
	sock := filepath.Join(dir, "oberon.sock")
	for range 2000 {
		l, err := listenUnix(sock)
		if err != nil {
			t.Fatal(err)
		}
		if fi, err := os.Stat(sock); err != nil || fi.Mode().Perm() != 0o600 {
			t.Fatalf("socket: %v, %v", fi.Mode(), err)
		}
		l.Close()
	}
	close(stop)
	<-done
}

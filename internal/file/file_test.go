package file

import (
	"os"
	"path/filepath"
	"testing"
)

func TestWrite(t *testing.T) {
	mode := func(p string) os.FileMode {
		fi, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		return fi.Mode().Perm()
	}
	dir := t.TempDir()
	for name, want := range map[string][2]os.FileMode{"secret": {0o600, 0o700}, "open": {0o644, 0o755}} {
		p := filepath.Join(dir, name, "file")
		if err := Write(p, []byte("one"), want[0]); err != nil {
			t.Fatal(err)
		}
		if mode(p) != want[0] || mode(filepath.Dir(p)) != want[1] {
			t.Errorf("%s: %o in %o", name, mode(p), mode(filepath.Dir(p)))
		}
	}

	// A file that exists keeps its mode, and nothing is left next to it.
	p := filepath.Join(dir, "open", "file")
	os.Chmod(p, 0o640)
	if err := Write(p, []byte("two"), 0o644); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(p)
	if left, _ := os.ReadDir(filepath.Dir(p)); string(data) != "two" || mode(p) != 0o640 || len(left) != 1 {
		t.Errorf("%q %o %v", data, mode(p), left)
	}
}

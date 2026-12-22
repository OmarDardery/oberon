package store

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
)

// The apps file is JSON, so that both a program and a person can edit it:
//
//	{ "apps": { "vlc": { "package": "vlc" } } }
//
// Each entry takes the options of programs.oberon.apps.<id>, with the package
// as a name from nixpkgs. The installer only adds and removes whole entries
// and keeps everything else as it finds it.

type appsFile struct {
	all  map[string]any
	apps map[string]any
}

func parseApps(data []byte) (appsFile, error) {
	f := appsFile{all: map[string]any{}}
	if len(bytes.TrimSpace(data)) > 0 {
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.UseNumber()
		if err := dec.Decode(&f.all); err != nil {
			return f, err
		}
		if _, err := dec.Token(); err != io.EOF {
			return f, errors.New("there is something after the closing brace")
		}
	}
	if f.all == nil {
		f.all = map[string]any{}
	}
	switch apps := f.all["apps"].(type) {
	case nil:
		f.apps = map[string]any{}
	case map[string]any:
		f.apps = apps
	default:
		return f, errors.New(`"apps" must be a set of apps in braces`)
	}
	return f, nil
}

func (f appsFile) bytes() []byte {
	f.all["apps"] = f.apps
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	_ = enc.Encode(f.all)
	return b.Bytes()
}

// find returns the ID under which a package is in the file.
func (f appsFile) find(pkg string) (string, bool) {
	for id, a := range f.apps {
		if m, ok := a.(map[string]any); ok && m["package"] == pkg {
			return id, true
		}
	}
	return "", false
}

// add puts a package in and returns its ID.
func (f appsFile) add(a CatalogApp, taken func(string) bool) string {
	base := AppID(a.ID)
	id := base
	for i := 2; ; i++ {
		if _, there := f.apps[id]; !there && !taken(id) {
			break
		}
		id = fmt.Sprintf("%s-%d", base, i)
	}
	entry := map[string]any{"package": a.ID}
	if a.Unfree {
		entry["allowUnfree"] = true
	}
	f.apps[id] = entry
	return id
}

// writeFile replaces a file in one step and makes sure it is on the disk. A
// file that exists keeps its owner and mode.
func writeFile(path string, data []byte, mode os.FileMode) error {
	uid, gid := -1, -1
	if fi, err := os.Stat(path); err == nil {
		mode = fi.Mode().Perm()
		if st, ok := fi.Sys().(*syscall.Stat_t); ok {
			uid, gid = int(st.Uid), int(st.Gid)
		}
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	err = errors.Join(err, tmp.Chmod(mode))
	if uid >= 0 && os.Geteuid() == 0 {
		err = errors.Join(err, tmp.Chown(uid, gid))
	}
	if err := errors.Join(err, tmp.Sync(), tmp.Close()); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return err
	}
	if d, err := os.Open(filepath.Dir(path)); err == nil {
		_ = d.Sync()
		d.Close()
	}
	return nil
}

// copyTree copies a config folder, without a Git repository's own files and
// without `result` links.
func copyTree(from, to string) error {
	const limit = 200 << 20
	var total int64
	return filepath.WalkDir(from, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(from, p)
		if err != nil {
			return err
		}
		dst := filepath.Join(to, rel)
		switch {
		case d.IsDir():
			if d.Name() == ".git" && rel != "." {
				return filepath.SkipDir
			}
			return os.MkdirAll(dst, 0o700)
		case d.Name() == ".git":
			return nil // a worktree's pointer
		case d.Type()&os.ModeSymlink != 0:
			target, err := os.Readlink(p)
			if err != nil {
				return err
			}
			if filepath.IsAbs(target) && len(target) > 11 && target[:11] == "/nix/store/" && rel == "result" {
				return nil
			}
			return os.Symlink(target, dst)
		case !d.Type().IsRegular():
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		if total += int64(len(data)); total > limit {
			return fmt.Errorf("%s holds more than %d MB; keep large files elsewhere", from, limit>>20)
		}
		return os.WriteFile(dst, data, 0o600)
	})
}

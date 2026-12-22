// Package env handles environment variables for the apps: files that hold them,
// such as decrypted secrets, and the ones that were added on the phone.
package env

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
)

var namePattern = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]{0,127}$`)

// Check says whether a variable can be set.
func Check(name, value string) error {
	switch {
	case !namePattern.MatchString(name):
		return errors.New("a name has letters, digits and underscores, and no digit first")
	case value == "":
		return errors.New("the value is empty")
	case len(value) > 8192 || strings.ContainsAny(value, "\x00\n\r"):
		return errors.New("the value has to be one line of at most 8192 characters")
	}
	return nil
}

// Parse reads the lines NAME=value of an environment file. Empty lines and
// those that start with # are skipped, and quotes around a value are taken off.
func Parse(text string) (map[string]string, error) {
	out := map[string]string{}
	for i, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || line[0] == '#' {
			continue
		}
		name, value, ok := strings.Cut(strings.TrimPrefix(line, "export "), "=")
		if name = strings.TrimSpace(name); !ok || !namePattern.MatchString(name) {
			return out, fmt.Errorf("line %d isn’t NAME=value", i+1) // never the line itself
		}
		value = strings.TrimSpace(value)
		if n := len(value); n >= 2 && (value[0] == '"' || value[0] == '\'') && value[n-1] == value[0] {
			value = value[1 : n-1]
		}
		out[name] = value
	}
	return out, nil
}

// ReadFiles merges environment files, the later ones over the earlier ones. A
// file that can't be read is reported and left out.
func ReadFiles(paths []string) (map[string]string, error) {
	out := map[string]string{}
	var errs []error
	for _, p := range paths {
		data, err := os.ReadFile(p)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		vars, err := Parse(string(data))
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", p, err))
		}
		maps.Copy(out, vars)
	}
	return out, errors.Join(errs...)
}

// Added are the variables that were added on the phone. They are kept in a file
// that only the TV's user can read, and never in the config.
type Added struct {
	Path string
	mu   sync.Mutex
}

// Var names a variable. App is empty for all apps.
type Var struct {
	App  string `json:"app"`
	Name string `json:"name"`
}

func (a *Added) load() (map[string]map[string]string, error) {
	all := map[string]map[string]string{}
	data, err := os.ReadFile(a.Path)
	if errors.Is(err, os.ErrNotExist) {
		return all, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, &all); err != nil {
		return nil, fmt.Errorf("%s: %w", a.Path, err)
	}
	return all, nil
}

// Set sets a variable, or removes it when value is empty.
func (a *Added) Set(app, name, value string) error {
	if value != "" {
		if err := Check(name, value); err != nil {
			return err
		}
	}
	return a.change(func(all map[string]map[string]string) {
		if value == "" {
			delete(all[app], name)
			return
		}
		merge(all, map[string]map[string]string{app: {name: value}})
	})
}

// Merge sets many variables at once, by app and name.
func (a *Added) Merge(vars map[string]map[string]string) error {
	return a.change(func(all map[string]map[string]string) { merge(all, vars) })
}

func merge(all, more map[string]map[string]string) {
	for app, vars := range more {
		if all[app] == nil {
			all[app] = map[string]string{}
		}
		maps.Copy(all[app], vars)
	}
}

// change saves what fn does to the variables.
func (a *Added) change(fn func(map[string]map[string]string)) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	all, err := a.load()
	if err != nil {
		return err
	}
	fn(all)
	data, err := json.Marshal(all)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(a.Path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(a.Path), ".env.*") // 0600
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(data)
	if err := errors.Join(err, tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), a.Path)
}

// List names the variables, without their values.
func (a *Added) List() ([]Var, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	all, err := a.load()
	out := []Var{}
	for _, app := range slices.Sorted(maps.Keys(all)) {
		for _, name := range slices.Sorted(maps.Keys(all[app])) {
			out = append(out, Var{app, name})
		}
	}
	return out, err
}

// All returns every variable, by app and name.
func (a *Added) All() (map[string]map[string]string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.load()
}

// For returns the variables for one app, or with "" those for all.
func (a *Added) For(app string) (map[string]string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	all, err := a.load()
	return all[app], err
}

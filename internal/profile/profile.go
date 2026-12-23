// Package profile reads a Nix profile: the apps that were added on the TV with
// `nix profile add`, as opposed to those in the Nix config.
package profile

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// App is one entry of the profile.
type App struct {
	// Name is what `nix profile` calls it.
	Name string
	// Package is its attribute path in nixpkgs, such as "kdePackages.kate".
	Package string
	// Paths are its folders in the Nix store.
	Paths []string
	// From is the exact nixpkgs it came from.
	From     string
	Priority int
}

// Read lists the apps of a profile, by name. A profile that doesn't exist yet
// has none.
func Read(dir string) ([]App, error) {
	data, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var m struct {
		Version  int `json:"version"`
		Elements map[string]struct {
			AttrPath   string   `json:"attrPath"`
			URL        string   `json:"url"`
			StorePaths []string `json:"storePaths"`
			Priority   int      `json:"priority"`
		} `json:"elements"`
	}
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("%s: %w", dir, err)
	}
	var out []App
	for name, e := range m.Elements {
		// "legacyPackages.x86_64-linux.vlc"
		pkg := e.AttrPath
		if p := strings.SplitN(pkg, ".", 3); len(p) == 3 && (p[0] == "legacyPackages" || p[0] == "packages") {
			pkg = p[2]
		}
		out = append(out, App{Name: name, Package: pkg, Paths: e.StorePaths, From: e.URL, Priority: e.Priority})
	}
	slices.SortFunc(out, func(a, b App) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

var slug = regexp.MustCompile(`[^a-z0-9]+`)

// ID makes a home screen ID from a package name.
func ID(pkg string) string {
	id := strings.Trim(slug.ReplaceAllString(strings.ToLower(pkg[strings.LastIndex(pkg, ".")+1:]), "-"), "-")
	if len(id) > 28 {
		id = strings.TrimRight(id[:28], "-")
	}
	if id == "" || id == "home" {
		id = "app-" + id
	}
	return strings.TrimSuffix(id, "-")
}

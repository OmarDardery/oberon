// Package source knows how a computer follows a config on GitHub: a small
// flake.nix in /etc/nixos takes the config from the repository and adds
// machine.nix, which holds what belongs to this computer alone. flake.lock says
// which commit is in use, so moving to the newest one is an update of that lock.
package source

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Repo is a repository on GitHub.
type Repo struct {
	Owner string `json:"owner"`
	Name  string `json:"name"`
	// Ref is a branch, a tag or a commit. Empty is the default branch.
	Ref string `json:"ref,omitempty"`
	// Key reads it over SSH, with this computer's own key.
	Key bool `json:"key,omitempty"`
}

var (
	ownerPattern  = regexp.MustCompile(`^[A-Za-z0-9](?:[A-Za-z0-9-]{0,38})$`)
	namePattern   = regexp.MustCompile(`^[A-Za-z0-9._-]{1,100}$`)
	refPattern    = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._/+-]{0,199}$`)
	outputPattern = regexp.MustCompile(`^(nixosConfigurations|nixosModules)\.([A-Za-z0-9_-][A-Za-z0-9_.-]{0,99})$`)
)

// Parse reads what people write for a repository: "me/my-tv", its web
// address, also of a branch, or Nix's "github:me/my-tv/branch".
func Parse(s string) (Repo, error) {
	s = strings.TrimSpace(s)
	for _, p := range []string{"https://", "http://", "ssh://git@", "git@", "www."} {
		s = strings.TrimPrefix(s, p)
	}
	for _, p := range []string{"github.com/", "github.com:", "github:"} {
		s = strings.TrimPrefix(s, p)
	}
	s, _, _ = strings.Cut(s, "#")
	s, query, _ := strings.Cut(strings.TrimSuffix(s, "/"), "?")
	parts := strings.SplitN(s, "/", 3)
	if len(parts) < 2 {
		return Repo{}, errors.New("write the repository as OWNER/NAME, for example me/my-tv")
	}
	r := Repo{Owner: parts[0], Name: strings.TrimSuffix(parts[1], ".git")}
	if len(parts) == 3 {
		r.Ref = strings.TrimPrefix(strings.TrimPrefix(parts[2], "tree/"), "commit/")
	}
	if ref, ok := strings.CutPrefix(query, "ref="); ok {
		r.Ref = ref
	}
	return r, r.Check()
}

// Check makes sure that a repository can be written into a file or a command.
func (r Repo) Check() error {
	switch {
	case !ownerPattern.MatchString(r.Owner) || !namePattern.MatchString(r.Name) || strings.Trim(r.Name, ".") == "":
		return errors.New("write the repository as OWNER/NAME, for example me/my-tv")
	case r.Ref != "" && (!refPattern.MatchString(r.Ref) || strings.Contains(r.Ref, "..")):
		return fmt.Errorf("%q isn’t the name of a branch", r.Ref)
	}
	return nil
}

func (r Repo) String() string { return r.Owner + "/" + r.Name }

// URL is the repository for Nix.
func (r Repo) URL() string {
	if r.Key {
		u := "git+ssh://git@github.com/" + r.String() + ".git?shallow=1"
		if r.Ref != "" {
			u += "&ref=" + r.Ref
		}
		return u
	}
	u := "github:" + r.String()
	if r.Ref != "" {
		u += "/" + r.Ref
	}
	return u
}

// CheckOutput makes sure that an output of a flake is one that Flake takes.
func CheckOutput(output string) error {
	if !outputPattern.MatchString(output) {
		return errors.New("choose a configuration")
	}
	return nil
}

const mark = "# This computer's system comes from GitHub."

// Flake is the flake.nix that follows a repository. output is
// "nixosConfigurations.NAME", a whole system, or "nixosModules.NAME", a part of
// one that leaves the rest to machine.nix.
func Flake(r Repo, output string) string {
	kind, name, _ := strings.Cut(output, ".")
	system := fmt.Sprintf(`config.nixosConfigurations.%q.extendModules {
        modules = [ ./machine.nix ];
      }`, name)
	if kind == "nixosModules" {
		system = fmt.Sprintf(`(config.inputs.nixpkgs or config.inputs.oberon.inputs.nixpkgs).lib.nixosSystem {
        modules = [ config.nixosModules.%q ./machine.nix ];
      }`, name)
	}
	return mark + ` Oberon wrote this file.
# What belongs to this computer alone, such as its disks, is in machine.nix.
# flake.lock says which commit is in use; "Sync" moves it to the newest one.
{
  inputs.config.url = "` + r.URL() + `";

  outputs =
    { config, ... }:
    {
      nixosConfigurations.default = ` + system + `;
    };
}
`
}

// LookFlake is a flake.nix that says what a repository has to offer, as `look`.
func LookFlake(r Repo) string {
	return `{
  inputs.config.url = "` + r.URL() + `";
  outputs = { config, ... }: {
    look = {
      configurations = builtins.attrNames (config.nixosConfigurations or { });
      modules = builtins.attrNames (config.nixosModules or { });
    };
  };
}
`
}

// Following is the repository that a config folder follows, and the commit in
// use.
type Following struct {
	Repo
	Output string `json:"output,omitempty"`
	Commit string `json:"commit"`
	Date   int64  `json:"date"` // of the commit, in Unix time
}

var systemLine = regexp.MustCompile(`config\.(nixosConfigurations|nixosModules)\."([^"]+)"`)

// Read tells what a folder follows, or nil when its flake.nix is a person's own.
func Read(dir string) (*Following, error) {
	text, err := os.ReadFile(filepath.Join(dir, "flake.nix"))
	if errors.Is(err, os.ErrNotExist) || (err == nil && !strings.HasPrefix(string(text), mark)) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	f, err := ReadLock(dir)
	if err != nil {
		return nil, err
	}
	if m := systemLine.FindStringSubmatch(string(text)); m != nil {
		f.Output = m[1] + "." + m[2]
	}
	return f, nil
}

// ReadLock tells which commit a folder's flake.lock names.
func ReadLock(dir string) (*Following, error) {
	data, err := os.ReadFile(filepath.Join(dir, "flake.lock"))
	if err != nil {
		return nil, err
	}
	var lock struct {
		Nodes map[string]struct {
			Inputs   map[string]any
			Original struct{ Type, Owner, Repo, Ref, Rev, URL string }
			Locked   struct {
				Rev          string
				LastModified int64
			}
		}
		Root string
	}
	if err := json.Unmarshal(data, &lock); err != nil {
		return nil, fmt.Errorf("flake.lock: %w", err)
	}
	name, _ := lock.Nodes[lock.Root].Inputs["config"].(string)
	n, ok := lock.Nodes[name]
	if !ok {
		return nil, errors.New("flake.lock doesn’t name the repository")
	}
	f := &Following{Commit: n.Locked.Rev, Date: n.Locked.LastModified}
	if o := n.Original; o.Type == "github" {
		f.Repo = Repo{Owner: o.Owner, Name: o.Repo, Ref: o.Ref + o.Rev}
	} else {
		r, err := Parse(o.URL)
		if err != nil {
			return nil, err
		}
		f.Repo = Repo{Owner: r.Owner, Name: r.Name, Ref: strings.TrimPrefix(o.Ref, "refs/heads/"), Key: true}
	}
	return f, nil
}

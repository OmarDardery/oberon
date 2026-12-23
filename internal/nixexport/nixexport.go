// Package nixexport writes what was added on the TV and the phone as a Nix
// config, to keep in a repository. One line of tv.nix is one thing, so a person
// can take it out or copy it, and a later export can add to the file.
package nixexport

import (
	"archive/zip"
	"bytes"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/OmarDardery/oberon/internal/style"
)

const (
	guide = "https://github.com/OmarDardery/oberon/blob/main/docs/config.md"
	// Name is the file that an export writes.
	Name = "tv.nix"
)

// App is an app from nixpkgs.
type App struct {
	ID string
	// Package is its attribute path, such as "kdePackages.kate".
	Package string
	// Unfree means that its licence is proprietary.
	Unfree bool
	// Unknown means that Nix can't find it by that name.
	Unknown bool
}

// Site is a website with a tile.
type Site struct {
	ID, Name, URL, Icon string
	Order               int
}

// TV is what was added.
type TV struct {
	Apps  []App
	Sites []Site
	Style []style.Setting
	// Picture is the name of the wallpaper's file, for style.File.
	Picture string
}

// line is one statement of the file. key is how it starts.
type line struct{ heading, key, text string }

const (
	appsHeading  = "  # Apps. A name after “pkgs.” is one from https://search.nixos.org/packages"
	sitesHeading = "  # Websites"
	styleHeading = "  # The look"
	restHeading  = "  # Notes"
)

func (tv TV) lines() []line {
	var out []line
	set := func(heading, key, value, note string) {
		text := "  " + key + " = " + value + ";"
		if note != "" {
			text += " # " + note
		}
		out = append(out, line{heading, key + " =", text})
	}
	for _, a := range tv.Apps {
		switch {
		case a.Unknown:
			t := "# Not in here: the app " + comment(a.Package) + ", which isn’t in Oberon’s list. Add it by hand."
			out = append(out, line{restHeading, t, "  " + t})
		default:
			set(appsHeading, "programs.oberon.apps."+attr(a.ID)+".package", "pkgs."+path(a.Package), "")
		}
	}
	if slices.ContainsFunc(tv.Apps, func(a App) bool { return a.Unfree && !a.Unknown }) {
		set(appsHeading, "nixpkgs.config.allowUnfree", "true", "for proprietary apps")
	}
	for _, s := range tv.Sites {
		set(sitesHeading, "programs.oberon.apps."+attr(s.ID), fmt.Sprintf("{ name = %s; url = %s; icon = %s; order = %d; startOnBoot = false; }",
			String(s.Name), String(s.URL), String(s.Icon), s.Order), "")
	}
	for _, s := range tv.Style {
		v := "null"
		switch x := s.Value.(type) {
		case string:
			v = String(x)
		case int:
			v = strconv.Itoa(x)
		case style.File:
			v = "./" + tv.Picture
		}
		if s.InConfig {
			v = "lib.mkForce " + v
		}
		set(styleHeading, "programs.oberon."+s.Key, v, "")
	}
	return out
}

const empty = `# The apps, websites and look of this TV, exported by Oberon. One line is one
# thing: take a line out, and it leaves the TV with the next sync. More in
# ` + guide + `
{ lib, pkgs, ... }:
{
  # The next export starts from this file.
  environment.etc."oberon/tv.nix".source = ./tv.nix;
}
`

// File is tv.nix. old is the one that the config has now, or "". What is in it
// stays, with everything that a person wrote.
func (tv TV) File(old string) (string, error) {
	if strings.TrimSpace(old) == "" {
		old = empty
	}
	file := strings.Split(strings.TrimRight(old, "\n"), "\n")
	for _, l := range tv.lines() {
		has := func(s string) bool { return strings.HasPrefix(strings.TrimSpace(s), l.key) }
		if i := slices.IndexFunc(file, has); i >= 0 {
			if !strings.Contains(file[i], "mkForce") {
				// Nothing else sets it, or that would have been needed before.
				l.text = strings.Replace(l.text, "lib.mkForce ", "", 1)
			}
			file[i] = l.text
			continue
		}
		at := slices.Index(file, l.heading)
		if at < 0 {
			end := len(file) - 1
			for end >= 0 && strings.TrimSpace(file[end]) != "}" {
				end--
			}
			if end < 0 {
				return "", errors.New("the config’s tv.nix has no line with only a } at its end, so nothing can be added to it")
			}
			file = slices.Insert(file, end, "", l.heading)
			at = end + 1
		}
		for at++; at < len(file) && strings.TrimSpace(file[at]) != "" && strings.TrimSpace(file[at]) != "}"; {
			at++
		}
		file = slices.Insert(file, at, l.text)
	}
	return strings.Join(file, "\n") + "\n", nil
}

const local = "oberon.lib.tv [ ./configuration.nix ./machine.nix"

// Flake turns the flake.nix that the installer wrote into one for a repository.
// It returns "" for any other.
func Flake(installed string) string {
	_, body, ok := strings.Cut(installed, "\n{")
	if !ok || !strings.Contains(body, local) {
		return ""
	}
	return `# This TV's system, for a repository on GitHub. How to use and change it:
# ` + guide + `
#
# There is no flake.lock on purpose: without one the TV gets Oberon's updates by
# itself. To stay at one version, run "nix flake lock" and add the file.
{` + strings.Replace(body, local, strings.Replace(local, "machine.nix", Name, 1), 1)
}

var relative = regexp.MustCompile(`(?:^|[\s(\["])(\.{1,2}/[A-Za-z0-9_][A-Za-z0-9_./+-]*)`)

// Missing lists the files that Nix code names and that aren't among have.
func Missing(code string, have []string) []string {
	var out []string
	for _, l := range strings.Split(code, "\n") {
		l, _, _ = strings.Cut(l, "#")
		for _, m := range relative.FindAllStringSubmatch(l, -1) {
			if f := strings.TrimPrefix(m[1], "./"); !slices.Contains(have, f) && !slices.Contains(out, f) {
				out = append(out, f)
			}
		}
	}
	return out
}

var secret = regexp.MustCompile(`(?i)(passw|secret|token|psk|api_?key|private_?key)[A-Za-z_-]*"?\s*=\s*"[^"]`)

// Secrets lists the lines of Nix code that seem to hold a password.
func Secrets(code string) []int {
	var out []int
	for i, l := range strings.Split(code, "\n") {
		m := strings.ToLower(secret.FindString(l))
		if m != "" && !strings.Contains(m, "file") && !strings.HasPrefix(strings.TrimSpace(l), "#") {
			out = append(out, i+1)
		}
	}
	return out
}

var secretParam = regexp.MustCompile(`(?i)passw|secret|token|auth$|key$|^sig`)

// SecretURL reports whether a web address seems to hold a password or a key.
func SecretURL(address string) bool {
	u, err := url.Parse(address)
	if err != nil {
		return true
	}
	if u.User != nil {
		return true
	}
	// Some pages keep theirs behind the #.
	_, fragment, _ := strings.Cut(u.Fragment, "?")
	for _, q := range []string{u.RawQuery, fragment, u.Fragment} {
		values, _ := url.ParseQuery(q)
		for name, v := range values {
			if v[0] != "" && secretParam.MatchString(name) {
				return true
			}
		}
	}
	return false
}

// File of an export.
type File struct {
	Name string
	Data []byte
}

// Zip packs the files.
func Zip(files []File) ([]byte, error) {
	var out bytes.Buffer
	z := zip.NewWriter(&out)
	for _, f := range files {
		w, err := z.Create(f.Name)
		if err != nil {
			return nil, err
		}
		if _, err := w.Write(f.Data); err != nil {
			return nil, err
		}
	}
	if err := z.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

// String is a text in Nix code.
func String(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "${", `\${`, "\n", `\n`, "\r", `\r`, "\t", `\t`).Replace(s) + `"`
}

var (
	plain    = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_'-]*$`)
	keywords = []string{"assert", "else", "if", "in", "inherit", "let", "or", "rec", "then", "with"}
)

func attr(name string) string {
	if plain.MatchString(name) && !slices.Contains(keywords, name) {
		return name
	}
	return String(name)
}

func path(pkg string) string {
	parts := strings.Split(pkg, ".")
	for i := range parts {
		parts[i] = attr(parts[i])
	}
	return strings.Join(parts, ".")
}

// comment keeps a text on its line.
func comment(s string) string { return strings.Join(strings.Fields(s), " ") }

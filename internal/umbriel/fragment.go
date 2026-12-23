package umbriel

import (
	"fmt"
	"maps"
	"os"
	"regexp"
	"slices"
	"strings"

	"github.com/OmarDardery/oberon/internal/config"
	"github.com/OmarDardery/oberon/internal/file"
)

// Fragment renders the Umbriel config fragment for a config: the home
// workspace and one workspace and window rule per app. It holds only
// list-type tables ([[workspace]] and [[window_rule]]), because Umbriel
// appends those across includes, while plain keys in an include would
// override the user's own settings.
func Fragment(c *config.Config) (string, error) {
	return render(c.Output, true, c.Sorted())
}

// ShortcutFragment renders rules for what isn't in the config: website
// shortcuts and installed apps. The NixOS module bakes the main fragment in at
// build time; these land in another one, which Umbriel's config includes
// optionally.
func ShortcutFragment(c *config.Config) (string, error) {
	var short []config.App
	for _, a := range c.Sorted() {
		if a.Shortcut || a.Installed != "" {
			short = append(short, a)
		}
	}
	return render(c.Output, false, short)
}

func render(output string, withHome bool, apps []config.App) (string, error) {
	var b strings.Builder
	b.WriteString("# Written by Oberon. Do not edit: it is rewritten when the app list changes.\n")
	b.WriteString("# Include it once from config.toml:\n#   [include.optional]\n#   files = [\"oberon.toml\"]\n\n")

	workspace := func(name string) {
		fmt.Fprintf(&b, "[[workspace]]\nname = %s\n", tomlString(name))
		if output != "" {
			fmt.Fprintf(&b, "home_output = %s\n", tomlString(output))
		}
		b.WriteString("layout.mode = \"stacking\"\n\n")
	}
	rule := func(appID, ws string) error {
		pat, err := literalPattern(appID)
		if err != nil {
			return err
		}
		fmt.Fprintf(&b, "[[window_rule]]\nmatch.app_id = %s\ndefault_workspace = %s\ndefault_fullscreen = true\ndefault_focused = false\n\n", pat, tomlString(ws))
		return nil
	}

	if withHome {
		workspace(config.HomeWorkspace)
		if err := rule(config.HomeAppID, config.HomeWorkspace); err != nil {
			return "", err
		}
	}
	for _, a := range apps {
		workspace(a.Workspace())
		if err := rule(a.WaylandAppID(), a.Workspace()); err != nil {
			return "", fmt.Errorf("app %q: %w", a.ID, err)
		}
	}
	return b.String(), nil
}

// WriteFragments writes what the setup needs: the whole fragment to
// FragmentPath, or, when that is "-" (the NixOS module built it already),
// only the shortcut fragment to ShortcutFragmentPath.
func WriteFragments(c *config.Config) (path string, wrote bool, err error) {
	path, render := c.FragmentPath, Fragment
	if path == "-" {
		path, render = c.ShortcutFragmentPath(), ShortcutFragment
	}
	text, err := render(c)
	if err == nil {
		wrote, err = writeIfChanged(path, text)
	}
	return path, wrote, err
}

// WritePositions writes a fragment that says how far down each output is.
func WritePositions(path string, y map[string]int) error {
	var b strings.Builder
	b.WriteString("# Written by Oberon, so the pointer stays on one screen.\n")
	for _, name := range slices.Sorted(maps.Keys(y)) {
		fmt.Fprintf(&b, "\n[output.%s]\nposition = [0, %d]\n", tomlString(name), y[name])
	}
	_, err := writeIfChanged(path, b.String())
	return err
}

func writeIfChanged(path, text string) (bool, error) {
	if old, err := os.ReadFile(path); err == nil && string(old) == text {
		return false, nil
	}
	return true, file.Write(path, []byte(text), 0o644)
}

var safeAppID = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)

// literalPattern turns an exact app_id into an anchored regex in a TOML
// literal string, so no TOML escaping is involved.
func literalPattern(appID string) (string, error) {
	if !safeAppID.MatchString(appID) {
		return "", fmt.Errorf("app_id %q may only hold letters, digits, dots, dashes and underscores", appID)
	}
	return "'^" + regexp.QuoteMeta(appID) + "$'", nil
}

func tomlString(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			b.WriteString(`\"`)
		case '\\':
			b.WriteString(`\\`)
		case '\n':
			b.WriteString(`\n`)
		default:
			if r < 0x20 {
				fmt.Fprintf(&b, `\u%04X`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}

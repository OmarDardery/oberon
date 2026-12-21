package umbriel

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/OmarDardery/oberon/internal/config"
)

// Fragment renders the Umbriel config fragment for a config. It holds only
// list-type tables ([[workspace]] and [[window_rule]]), because Umbriel
// appends those across includes, while plain keys in an include would
// override the user's own settings.
func Fragment(c *config.Config) (string, error) {
	var b strings.Builder
	b.WriteString("# Written by Oberon. Do not edit: it is rewritten when the app list changes.\n")
	b.WriteString("# Include it once from config.toml:\n#   [include.optional]\n#   files = [\"oberon.toml\"]\n\n")

	workspace := func(name string) {
		fmt.Fprintf(&b, "[[workspace]]\nname = %s\n", tomlString(name))
		if c.Output != "" {
			fmt.Fprintf(&b, "home_output = %s\n", tomlString(c.Output))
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

	workspace(config.HomeWorkspace)
	if err := rule(config.HomeAppID, config.HomeWorkspace); err != nil {
		return "", err
	}
	for _, a := range c.Sorted() {
		workspace(a.Workspace())
		if err := rule(a.WaylandAppID(), a.Workspace()); err != nil {
			return "", fmt.Errorf("app %q: %w", a.ID, err)
		}
	}
	return b.String(), nil
}

// WriteFragment writes the fragment if it changed. It returns whether it wrote.
func WriteFragment(c *config.Config) (bool, error) {
	if c.FragmentPath == "-" {
		return false, nil
	}
	text, err := Fragment(c)
	if err != nil {
		return false, err
	}
	if old, err := os.ReadFile(c.FragmentPath); err == nil && string(old) == text {
		return false, nil
	}
	if err := os.MkdirAll(filepath.Dir(c.FragmentPath), 0o755); err != nil {
		return false, err
	}
	tmp := c.FragmentPath + ".tmp"
	if err := os.WriteFile(tmp, []byte(text), 0o644); err != nil {
		return false, err
	}
	return true, os.Rename(tmp, c.FragmentPath)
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

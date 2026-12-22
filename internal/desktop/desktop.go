// Package desktop reads the menu entry (.desktop file) of an installed
// package: what the app is called, how it starts and what its icon is. It
// follows the parts of the Desktop Entry Specification that a home screen
// needs.
package desktop

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Entry is one menu entry.
type Entry struct {
	// ID is the file name without .desktop. A Wayland app uses it as its app_id.
	ID         string
	Name       string
	Comment    string
	Exec       []string // without field codes such as %U
	Icon       string   // a name, or a full path
	Categories []string
	WMClass    string
	NoDisplay  bool
	Terminal   bool
	OnlyShowIn []string
}

// Parse reads a .desktop file.
func Parse(text string) (Entry, error) {
	var e Entry
	in := false
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "[") {
			if in {
				break // the groups after it hold extra actions
			}
			in = line == "[Desktop Entry]"
			continue
		}
		key, value, ok := strings.Cut(line, "=")
		if !in || !ok || strings.HasPrefix(line, "#") {
			continue
		}
		key, value = strings.TrimSpace(key), strings.TrimSpace(value)
		switch key {
		case "Type":
			if value != "Application" {
				return e, fmt.Errorf("a menu entry of type %q is not an app", value)
			}
		case "Name":
			e.Name = unescape(value)
		case "Comment":
			e.Comment = unescape(value)
		case "Exec":
			argv, err := parseExec(unescape(value))
			if err != nil {
				return e, err
			}
			e.Exec = argv
		case "Icon":
			e.Icon = unescape(value)
		case "Categories":
			e.Categories = list(value)
		case "StartupWMClass":
			e.WMClass = unescape(value)
		case "NoDisplay", "Hidden":
			e.NoDisplay = e.NoDisplay || value == "true"
		case "Terminal":
			e.Terminal = value == "true"
		case "OnlyShowIn":
			e.OnlyShowIn = list(value)
		}
	}
	if !in {
		return e, errors.New("no [Desktop Entry] group")
	}
	return e, nil
}

func list(v string) []string {
	var out []string
	for _, s := range strings.Split(v, ";") {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

var escapes = strings.NewReplacer(`\\`, `\`, `\s`, " ", `\n`, "\n", `\t`, "\t", `\r`, "\r", `\;`, ";")

func unescape(v string) string { return escapes.Replace(v) }

// parseExec splits an Exec value into arguments. Field codes stand for files
// the app should open, and there are none.
func parseExec(v string) ([]string, error) {
	var out []string
	var arg strings.Builder
	started, quoted := false, false
	flush := func() {
		if started {
			out = append(out, arg.String())
		}
		arg.Reset()
		started = false
	}
	r := []rune(v)
	for i := 0; i < len(r); i++ {
		c := r[i]
		switch {
		case quoted && c == '\\' && i+1 < len(r):
			i++
			arg.WriteRune(r[i])
		case c == '"':
			quoted, started = !quoted, true
		case !quoted && (c == ' ' || c == '\t'):
			flush()
		case !quoted && c == '%' && i+1 < len(r):
			i++
			if r[i] == '%' {
				arg.WriteByte('%')
				started = true
			}
		default:
			arg.WriteRune(c)
			started = true
		}
	}
	if quoted {
		return nil, fmt.Errorf("unfinished quote in %q", v)
	}
	flush()
	return out, nil
}

// Find returns the menu entry of a package's main app. program is the name of
// its main program or of the package, if known. Entries that a menu wouldn't show are passed
// over.
func Find(pkg, program string) (Entry, error) {
	dir := filepath.Join(pkg, "share", "applications")
	files, err := filepath.Glob(filepath.Join(dir, "*.desktop"))
	if err != nil {
		return Entry{}, err
	}
	slices.SortFunc(files, func(a, b string) int {
		if len(a) != len(b) {
			return len(a) - len(b)
		}
		return strings.Compare(a, b)
	})
	var found []Entry
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		e, err := Parse(string(data))
		if err != nil || len(e.Exec) == 0 || e.NoDisplay || e.Terminal {
			continue
		}
		e.ID = strings.TrimSuffix(filepath.Base(f), ".desktop")
		found = append(found, e)
	}
	if len(found) == 0 {
		return Entry{}, fmt.Errorf("%s has no menu entry for an app with a window", pkg)
	}
	best := found[0]
	if program != "" {
		by := func(fits func(Entry) bool) bool {
			i := slices.IndexFunc(found, fits)
			if i >= 0 {
				best = found[i]
			}
			return i >= 0
		}
		_ = by(func(e Entry) bool { return filepath.Base(e.Exec[0]) == program }) ||
			by(func(e Entry) bool { return strings.Contains(strings.ToLower(e.ID), strings.ToLower(program)) })
	}
	// A bare program name means the package's own program.
	if !strings.Contains(best.Exec[0], "/") {
		if p := filepath.Join(pkg, "bin", best.Exec[0]); isFile(p) {
			best.Exec[0] = p
		}
	}
	return best, nil
}

// IconFile finds an icon in a package, the largest picture first. It returns
// "" if there is none.
func IconFile(pkg, icon string) string {
	if icon == "" {
		return ""
	}
	if filepath.IsAbs(icon) {
		if isFile(icon) && known(icon) {
			return icon
		}
		icon = strings.TrimSuffix(filepath.Base(icon), filepath.Ext(icon))
	}
	if strings.ContainsAny(icon, `/*?[\`) {
		return ""
	}
	for _, dir := range []string{"scalable", "512x512", "256x256", "192x192", "128x128", "96x96", "72x72", "64x64", "1024x1024", "48x48", "*"} {
		for _, ext := range []string{".svg", ".png"} {
			files, _ := filepath.Glob(filepath.Join(pkg, "share", "icons", "*", dir, "apps", icon+ext))
			if len(files) > 0 {
				return files[0]
			}
		}
	}
	for _, name := range []string{icon, icon + ".svg", icon + ".png"} {
		if p := filepath.Join(pkg, "share", "pixmaps", name); known(p) && isFile(p) {
			return p
		}
	}
	return ""
}

func known(p string) bool { ext := filepath.Ext(p); return ext == ".svg" || ext == ".png" }

func isFile(p string) bool { fi, err := os.Stat(p); return err == nil && fi.Mode().IsRegular() }

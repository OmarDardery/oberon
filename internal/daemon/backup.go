package daemon

import (
	"context"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/OmarDardery/oberon/internal/backup"
	"github.com/OmarDardery/oberon/internal/config"
	"github.com/OmarDardery/oberon/internal/env"
	"github.com/OmarDardery/oberon/internal/profile"
	"github.com/OmarDardery/oberon/internal/scripts"
	"github.com/OmarDardery/oberon/internal/store"
)

// A backup holds what was added on the TV and the phone. What it leaves out
// belongs to one TV (the PIN, the Wi-Fi, the sign-in to GitHub, the paired
// phones) or is in the Nix config.

// Backup makes a backup file and a name for it.
func (d *Daemon) Backup(ctx context.Context, pin, password string) ([]byte, string, error) {
	if err := d.checkPIN(ctx, pin); err != nil {
		return nil, "", err
	}
	vars, err := d.vars.All()
	if err != nil {
		return nil, "", err
	}
	host, _ := os.Hostname()
	now := time.Now()
	b := backup.Backup{Made: now, Host: host, Vars: vars, Scripts: d.scripts.Added()}
	b.Style, b.Wallpaper = d.look.Export()
	for _, a := range d.cfg.Sorted() {
		switch {
		case a.Installed != "":
			b.Apps = append(b.Apps, a.Installed)
		case a.Shortcut:
			b.Sites = append(b.Sites, backup.Site{Name: a.Name, URL: a.URL, Icon: a.Icon})
		}
	}
	d.mu.Lock()
	if src := d.store.status.Source; src != nil {
		b.Repo = src.String()
	}
	d.mu.Unlock()
	file, err := backup.Seal(b, password)
	if err != nil {
		return nil, "", errorf(ErrInvalid, "%s", err)
	}
	return file, "oberon-" + host + "-" + now.Format("2006-01-02") + ".age", nil
}

// Restoring says what a backup would do to this TV.
type Restoring struct {
	Made time.Time    `json:"made"`
	Host string       `json:"host"`
	Repo string       `json:"repo,omitempty"`
	Vars []RestoreVar `json:"vars"`
	Apps []RestoreApp `json:"apps"`
	// Sites are the websites that this TV doesn't have yet.
	Sites []string `json:"sites"`
	// Scripts are the ones that this TV doesn't have like that yet.
	Scripts []RestoreScript `json:"scripts"`
	// Style means that it replaces the style and the wallpaper.
	Style bool `json:"style"`
}

// RestoreVar is a variable of a backup, without its value.
type RestoreVar struct {
	env.Var
	Replaces bool `json:"replaces,omitempty"`
}

// RestoreScript is a script of a backup.
type RestoreScript struct {
	Name     string `json:"name"`
	Replaces bool   `json:"replaces,omitempty"`
	// Config means that the config has another one of that name, which stays.
	Config bool `json:"config,omitempty"`
}

// RestoreApp is an app of a backup.
type RestoreApp struct {
	Name   string `json:"name"`
	Unfree bool   `json:"unfree,omitempty"`
	// Have means that it is here already, and Gone that nixpkgs has it no more.
	Have bool `json:"have,omitempty"`
	Gone bool `json:"gone,omitempty"`
}

// Restore unlocks a backup and, unless it is only to look, takes it over. All
// of the file is checked before anything changes.
func (d *Daemon) Restore(ctx context.Context, pin, password string, file []byte, look bool) (Restoring, error) {
	var out Restoring
	if err := d.checkPIN(ctx, pin); err != nil {
		return out, err
	}
	b, err := backup.Open(file, password)
	if err != nil {
		return out, errorf(ErrInvalid, "%s", err)
	}
	out = Restoring{Made: b.Made, Host: b.Host, Repo: b.Repo, Vars: []RestoreVar{}, Apps: []RestoreApp{}, Sites: []string{}, Scripts: []RestoreScript{}, Style: b.Style != nil}
	mine, err := d.vars.All()
	if err != nil {
		return out, err
	}
	for app, vars := range b.Vars {
		for name, value := range vars {
			if err := env.Check(name, value); err != nil {
				return out, errorf(ErrInvalid, "the variable %s in the file: %s", name, err)
			}
			old, have := mine[app][name]
			out.Vars = append(out.Vars, RestoreVar{env.Var{App: app, Name: name}, have && old != value})
		}
	}
	slices.SortFunc(out.Vars, func(x, y RestoreVar) int { return strings.Compare(x.App+"\x00"+x.Name, y.App+"\x00"+y.Name) })
	var packages []string
	for _, p := range b.Apps {
		c, known := d.store.catalog.Get(p)
		have := slices.ContainsFunc(d.cfg.Sorted(), func(a config.App) bool { return a.Installed == p || (a.ID == profile.ID(p) && a.Package != "") })
		a := RestoreApp{Name: c.Name, Unfree: c.Unfree, Have: have, Gone: !known}
		if !known {
			a.Name = p
		} else if !have {
			packages = append(packages, p)
		}
		out.Apps = append(out.Apps, a)
	}
	var sites []backup.Site
	for _, s := range b.Sites {
		if s.URL, err = CheckURL(s.URL); err != nil {
			return out, errorf(ErrInvalid, "the website %s in the file: %s", s.Name, err)
		}
		if !slices.ContainsFunc(d.cfg.Sorted(), func(a config.App) bool { return a.URL == s.URL }) {
			sites = append(sites, s)
			out.Sites = append(out.Sites, s.Name)
		}
	}
	var added []scripts.Script
	for _, s := range b.Scripts {
		if err := s.Check(); err != nil {
			return out, errorf(ErrInvalid, "the script %s in the file: %s", s.Name, err)
		}
		same, id, fixed := d.scripts.Taken(s)
		if same {
			continue
		}
		out.Scripts = append(out.Scripts, RestoreScript{Name: s.Name, Replaces: id != "" && !fixed, Config: fixed})
		if s.ID = id; !fixed {
			added = append(added, s)
		}
	}
	if b.Style != nil {
		if err := d.look.Import(b.Style, b.Wallpaper, true); err != nil {
			return out, errorf(ErrInvalid, "the style in the file: %s", err)
		}
	}
	if look {
		return out, nil
	}

	// The apps first: they are refused while another change runs.
	if len(packages) > 0 {
		if _, err := d.Ask(ctx, "restore", store.Request{Packages: packages, PIN: pin}); err != nil {
			return out, err
		}
	}
	if err := d.vars.Merge(b.Vars); err != nil {
		return out, err
	}
	for _, s := range sites {
		if _, err := d.AddShortcut(s.Name, s.URL, s.Icon); err != nil {
			return out, err
		}
	}
	for _, s := range added {
		if err := d.scripts.Set(s); err != nil {
			return out, scriptError(err)
		}
	}
	if b.Style != nil {
		if err := d.look.Import(b.Style, b.Wallpaper, false); err != nil {
			return out, err
		}
	}
	d.changed()
	return out, nil
}

package daemon

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/OmarDardery/oberon/internal/nixexport"
	"github.com/OmarDardery/oberon/internal/profile"
)

// tvNix is where the config puts its own tv.nix, for the next export.
var tvNix = "/etc/oberon/" + nixexport.Name

// ConfigExport is this TV's setup as Nix files.
type ConfigExport struct {
	// Name is the zip file's, and Zip what is in it.
	Name  string   `json:"name"`
	Zip   []byte   `json:"zip"`
	Files []string `json:"files"`
	// Whole means that the files are a repository of their own. Otherwise they
	// go into the config that there is, and Adds says that they carry on from
	// the tv.nix in there.
	Whole bool `json:"whole"`
	Adds  bool `json:"adds"`
	// Notes say what isn't in the files, or needs a look.
	Notes []string `json:"notes"`
}

// ExportConfig writes the setup as Nix files. Variables aren't among them:
// they may be secret, and what is in a config isn't.
func (d *Daemon) ExportConfig(ctx context.Context, pin string) (ConfigExport, error) {
	out := ConfigExport{Notes: []string{}}
	if err := d.checkPIN(ctx, pin); err != nil {
		return out, err
	}
	note := func(format string, args ...any) { out.Notes = append(out.Notes, fmt.Sprintf(format, args...)) }

	var tv nixexport.TV
	apps, err := profile.Read(d.cfg.Store.Profile)
	if err != nil {
		return out, err
	}
	shown := map[string]string{}
	for _, a := range d.cfg.Sorted() {
		if a.Installed != "" {
			shown[a.Installed] = a.ID
		} else if a.Shortcut && nixexport.SecretURL(a.URL) {
			note("The website %s stays on this TV, because its address seems to have a password or a key in it. A backup carries it to another TV.", a.Name)
		} else if a.Shortcut {
			tv.Sites = append(tv.Sites, nixexport.Site{ID: a.ID, Name: a.Name, URL: a.URL, Icon: a.Icon, Order: a.Order})
		}
	}
	for _, p := range apps {
		id := profile.ID(p.Package)
		if c, ok := d.cfg.App(id); ok && c.Package != "" && c.Installed == "" {
			continue // the config has it
		}
		c, known := d.store.catalog.Get(p.Package)
		if shown[p.Package] != "" {
			id = shown[p.Package]
		}
		tv.Apps = append(tv.Apps, nixexport.App{ID: id, Package: p.Package, Unfree: c.Unfree, Unknown: !known})
		if !known {
			note("The app %s isn’t in Oberon’s list, so the files only name it in a comment.", p.Name)
		}
	}
	for _, s := range d.scripts.Added() {
		if nixexport.SecretScript(s.Text) {
			note("The script %s stays on this TV, because it seems to have a password or a key in it. A backup carries it to another TV.", s.Name)
			continue
		}
		tv.Scripts = append(tv.Scripts, nixexport.Script{ID: s.ID, Name: s.Name, Text: s.Text, Ask: s.Ask})
	}
	if len(tv.Scripts) > 0 {
		names := []string{}
		for _, s := range tv.Scripts {
			names = append(names, s.Name)
		}
		note("These scripts are in the files; read them before you make the repository public: %s", strings.Join(names, ", "))
	}
	if len(tv.Sites) > 0 {
		addresses := []string{}
		for _, s := range tv.Sites {
			addresses = append(addresses, s.URL)
		}
		note("These addresses are in the files; check these before you make the repository public: %s", strings.Join(addresses, " "))
	}
	var files []nixexport.File
	style, picture, mime := d.look.Changes()
	tv.Style = style
	if picture != nil {
		// By this name nix/options.nix takes it as it is.
		tv.Picture = "tv-wallpaper." + strings.Replace(strings.TrimPrefix(mime, "image/"), "jpeg", "jpg", 1)
		files = append(files, nixexport.File{Name: tv.Picture, Data: picture})
	}

	d.mu.Lock()
	following := d.store.status.Source != nil
	d.mu.Unlock()
	old, _ := os.ReadFile(tvNix)
	out.Adds = len(old) > 0
	text, err := tv.File(string(old))
	if err != nil {
		return out, errorf(ErrInvalid, "%s", err)
	}
	files = append(files, nixexport.File{Name: nixexport.Name, Data: []byte(text)})
	if !following && !out.Adds {
		read := func(name string) string {
			data, _ := os.ReadFile(filepath.Join(d.cfg.Store.Flake, name))
			return string(data)
		}
		conf := read("configuration.nix")
		if flake := nixexport.Flake(read("flake.nix")); flake != "" && conf != "" {
			out.Whole = true
			files = append(files, nixexport.File{Name: "flake.nix", Data: []byte(flake)}, nixexport.File{Name: "configuration.nix", Data: []byte(conf)})
			have := []string{}
			for _, f := range files {
				have = append(have, f.Name)
			}
			if m := nixexport.Missing(flake+"\n"+conf, have); len(m) > 0 {
				note("The config also uses %s from %s. Add that yourself.", strings.Join(m, ", "), d.cfg.Store.Flake)
			}
			if l := nixexport.Secrets(conf); len(l) > 0 {
				note("configuration.nix seems to have a password in it (line %d). Take it out before you upload the file.", l[0])
			}
		}
	}
	slices.SortFunc(files, func(a, b nixexport.File) int { return strings.Compare(a.Name, b.Name) })
	for _, f := range files {
		out.Files = append(out.Files, f.Name)
	}
	if vars, err := d.vars.List(); err == nil && len(vars) > 0 {
		names := []string{}
		for _, v := range vars {
			names = append(names, v.Name)
		}
		note("Variables stay on this TV, because they may be secret: %s. A backup carries them to another TV.", strings.Join(slices.Compact(names), ", "))
	}
	host, _ := os.Hostname()
	out.Name = "oberon-" + host + "-config.zip"
	out.Zip, err = nixexport.Zip(files)
	return out, err
}

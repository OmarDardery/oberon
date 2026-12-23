// Command catalog writes the list of apps the TV offers to install
// (internal/store/catalog.json): every package in nixpkgs that brings a menu
// entry for a program with a window.
//
//	go run ./tools/catalog -nixpkgs PATH -appstream PATH -index FILE
//
// It joins three sources:
//
//   - nix-index-database, a weekly listing of the files in every package of
//     nixos-unstable, says which packages have a .desktop file;
//   - nixpkgs itself says what is unfree, broken or not for this kind of PC;
//   - names, summaries and categories come from the AppStream data that
//     snowfallorg/nixos-appstream-data collects, and for packages it doesn't
//     have, from the .desktop file in the binary cache.
//
// Reading a .desktop file means downloading its package, so what an earlier
// run found is reused, and packages above -max-size are left out until
// AppStream data for them turns up. What was left out is in skipped.txt.
package main

import (
	"bufio"
	"compress/gzip"
	"encoding/json"
	"encoding/xml"
	"flag"
	"fmt"
	"io"
	"log"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/OmarDardery/oberon/internal/desktop"
	"github.com/OmarDardery/oberon/internal/store"
)

const cacheURL = "https://cache.nixos.org"

// Sets of packages that are plug-ins, parts or many versions of one program.
var notApps = regexp.MustCompile(`^(python3\d*Packages|perlPackages|perl\d+Packages|haskellPackages|rPackages|tests|factorPackages.*|openraPackages.*|eclipses|zathuraPkgs|ibus-engines|fcitx.*|wine.*|enlightenment|lomiri.*|lumina|lxqt|pantheon|godotPackages.*|wayfirePlugins|rocqPackages.*|coqPackages.*|libsForQt5|libsForQt6|qt5|qt6|typstPackages|texlivePackages|linuxPackages.*|linuxKernel|gnomeExtensions|vimPlugins|emacsPackages|ocamlPackages.*|luaPackages|nodePackages|rubyPackages.*|phpPackages|php\d+.*|beam.*|darwin|pkgs.*|xorg)\.|(-unwrapped|-bare|-debug|-headless|-server|-cli|-daemon|-git|-unstable|-nightly|-beta|-alpha|-canary|-legacy|-nox|-gbm|_\d+(_\d+)*)$`)

// Menu entries for parts of a desktop, not for apps.
var notAppCategories = map[string]bool{
	"Settings": true, "DesktopSettings": true, "Screensaver": true, "Shell": true, "Core": true, "Applet": true,
	"TrayIcon": true, "PackageManager": true, "Documentation": true, "X-LXQt": true, "X-XFCE-SettingsDialog": true,
}

type entry struct {
	attr, path string
	files      []string // names of regular .desktop files
	links      []string // names of .desktop files that are links to another package's
}

func main() {
	nixpkgs := flag.String("nixpkgs", "", "the nixpkgs source the TV uses")
	appstream := flag.String("appstream", "", "a checkout of snowfallorg/nixos-appstream-data")
	index := flag.String("index", "", "nix-index-database's index-x86_64-linux")
	out := flag.String("out", "internal/store", "where catalog.json and skipped.txt go")
	maxSize := flag.Int64("max-size", 60_000_000, "largest download for one .desktop file, in bytes")
	flag.Parse()
	log.SetFlags(0)
	if *nixpkgs == "" || *appstream == "" || *index == "" {
		flag.Usage()
		os.Exit(2)
	}

	entries, err := locate(*index)
	check(err)
	log.Printf("%d packages have a .desktop file", len(entries))
	comps, err := readAppStream(*appstream)
	check(err)
	log.Printf("%d packages have AppStream data", len(comps))
	for attr, c := range comps {
		// nix-index doesn't cover unfree packages; AppStream has some.
		if c.unfree && entries[attr] == nil {
			entries[attr] = &entry{attr: attr}
		}
	}
	for _, attr := range store.Featured() {
		if entries[attr] == nil {
			entries[attr] = &entry{attr: attr}
		}
	}

	byFile := map[string]*entry{} // .desktop name -> a package that has the file itself
	for _, attr := range slices.Sorted(maps.Keys(entries)) {
		for _, f := range entries[attr].files {
			if byFile[f] == nil {
				byFile[f] = entries[attr]
			}
		}
	}

	skipped := map[string]string{}
	var attrs []string
	for attr := range entries {
		if notApps.MatchString(attr) && !slices.Contains(store.Featured(), attr) {
			delete(entries, attr)
			continue
		}
		attrs = append(attrs, attr)
	}
	sort.Strings(attrs)
	meta, err := readMeta(*nixpkgs, attrs)
	check(err)

	old := map[string]store.CatalogApp{}
	if data, err := os.ReadFile(filepath.Join(*out, "catalog.json")); err == nil {
		var list []store.CatalogApp
		check(json.Unmarshal(data, &list))
		for _, a := range list {
			old[a.ID] = a
		}
	}
	oldSkipped := readSkipped(filepath.Join(*out, "skipped.txt"))

	var mu sync.Mutex
	var apps []store.CatalogApp
	skip := func(attr, why string) { mu.Lock(); skipped[attr] = why; mu.Unlock() }
	add := func(a store.CatalogApp) { mu.Lock(); apps = append(apps, a); mu.Unlock() }
	sem := make(chan struct{}, 12)
	var wg sync.WaitGroup
	for _, attr := range attrs {
		m, ok := meta[attr]
		if !ok {
			skip(attr, "not in this nixpkgs, or doesn't evaluate")
			continue
		}
		if m.Broken || m.Insecure {
			skip(attr, "marked broken or insecure")
			continue
		}
		if !m.X86 && !m.Arm {
			skip(attr, "not for PCs")
			continue
		}
		a := store.CatalogApp{ID: attr, Summary: m.Description, Unfree: m.Unfree}
		if !m.X86 {
			a.Only = "aarch64-linux"
		} else if !m.Arm {
			a.Only = "x86_64-linux"
		}
		if c, ok := comps[attr]; ok {
			a.Name, a.Icon = c.name, c.icon
			if c.summary != "" {
				a.Summary = c.summary
			}
			a.Category = store.CategoryOf(c.categories)
			add(tidy(a))
			continue
		}
		if slices.Contains(store.Featured(), attr) && len(entries[attr].files)+len(entries[attr].links) == 0 {
			a.Name, a.Category = old[attr].Name, old[attr].Category
			add(tidy(a))
			continue
		}
		if o, ok := old[attr]; ok && o.Name != "" {
			a.Name, a.Category = o.Name, o.Category
			add(tidy(a))
			continue
		}
		if why := oldSkipped[attr]; strings.HasPrefix(why, "menu entry") {
			skip(attr, why)
			continue
		}
		e := entries[attr]
		if len(e.files) == 0 {
			// Only links: a wrapper around another package.
			for _, f := range e.links {
				if o := byFile[f]; o != nil {
					e = &entry{attr: attr, path: o.path, files: []string{f}}
					break
				}
			}
		}
		if len(e.files) == 0 {
			skip(attr, "no readable .desktop file")
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			size, err := downloadSize(e.path)
			if err != nil {
				skip(attr, "not in the binary cache")
				return
			}
			if size > *maxSize && !slices.Contains(store.Featured(), attr) {
				skip(attr, fmt.Sprintf("needs a %d MB download to read its menu entry", size/1_000_000))
				return
			}
			d, why := readDesktop(e)
			if why != "" {
				skip(attr, why)
				return
			}
			a.Name = d.Name
			a.Category = store.CategoryOf(d.Categories)
			if d.Comment != "" && a.Summary == "" {
				a.Summary = d.Comment
			}
			add(tidy(a))
		}()
	}
	wg.Wait()

	sort.Slice(apps, func(i, j int) bool { return apps[i].ID < apps[j].ID })
	var b strings.Builder
	b.WriteString("[\n")
	for i, a := range apps {
		line, err := json.Marshal(a)
		check(err)
		b.Write(line)
		if i < len(apps)-1 {
			b.WriteByte(',')
		}
		b.WriteByte('\n')
	}
	b.WriteString("]\n")
	check(os.WriteFile(filepath.Join(*out, "catalog.json"), []byte(b.String()), 0o644))
	b.Reset()
	var names []string
	for attr := range skipped {
		names = append(names, attr)
	}
	sort.Strings(names)
	b.WriteString("# Packages with a .desktop file that the catalog leaves out, and why.\n# Written by tools/catalog.\n")
	for _, attr := range names {
		fmt.Fprintf(&b, "%s\t%s\n", attr, skipped[attr])
	}
	check(os.WriteFile(filepath.Join(*out, "skipped.txt"), []byte(b.String()), 0o644))
	log.Printf("%d apps, %d left out", len(apps), len(skipped))
}

func tidy(a store.CatalogApp) store.CatalogApp {
	if a.Name == "" {
		parts := strings.Split(a.ID, ".")
		words := strings.Split(parts[len(parts)-1], "-")
		for i, w := range words {
			if w != "" {
				words[i] = strings.ToUpper(w[:1]) + w[1:]
			}
		}
		a.Name = strings.Join(words, " ")
	}
	a.Name = strings.Join(strings.Fields(a.Name), " ")
	a.Summary = strings.TrimSuffix(strings.Join(strings.Fields(a.Summary), " "), ".")
	if r := []rune(a.Summary); len(r) > 140 {
		a.Summary = strings.TrimRight(string(r[:139]), " ,;") + "…"
	}
	if a.Category == "" {
		a.Category = store.Other
	}
	return a
}

func check(err error) {
	if err != nil {
		log.Fatal(err)
	}
}

// locate lists the packages with a .desktop file.
func locate(index string) (map[string]*entry, error) {
	dir, err := os.MkdirTemp("", "catalog")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	abs, err := filepath.Abs(index)
	if err != nil {
		return nil, err
	}
	if err := os.Symlink(abs, filepath.Join(dir, "files")); err != nil {
		return nil, err
	}
	cmd := exec.Command("nix-locate", "--db", dir, "-r", `/share/applications/[^/]*\.desktop$`)
	cmd.Stderr = os.Stderr
	data, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("nix-locate: %w", err)
	}
	out := map[string]*entry{}
	line := regexp.MustCompile(`^(\S+)\s+[\d,]+ (\w) (/nix/store/[^/]+)/share/applications/(.*\.desktop)$`)
	for _, l := range strings.Split(string(data), "\n") {
		m := line.FindStringSubmatch(l)
		if m == nil || strings.HasPrefix(m[1], "(") {
			continue // "(pkg.out)" is only a dependency of something
		}
		attr := m[1][:strings.LastIndex(m[1], ".")]
		e := out[attr]
		if e == nil {
			e = &entry{attr: attr, path: m[3]}
			out[attr] = e
		}
		if m[2] == "s" {
			e.links = append(e.links, m[4])
		} else if m[3] == e.path {
			e.files = append(e.files, m[4])
		}
	}
	return out, nil
}

type component struct {
	name, summary, icon string
	categories          []string
	unfree              bool
}

func readAppStream(root string) (map[string]component, error) {
	type text struct {
		Lang string `xml:"http://www.w3.org/XML/1998/namespace lang,attr"`
		Text string `xml:",chardata"`
	}
	type xmlComponent struct {
		Type  string   `xml:"type,attr"`
		Pkg   string   `xml:"pkgname"`
		Names []text   `xml:"name"`
		Sums  []text   `xml:"summary"`
		Cats  []string `xml:"categories>category"`
		Icons []struct {
			Type  string `xml:"type,attr"`
			Width int    `xml:"width,attr"`
			Scale int    `xml:"scale,attr"`
			Name  string `xml:",chardata"`
		} `xml:"icon"`
	}
	plain := func(ts []text) string {
		for _, t := range ts {
			if t.Lang == "" || t.Lang == "en" || t.Lang == "C" {
				return strings.TrimSpace(t.Text)
			}
		}
		return ""
	}
	out := map[string]component{}
	for _, section := range []string{"nixos-unstable", "nixos-unstable-unfree"} {
		f, err := os.Open(filepath.Join(root, "appstream", section, "Components-x86_64-linux.xml.gz"))
		if err != nil {
			return nil, err
		}
		defer f.Close()
		z, err := gzip.NewReader(f)
		if err != nil {
			return nil, err
		}
		dec := xml.NewDecoder(z)
		for {
			tok, err := dec.Token()
			if err == io.EOF {
				break
			}
			if err != nil {
				return nil, err
			}
			se, ok := tok.(xml.StartElement)
			if !ok || se.Name.Local != "component" {
				continue
			}
			var c xmlComponent
			if err := dec.DecodeElement(&c, &se); err != nil {
				return nil, err
			}
			name := plain(c.Names)
			if c.Pkg == "" || name == "" || (c.Type != "desktop-application" && c.Type != "desktop") {
				continue
			}
			if had, ok := out[c.Pkg]; ok && !better(c.Pkg, name, had.name) {
				continue
			}
			v := component{name: name, summary: plain(c.Sums), categories: c.Cats, unfree: section != "nixos-unstable"}
			for _, i := range c.Icons {
				if i.Type == "cached" && i.Width == 128 && i.Scale <= 1 {
					v.icon = i.Name
				}
			}
			out[c.Pkg] = v
		}
	}
	return out, nil
}

// better picks the main program of a package with several.
func better(pkg, name, had string) bool {
	last := pkg[strings.LastIndex(pkg, ".")+1:]
	match := func(n string) bool { return strings.EqualFold(strings.ReplaceAll(n, " ", "-"), last) }
	if match(name) != match(had) {
		return match(name)
	}
	return len(name) < len(had)
}

type pkgMeta struct {
	Description string `json:"description"`
	Unfree      bool   `json:"unfree"`
	Broken      bool   `json:"broken"`
	Insecure    bool   `json:"insecure"`
	X86         bool   `json:"x86"`
	Arm         bool   `json:"arm"`
}

const metaExpr = `
{ nixpkgs, attrs }:
let
  pkgs = import nixpkgs { system = "x86_64-linux"; config = { allowUnfree = true; allowBroken = true; allowInsecurePredicate = _: true; allowAliases = false; }; };
  lib = pkgs.lib;
  on = system: p: lib.meta.availableOn (lib.systems.elaborate system) p;
  one = attr:
    let
      p = lib.attrByPath (lib.splitString "." attr) null pkgs;
      v = {
        description = p.meta.description or "";
        unfree = p.meta.unfree or false;
        broken = p.meta.broken or false;
        insecure = p.meta.insecure or false;
        x86 = on "x86_64-linux" p;
        arm = on "aarch64-linux" p;
      };
      r = builtins.tryEval (if lib.isDerivation p then builtins.seq p.drvPath (builtins.deepSeq v v) else null);
    in
    if r.success then r.value else null;
in
lib.filterAttrs (_: v: v != null) (lib.genAttrs (lib.importJSON attrs) one)
`

func readMeta(nixpkgs string, attrs []string) (map[string]pkgMeta, error) {
	dir, err := os.MkdirTemp("", "catalog")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	list, _ := json.Marshal(attrs)
	if err := os.WriteFile(filepath.Join(dir, "attrs.json"), list, 0o644); err != nil {
		return nil, err
	}
	if err := os.WriteFile(filepath.Join(dir, "meta.nix"), []byte(metaExpr), 0o644); err != nil {
		return nil, err
	}
	cmd := exec.Command("nix-instantiate", "--eval", "--strict", "--json", "--read-write-mode", filepath.Join(dir, "meta.nix"),
		"--arg", "nixpkgs", nixpkgs, "--arg", "attrs", filepath.Join(dir, "attrs.json"))
	cmd.Stderr = os.Stderr
	data, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("evaluate nixpkgs: %w", err)
	}
	var out map[string]pkgMeta
	return out, json.Unmarshal(data, &out)
}

func readSkipped(path string) map[string]string {
	out := map[string]string{}
	f, err := os.Open(path)
	if err != nil {
		return out
	}
	defer f.Close()
	for s := bufio.NewScanner(f); s.Scan(); {
		if attr, why, ok := strings.Cut(s.Text(), "\t"); ok {
			out[attr] = why
		}
	}
	return out
}

func downloadSize(path string) (int64, error) {
	hash, _, _ := strings.Cut(strings.TrimPrefix(path, "/nix/store/"), "-")
	resp, err := http.Get(cacheURL + "/" + hash + ".narinfo")
	if err != nil {
		return 0, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 0, fmt.Errorf("%s", resp.Status)
	}
	data, err := io.ReadAll(resp.Body)
	if err != nil {
		return 0, err
	}
	for _, l := range strings.Split(string(data), "\n") {
		if v, ok := strings.CutPrefix(l, "FileSize: "); ok {
			return strconv.ParseInt(v, 10, 64)
		}
	}
	return 0, fmt.Errorf("no FileSize")
}

// readDesktop reads a package's menu entries from the binary cache and
// returns the one for its app, or why there is none.
func readDesktop(e *entry) (desktop.Entry, string) {
	sort.Slice(e.files, func(i, j int) bool { return len(e.files[i]) < len(e.files[j]) })
	why := "no readable .desktop file"
	for _, f := range e.files[:min(len(e.files), 3)] {
		data, err := exec.Command("nix", "store", "cat", "--store", cacheURL, e.path+"/share/applications/"+f).Output()
		if err != nil {
			continue
		}
		d, err := desktop.Parse(string(data))
		if err != nil {
			continue
		}
		switch {
		case d.NoDisplay:
			why = "menu entry is hidden"
		case d.Terminal:
			why = "menu entry runs in a terminal"
		case len(d.OnlyShowIn) > 0:
			why = "menu entry is for one desktop only"
		case slices.ContainsFunc(d.Categories, func(c string) bool { return notAppCategories[c] }):
			why = "menu entry is for a part of a desktop"
		case d.Name == "" || len(d.Exec) == 0:
			why = "menu entry starts nothing"
		default:
			return d, ""
		}
	}
	return desktop.Entry{}, why
}

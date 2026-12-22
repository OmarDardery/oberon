// Package store installs and removes apps from nixpkgs, and updates the system.
// A root service puts apps into a Nix profile of their own, with `nix profile
// add`, next to the system and its config; the daemon, which has no such
// rights, asks it to over a local socket. See docs/os.md.
package store

import (
	_ "embed"
	"encoding/json"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
)

// CatalogApp is one app that can be installed.
type CatalogApp struct {
	// ID is the package's attribute path in nixpkgs, for example "vlc" or
	// "kdePackages.kate".
	ID       string `json:"id"`
	Name     string `json:"name"`
	Summary  string `json:"summary,omitempty"`
	Category string `json:"category"`
	// Icon is the file name of its picture in the icon folder.
	Icon string `json:"icon,omitempty"`
	// Unfree apps have a licence that limits what you may do with them.
	Unfree bool `json:"unfree,omitempty"`
	// Only names the one kind of machine it runs on, if not both.
	Only string `json:"only,omitempty"`
	// Config is what the Nix config must say for it. Such an app changes the
	// system itself, which a profile can't.
	Config string `json:"config,omitempty"`
}

// needsConfig are the apps that don't work from a profile, with the lines they
// need in the Nix config.
var needsConfig = map[string]string{
	"steam":             "nixpkgs.config.allowUnfree = true;\nprograms.steam.enable = true;\nprograms.oberon.apps.steam.package = pkgs.steam;",
	"virtualbox":        "virtualisation.virtualbox.host.enable = true;\nprograms.oberon.apps.virtualbox.package = pkgs.virtualbox;",
	"waydroid":          "virtualisation.waydroid.enable = true;\nprograms.oberon.apps.waydroid.package = pkgs.waydroid;",
	"waydroid-nftables": "virtualisation.waydroid.enable = true;\nprograms.oberon.apps.waydroid.package = pkgs.waydroid;",
}

//go:embed catalog.json
var catalogJSON []byte

// featured are the apps that suit a TV, best first.
var featured = []string{
	"kodi-wayland", "jellyfin-desktop", "vlc", "steam", "moonlight-qt", "retroarch-free", "spotify", "freetube",
	"plex-desktop", "supertuxkart", "supertux", "stellarium", "celluloid", "shortwave", "dolphin-emu", "ppsspp",
	"extremetuxracer", "luanti", "gcompris", "audacious",
}

// Featured lists the IDs of apps that suit a TV.
func Featured() []string { return slices.Clone(featured) }

// The store's categories, in the order they are shown.
const (
	TV        = "TV and video"
	Games     = "Games"
	Music     = "Music"
	Internet  = "Internet"
	Photos    = "Photos and graphics"
	Office    = "Office"
	Learning  = "Learning"
	Developer = "Programming"
	Tools     = "Tools"
	Other     = "Other"
)

// Categories lists the store's categories.
func Categories() []string {
	return []string{TV, Games, Music, Internet, Photos, Office, Learning, Tools, Developer, Other}
}

// CategoryOf picks a store category for a menu entry's categories.
func CategoryOf(cats []string) string {
	has := func(names ...string) bool {
		return slices.ContainsFunc(names, func(n string) bool { return slices.Contains(cats, n) })
	}
	switch {
	case has("Game", "Emulator"):
		return Games
	case has("Education", "Science", "Math", "Astronomy"):
		return Learning
	case has("Development", "IDE"):
		return Developer
	case has("Graphics", "Photography"):
		return Photos
	case has("Office", "WordProcessor", "Spreadsheet"):
		return Office
	case has("Video", "TV", "VideoConference"):
		return TV
	case has("Audio", "Music", "Midi", "Mixer"):
		return Music
	case has("AudioVideo", "Player", "Recorder"):
		return TV
	case has("Network", "WebBrowser", "Chat", "Email"):
		return Internet
	case has("Utility", "System", "Settings", "FileManager", "TextEditor", "TerminalEmulator", "Security"):
		return Tools
	}
	return Other
}

var loadCatalog = sync.OnceValue(func() []CatalogApp {
	var list []CatalogApp
	if err := json.Unmarshal(catalogJSON, &list); err != nil {
		panic("catalog.json: " + err.Error())
	}
	return list
})

// Catalog is the list of apps for one kind of machine, such as "x86_64-linux".
type Catalog struct {
	apps  []CatalogApp
	byID  map[string]CatalogApp
	words map[string]string // ID -> what a search looks through
}

// NewCatalog returns the apps that run on a system.
func NewCatalog(system string) *Catalog { return newCatalog(loadCatalog(), system) }

func newCatalog(list []CatalogApp, system string) *Catalog {
	c := &Catalog{byID: map[string]CatalogApp{}, words: map[string]string{}}
	for _, a := range list {
		if a.Only != "" && a.Only != system {
			continue
		}
		a.Config = needsConfig[a.ID]
		c.apps = append(c.apps, a)
		c.byID[a.ID] = a
		c.words[a.ID] = strings.ToLower(a.Name + " " + a.ID + " " + a.Summary)
	}
	return c
}

// Get returns one app.
func (c *Catalog) Get(id string) (CatalogApp, bool) { a, ok := c.byID[id]; return a, ok }

// Len is the number of apps.
func (c *Catalog) Len() int { return len(c.apps) }

// Search finds apps by words and category, the best match first. Without
// either it returns the apps that suit a TV. It also returns how many there
// are in all.
func (c *Catalog) Search(query, category string, offset, limit int) ([]CatalogApp, int) {
	words := strings.Fields(strings.ToLower(query))
	var out []CatalogApp
	if len(words) == 0 && category == "" {
		for _, id := range featured {
			if a, ok := c.byID[id]; ok {
				out = append(out, a)
			}
		}
	} else {
		type hit struct {
			app   CatalogApp
			score int
		}
		var hits []hit
		for _, a := range c.apps {
			if category != "" && a.Category != category {
				continue
			}
			if s := c.score(a, words); s >= 0 {
				hits = append(hits, hit{a, s})
			}
		}
		sort.SliceStable(hits, func(i, j int) bool {
			if hits[i].score != hits[j].score {
				return hits[i].score > hits[j].score
			}
			return strings.ToLower(hits[i].app.Name) < strings.ToLower(hits[j].app.Name)
		})
		for _, h := range hits {
			out = append(out, h.app)
		}
	}
	total := len(out)
	offset = max(0, min(offset, total))
	return out[offset:min(total, offset+limit)], total
}

// score rates a match; -1 is none.
func (c *Catalog) score(a CatalogApp, words []string) int {
	name, text := strings.ToLower(a.Name), c.words[a.ID]
	s := 0
	if i := slices.Index(featured, a.ID); i >= 0 {
		s += 6
	}
	if a.Icon != "" {
		s++ // it has data from its makers, so more people know it
	}
	for _, w := range words {
		switch {
		case name == w || a.ID == w:
			s += 100
		case strings.HasPrefix(name, w):
			s += 40
		case strings.Contains(" "+strings.ReplaceAll(name, "-", " "), " "+w):
			s += 25
		case strings.Contains(name, w):
			s += 12
		case strings.Contains(text, w):
			s += 3
		default:
			return -1
		}
	}
	return s
}

// packagePattern is a nixpkgs attribute path. It is stricter than Nix, so a
// name can't break out of a command line.
var packagePattern = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_+-]*(\.[A-Za-z0-9_][A-Za-z0-9_+-]*){0,3}$`)

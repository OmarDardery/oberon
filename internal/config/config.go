// Package config reads Oberon's JSON config. The Nix modules write this file;
// it can also be written by hand.
package config

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"

	"github.com/OmarDardery/oberon/internal/desktop"
	"github.com/OmarDardery/oberon/internal/profile"
	"github.com/OmarDardery/oberon/internal/scripts"
	"github.com/OmarDardery/oberon/internal/style"
	"github.com/OmarDardery/oberon/internal/wl"
)

// Config is the whole daemon config.
type Config struct {
	// Output is the connector the TV screen is on, for example "eDP-1".
	// Empty means whichever output Umbriel puts the workspaces on.
	Output string `json:"output"`
	// Screens is what to do with a second screen, one of ScreenModes, until
	// somebody chooses on the remote. Empty is ScreensTV for a computer with a
	// screen of its own, and otherwise leaves the screens alone. Output turns
	// all of this off.
	Screens string `json:"screens"`
	// MirrorCommand shows one screen's picture on another, called with
	// "--fullscreen-output ON OF". Defaults to wl-mirror.
	MirrorCommand []string `json:"mirrorCommand"`
	// Listen is the HTTP address for the phone remote, for example
	// "127.0.0.1:8095" or "0.0.0.0:8095".
	Listen string `json:"listen"`
	// PublicURL is the remote's address shown on the home screen, for
	// example "https://tv.home.arpa". Defaults to the LAN addresses Oberon
	// listens on.
	PublicURL string `json:"publicURL"`
	// Browser runs web apps and the home screen: "chromium" or "firefox".
	Browser string `json:"browser"`
	// BrowserCommand overrides the browser binary. Defaults to Browser.
	BrowserCommand string `json:"browserCommand"`
	// FragmentPath is where the Umbriel config fragment is written.
	// Defaults to $XDG_CONFIG_HOME/umbriel/oberon.toml. "-" turns it off.
	FragmentPath string `json:"fragmentPath"`
	// StateDir holds paired tokens and browser profiles.
	// Defaults to $XDG_STATE_HOME/oberon.
	StateDir string `json:"stateDir"`
	// Title is shown on the home screen and the remote.
	Title string `json:"title"`
	// Style is the look of the home screen and the remote: "noctalia"
	// (the default), "claude", "vercel", "dardery" or "wallpaper".
	Style string `json:"style"`
	// Styles changes parts of each look, by its ID.
	Styles map[string]style.Tuning `json:"styles"`
	// Wallpaper is the picture behind the home screen.
	Wallpaper Wallpaper `json:"wallpaper"`
	// Screensaver configures what `oberon screensaver on` shows.
	Screensaver Screensaver `json:"screensaver"`
	// Idle turns on Oberon's own idle timers. Leave them at 0 when another
	// idle service (Noctalia's) calls `oberon screensaver` and `oberon screen idle`.
	Idle Idle `json:"idle"`
	// Screen configures what the idle timer does while a hold is active.
	Screen Screen `json:"screen"`
	// Volume holds the commands the remote's volume buttons run.
	Volume Volume `json:"volume"`
	// Remote limits what a paired phone may do.
	Remote Remote `json:"remote"`
	// AllowedHosts are extra host names the remote may be reached by, for
	// example "tv.home.arpa". IP addresses, localhost, this machine's host
	// name (also with .local and .lan) and the PublicURL host are always
	// allowed. Requests for any other host are refused, which stops DNS
	// rebinding from web pages.
	AllowedHosts []string `json:"allowedHosts"`
	// Env and EnvFiles are environment variables for all apps. The files are
	// read when an app starts, so they can hold secrets that appear at boot.
	Env      map[string]string `json:"env"`
	EnvFiles []string          `json:"envFiles"`
	// Store is the app installer.
	Store Store `json:"store"`
	// Terminal is the shell on the phone.
	Terminal Terminal `json:"terminal"`
	// Scripts have a button on the remote. They are keyed by ID. After a
	// Reload, the daemon passes the new ones on.
	Scripts map[string]scripts.Script `json:"scripts"`
	// Build names the programs this config belongs to. When it changes, the
	// daemon has to start again to use the config, see Reload.
	Build string `json:"build"`
	// Apps is keyed by app ID. After loading, use App, Sorted, AddShortcut,
	// RemoveShortcut and Reload, which lock: it changes at runtime.
	Apps map[string]App `json:"apps"`

	// Warnings says which installed apps were left out, and why.
	Warnings []string `json:"-"`

	mu sync.RWMutex
}

// What two screens can show.
const (
	ScreensTV   = "tv"   // only the TV is on
	ScreensSame = "same" // the TV's picture is on both
	ScreensEach = "each" // each has its own app
)

// ScreenModes are the values of Config.Screens.
var ScreenModes = []string{ScreensTV, ScreensSame, ScreensEach}

// Store config: how the daemon reaches the service that installs apps.
type Store struct {
	// Socket is the service's socket. Empty turns the app installer off.
	Socket string `json:"socket"`
	// Icons is a folder with pictures of the apps that can be installed.
	Icons string `json:"icons"`
	// System is the kind of machine, such as "x86_64-linux".
	System string `json:"system"`
	// Nixpkgs is the nixpkgs this system was built from. Installed apps come
	// from the same one.
	Nixpkgs string `json:"nixpkgs"`
	// Flake is the folder with the flake.nix of this system.
	Flake string `json:"flake"`
	// Profile is the Nix profile that the service installs apps into.
	Profile string `json:"profile"`
}

// Terminal config: how the daemon reaches the service that logs people in.
type Terminal struct {
	// Socket is the service's socket. Empty turns the terminal off.
	Socket string `json:"socket"`
	// Users are the ones who may log in. The service checks that itself.
	Users []string `json:"users"`
}

// Wallpaper config. The remote can replace both values.
type Wallpaper struct {
	// Image is the full path of a PNG or JPEG file, or "oberon" for the
	// picture that comes with Oberon. Empty means no wallpaper.
	Image string `json:"image"`
	// Dim is the least the picture is dimmed, in percent. Oberon dims it
	// as far as readable text needs anyway.
	Dim int `json:"dim"`
}

// StyleConfig is the style part of the config.
func (c *Config) StyleConfig() style.Config {
	return style.Config{Style: c.Style, Styles: c.Styles, Image: c.Wallpaper.Image, Dim: c.Wallpaper.Dim}
}

// Screensaver config.
type Screensaver struct {
	// App is an app ID to show as the screensaver. Empty means the home
	// screen's own screensaver (a clock with drifting moons).
	App string `json:"app"`
}

// Idle timers, in seconds. 0 turns a timer off.
type Idle struct {
	// ScreensaverAfter shows the screensaver after this much idle time.
	ScreensaverAfter int `json:"screensaverAfter"`
	// ScreenOffAfter turns the screen off, or, during a hold, dims it and
	// turns it off when the hold ends.
	ScreenOffAfter int `json:"screenOffAfter"`
}

// Screen config.
type Screen struct {
	// DimCommand runs when the idle timer fires while a hold is active.
	DimCommand []string `json:"dimCommand"`
	// UndimCommand runs when the screen wakes after a dim.
	UndimCommand []string `json:"undimCommand"`
}

// Remote limits for paired phones.
type Remote struct {
	// CompositorKeys lets a paired phone send key combos with Super, or
	// with Ctrl and Alt together. Those reach Umbriel's own shortcuts
	// (spawn a terminal, close windows, quit), so they are refused by
	// default. The local socket can always send them.
	CompositorKeys bool `json:"compositorKeys"`
}

// Volume commands. Each is optional.
type Volume struct {
	Up   []string `json:"up"`
	Down []string `json:"down"`
	Mute []string `json:"mute"`
}

// App is one entry on the home screen.
type App struct {
	ID string `json:"-"`
	// Name shown on the tile.
	Name string `json:"name"`
	// Icon is a built-in icon name (see web/tv/icons.js) or a single character.
	Icon string `json:"icon"`
	// Color is an optional tile accent colour, "#RRGGBB".
	Color string `json:"color"`
	// Order sorts tiles, lowest first. Ties sort by name.
	Order int `json:"order"`
	// URL makes this a web app, run in its own browser profile in kiosk mode.
	URL string `json:"url"`
	// Command makes this a native app. The window should use AppID as its
	// Wayland app_id; if it doesn't, Oberon matches it by process ID.
	Command []string `json:"command"`
	// AppID overrides the expected Wayland app_id. Default "oberon.<id>".
	AppID string `json:"appId"`
	// StartOnBoot starts the app with the daemon so it opens instantly.
	StartOnBoot *bool `json:"startOnBoot"`
	// Hidden keeps it off the home screen (for a screensaver app).
	Hidden bool `json:"hidden"`
	// KeepOnIdle keeps this app on screen when the screensaver would start.
	KeepOnIdle bool `json:"keepOnIdle"`
	// BackKey is the key combo the remote's Back button sends in this app,
	// for example "alt+left". Default "alt+left" for web apps (a page back
	// in the browser) and "escape" for native apps. "@home" goes to the home
	// screen instead of sending a key.
	BackKey string `json:"backKey"`
	// Env and EnvFiles add environment variables, see Config.
	Env      map[string]string `json:"env"`
	EnvFiles []string          `json:"envFiles"`
	// Package is the path of an installed package. Its menu entry gives the
	// command, name, icon and app_id that aren't set here.
	Package string `json:"package"`
	// Program is the name of the package's main program, which picks the
	// right menu entry when it has several.
	Program string `json:"program"`
	// Installed is the package in nixpkgs of an app that was added on the TV
	// and not in the config. It can be removed from the remote and the TV.
	Installed string `json:"-"`
	// IconFile is the picture that comes with the package, if any.
	IconFile string `json:"-"`
	// Shortcut marks a website added from the remote, not from the config.
	Shortcut bool `json:"-"`
}

// IsWeb reports whether the app is a web app.
func (a App) IsWeb() bool { return a.URL != "" }

// WaylandAppID is the app_id Oberon expects the app's window to report.
func (a App) WaylandAppID() string {
	if a.AppID != "" {
		return a.AppID
	}
	if a.Shortcut {
		return "oberon-site." + a.ID
	}
	return "oberon." + a.ID
}

// Starts reports whether the app starts with the daemon.
func (a App) Starts() bool {
	if a.StartOnBoot != nil {
		return *a.StartOnBoot
	}
	return a.IsWeb()
}

// Workspace is the Umbriel workspace name the app lives on. Website shortcuts
// have their own prefix, here and in WaylandAppID, so one saved earlier can
// never clash with an app added to the config later: Umbriel rejects its whole
// config when two rules name the same workspace.
func (a App) Workspace() string {
	if a.Shortcut {
		return "site-" + a.ID
	}
	return "app-" + a.ID
}

// BackHome as an app's BackKey makes the remote's Back go to the home screen.
const BackHome = "@home"

// Back is the back key combo.
func (a App) Back() string {
	if a.BackKey == "" {
		if a.IsWeb() {
			return "alt+left"
		}
		return "escape"
	}
	return a.BackKey
}

var (
	idPattern    = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)
	appIDPattern = regexp.MustCompile(`^[A-Za-z0-9._-]+$`)
)

// HomeWorkspace is the workspace the home screen lives on.
const HomeWorkspace = "home"

// HomeAppID is the Wayland app_id of the home screen window.
const HomeAppID = "oberon.home"

// Load reads and checks a config file.
func Load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return Parse(data)
}

// Parse decodes and checks a config.
func Parse(data []byte) (*Config, error) {
	var c Config
	dec := json.NewDecoder(strings.NewReader(string(data)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		return nil, fmt.Errorf("config: %w", err)
	}
	if err := c.fill(); err != nil {
		return nil, err
	}
	return &c, nil
}

func (c *Config) fill() error {
	if c.Listen == "" {
		c.Listen = "127.0.0.1:8095"
	}
	if c.Browser == "" {
		c.Browser = "chromium"
	}
	if c.Browser != "chromium" && c.Browser != "firefox" {
		return fmt.Errorf("config: browser must be \"chromium\" or \"firefox\", not %q", c.Browser)
	}
	if c.BrowserCommand == "" {
		c.BrowserCommand = c.Browser
	}
	if c.Title == "" {
		c.Title = "Oberon"
	}
	if c.FragmentPath == "" {
		c.FragmentPath = filepath.Join(xdgDir("XDG_CONFIG_HOME", ".config"), "umbriel", "oberon.toml")
	}
	if c.StateDir == "" {
		c.StateDir = filepath.Join(xdgDir("XDG_STATE_HOME", ".local/state"), "oberon")
	}
	if c.Volume.Up == nil {
		c.Volume.Up = []string{"wpctl", "set-volume", "-l", "1.0", "@DEFAULT_AUDIO_SINK@", "5%+"}
	}
	if c.Volume.Down == nil {
		c.Volume.Down = []string{"wpctl", "set-volume", "@DEFAULT_AUDIO_SINK@", "5%-"}
	}
	if c.Volume.Mute == nil {
		c.Volume.Mute = []string{"wpctl", "set-mute", "@DEFAULT_AUDIO_SINK@", "toggle"}
	}
	if c.MirrorCommand == nil {
		c.MirrorCommand = []string{"wl-mirror"}
	}
	if c.Apps == nil {
		c.Apps = map[string]App{}
	}
	var errs []error
	if c.Screens != "" && !slices.Contains(ScreenModes, c.Screens) {
		errs = append(errs, fmt.Errorf("screens: %q must be tv, same or each", c.Screens))
	}
	for id, a := range c.Apps {
		a.ID = id
		if !idPattern.MatchString(id) {
			errs = append(errs, fmt.Errorf("app %q: ID must be lowercase letters, digits and dashes, up to 32", id))
		}
		if id == "home" {
			errs = append(errs, errors.New(`app "home": the ID "home" is reserved`))
		}
		if err := a.fromPackage(); err != nil {
			errs = append(errs, fmt.Errorf("app %q: %w; set command", id, err))
		} else if (a.URL == "") == (len(a.Command) == 0) {
			errs = append(errs, fmt.Errorf("app %q: set exactly one of url, command and package", id))
		}
		if a.Name == "" {
			a.Name = id
		}
		if a.AppID != "" && !appIDPattern.MatchString(a.AppID) {
			errs = append(errs, fmt.Errorf("app %q: appId may only hold letters, digits, dots, dashes and underscores", id))
		}
		if _, err := ParseCombo(a.Back()); err != nil && a.Back() != BackHome {
			errs = append(errs, fmt.Errorf("app %q: backKey: %w", id, err))
		}
		c.Apps[id] = a
	}
	for id, s := range c.Scripts {
		if s.Name == "" {
			s.Name = id
		}
		if !idPattern.MatchString(id) {
			errs = append(errs, fmt.Errorf("script %q: ID must be lowercase letters, digits and dashes, up to 32", id))
		}
		if err := s.Check(); err != nil {
			errs = append(errs, fmt.Errorf("script %q: %w", id, err))
		}
		c.Scripts[id] = s
	}
	if c.Idle.ScreensaverAfter < 0 || c.Idle.ScreenOffAfter < 0 {
		errs = append(errs, errors.New("idle timers can't be negative"))
	}
	for _, h := range c.AllowedHosts {
		if h == "" || strings.ContainsAny(h, "/:@ ") {
			errs = append(errs, fmt.Errorf("allowedHosts: %q is not a host name", h))
		}
	}
	if err := c.StyleConfig().Check(); err != nil {
		errs = append(errs, err)
	}
	if c.Screensaver.App != "" {
		if _, ok := c.Apps[c.Screensaver.App]; !ok {
			errs = append(errs, fmt.Errorf("screensaver.app %q is not in apps", c.Screensaver.App))
		}
	}
	return errors.Join(errs...)
}

// fromPackage fills in what the package's menu entry says.
func (a *App) fromPackage() error {
	if a.Package == "" || a.URL != "" {
		return nil
	}
	e, err := desktop.Find(a.Package, a.Program)
	if err != nil {
		if len(a.Command) > 0 {
			return nil // it says itself how it starts
		}
		return err
	}
	a.IconFile = desktop.IconFile(a.Package, e.Icon)
	if a.Name == "" {
		a.Name = e.Name
	}
	if len(a.Command) > 0 {
		return nil
	}
	a.Command = e.Exec
	// Wayland apps use the menu entry's name as their app_id. One that
	// doesn't is found by its process.
	if a.AppID == "" && appIDPattern.MatchString(e.ID) {
		a.AppID = e.ID
	}
	return nil
}

// AddInstalled adds the apps from the profile, which aren't in the config.
// When the config has the same app, that one counts. An app that can't be used
// is left out with a warning, instead of taking the whole TV down.
func (c *Config) AddInstalled() error {
	if c.Store.Profile == "" {
		return nil
	}
	list, err := profile.Read(c.Store.Profile)
	if err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, p := range list {
		base := profile.ID(p.Package)
		if c.Apps[base].Package != "" && c.Apps[base].Installed == "" {
			continue
		}
		id := freeID(c.Apps, base)
		err := errors.New("it has no files")
		for _, path := range p.Paths {
			a := App{ID: id, Package: path, Installed: p.Package, Program: p.Package[strings.LastIndex(p.Package, ".")+1:]}
			if err = a.fromPackage(); err == nil {
				if a.Name == "" {
					a.Name = id
				}
				c.Apps[id] = a
				break
			}
		}
		if err != nil {
			c.Warnings = append(c.Warnings, fmt.Sprintf("app %q was left out: %v", id, err))
		}
	}
	return nil
}

// ErrRestart means that a new config changes more than the apps.
var ErrRestart = errors.New("the new config needs a restart")

// Reload takes over the apps of a newer config and returns the IDs of apps
// that are gone or start differently now. When anything else changed too, it
// changes nothing and returns ErrRestart.
func (c *Config) Reload(next *Config) ([]string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.rest() != next.rest() {
		return nil, ErrRestart
	}
	apps := maps.Clone(next.Apps)
	var changed []string
	for id, a := range c.Apps {
		if a.Shortcut {
			if sameSite(apps, a.URL) {
				changed = append(changed, id) // the config brings it now
				continue
			}
			// A new app may have taken the ID; keep the website.
			a.ID = freeID(apps, id)
			apps[a.ID] = a
			if a.ID != id {
				changed = append(changed, id)
			}
			continue
		}
		n, ok := apps[id]
		if !ok || a.URL != n.URL || !slices.Equal(a.Command, n.Command) || !maps.Equal(a.Env, n.Env) || !slices.Equal(a.EnvFiles, n.EnvFiles) || a.AppID != n.AppID {
			changed = append(changed, id)
		}
	}
	c.Apps = apps
	c.Warnings = next.Warnings
	return changed, nil
}

func sameSite(apps map[string]App, url string) bool {
	for _, a := range apps {
		if a.URL == url && !a.Shortcut {
			return true
		}
	}
	return false
}

// HasSite reports whether the config itself has a website. One that was also
// added on the TV would be there twice.
func (c *Config) HasSite(url string) bool {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return sameSite(c.Apps, url)
}

// rest is everything but the apps and the scripts, for comparing.
func (c *Config) rest() string {
	data, _ := json.Marshal(struct {
		*Config
		Apps    any `json:"apps"`
		Scripts any `json:"scripts"`
	}{Config: c})
	return string(data)
}

// App returns one app.
func (c *Config) App(id string) (App, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	a, ok := c.Apps[id]
	return a, ok
}

// FreeID is base, or base-2, base-3 and so on when an app has that ID.
func (c *Config) FreeID(base string) string {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return freeID(c.Apps, base)
}

func freeID(apps map[string]App, base string) string {
	id := base
	for n := 2; ; n++ {
		if _, taken := apps[id]; !taken {
			return id
		}
		id = fmt.Sprintf("%s-%d", base, n)
	}
}

// AddShortcut adds a website shortcut. Its ID must be free.
func (c *Config) AddShortcut(a App) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, taken := c.Apps[a.ID]; taken {
		return fmt.Errorf("an app with the ID %q already exists", a.ID)
	}
	if !idPattern.MatchString(a.ID) {
		return fmt.Errorf("bad shortcut ID %q", a.ID)
	}
	a.Shortcut = true
	c.Apps[a.ID] = a
	return nil
}

// RemoveShortcut removes a website shortcut. Apps from the config can't be
// removed this way.
func (c *Config) RemoveShortcut(id string) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	a, ok := c.Apps[id]
	if !ok {
		return fmt.Errorf("no app %q", id)
	}
	if !a.Shortcut {
		return fmt.Errorf("%s comes from the config file; remove it there", a.Name)
	}
	delete(c.Apps, id)
	return nil
}

// ShortcutFragmentPath is where the Umbriel rules for website shortcuts go
// when FragmentPath is "-".
func (c *Config) ShortcutFragmentPath() string {
	return filepath.Join(c.StateDir, "umbriel-shortcuts.toml")
}

// ScreensFragmentPath is where the places of the screens go for Umbriel.
func (c *Config) ScreensFragmentPath() string {
	return filepath.Join(c.StateDir, "umbriel-screens.toml")
}

// ShortcutsPath is where website shortcuts added from the remote are saved.
func (c *Config) ShortcutsPath() string { return filepath.Join(c.StateDir, "shortcuts.json") }

// Sorted returns the apps in tile order.
func (c *Config) Sorted() []App {
	c.mu.RLock()
	defer c.mu.RUnlock()
	out := make([]App, 0, len(c.Apps))
	for _, a := range c.Apps {
		out = append(out, a)
	}
	slices.SortFunc(out, func(a, b App) int {
		return cmp.Or(cmp.Compare(a.Order, b.Order), cmp.Compare(a.Name, b.Name), cmp.Compare(a.ID, b.ID))
	})
	return out
}

func xdgDir(env, fallback string) string {
	if v := os.Getenv(env); v != "" {
		return v
	}
	home, _ := os.UserHomeDir()
	return filepath.Join(home, fallback)
}

// Combo is a key with modifiers, for example "ctrl+v".
type Combo struct {
	Mods []string // "ctrl", "alt", "shift", "super"
	Key  string   // a name from wl.NamedKeys, or one character
}

// ParseCombo parses "alt+left", "escape" or "ctrl+v".
func ParseCombo(s string) (Combo, error) {
	parts := strings.Split(strings.ToLower(strings.TrimSpace(s)), "+")
	var c Combo
	for i, p := range parts {
		if i == len(parts)-1 {
			if _, named := wl.NamedKeys[p]; !named && len([]rune(p)) != 1 {
				return c, fmt.Errorf("unknown key %q", p)
			}
			c.Key = p
			break
		}
		switch p {
		case "ctrl", "alt", "shift", "super":
			c.Mods = append(c.Mods, p)
		default:
			return c, fmt.Errorf("unknown modifier %q", p)
		}
	}
	return c, nil
}

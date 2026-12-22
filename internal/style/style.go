// Package style holds the looks of the home screen and the phone remote: five
// styles, what the config changes about them, and what was changed from the
// remote or the home screen on top of that.
package style

import (
	"errors"
	"fmt"
	"maps"
	"math"
	"regexp"
	"slices"
	"strings"
)

// Default is the style used when nothing is set.
const Default = "noctalia"

// Wallpaper is the ID of the style that takes its colours from the wallpaper.
const Wallpaper = "wallpaper"

// Tokens are the colours of a style, in the order the remote lists them.
var Tokens = []string{"background", "surface", "raised", "line", "text", "muted", "accent", "onAccent", "ring", "error"}

// Style is one look.
type Style struct {
	ID    string
	Label string
	// Colors by token, "#RRGGBB". Empty for the wallpaper style.
	Colors map[string]string
	// Roundness of the corners, from 0 (square) to 100.
	Roundness int
	// HeadingFont and BodyFont are font family names.
	HeadingFont, BodyFont string
	// deep is a shade behind the background, for sheets and the
	// screensaver. Empty means one made from the background.
	deep string
	// tint colours the selected tile. Empty means the accent.
	tint string
	// ok marks something that works, such as the connection dot.
	ok string
	// heading is extra CSS for the title: its weight and letter spacing.
	weight   int
	tracking string
	// backdrop is a CSS background layer under the tiles, made of the
	// style's own variables.
	backdrop string
}

// Styles are the built-in looks, in menu order.
var Styles = []Style{
	{
		// The "Noctalia" palette, dark, from noctalia-dev/noctalia
		// (src/theme/builtin_palettes.cpp, MIT). raised lies between its
		// surfaceContainer and outlineVariant.
		ID: "noctalia", Label: "Noctalia",
		Colors: map[string]string{
			"background": "#15162E", "surface": "#20213D", "raised": "#2D2F50", "line": "#3E4166",
			"text": "#ECE9F4", "muted": "#A5A7C6",
			"accent": "#F7E9A8", "onAccent": "#302C1E", "ring": "#F7E9A8", "error": "#ED8296",
		},
		Roundness: 70, HeadingFont: "Geist", BodyFont: "Geist",
		// The accent's yellow turns grey on navy, so the tile takes the
		// palette's secondary.
		tint: "#B3B8ED", ok: "#A0DDC0", weight: 500, tracking: "-.01em",
		backdrop: "radial-gradient(120vh 80vh at 12% 0%, rgba(179, 184, 237, .13), transparent 62%), " +
			"radial-gradient(90vh 70vh at 100% 100%, rgba(160, 221, 192, .06), transparent 60%)",
	},
	{
		// Warm greys and clay, from the dark theme of claude.com. Its own
		// typefaces aren't free, so Newsreader stands in for the serif.
		ID: "claude", Label: "Claude",
		Colors: map[string]string{
			"background": "#1F1E1D", "surface": "#30302E", "raised": "#3D3D3A", "line": "#4D4C48",
			"text": "#FAF9F5", "muted": "#B0AEA5",
			"accent": "#D97757", "onAccent": "#141413", "ring": "#D97757", "error": "#F08A7E",
		},
		Roundness: 60, HeadingFont: "Newsreader", BodyFont: "Geist",
		deep: "#141413", ok: "#A3B889", weight: 450, tracking: "-.015em", backdrop: "none",
	},
	{
		// Black, white and hairlines, from vercel.com/design.md.
		ID: "vercel", Label: "Vercel",
		Colors: map[string]string{
			"background": "#000000", "surface": "#171717", "raised": "#242424", "line": "#2E2E2E",
			"text": "#EDEDED", "muted": "#A1A1A1",
			"accent": "#EDEDED", "onAccent": "#0A0A0A", "ring": "#52A8FF", "error": "#FF6166",
		},
		Roundness: 25, HeadingFont: "Geist", BodyFont: "Geist",
		deep: "#0A0A0A", ok: "#62C073", weight: 500, tracking: "-.045em", backdrop: "none",
	},
	{
		// The branding of Oberon's author: a navy panel with a dot grid,
		// cream text and blue for what can be pressed.
		ID: "dardery", Label: "Dardery",
		Colors: map[string]string{
			"background": "#0B1D30", "surface": "#132A43", "raised": "#1B3653", "line": "#1E3550",
			"text": "#F4EEE1", "muted": "#D3C8B2",
			"accent": "#8EB8FF", "onAccent": "#060E18", "ring": "#8EB8FF", "error": "#FF6B6B",
		},
		Roundness: 100, HeadingFont: "Newsreader", BodyFont: "Geist",
		deep: "#060E18", ok: "#8FD18F", weight: 500, tracking: "-.015em",
		backdrop: "radial-gradient(circle, var(--line) .17vh, transparent .2vh) 0 0 / 2.6vh 2.6vh",
	},
	{
		ID: Wallpaper, Label: "From wallpaper",
		Roundness: 80, HeadingFont: "Geist", BodyFont: "Geist",
		ok: "#A0DDC0", weight: 500, tracking: "-.01em", backdrop: "none",
	},
}

// Find returns a built-in style.
func Find(id string) (Style, bool) {
	i := slices.IndexFunc(Styles, func(s Style) bool { return s.ID == id })
	if i < 0 {
		return Style{}, false
	}
	return Styles[i], true
}

// IDs lists the built-in styles.
func IDs() []string {
	var out []string
	for _, s := range Styles {
		out = append(out, s.ID)
	}
	return out
}

// Fonts that Oberon brings along, plus the system's own.
var Fonts = []string{"Geist", "Newsreader", "Geist Mono", "system-ui"}

// Tuning changes parts of a style. Empty fields leave the style's own.
type Tuning struct {
	Colors      map[string]string `json:"colors,omitempty"`
	Roundness   *int              `json:"roundness,omitempty"`
	HeadingFont string            `json:"headingFont,omitempty"`
	BodyFont    string            `json:"bodyFont,omitempty"`
}

func (t Tuning) empty() bool {
	return len(t.Colors) == 0 && t.Roundness == nil && t.HeadingFont == "" && t.BodyFont == ""
}

// Font names end up in a stylesheet, so only plain names pass.
var fontPattern = regexp.MustCompile(`^[\p{L}\p{N}][\p{L}\p{N} ._-]{0,59}$`)

// Check reports what is wrong with a tuning.
func (t Tuning) Check() error {
	var errs []error
	for _, k := range slices.Sorted(maps.Keys(t.Colors)) {
		if !slices.Contains(Tokens, k) {
			errs = append(errs, fmt.Errorf("no colour %q; use one of %s", k, strings.Join(Tokens, ", ")))
		} else if !ValidColor(t.Colors[k]) {
			errs = append(errs, fmt.Errorf("%s: %q is not a colour like #F7E9A8", k, t.Colors[k]))
		}
	}
	if t.Roundness != nil && (*t.Roundness < 0 || *t.Roundness > 100) {
		errs = append(errs, errors.New("roundness must be from 0 to 100"))
	}
	for _, f := range []string{t.HeadingFont, t.BodyFont} {
		if f != "" && !fontPattern.MatchString(f) {
			errs = append(errs, fmt.Errorf("%q is not a font name", f))
		}
	}
	return errors.Join(errs...)
}

// with returns the style with a tuning applied.
func (s Style) with(t Tuning) Style {
	before := s.Colors
	s.Colors = maps.Clone(s.Colors)
	for k, v := range t.Colors {
		s.Colors[k] = strings.ToUpper(v)
	}
	set := func(k string) bool { return t.Colors[k] != "" }
	// Colours that belong to a changed one follow it, unless they were set too.
	if set("accent") && !set("onAccent") {
		s.Colors["onAccent"] = ink(s.Colors["accent"])
	}
	if set("accent") && !set("ring") && before["ring"] == before["accent"] {
		s.Colors["ring"] = s.Colors["accent"]
	}
	if set("accent") {
		s.tint = ""
	}
	if set("background") {
		s.deep = ""
	}
	if t.Roundness != nil {
		s.Roundness = *t.Roundness
	}
	if t.HeadingFont != "" {
		s.HeadingFont = t.HeadingFont
	}
	if t.BodyFont != "" {
		s.BodyFont = t.BodyFont
	}
	return s
}

// ink is the better of a near-black and a white for text on a colour.
func ink(on string) string {
	c := parseHex(on)
	dark, light := "#141413", "#FFFFFF"
	if contrast(parseHex(dark), c) >= contrast(parseHex(light), c) {
		return dark
	}
	return light
}

func (s Style) color(token string) rgb { return parseHex(s.Colors[token]) }

// dark reports whether the style is light text on a dark background.
func (s Style) dark() bool { return s.color("text").luminance() >= s.color("background").luminance() }

// deepColor is the shade behind the background, further away from the text.
func (s Style) deepColor() rgb {
	if s.deep != "" {
		return parseHex(s.deep)
	}
	if s.dark() {
		return rgb{}.over(s.color("background"), 0.4)
	}
	return rgb{1, 1, 1}.over(s.color("background"), 0.5)
}

// soft is a text colour between text and muted.
func (s Style) soft() rgb { return s.color("text").over(s.color("muted"), 0.6) }

// focus is the fill of the selected tile: as much tint as its text allows.
func (s Style) focus() rgb {
	text, surface, tint := s.color("text"), s.color("surface"), s.color("accent")
	if s.tint != "" {
		tint = parseHex(s.tint)
	}
	for a := 0.42; a > 0; a -= 0.02 {
		if c := tint.over(surface, a); contrast(text, c) >= readable {
			return c
		}
	}
	return surface
}

// Warnings lists pairs of colours that are hard to tell apart. The built-in
// styles have none; a tuning can.
func (s Style) Warnings() []string {
	var out []string
	for _, p := range []struct {
		fg, bg, what string
		min          float64
	}{
		{"text", "background", "Text on the background", readable},
		{"text", "surface", "Text on tiles", readable},
		{"muted", "background", "Muted text on the background", readable},
		{"muted", "surface", "Muted text on tiles", readable},
		{"onAccent", "accent", "Text on the accent colour", readable},
		{"error", "surface", "Error text", readable},
		{"ring", "background", "The ring around the selected tile", 3},
	} {
		if r := contrast(s.color(p.fg), s.color(p.bg)); r < p.min {
			out = append(out, fmt.Sprintf("%s is hard to see: contrast %.1f, needs %g.", p.what, r, p.min))
		}
	}
	return out
}

func fontStack(name, fallback string) string {
	if name == "system-ui" {
		return "system-ui, sans-serif"
	}
	if name == "Newsreader" {
		fallback = "Georgia, serif"
	} else if name == "Geist Mono" {
		fallback = "ui-monospace, monospace"
	}
	return fmt.Sprintf("%q, %s", name, fallback)
}

// css is the stylesheet with the style's variables. veil is how opaque the
// background colour lies over the wallpaper.
func (s Style) css(veil float64) string {
	var b strings.Builder
	line := func(k, v string) { fmt.Fprintf(&b, "  --%s: %s;\n", k, v) }
	fmt.Fprintf(&b, "/* Oberon's %s style, written by the daemon. */\n:root {\n", s.Label)
	for _, t := range Tokens {
		k := t
		if t == "onAccent" {
			k = "on-accent"
		}
		line(k, s.Colors[t])
	}
	line("deep", s.deepColor().hex())
	line("soft", s.soft().hex())
	line("focus", s.focus().hex())
	line("ok", s.ok)
	line("round", fmt.Sprintf("%g", float64(s.Roundness)/100))
	pill := "99px"
	if s.Roundness < 60 {
		pill = "calc(1.6em * var(--round))"
	}
	line("pill", pill)
	line("heading", fontStack(s.HeadingFont, `"Geist", system-ui, sans-serif`))
	line("body", fontStack(s.BodyFont, `"Geist", system-ui, sans-serif`))
	line("mono", fontStack("Geist Mono", ""))
	line("heading-weight", fmt.Sprint(s.weight))
	line("heading-tracking", s.tracking)
	line("backdrop", s.backdrop)
	line("veil", fmt.Sprintf("%.0f%%", math.Ceil(veil*100)))
	scheme := "dark"
	if !s.dark() {
		scheme = "light"
	}
	fmt.Fprintf(&b, "  color-scheme: %s;\n}\nhtml { background: var(--background); }\n", scheme)
	return b.String()
}

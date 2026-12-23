package style

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"testing"
)

// checkReadable goes over every pair of text and background the two pages
// use. Text needs 4.5:1, marks and the ring 3:1 (WCAG AA).
func checkReadable(t *testing.T, name string, s Style) {
	t.Helper()
	pair := func(what string, fg, bg rgb, need float64) {
		t.Helper()
		if r := contrast(fg, bg); r < need {
			t.Errorf("%s: %s is %.2f, needs %g (%s on %s)", name, what, r, need, fg.hex(), bg.hex())
		}
	}
	deep := s.deepColor()
	for _, bg := range []string{"background", "surface"} {
		for _, fg := range []string{"text", "muted", "error"} {
			pair(fg+" on "+bg, s.color(fg), s.color(bg), 4.5)
		}
		pair("soft on "+bg, s.soft(), s.color(bg), 4.5)
		pair("ring on "+bg, s.color("ring"), s.color(bg), 3)
		pair("accent on "+bg, s.color("accent"), s.color(bg), 3)
	}
	pair("text on raised", s.color("text"), s.color("raised"), 4.5)
	pair("text on deep", s.color("text"), deep, 4.5)
	pair("muted on deep", s.color("muted"), deep, 4.5)
	pair("error on deep", s.color("error"), deep, 4.5) // and deep on error
	pair("onAccent on accent", s.color("onAccent"), s.color("accent"), 4.5)
	pair("text on the selected tile", s.color("text"), s.focus(), 4.5)
	pair("ok on background", parseHex(s.ok), s.color("background"), 3)
	// Tiles take up to 30% of an app's own colour.
	for _, app := range []string{"#FFFFFF", "#285DCB", "#FF0000", "#000000"} {
		pair("text on a tile coloured "+app, s.color("text"), parseHex(app).over(s.color("surface"), 0.3), 4.5)
	}
	if w := s.Warnings(); len(w) > 0 {
		t.Errorf("%s: %v", name, w)
	}
}

func TestBuiltInStylesAreReadable(t *testing.T) {
	for _, s := range Styles {
		if s.ID != Wallpaper {
			checkReadable(t, s.ID, s)
		}
		for _, k := range Tokens {
			if s.ID != Wallpaper && !ValidColor(s.Colors[k]) {
				t.Errorf("%s: %s is %q", s.ID, k, s.Colors[k])
			}
		}
	}
}

// pictures are wallpapers that are hard in different ways.
var pictures = sync.OnceValue(func() map[string]*picture {
	r := rand.New(rand.NewPCG(1, 2))
	out := map[string]*picture{"own": ownPicture()}
	add := func(name string, w, h int, at func(x, y int) color.Color) {
		img := image.NewRGBA(image.Rect(0, 0, w, h))
		for y := range h {
			for x := range w {
				img.Set(x, y, at(x, y))
			}
		}
		p, err := readPicture(encode(img))
		if err != nil {
			panic(err)
		}
		out[name] = p
	}
	add("white", 400, 300, func(_, _ int) color.Color { return color.White })
	add("black", 400, 300, func(_, _ int) color.Color { return color.Black })
	add("see-through", 400, 300, func(_, _ int) color.Color { return color.Transparent })
	add("black and white halves", 1000, 600, func(x, _ int) color.Color { return color.Gray{uint8(x / 500 * 255)} })
	add("checkerboard", 1920, 1080, func(x, y int) color.Color { return color.Gray{uint8((x/32 + y/32) % 2 * 255)} })
	add("noise", 900, 600, func(_, _ int) color.Color {
		return color.RGBA{uint8(r.IntN(256)), uint8(r.IntN(256)), uint8(r.IntN(256)), 255}
	})
	for i := range 24 { // every hue, bright
		c := oklch(0.75, 0.2, float64(i)/24*2*math.Pi)
		add(fmt.Sprintf("hue %d", i*15), 64, 64, func(_, _ int) color.Color {
			return color.RGBA{uint8(c[0] * 255), uint8(c[1] * 255), uint8(c[2] * 255), 255}
		})
	}
	return out
})

func encode(img image.Image) []byte {
	var b bytes.Buffer
	if err := png.Encode(&b, img); err != nil {
		panic(err)
	}
	return b.Bytes()
}

func TestWallpaperPalettesAreReadable(t *testing.T) {
	for name, p := range pictures() {
		s, _ := Find(Wallpaper)
		s.Colors = p.palette()
		checkReadable(t, "wallpaper "+name, s)
	}
}

// Text on the bare wallpaper is readable everywhere, in every style.
func TestVeil(t *testing.T) {
	for name, p := range pictures() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			checkVeil(t, name, p)
		})
	}
}

func checkVeil(t *testing.T, name string, p *picture) {
	for _, s := range Styles {
		if s.ID == Wallpaper {
			s.Colors = p.palette()
		}
		m := &Manager{}
		v := math.Ceil(m.veil(s, p)*100) / 100 // as the stylesheet rounds it
		for _, c := range p.cells {
			on := s.color("background").over(c, v)
			for what, fg := range map[string]rgb{"text": s.color("text"), "muted": s.color("muted"), "soft": s.soft()} {
				if r := contrast(fg, on); r < 4.49 {
					t.Fatalf("%s with %s: %s is %.2f at %.0f%%", s.ID, name, what, r, v*100)
				}
			}
		}
		if name == "black" && v > 0 {
			t.Errorf("%s: a black wallpaper is dimmed by %.0f%%", s.ID, v*100)
		}
	}
}

func TestPaletteFollowsThePicture(t *testing.T) {
	ps := pictures()
	for i := range 24 {
		want := float64(i) / 24 * 2 * math.Pi
		got := parseHex(ps[fmt.Sprintf("hue %d", i*15)].palette()["accent"]).oklab().hue()
		if d := math.Abs(math.Remainder(got-want, 2*math.Pi)); d > 0.35 {
			t.Errorf("hue %d: the accent is %.0f degrees off", i*15, d*180/math.Pi)
		}
	}
	if c := parseHex(ps["white"].palette()["accent"]).oklab().chroma(); c > 0.02 {
		t.Errorf("a white picture gave a coloured accent (chroma %.3f)", c)
	}
}

func TestReadPictureRefuses(t *testing.T) {
	huge := encode(image.NewRGBA(image.Rect(0, 0, 20, 20)))
	copy(huge[16:24], []byte{0, 0, 0x80, 0, 0, 0, 0x80, 0}) // claims 32768 by 32768
	for name, data := range map[string][]byte{
		"text": []byte("hello"), "empty": nil, "gif": []byte("GIF89a......"),
		"tiny": encode(image.NewRGBA(image.Rect(0, 0, 2, 2))),
		"huge": huge,
		"cut":  ownWallpaper[:3000],
	} {
		if _, err := readPicture(data); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

// ---------- Settings ----------

func ptr[T any](v T) *T { return &v }

func change[T any](v T) Field[T] { return Field[T]{Set: true, Value: &v} }

func manager(t *testing.T, cfg Config, dir string) *Manager {
	t.Helper()
	if err := cfg.Check(); err != nil {
		t.Fatal(err)
	}
	m, err := NewManager(cfg, dir)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func apply(t *testing.T, m *Manager, c Change) {
	t.Helper()
	if err := m.Apply(c); err != nil {
		t.Fatal(err)
	}
}

func tuneOf(m *Manager, id string) StyleSettings {
	for _, s := range m.Settings().Styles {
		if s.ID == id {
			return s
		}
	}
	return StyleSettings{}
}

func TestDefaultIsNoctalia(t *testing.T) {
	m := manager(t, Config{}, t.TempDir())
	if st := m.State(); st.ID != "noctalia" || st.Wallpaper || st.Overridden || len(st.Styles) != 5 {
		t.Fatalf("%+v", st)
	}
	if css := m.CSS(); !strings.Contains(css, "--background: #15162E;") || !strings.Contains(css, "--accent: #F7E9A8;") {
		t.Fatal(css)
	}
}

// The web pages' choice wins over the config, stays after a restart, and goes
// away on reset.
func TestOverrideAndReset(t *testing.T) {
	dir := t.TempDir()
	cfg := Config{Style: "claude", Styles: map[string]Tuning{"claude": {Colors: map[string]string{"accent": "#ffcc00"}, Roundness: ptr(10)}}}
	m := manager(t, cfg, dir)
	if s := tuneOf(m, "claude"); s.Colors["accent"] != "#FFCC00" || s.Colors["ring"] != "#FFCC00" || s.Roundness != 10 {
		t.Fatalf("the config's tuning is not in use: %+v", s)
	}
	rev := m.State().Rev
	apply(t, m, Change{Style: change("vercel")})
	if m.State().ID != "vercel" || m.State().Rev == rev || !m.State().Overridden {
		t.Fatalf("%+v", m.State())
	}
	if m = manager(t, cfg, dir); m.State().ID != "vercel" {
		t.Fatal("the choice is gone after a restart")
	}
	if err := m.Reset(); err != nil {
		t.Fatal(err)
	}
	if st := m.State(); st.ID != "claude" || st.Overridden || st.Rev != rev {
		t.Fatalf("after reset: %+v", st)
	}
	if m = manager(t, cfg, dir); m.State().ID != "claude" {
		t.Fatal("the reset is gone after a restart")
	}
}

// Choosing the config's own value leaves no override behind, so a later change
// to the config applies.
func TestSameAsConfigIsNoOverride(t *testing.T) {
	dir := t.TempDir()
	m := manager(t, Config{Dim: 20}, dir)
	c := Change{Style: change("claude"), Wallpaper: change("oberon"), Dim: change(50)}
	apply(t, m, c)
	apply(t, m, Change{Style: change("noctalia"), Wallpaper: change("none"), Dim: change(20)})
	if m.State().Overridden {
		t.Fatalf("%+v", m.over)
	}
	if _, err := os.Stat(m.path()); !os.IsNotExist(err) {
		t.Error("style.json is still there")
	}
	// null does the same.
	apply(t, m, c)
	apply(t, m, Change{Style: Field[string]{Set: true}, Wallpaper: Field[string]{Set: true}, Dim: Field[int]{Set: true}})
	if m.State().Overridden {
		t.Fatalf("%+v", m.over)
	}
}

func TestTuning(t *testing.T) {
	m := manager(t, Config{Styles: map[string]Tuning{"noctalia": {HeadingFont: "Comic Neue"}}}, t.TempDir())
	var c Change
	mustJSON(t, `{"tune":{"colors":{"accent":"#112233"},"roundness":0,"headingFont":"Newsreader"}}`, &c)
	apply(t, m, c)
	s := tuneOf(m, "noctalia")
	if s.Colors["accent"] != "#112233" || s.Colors["onAccent"] != "#FFFFFF" || s.Roundness != 0 || s.HeadingFont != "Newsreader" {
		t.Fatalf("%+v", s)
	}
	if len(m.Settings().Warnings) == 0 {
		t.Error("a dark blue ring on navy gave no warning")
	}
	// Each style keeps its own tuning.
	apply(t, m, Change{Style: change("vercel")})
	if tuneOf(m, "vercel").Colors["accent"] != "#EDEDED" || tuneOf(m, "noctalia").Colors["accent"] != "#112233" {
		t.Error("the tuning moved to another style")
	}
	c = Change{}
	mustJSON(t, `{"tune":{"for":"noctalia","colors":{"accent":null},"roundness":null,"headingFont":null}}`, &c)
	apply(t, m, c)
	if s = tuneOf(m, "noctalia"); s.Colors["accent"] != "#F7E9A8" || s.HeadingFont != "Comic Neue" || !s.Overrides.empty() {
		t.Fatalf("%+v", s)
	}
}

// What the pages send ends up in a stylesheet and in a file.
func TestApplyRefuses(t *testing.T) {
	m := manager(t, Config{}, t.TempDir())
	before := m.State()
	for _, body := range []string{
		`{"style":"kde"}`,
		`{"tune":{"for":"kde"}}`,
		`{"tune":{"colors":{"accent":"red"}}}`,
		`{"tune":{"colors":{"accent":"#fff;}*{display:none"}}}`,
		`{"tune":{"colors":{"glow":"#ffffff"}}}`,
		`{"tune":{"roundness":101}}`,
		`{"tune":{"headingFont":"a\"; } body { x"}}`,
		`{"wallpaper":"upload"}`,
		`{"wallpaper":"/etc/passwd"}`,
		`{"dim":-1}`,
	} {
		var c Change
		mustJSON(t, body, &c)
		if m.Apply(c) == nil {
			t.Errorf("%s: no error", body)
		}
	}
	if m.State().Rev != before.Rev || m.State().Overridden {
		t.Error("a refused change left something behind")
	}
}

func TestWallpaperChoices(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "red.png")
	red := image.NewRGBA(image.Rect(0, 0, 64, 36))
	for i := range red.Pix {
		red.Pix[i] = []uint8{200, 30, 30, 255}[i%4]
	}
	if err := os.WriteFile(file, encode(red), 0o600); err != nil {
		t.Fatal(err)
	}
	m := manager(t, Config{Style: Wallpaper}, dir)
	if w := m.Settings().Wallpaper; w.Choice != ImageOwn || w.Config != ImageNone {
		t.Fatalf("the wallpaper style without a wallpaper: %+v", w)
	}
	own := m.Settings().Styles[4].Colors["accent"]

	m = manager(t, Config{Style: Wallpaper, Image: file}, dir)
	if w := m.Settings().Wallpaper; w.Choice != ImageConfig {
		t.Fatalf("%+v", w)
	}
	if m.Settings().Styles[4].Colors["accent"] == own {
		t.Error("the colours don't follow the wallpaper")
	}
	// A picture from the phone wins, and survives a restart.
	blue := image.NewRGBA(image.Rect(0, 0, 64, 36))
	for i := range blue.Pix {
		blue.Pix[i] = []uint8{30, 60, 220, 255}[i%4]
	}
	if err := m.Upload(encode(blue)); err != nil {
		t.Fatal(err)
	}
	m = manager(t, Config{Style: Wallpaper, Image: file}, dir)
	if w := m.Settings().Wallpaper; w.Choice != ImageUpload || !w.Upload {
		t.Fatalf("%+v", w)
	}
	if err := m.Reset(); err != nil {
		t.Fatal(err)
	}
	if w := m.Settings().Wallpaper; w.Choice != ImageConfig || w.Upload {
		t.Fatalf("after reset: %+v", w)
	}
	if _, err := os.Stat(m.uploadPath()); !os.IsNotExist(err) {
		t.Error("the phone's picture is still on the disk")
	}
	// Other styles can go without.
	apply(t, m, Change{Style: change("claude"), Wallpaper: change("none")})
	if _, _, ok := m.Picture(false); ok || m.State().Wallpaper {
		t.Error("none still shows a wallpaper")
	}
}

// Broken files never stop the TV from starting.
func TestBrokenFiles(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "style.json"), []byte(`{"style":"gone"}`), 0o600)
	os.WriteFile(filepath.Join(dir, "wallpaper"), []byte("not a picture"), 0o600)
	m, err := NewManager(Config{Style: "vercel", Image: "/does/not/exist.png"}, dir)
	if err == nil || strings.Count(err.Error(), "\n") != 2 {
		t.Errorf("want three problems, got: %v", err)
	}
	if st := m.State(); st.ID != "vercel" || st.Wallpaper {
		t.Fatalf("%+v", st)
	}
	os.WriteFile(filepath.Join(dir, "style.json"), []byte(`{`), 0o600)
	if m, _ = NewManager(Config{}, dir); m.State().ID != Default {
		t.Fatalf("%+v", m.State())
	}
}

func TestConfigCheck(t *testing.T) {
	for want, c := range map[string]Config{
		"no style \"kde\"": {Style: "kde"}, "styles: no style": {Styles: map[string]Tuning{"kde": {}}},
		"not a colour": {Styles: map[string]Tuning{"claude": {Colors: map[string]string{"text": "white"}}}},
		"roundness":    {Styles: map[string]Tuning{"claude": {Roundness: ptr(-1)}}},
		"full path":    {Image: "pic.png"}, "dim": {Dim: 101},
	} {
		if err := c.Check(); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%+v: got %v, want %q", c, err, want)
		}
	}
}

// Every variable the two pages use is in the stylesheet or set by the pages.
func TestPagesUseKnownVariables(t *testing.T) {
	m := manager(t, Config{}, t.TempDir())
	known := map[string]bool{"app": true, "wallpaper": true, "cover": true}
	for _, d := range regexp.MustCompile(`--([\w-]+):`).FindAllStringSubmatch(m.CSS(), -1) {
		known[d[1]] = true
	}
	for _, f := range []string{"tv/tv.css", "tv/tv.js", "remote/style.css", "remote/app.js", "remote/style.js", "remote/theme.js"} {
		b, err := os.ReadFile("../../web/" + f)
		if err != nil {
			t.Fatal(err)
		}
		for _, u := range regexp.MustCompile(`var\(--([\w-]+)`).FindAllStringSubmatch(string(b), -1) {
			if !known[u[1]] && !strings.HasPrefix(u[1], "l-") {
				t.Errorf("%s uses --%s, which no style sets", f, u[1])
			}
		}
	}
}

func mustJSON(t *testing.T, s string, v any) {
	t.Helper()
	if err := json.Unmarshal([]byte(s), v); err != nil {
		t.Fatal(err)
	}
}

func TestChangesMoveIntoTheConfig(t *testing.T) {
	dir := t.TempDir()
	m, err := NewManager(Config{Styles: map[string]Tuning{"claude": {BodyFont: "Geist Mono"}}}, dir)
	if err != nil {
		t.Fatal(err)
	}
	var c Change
	if err := json.Unmarshal([]byte(`{"style":"claude","tune":{"for":"claude","colors":{"accent":"#e0a040"},"roundness":30,"bodyFont":"Newsreader"},"dim":20}`), &c); err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(m.Apply(c), m.Upload(ownWallpaper)); err != nil {
		t.Fatal(err)
	}
	list, picture, mime := m.Changes()
	want := []Setting{{"style", "claude", false}, {"styles.claude.colors.accent", "#E0A040", false}, {"styles.claude.roundness", 30, false},
		{"styles.claude.bodyFont", "Newsreader", true}, {"wallpaper.image", File{}, false}, {"wallpaper.dim", 20, false}}
	if !reflect.DeepEqual(list, want) || !bytes.Equal(picture, ownWallpaper) || mime != "image/jpeg" {
		t.Errorf("%+v %d %s", list, len(picture), mime)
	}
	css := m.CSS()

	// The exported config brings it all.
	round := 30
	image := filepath.Join(t.TempDir(), "tv-wallpaper.jpg")
	os.WriteFile(image, ownWallpaper, 0o600)
	cfg := Config{Style: "claude", Styles: map[string]Tuning{"claude": {Colors: map[string]string{"accent": "#E0A040"}, Roundness: &round, BodyFont: "Newsreader"}},
		Image: image, Dim: 20}
	if m, err = NewManager(cfg, dir); err != nil {
		t.Fatal(err)
	}
	if m.State().Overridden || m.CSS() != css {
		t.Error("the changes still hide the config, or it looks different")
	}
	// A config that doesn't work is undone, and then they are needed again.
	if old, _ := NewManager(Config{}, dir); old.State().ID != "claude" {
		t.Error("the changes were lost before the config was kept")
	}
	if err := m.Settle(); err != nil {
		t.Fatal(err)
	}
	cfg.Style = "vercel"
	if m, _ = NewManager(cfg, dir); m.State().ID != "vercel" {
		t.Error("an old change hides what the config says now")
	}
}

// Decoding takes a few bytes a pixel, so the limit keeps a small TV's memory.
func TestHugePicture(t *testing.T) {
	var data bytes.Buffer
	if err := png.Encode(&data, image.NewGray(image.Rect(0, 0, 6000, 5000))); err != nil {
		t.Fatal(err)
	}
	if _, err := readPicture(data.Bytes()); err == nil {
		t.Fatal("30 megapixels: accepted")
	}
}

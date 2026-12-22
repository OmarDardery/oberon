package style

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
)

// Config is the style part of Oberon's config file.
type Config struct {
	// Style is the ID of the look to use. Default "noctalia".
	Style string
	// Styles tunes each look, by ID.
	Styles map[string]Tuning
	// Image is the wallpaper: a PNG or JPEG file, OwnImage, or empty for none.
	Image string
	// Dim lays more of the background colour over the wallpaper than
	// readable text needs, in percent.
	Dim int
}

// OwnImage as the wallpaper means Oberon's own picture.
const OwnImage = "oberon"

// Check reports what is wrong with the config.
func (c Config) Check() error {
	var errs []error
	if _, ok := Find(c.Style); !ok && c.Style != "" {
		errs = append(errs, fmt.Errorf("no style %q; use one of %s", c.Style, strings.Join(IDs(), ", ")))
	}
	for id, t := range c.Styles {
		if _, ok := Find(id); !ok {
			errs = append(errs, fmt.Errorf("styles: no style %q; use one of %s", id, strings.Join(IDs(), ", ")))
		}
		if err := t.Check(); err != nil {
			errs = append(errs, fmt.Errorf("styles.%s: %w", id, err))
		}
	}
	if c.Image != "" && c.Image != OwnImage && !filepath.IsAbs(c.Image) {
		errs = append(errs, fmt.Errorf("wallpaper.image: %q is neither a full path nor %q", c.Image, OwnImage))
	}
	if c.Dim < 0 || c.Dim > 100 {
		errs = append(errs, errors.New("wallpaper.dim must be from 0 to 100"))
	}
	return errors.Join(errs...)
}

// Choices for the wallpaper in an override.
const (
	ImageNone   = "none"
	ImageOwn    = OwnImage
	ImageUpload = "upload"
	// ImageConfig is the config's own file. It is only reported, never saved.
	ImageConfig = "config"
)

// overrides is what was changed from the web pages, saved in the state
// directory. An absent field leaves the config's value.
type overrides struct {
	Style     string            `json:"style,omitempty"`
	Styles    map[string]Tuning `json:"styles,omitempty"`
	Wallpaper string            `json:"wallpaper,omitempty"`
	Dim       *int              `json:"dim,omitempty"`
}

func (o overrides) empty() bool {
	return o.Style == "" && len(o.Styles) == 0 && o.Wallpaper == "" && o.Dim == nil
}

// Manager resolves the style in use and keeps the overrides.
type Manager struct {
	cfg Config
	dir string

	mu   sync.Mutex
	over overrides
	pics map[string]*picture // by choice: ImageConfig, ImageOwn, ImageUpload
	cur  current
}

// current is what the pages get.
type current struct {
	style Style
	css   string
	pic   *picture // nil without a wallpaper
	rev   string
}

// NewManager loads the saved overrides from dir. It always returns a working
// manager; the error lists what had to be left out.
func NewManager(cfg Config, dir string) (*Manager, error) {
	if cfg.Style == "" {
		cfg.Style = Default
	}
	m := &Manager{cfg: cfg, dir: dir, pics: map[string]*picture{}}
	var errs []error
	m.pics[ImageOwn] = ownPicture()
	if cfg.Image != "" && cfg.Image != OwnImage {
		if p, err := readFile(cfg.Image); err != nil {
			errs = append(errs, fmt.Errorf("wallpaper %s: %w", cfg.Image, err))
		} else {
			m.pics[ImageConfig] = p
		}
	}
	if p, err := readFile(m.uploadPath()); err == nil {
		m.pics[ImageUpload] = p
	} else if !errors.Is(err, os.ErrNotExist) {
		errs = append(errs, fmt.Errorf("the wallpaper from the remote: %w", err))
	}
	if data, err := os.ReadFile(m.path()); err == nil {
		var o overrides
		if err := json.Unmarshal(data, &o); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", m.path(), err))
		} else if err := (Config{Style: o.Style, Styles: o.Styles}).Check(); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", m.path(), err))
		} else {
			m.over = o
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		errs = append(errs, err)
	}
	m.refresh()
	return m, errors.Join(errs...)
}

func readFile(path string) (*picture, error) {
	st, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	// A file named in the config may be larger than an upload.
	if !st.Mode().IsRegular() || st.Size() > 8*MaxWallpaperBytes {
		return nil, errors.New("not a picture, or too large")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	return readPicture(data)
}

func (m *Manager) path() string       { return filepath.Join(m.dir, "style.json") }
func (m *Manager) uploadPath() string { return filepath.Join(m.dir, "wallpaper") }

// configChoice is the wallpaper the config asks for.
func (m *Manager) configChoice() string {
	switch {
	case m.cfg.Image == OwnImage:
		return ImageOwn
	case m.pics[ImageConfig] != nil:
		return ImageConfig
	}
	return ImageNone
}

// choice is the wallpaper in use for a style. The wallpaper style always has
// one: without any, it uses Oberon's own.
func (m *Manager) choice(id string) string {
	c := m.over.Wallpaper
	if c == "" || c != ImageNone && m.pics[c] == nil {
		c = m.configChoice()
	}
	if c == ImageNone && id == Wallpaper {
		c = ImageOwn
	}
	return c
}

func (m *Manager) styleID() string {
	if m.over.Style != "" {
		return m.over.Style
	}
	return m.cfg.Style
}

func (m *Manager) dim() int {
	if m.over.Dim != nil {
		return *m.over.Dim
	}
	return m.cfg.Dim
}

// configured is a style as the config has it, without the overrides.
func (m *Manager) configured(id string) Style {
	s, _ := Find(id)
	if id == Wallpaper {
		s.Colors = m.pics[m.choice(id)].palette()
	}
	return s.with(m.cfg.Styles[id])
}

func (m *Manager) resolve(id string) Style { return m.configured(id).with(m.over.Styles[id]) }

// refresh works out the style in use. Call it with mu held, or before the
// manager is shared.
func (m *Manager) refresh() {
	id := m.styleID()
	s := m.resolve(id)
	c := current{style: s, pic: m.pics[m.choice(id)]}
	veil, hash := 0.0, ""
	if c.pic != nil {
		veil = m.veil(s, c.pic)
		hash = c.pic.hash
	}
	c.css = s.css(veil)
	sum := sha256.Sum256([]byte(c.css + hash))
	c.rev = hex.EncodeToString(sum[:6])
	m.cur = c
}

func (m *Manager) veil(s Style, p *picture) float64 {
	need := p.veil(s.color("background"), s.color("text"), s.color("muted"), s.soft(), s.color("error"))
	return max(need, float64(m.dim())/100)
}

// State is the part of the style that goes into every state event.
type State struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	// Rev changes whenever the stylesheet or the wallpaper does.
	Rev       string `json:"rev"`
	Wallpaper bool   `json:"wallpaper"`
	// Overridden is set while the web pages' choices replace the config's.
	Overridden bool `json:"overridden"`
	// Styles are the looks to choose from.
	Styles []Name `json:"styles"`
}

// Name is a style's ID and label.
type Name struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

// State returns what the pages need to know about the style in use.
func (m *Manager) State() State {
	m.mu.Lock()
	defer m.mu.Unlock()
	st := State{ID: m.cur.style.ID, Label: m.cur.style.Label, Rev: m.cur.rev, Wallpaper: m.cur.pic != nil, Overridden: !m.over.empty()}
	for _, s := range Styles {
		st.Styles = append(st.Styles, Name{s.ID, s.Label})
	}
	return st
}

// CSS is the stylesheet of the style in use.
func (m *Manager) CSS() string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.cur.css
}

// Picture returns the wallpaper in use, or a small version of it.
func (m *Manager) Picture(small bool) (data []byte, mime string, ok bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p := m.cur.pic
	if p == nil {
		return nil, "", false
	}
	if small {
		return p.thumb, "image/jpeg", true
	}
	return p.data, p.mime, true
}

// StyleSettings is one style in Settings.
type StyleSettings struct {
	Name
	Colors      map[string]string `json:"colors"`
	Roundness   int               `json:"roundness"`
	HeadingFont string            `json:"headingFont"`
	BodyFont    string            `json:"bodyFont"`
	// Overrides is what the web pages changed about it.
	Overrides Tuning `json:"overrides"`
}

// Settings is everything the remote's style sheet shows.
type Settings struct {
	Style       string          `json:"style"`
	ConfigStyle string          `json:"configStyle"`
	Overridden  bool            `json:"overridden"`
	Styles      []StyleSettings `json:"styles"`
	Tokens      []string        `json:"tokens"`
	Fonts       []string        `json:"fonts"`
	Wallpaper   struct {
		Choice string `json:"choice"`
		Config string `json:"config"`
		Upload bool   `json:"upload"` // a picture was sent from the remote
		// Dim is the least dimming asked for; Dimmed is what it takes for
		// readable text, or Dim if that is more. Both in percent.
		Dim    int `json:"dim"`
		Dimmed int `json:"dimmed"`
	} `json:"wallpaper"`
	Warnings []string `json:"warnings"`
}

// Settings returns the settings in use and where they come from.
func (m *Manager) Settings() Settings {
	m.mu.Lock()
	defer m.mu.Unlock()
	id := m.styleID()
	s := Settings{
		Style: id, ConfigStyle: m.cfg.Style, Overridden: !m.over.empty(), Tokens: Tokens,
		Fonts: slices.Clone(Fonts), Warnings: m.cur.style.Warnings(),
	}
	if s.Warnings == nil {
		s.Warnings = []string{}
	}
	for _, b := range Styles {
		r := m.resolve(b.ID)
		s.Styles = append(s.Styles, StyleSettings{
			Name: Name{b.ID, b.Label}, Colors: r.Colors, Roundness: r.Roundness,
			HeadingFont: r.HeadingFont, BodyFont: r.BodyFont, Overrides: m.over.Styles[b.ID],
		})
		// Fonts named in the config can be picked too.
		for _, f := range []string{m.configured(b.ID).HeadingFont, m.configured(b.ID).BodyFont, r.HeadingFont, r.BodyFont} {
			if !slices.Contains(s.Fonts, f) {
				s.Fonts = append(s.Fonts, f)
			}
		}
	}
	s.Wallpaper.Choice = m.choice(id)
	s.Wallpaper.Config = m.configChoice()
	s.Wallpaper.Upload = m.pics[ImageUpload] != nil
	s.Wallpaper.Dim = m.dim()
	if m.cur.pic != nil {
		s.Wallpaper.Dimmed = int(m.veil(m.cur.style, m.cur.pic)*100 + 0.5)
	}
	return s
}

// Field is a value in a Change: left out, null for "back to the config's", or
// a new value.
type Field[T any] struct {
	Set   bool
	Value *T
}

// UnmarshalJSON implements json.Unmarshaler. It is only called for fields
// that are present.
func (f *Field[T]) UnmarshalJSON(b []byte) error {
	f.Set = true
	return json.Unmarshal(b, &f.Value)
}

// Change is what the web pages ask for.
type Change struct {
	Style Field[string] `json:"style"`
	// Tune changes one style: the one in For, or the one in use.
	Tune *struct {
		For         string                   `json:"for"`
		Colors      map[string]Field[string] `json:"colors"`
		Roundness   Field[int]               `json:"roundness"`
		HeadingFont Field[string]            `json:"headingFont"`
		BodyFont    Field[string]            `json:"bodyFont"`
	} `json:"tune"`
	Wallpaper Field[string] `json:"wallpaper"`
	Dim       Field[int]    `json:"dim"`
}

// Apply saves a change. A value that is the same as the config's is not kept
// as an override, so the page follows later changes to the config again.
func (m *Manager) Apply(c Change) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	next := m.over
	if c.Style.Set {
		next.Style = value(c.Style)
		if _, ok := Find(next.Style); !ok && next.Style != "" {
			return fmt.Errorf("no style %q; use one of %s", next.Style, strings.Join(IDs(), ", "))
		}
		if next.Style == m.cfg.Style {
			next.Style = ""
		}
	}
	if t := c.Tune; t != nil {
		id := t.For
		if id == "" {
			id = m.styleID()
		}
		if _, ok := Find(id); !ok {
			return fmt.Errorf("no style %q", id)
		}
		base := m.configured(id)
		tune := next.Styles[id]
		colors := map[string]string{}
		for k, v := range tune.Colors {
			colors[k] = v
		}
		for k, f := range t.Colors {
			v := strings.ToUpper(value(f))
			if v == "" || v == base.Colors[k] {
				delete(colors, k)
			} else {
				colors[k] = v
			}
		}
		tune.Colors = colors
		if t.Roundness.Set {
			tune.Roundness = t.Roundness.Value
			if tune.Roundness != nil && *tune.Roundness == base.Roundness {
				tune.Roundness = nil
			}
		}
		if t.HeadingFont.Set {
			tune.HeadingFont = value(t.HeadingFont)
			if tune.HeadingFont == base.HeadingFont {
				tune.HeadingFont = ""
			}
		}
		if t.BodyFont.Set {
			tune.BodyFont = value(t.BodyFont)
			if tune.BodyFont == base.BodyFont {
				tune.BodyFont = ""
			}
		}
		if err := tune.Check(); err != nil {
			return err
		}
		styles := map[string]Tuning{}
		for k, v := range next.Styles {
			styles[k] = v
		}
		if styles[id] = tune; tune.empty() {
			delete(styles, id)
		}
		next.Styles = styles
	}
	if c.Wallpaper.Set {
		w := value(c.Wallpaper)
		switch {
		case w == "" || w == ImageConfig || w == m.configChoice():
			w = ""
		case w != ImageNone && m.pics[w] == nil:
			return fmt.Errorf("no wallpaper %q", w)
		}
		next.Wallpaper = w
	}
	if c.Dim.Set {
		if v := c.Dim.Value; v != nil && (*v < 0 || *v > 100) {
			return errors.New("dim must be from 0 to 100")
		}
		if next.Dim = c.Dim.Value; next.Dim != nil && *next.Dim == m.cfg.Dim {
			next.Dim = nil
		}
	}
	return m.save(next)
}

func value[T any](f Field[T]) T {
	var zero T
	if f.Value == nil {
		return zero
	}
	return *f.Value
}

// Upload makes a picture from the remote the wallpaper.
func (m *Manager) Upload(data []byte) error {
	p, err := readPicture(data)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := writeFile(m.uploadPath(), data); err != nil {
		return err
	}
	m.pics[ImageUpload] = p
	next := m.over
	next.Wallpaper = ImageUpload
	return m.save(next)
}

// Reset drops every override and the uploaded picture, so the config applies.
func (m *Manager) Reset() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := os.Remove(m.uploadPath()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	delete(m.pics, ImageUpload)
	return m.save(overrides{})
}

// Export returns the overrides and the uploaded picture, both nil without any.
func (m *Manager) Export() (json.RawMessage, []byte) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.over.empty() {
		return nil, nil
	}
	data, _ := json.Marshal(m.over)
	if p := m.pics[ImageUpload]; p != nil && m.over.Wallpaper == ImageUpload {
		return data, p.data
	}
	return data, nil
}

// Import takes over what Export gave. With dry it only checks it.
func (m *Manager) Import(over json.RawMessage, wallpaper []byte, dry bool) error {
	var o overrides
	if err := json.Unmarshal(over, &o); err != nil {
		return err
	}
	if err := (Config{Style: o.Style, Styles: o.Styles}).Check(); err != nil {
		return err
	}
	var p *picture
	if wallpaper != nil {
		var err error
		if p, err = readPicture(wallpaper); err != nil {
			return err
		}
	}
	if dry {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if p != nil {
		if err := writeFile(m.uploadPath(), wallpaper); err != nil {
			return err
		}
		m.pics[ImageUpload] = p
	}
	return m.save(o)
}

// save writes the overrides and applies them. mu is held.
func (m *Manager) save(o overrides) error {
	if o.empty() {
		if err := os.Remove(m.path()); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	} else {
		data, err := json.MarshalIndent(o, "", "  ")
		if err != nil {
			return err
		}
		if err := writeFile(m.path(), data); err != nil {
			return err
		}
	}
	m.over = o
	m.refresh()
	return nil
}

func writeFile(path string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(path+".tmp", data, 0o600); err != nil {
		return err
	}
	return os.Rename(path+".tmp", path)
}

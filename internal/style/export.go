package style

import (
	"crypto/sha256"
	"encoding/hex"
	"maps"
	"slices"
	"strings"
)

// Setting is something that was changed on the TV or the phone, as an option of
// the Nix module.
type Setting struct {
	// Key is its name under programs.oberon.
	Key string
	// Value is a string, a number, File or nil for null.
	Value any
	// InConfig means that the config sets it as well, to something else.
	InConfig bool
}

// File as a value is the picture that Changes returns.
type File struct{}

// Changes lists what replaces the config's settings, with the picture from the
// phone if it is in use. mime is its type.
func (m *Manager) Changes() (list []Setting, picture []byte, mime string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	add := func(key string, value any, inConfig bool) { list = append(list, Setting{key, value, inConfig}) }
	if m.over.Style != "" {
		add("style", m.over.Style, m.cfg.Style != Default)
	}
	for _, id := range slices.Sorted(maps.Keys(m.over.Styles)) {
		t, cfg, key := m.over.Styles[id], m.cfg.Styles[id], "styles."+id+"."
		for _, token := range Tokens {
			if c := t.Colors[token]; c != "" {
				add(key+"colors."+token, c, cfg.Colors[token] != "")
			}
		}
		if t.Roundness != nil {
			add(key+"roundness", *t.Roundness, cfg.Roundness != nil)
		}
		if t.HeadingFont != "" {
			add(key+"headingFont", t.HeadingFont, cfg.HeadingFont != "")
		}
		if t.BodyFont != "" {
			add(key+"bodyFont", t.BodyFont, cfg.BodyFont != "")
		}
	}
	switch p := m.pics[ImageUpload]; {
	case m.over.Wallpaper == ImageNone:
		add("wallpaper.image", nil, m.cfg.Image != "")
	case m.over.Wallpaper == ImageOwn:
		add("wallpaper.image", ImageOwn, m.cfg.Image != "")
	case m.over.Wallpaper == ImageUpload && p != nil:
		add("wallpaper.image", File{}, m.cfg.Image != "")
		picture, mime = p.data, p.mime
	}
	if m.over.Dim != nil {
		add("wallpaper.dim", *m.over.Dim, m.cfg.Dim != 0)
	}
	return list, picture, mime
}

// without leaves out what the config says as well by now, for example because
// the changes were exported into it. Otherwise they would hide what the config
// says later.
func (m *Manager) without(o overrides) overrides {
	if o.Style == m.cfg.Style {
		o.Style = ""
	}
	if o.Dim != nil && *o.Dim == m.cfg.Dim {
		o.Dim = nil
	}
	if o.Wallpaper == m.configChoice() || (o.Wallpaper == ImageUpload && m.uploadInConfig()) {
		o.Wallpaper = ""
	}
	var styles map[string]Tuning
	for id, t := range o.Styles {
		cfg := m.cfg.Styles[id]
		t.Colors = maps.Clone(t.Colors)
		maps.DeleteFunc(t.Colors, func(token, c string) bool { return strings.EqualFold(c, cfg.Colors[token]) })
		if t.Roundness != nil && cfg.Roundness != nil && *t.Roundness == *cfg.Roundness {
			t.Roundness = nil
		}
		if t.HeadingFont == cfg.HeadingFont {
			t.HeadingFont = ""
		}
		if t.BodyFont == cfg.BodyFont {
			t.BodyFont = ""
		}
		if t.empty() {
			continue
		}
		if styles == nil {
			styles = map[string]Tuning{}
		}
		styles[id] = t
	}
	o.Styles = styles
	return o
}

func (m *Manager) uploadInConfig() bool {
	p := m.pics[ImageUpload]
	if p == nil || m.cfg.ImageSHA256 == "" {
		return false
	}
	sum := sha256.Sum256(p.data)
	return hex.EncodeToString(sum[:]) == m.cfg.ImageSHA256
}

// Settle saves what NewManager left out because the config has it.
func (m *Manager) Settle() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.stale {
		return nil
	}
	m.stale = false
	return m.save(m.over)
}

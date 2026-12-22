package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/OmarDardery/oberon/internal/config"
	"github.com/OmarDardery/oberon/internal/umbriel"
)

// A website shortcut is a web app added from the remote or the home screen
// instead of the config. It opens fullscreen in its own kiosk browser
// profile, like a web app from the config, and is saved in the state dir.
type shortcut struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	URL  string `json:"url"`
	Icon string `json:"icon"`
}

// LoadShortcuts adds saved shortcuts to the config's app list.
func LoadShortcuts(cfg *config.Config) error {
	data, err := os.ReadFile(cfg.ShortcutsPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var list []shortcut
	if err := json.Unmarshal(data, &list); err != nil {
		return fmt.Errorf("%s: %w", cfg.ShortcutsPath(), err)
	}
	var errs []error
	for i, s := range list {
		off := false
		// An app in the config may have taken the ID since; keep the site.
		for base, n := s.ID, 2; ; n++ {
			if _, taken := cfg.App(s.ID); !taken {
				break
			}
			s.ID = fmt.Sprintf("%s-%d", base, n)
		}
		errs = append(errs, cfg.AddShortcut(config.App{
			ID: s.ID, Name: s.Name, URL: s.URL, Icon: s.Icon,
			Order: 1000 + i, StartOnBoot: &off,
		}))
	}
	return errors.Join(errs...)
}

var slugRe = regexp.MustCompile(`[^a-z0-9]+`)

// CheckURL accepts http and https addresses only. Without a scheme, addresses
// that can only be in the home network get http, everything else https.
func CheckURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if !strings.Contains(raw, "://") {
		scheme := "https://"
		if u, err := url.Parse("http://" + raw); err == nil && homeHost(u.Hostname()) {
			scheme = "http://"
		}
		raw = scheme + raw
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", errors.New("enter a web address starting with http:// or https://")
	}
	return u.String(), nil
}

// homeHost reports whether a host is an IP address or a name that only
// resolves on the home network. Such services rarely have a certificate.
func homeHost(host string) bool {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	if host == "" {
		return false
	}
	if net.ParseIP(host) != nil || !strings.Contains(host, ".") {
		return true
	}
	for _, s := range []string{".local", ".lan", ".home.arpa", ".internal", ".localhost"} {
		if strings.HasSuffix(host, s) {
			return true
		}
	}
	return false
}

// AddShortcut adds a website as a tile. It returns the new app's ID.
func (d *Daemon) AddShortcut(name, rawURL, icon string) (string, error) {
	u, err := CheckURL(rawURL)
	if err != nil {
		return "", err
	}
	name = strings.TrimSpace(name)
	if name == "" {
		parsed, _ := url.Parse(u)
		name = strings.TrimPrefix(parsed.Hostname(), "www.")
	}
	if len([]rune(name)) > 40 {
		name = string([]rune(name)[:40])
	}
	if icon == "" {
		icon = "globe"
	}
	base := strings.Trim(slugRe.ReplaceAllString(strings.ToLower(name), "-"), "-")
	if base == "" {
		base = "site"
	}
	base = "web-" + base
	if len(base) > 28 {
		base = strings.TrimRight(base[:28], "-")
	}
	id := base
	for i := 2; ; i++ {
		if _, taken := d.cfg.App(id); !taken {
			break
		}
		id = fmt.Sprintf("%s-%d", base, i)
	}
	off := false
	order := 1000 + len(d.cfg.Sorted())
	if err := d.cfg.AddShortcut(config.App{ID: id, Name: name, URL: u, Icon: icon, Order: order, StartOnBoot: &off}); err != nil {
		return "", err
	}
	if err := d.saveShortcuts(); err != nil {
		_ = d.cfg.RemoveShortcut(id)
		return "", err
	}
	d.log.Info("added website shortcut", "app", id, "url", u)
	d.changed()
	return id, nil
}

// RemoveShortcut stops and removes a website shortcut.
func (d *Daemon) RemoveShortcut(ctx context.Context, id string) error {
	a, ok := d.cfg.App(id)
	if !ok {
		return noApp(id)
	}
	if !a.Shortcut {
		return errorf(ErrInvalid, "%s comes from the config; remove it there", a.Name)
	}
	if err := d.Stop(ctx, id); err != nil {
		return err
	}
	if err := d.cfg.RemoveShortcut(id); err != nil {
		return err
	}
	_ = os.RemoveAll(filepath.Join(d.cfg.StateDir, "profiles", id))
	d.changed()
	return d.saveShortcuts()
}

func (d *Daemon) saveShortcuts() error {
	var list []shortcut
	for _, a := range d.cfg.Sorted() {
		if a.Shortcut {
			list = append(list, shortcut{ID: a.ID, Name: a.Name, URL: a.URL, Icon: a.Icon})
		}
	}
	data, err := json.MarshalIndent(list, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(d.cfg.StateDir, 0o700); err != nil {
		return err
	}
	tmp := d.cfg.ShortcutsPath() + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, d.cfg.ShortcutsPath()); err != nil {
		return err
	}
	if _, _, err := umbriel.WriteFragments(d.cfg); err != nil {
		d.log.Warn("write Umbriel fragment for shortcuts", "err", err)
	}
	return nil
}

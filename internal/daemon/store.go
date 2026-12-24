package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/OmarDardery/oberon/internal/config"
	"github.com/OmarDardery/oberon/internal/profile"
	"github.com/OmarDardery/oberon/internal/sock"
	"github.com/OmarDardery/oberon/internal/store"
	"github.com/OmarDardery/oberon/internal/umbriel"
)

// StoreState is what the pages show about the app installer.
type StoreState struct {
	// Ready is false while the service that installs apps can't be reached.
	Ready bool `json:"ready"`
	store.Status
}

// storeSide is the daemon's side of the app installer.
type storeSide struct {
	client  *store.Client
	catalog *store.Catalog
	status  store.Status // guarded by Daemon.mu
	ready   bool
	apps    string // the version of the installed apps that the daemon shows
}

func newStoreSide(cfg *config.Config) *storeSide {
	if cfg.Store.Socket == "" {
		return nil
	}
	return &storeSide{client: store.NewClient(cfg.Store.Socket), catalog: store.NewCatalog(cfg.Store.System)}
}

// FollowStore keeps the installer's state current until ctx ends. Run starts it.
func (d *Daemon) FollowStore(ctx context.Context) {
	if d.store == nil {
		return
	}
	var since int64
	for ctx.Err() == nil {
		c, cancel := context.WithTimeout(ctx, 40*time.Second)
		st, err := d.store.client.Status(c, since)
		cancel()
		d.mu.Lock()
		same := d.store.ready == (err == nil) && (err != nil || st.Rev == d.store.status.Rev)
		d.store.ready = err == nil
		if err == nil {
			d.store.status = st
			since = st.Rev
		}
		d.mu.Unlock()
		if err == nil {
			d.followApps(ctx, st.Apps)
			if st.Job == nil || st.Job.Over() {
				d.settle()
			}
		}
		if !same {
			d.changed()
		}
		if err != nil {
			since = 0
			select {
			case <-ctx.Done():
			case <-time.After(3 * time.Second):
			}
		}
	}
}

// followApps shows the apps that were installed or removed since.
func (d *Daemon) followApps(ctx context.Context, version string) {
	if version == d.store.apps || d.ReadConfig == nil {
		return
	}
	next, err := d.ReadConfig()
	if err == nil {
		err = d.Reload(ctx, next)
	}
	if err != nil {
		// Something else in the config changed too; the rebuild that did it
		// tells the daemon.
		d.log.Warn("read the installed apps", "err", err)
		return
	}
	d.store.apps = version
}

func (d *Daemon) storeStateLocked() *StoreState {
	if d.store == nil {
		return nil
	}
	return &StoreState{Ready: d.store.ready, Status: d.store.status}
}

var errNoStore = errorf(ErrNotFound, "installing apps is not turned on; set programs.oberon.store.enable")

// StoreApp is one app in a search result.
type StoreApp struct {
	store.CatalogApp
	// App is its home screen ID, if it is installed.
	App string `json:"app,omitempty"`
}

// StoreSearch looks through the apps that can be installed.
func (d *Daemon) StoreSearch(query, category string, offset int) ([]StoreApp, int, error) {
	if d.store == nil {
		return nil, 0, errNoStore
	}
	list, total := d.store.catalog.Search(query, category, offset, 60)
	have := map[string]string{}
	for _, a := range d.cfg.Sorted() {
		if a.Installed != "" {
			have[a.Installed] = a.ID
		}
	}
	out := make([]StoreApp, 0, len(list))
	for _, a := range list {
		id := have[a.ID]
		// Or the config brings it.
		if c, ok := d.cfg.App(profile.ID(a.ID)); id == "" && ok && c.Package != "" && c.Installed == "" {
			id = c.ID
		}
		out = append(out, StoreApp{a, id})
	}
	return out, total, nil
}

// StoreIcon is the file name of a catalog app's picture, or "".
func (d *Daemon) StoreIcon(id string) string {
	if d.store == nil {
		return ""
	}
	a, _ := d.store.catalog.Get(id)
	return a.Icon
}

// Install asks the service to install an app from the catalog.
func (d *Daemon) Install(ctx context.Context, pkg string, unfree bool, pin string) error {
	_, err := d.Ask(ctx, "install", store.Request{Package: pkg, Unfree: unfree, PIN: pin})
	return err
}

// Uninstall stops an installed app and asks the service to remove it.
func (d *Daemon) Uninstall(ctx context.Context, id, pin string) error {
	a, ok := d.cfg.App(id)
	if !ok {
		return noApp(id)
	}
	if a.Installed == "" {
		return errorf(ErrInvalid, "%s comes from the Nix config; remove it there", a.Name)
	}
	_, err := d.Ask(ctx, "remove", store.Request{Package: a.Installed, PIN: pin})
	return err
}

// Ask passes a request about the system and its config on to the service, and
// returns its answer.
func (d *Daemon) Ask(ctx context.Context, action string, q store.Request) (json.RawMessage, error) {
	if d.store == nil {
		return nil, errNoStore
	}
	var out json.RawMessage
	err := d.store.client.Do(ctx, action, q, &out)
	return out, storeError(err)
}

// checkPIN is for what the daemon keeps behind the PIN itself.
func (d *Daemon) checkPIN(ctx context.Context, pin string) error {
	_, err := d.Ask(ctx, "pin", store.Request{PIN: pin})
	return err
}

// RestartSystem restarts the machine.
func (d *Daemon) RestartSystem(ctx context.Context) error {
	_, err := d.Ask(ctx, "restart", store.Request{})
	return err
}

// PowerOff turns the machine off.
func (d *Daemon) PowerOff(ctx context.Context) error {
	_, err := d.Ask(ctx, "poweroff", store.Request{})
	return err
}

func storeError(err error) error {
	var e *sock.StatusError
	if errors.As(err, &e) {
		kind := ErrInvalid
		switch e.Code {
		case http.StatusForbidden:
			kind = ErrNotAllowed
		case http.StatusNotFound:
			kind = ErrNotFound
		}
		return errorf(kind, "%s", e.Msg)
	}
	return err
}

// Reload takes over the apps of a new config, without disturbing the apps that
// stay the same. It returns config.ErrRestart when more than that changed.
func (d *Daemon) Reload(ctx context.Context, next *config.Config) error {
	view := d.View()
	changed, err := d.cfg.Reload(next)
	if err != nil {
		return err
	}
	if err := d.scripts.Use(next.Scripts); err != nil {
		d.log.Error("read the scripts", "err", err)
	}
	for _, w := range next.Warnings {
		d.log.Warn(w)
	}
	for _, id := range changed {
		if view == id {
			_ = d.Home(ctx)
		}
		if err := d.apps.Stop(id); err != nil {
			d.log.Warn("stop app", "app", id, "err", err)
		}
	}
	if _, there := d.cfg.App(view); len(changed) > 0 && (!there || slices.Contains(changed, view)) {
		// With the workspace of an app gone, Umbriel may show an empty one.
		_ = d.switchTo(ctx, config.HomeWorkspace)
	}
	d.mu.Lock()
	clear(d.owners) // app IDs may belong to other apps now
	d.mu.Unlock()
	if _, _, err := umbriel.WriteFragments(d.cfg); err != nil {
		d.log.Error("write Umbriel fragment", "err", err)
	}
	d.log.Info("reloaded the apps", "changed", changed)
	d.settled.Store(false)
	if d.store == nil {
		d.settle()
	}
	d.changed()
	return nil
}

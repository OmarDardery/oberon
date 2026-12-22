package daemon

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/OmarDardery/oberon/internal/config"
	"github.com/OmarDardery/oberon/internal/store"
)

// StoreState is what the pages show about the app installer.
type StoreState struct {
	// Ready is false while the service that installs apps can't be reached.
	Ready   bool       `json:"ready"`
	PinSet  bool       `json:"pinSet"`
	Restart bool       `json:"restart"`
	Job     *store.Job `json:"job,omitempty"`
}

// storeSide is the daemon's side of the app installer.
type storeSide struct {
	client  *store.Client
	catalog *store.Catalog
	status  store.Status // guarded by Daemon.mu
	ready   bool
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

func (d *Daemon) storeStateLocked() *StoreState {
	if d.store == nil {
		return nil
	}
	st := d.store.status
	return &StoreState{Ready: d.store.ready, PinSet: st.PinSet, Restart: st.Restart, Job: st.Job}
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
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make([]StoreApp, 0, len(list))
	for _, a := range list {
		out = append(out, StoreApp{a, d.store.status.Installed[a.ID]})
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
	if d.store == nil {
		return errNoStore
	}
	_, err := d.store.client.Install(ctx, pkg, unfree, pin)
	return storeError(err)
}

// Uninstall stops an installed app and asks the service to remove it.
func (d *Daemon) Uninstall(ctx context.Context, id, pin string) error {
	if d.store == nil {
		return errNoStore
	}
	a, ok := d.cfg.App(id)
	if !ok {
		return noApp(id)
	}
	if !a.Installed {
		return errorf(ErrInvalid, "%s comes from the Nix config; remove it there", a.Name)
	}
	_, err := d.store.client.Remove(ctx, id, pin)
	return storeError(err)
}

// UpdateSystem asks the service for newer versions of everything.
func (d *Daemon) UpdateSystem(ctx context.Context, pin string) error {
	if d.store == nil {
		return errNoStore
	}
	_, err := d.store.client.Update(ctx, pin)
	return storeError(err)
}

// RestartSystem restarts the machine.
func (d *Daemon) RestartSystem(ctx context.Context) error { return d.power(ctx, false) }

// PowerOff turns the machine off.
func (d *Daemon) PowerOff(ctx context.Context) error { return d.power(ctx, true) }

func (d *Daemon) power(ctx context.Context, off bool) error {
	if d.store == nil {
		return errNoStore
	}
	return storeError(d.store.client.Restart(ctx, off))
}

func storeError(err error) error {
	var e *store.StatusError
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
	d.mu.Lock()
	clear(d.owners) // app IDs may belong to other apps now
	d.mu.Unlock()
	d.log.Info("reloaded the apps", "changed", changed)
	d.changed()
	return nil
}

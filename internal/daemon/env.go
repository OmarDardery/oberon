package daemon

import (
	"context"
	"maps"

	"github.com/OmarDardery/oberon/internal/config"
	"github.com/OmarDardery/oberon/internal/env"
)

// envOf puts an app's environment variables together: those for all apps, then
// its own, and each time the config, its files and what was added on the phone.
// The later one wins.
func (d *Daemon) envOf(a config.App) map[string]string {
	out := map[string]string{}
	add := func(set map[string]string, files []string, app string) {
		maps.Copy(out, set)
		vars, err := env.ReadFiles(files)
		if err != nil {
			d.log.Warn("read environment files", "app", a.ID, "err", err)
		}
		maps.Copy(out, vars)
		if vars, err = d.vars.For(app); err != nil {
			d.log.Warn("read the variables from the phone", "err", err)
		}
		maps.Copy(out, vars)
	}
	add(d.cfg.Env, d.cfg.EnvFiles, "")
	add(a.Env, a.EnvFiles, a.ID)
	return out
}

// Vars names the environment variables that were added on the phone. Their
// values never leave the TV.
func (d *Daemon) Vars() ([]env.Var, error) {
	if d.store == nil {
		return nil, errNoStore
	}
	return d.vars.List()
}

// SetVar sets an environment variable for one app or, with "", for all. An empty
// value removes it. It takes the PIN, because a variable can make an app load
// other code.
func (d *Daemon) SetVar(ctx context.Context, app, name, value, pin string) error {
	if d.store == nil {
		return errNoStore
	}
	if _, ok := d.cfg.App(app); app != "" && !ok && value != "" {
		return noApp(app)
	}
	if err := d.store.client.CheckPIN(ctx, pin); err != nil {
		return storeError(err)
	}
	if err := d.vars.Set(app, name, value); err != nil {
		return errorf(ErrInvalid, "%s", err)
	}
	return nil
}

package daemon

import (
	"context"
	"errors"

	"github.com/OmarDardery/oberon/internal/scripts"
)

func scriptError(err error) error {
	switch {
	case errors.Is(err, scripts.ErrNone):
		return errorf(ErrNotFound, "%s", err)
	case errors.Is(err, scripts.ErrInvalid):
		return errorf(ErrInvalid, "%s", err)
	}
	return err
}

// RunScript presses a script's button. Any paired phone may; who is its name.
func (d *Daemon) RunScript(id, who string) error { return scriptError(d.scripts.Run(id, who)) }

// StopScript ends a script that runs.
func (d *Daemon) StopScript(id string) error {
	d.scripts.Stop(id)
	return nil
}

// ScriptOutput is the end of what a script wrote when it last ran.
func (d *Daemon) ScriptOutput(id string) (string, error) {
	out, err := d.scripts.Output(id)
	return out, scriptError(err)
}

// scriptPIN checks the PIN, without which nobody sees or changes the text of a
// script: a script can do on the TV what the TV's user can.
func (d *Daemon) scriptPIN(ctx context.Context, pin string) error {
	if d.store == nil {
		return errorf(ErrNotFound, "changing scripts takes the PIN, which comes with programs.oberon.store.enable; without it, use programs.oberon.scripts")
	}
	return d.checkPIN(ctx, pin)
}

// Script returns an added script, to change it.
func (d *Daemon) Script(ctx context.Context, id, pin string) (scripts.Script, error) {
	if err := d.scriptPIN(ctx, pin); err != nil {
		return scripts.Script{}, err
	}
	s, err := d.scripts.Get(id)
	return s, scriptError(err)
}

// SetScript adds a script, or changes the one with its ID.
func (d *Daemon) SetScript(ctx context.Context, s scripts.Script, pin string) error {
	if err := d.scriptPIN(ctx, pin); err != nil {
		return err
	}
	if err := d.scripts.Set(s); err != nil {
		return scriptError(err)
	}
	d.changed()
	return nil
}

// RemoveScript removes an added script.
func (d *Daemon) RemoveScript(ctx context.Context, id, pin string) error {
	if err := d.scriptPIN(ctx, pin); err != nil {
		return err
	}
	if err := d.scripts.Remove(id); err != nil {
		return scriptError(err)
	}
	d.changed()
	return nil
}

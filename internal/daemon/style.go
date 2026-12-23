package daemon

import "github.com/OmarDardery/oberon/internal/style"

// Look is the style the pages use. Read it freely; change it with SetStyle,
// SetWallpaper and ResetStyle, which tell the pages.
func (d *Daemon) Look() *style.Manager { return d.look }

// SetStyle changes the style, on top of what the config sets.
func (d *Daemon) SetStyle(c style.Change) error { return d.restyle(d.look.Apply(c)) }

// SetWallpaper makes a picture the wallpaper.
func (d *Daemon) SetWallpaper(data []byte) error { return d.restyle(d.look.Upload(data)) }

// ResetStyle goes back to the config's style and wallpaper.
func (d *Daemon) ResetStyle() error { return d.restyle(d.look.Reset()) }

func (d *Daemon) restyle(err error) error {
	if err != nil {
		return errorf(ErrInvalid, "%v", err)
	}
	d.changed()
	return nil
}

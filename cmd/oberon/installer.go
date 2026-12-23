package main

import (
	"context"
	"errors"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"

	"github.com/OmarDardery/oberon/internal/installer"
	"github.com/OmarDardery/oberon/internal/store"
)

// runInstaller serves the page that installs Oberon, on the USB stick.
func runInstaller(args []string) error {
	fs := flag.NewFlagSet("installer", flag.ContinueOnError)
	in := &installer.Installer{Root: "/mnt", State: "/run/oberon-installer", Log: slog.New(slog.NewTextHandler(os.Stderr, nil))}
	in.Access = accessFlags(fs)
	in.Access.Dir = in.State
	in.Sys = &store.Nix{Configuration: "default"}
	listen := fs.String("listen", "127.0.0.1:8096", "")
	fs.StringVar(&in.Template, "template", "", "folder with the files of /etc/nixos that don't depend on the machine")
	fs.StringVar(&in.Release, "release", "", "system.stateVersion")
	fs.StringVar(&in.XKB, "xkb", "/run/current-system/sw/share/X11/xkb", "")
	fs.StringVar(&in.Zoneinfo, "zoneinfo", "/etc/zoneinfo", "")
	fs.StringVar(&in.KeyboardFile, "keyboard-file", "", "Umbriel settings to write the chosen keyboard into")
	fs.Int64Var(&in.Size, "size", 0, "size of the installed system in bytes")
	if err := fs.Parse(args); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	srv := &http.Server{Addr: *listen, Handler: in.Handler()}
	go func() { <-ctx.Done(); _ = srv.Close() }()
	if err := srv.ListenAndServe(); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

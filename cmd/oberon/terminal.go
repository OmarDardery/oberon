package main

import (
	"flag"
	"log/slog"
	"net"
	"os"
	"strings"
	"time"

	"github.com/OmarDardery/oberon/internal/terminal"
)

// runTerminalService gives one phone a shell. systemd starts it for each
// connection, with the socket as its standard input.
func runTerminalService(args []string) error {
	fs := flag.NewFlagSet("terminal-service", flag.ContinueOnError)
	users := fs.String("users", "", "who may log in, with commas between them")
	su := fs.String("su", "/run/wrappers/bin/su", "")
	state := fs.String("state", os.Getenv("STATE_DIRECTORY"), "the service's own folder")
	idle := fs.Duration("idle", 15*time.Minute, "close a shell after this long without anything happening")
	if err := fs.Parse(args); err != nil {
		return err
	}
	c, err := net.FileConn(os.Stdin)
	if err != nil {
		return err
	}
	s := &terminal.Service{
		Users: strings.Split(*users, ","), State: *state, Su: *su, Idle: *idle,
		Log: slog.New(slog.NewTextHandler(os.Stderr, nil)),
	}
	return s.Serve(c)
}

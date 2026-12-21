// Command oberon is a TV-style home screen and phone remote for the Umbriel
// Wayland compositor. One binary holds the daemon and its command line.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/OmarDardery/oberon/internal/config"
	"github.com/OmarDardery/oberon/internal/daemon"
	"github.com/OmarDardery/oberon/internal/remote"
	"github.com/OmarDardery/oberon/internal/umbriel"
	"github.com/OmarDardery/oberon/internal/wl"
)

// version is set by the Nix build.
var version = "dev"

const usage = `oberon: a TV home screen and phone remote for Umbriel

Usage:
  oberon daemon [--config FILE]   run the daemon (normally a systemd user service)
  oberon check [--config FILE]    check the config and print the Umbriel fragment
  oberon fragment [--config FILE] print only the Umbriel fragment

  oberon status                   show what is on screen
  oberon open APP                 open an app fullscreen
  oberon home                     go to the home screen
  oberon restart APP | stop APP   restart or stop an app
  oberon overview                 toggle Umbriel's workspace overview
  oberon key KEY                  press a remote key (up, down, left, right,
                                  select, back, home, playpause, volup, ...)
  oberon combo COMBO              press a key combo, for example ctrl+v
  oberon text TEXT...             type text into the focused app
  oberon screen wake|off          screen power (off dims while a hold is active)
  oberon hold REASON SECONDS      keep the screen on (0 seconds releases)
  oberon screensaver on|off       idle hooks for Noctalia's idle service
  oberon pair                     show a pairing code on the TV and print it
  oberon devices                  list paired phones
  oberon unpair NAME|ID|--all     forget a paired phone, or every one
  oberon version

The config file defaults to $OBERON_CONFIG, then $XDG_CONFIG_HOME/oberon/config.json.
`

func main() {
	if len(os.Args) < 2 {
		fmt.Fprint(os.Stderr, usage)
		os.Exit(2)
	}
	var err error
	cmd, args := os.Args[1], os.Args[2:]
	switch cmd {
	case "daemon":
		err = runDaemon(args)
	case "check":
		err = runCheck(args)
	case "fragment":
		err = runFragment(args)
	case "version", "--version":
		fmt.Println("oberon", version)
	case "help", "-h", "--help":
		fmt.Print(usage)
	default:
		err = runClient(cmd, args)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "oberon:", err)
		os.Exit(1)
	}
}

func configPath(fs *flag.FlagSet, args []string) (string, error) {
	def := os.Getenv("OBERON_CONFIG")
	if def == "" {
		base := os.Getenv("XDG_CONFIG_HOME")
		if base == "" {
			home, _ := os.UserHomeDir()
			base = filepath.Join(home, ".config")
		}
		def = filepath.Join(base, "oberon", "config.json")
	}
	p := fs.String("config", def, "config file")
	if err := fs.Parse(args); err != nil {
		return "", err
	}
	return *p, nil
}

func runCheck(args []string) error {
	path, err := configPath(flag.NewFlagSet("check", flag.ContinueOnError), args)
	if err != nil {
		return err
	}
	cfg, err := config.Load(path)
	if err != nil {
		return err
	}
	frag, err := umbriel.Fragment(cfg)
	if err != nil {
		return err
	}
	fmt.Printf("# %s is valid: %d apps, listening on %s\n# Fragment for %s:\n\n%s", path, len(cfg.Apps), cfg.Listen, cfg.FragmentPath, frag)
	return nil
}

// runFragment prints only the Umbriel fragment. The NixOS module runs it at
// build time to put the fragment in /etc/xdg/umbriel.
func runFragment(args []string) error {
	path, err := configPath(flag.NewFlagSet("fragment", flag.ContinueOnError), args)
	if err != nil {
		return err
	}
	cfg, err := config.Load(path)
	if err != nil {
		return err
	}
	frag, err := umbriel.Fragment(cfg)
	if err != nil {
		return err
	}
	fmt.Print(frag)
	return nil
}

func runDaemon(args []string) error {
	path, err := configPath(flag.NewFlagSet("daemon", flag.ContinueOnError), args)
	if err != nil {
		return err
	}
	log := slog.New(slog.NewTextHandler(os.Stderr, nil))
	cfg, err := config.Load(path)
	if err != nil {
		return err
	}
	if err := daemon.LoadShortcuts(cfg); err != nil {
		log.Error("load website shortcuts", "err", err)
	}
	if path, wrote, err := umbriel.WriteFragments(cfg); err != nil {
		log.Error("write Umbriel fragment", "path", path, "err", err)
	} else if wrote {
		log.Info("wrote Umbriel fragment; Umbriel reloads it if its config includes it", "path", path)
	}
	// Without WAYLAND_DISPLAY this fails at once; the systemd unit restarts
	// it with no start limit until Umbriel has set up the environment.
	umb, err := umbriel.NewClient()
	if err != nil {
		return err
	}
	tokens, err := remote.LoadTokens(filepath.Join(cfg.StateDir, "tokens.json"))
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	d := daemon.New(cfg, log, umb)
	go keepInput(ctx, d, log)

	srv := remote.New(d, tokens, log)
	homeURL, err := homeURL(cfg.Listen)
	if err != nil {
		return err
	}
	sock, err := remote.SocketPath()
	if err != nil {
		return err
	}
	errc := make(chan error, 1)
	go func() { errc <- srv.Listen(ctx, cfg.Listen, sock) }()
	d.SetRemoteURLs(remoteURLs(cfg))
	ran := make(chan struct{})
	go func() {
		defer close(ran)
		_ = d.Run(ctx, homeURL)
	}()
	select {
	case <-ctx.Done():
		err = <-errc
	case err = <-errc:
		stop()
	}
	// Give the apps their grace period to stop.
	select {
	case <-ran:
	case <-time.After(10 * time.Second):
	}
	return err
}

// homeURL is where the home screen browser loads its page: always the
// loopback side of the listen address.
func homeURL(listen string) (string, error) {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return "", fmt.Errorf("listen %q: %w", listen, err)
	}
	ip := net.ParseIP(host)
	if host == "" || ip == nil || ip.IsUnspecified() {
		host = "127.0.0.1"
		if ip != nil && ip.To4() == nil {
			host = "::1"
		}
	}
	return "http://" + net.JoinHostPort(host, port) + "/tv/", nil
}

// keepInput connects the virtual keyboard and pointer, and reconnects if the
// compositor drops them.
func keepInput(ctx context.Context, d *daemon.Daemon, log *slog.Logger) {
	for ctx.Err() == nil {
		p, err := wl.SocketPath()
		var in *wl.Input
		if err == nil {
			in, err = wl.NewInput(p)
		}
		if err != nil {
			log.Warn("virtual input unavailable, retrying", "err", err)
			select {
			case <-ctx.Done():
				return
			case <-time.After(5 * time.Second):
			}
			continue
		}
		log.Info("virtual keyboard connected", "pointer", in.HasPointer(), "idle", in.HasIdle())
		d.SetInput(in)
		watchIdle(ctx, d, in, log)
		select {
		case <-ctx.Done():
			in.Close()
			return
		case err := <-in.Err():
			log.Warn("virtual input lost", "err", err)
			d.SetInput(nil)
			in.Close()
		}
	}
}

// watchIdle starts Oberon's own idle timers, if the config turns them on.
func watchIdle(ctx context.Context, d *daemon.Daemon, in *wl.Input, log *slog.Logger) {
	idle := d.Config().Idle
	if idle.ScreensaverAfter == 0 && idle.ScreenOffAfter == 0 {
		return
	}
	if !in.HasIdle() {
		log.Warn("the compositor has no ext_idle_notifier_v1; idle timers are off")
		return
	}
	bg := func(fn func(context.Context) error, what string) func() {
		return func() {
			c, cancel := context.WithTimeout(ctx, 20*time.Second)
			defer cancel()
			if err := fn(c); err != nil {
				log.Warn(what, "err", err)
			}
		}
	}
	if idle.ScreensaverAfter > 0 {
		err := in.WatchIdle(time.Duration(idle.ScreensaverAfter)*time.Second,
			bg(func(c context.Context) error { return d.Screensaver(c, true) }, "screensaver on"),
			bg(func(c context.Context) error { return d.Screensaver(c, false) }, "screensaver off"))
		if err != nil {
			log.Warn("idle timer", "err", err)
		}
	}
	if idle.ScreenOffAfter > 0 {
		err := in.WatchIdle(time.Duration(idle.ScreenOffAfter)*time.Second,
			bg(d.ScreenOff, "screen off"), bg(d.ScreenWake, "screen wake"))
		if err != nil {
			log.Warn("idle timer", "err", err)
		}
	}
}

// runClient sends one request to the daemon's local socket.
func runClient(cmd string, args []string) error {
	type req struct {
		method, path string
		body         any
	}
	need := func(n int, what string) error {
		if len(args) < n {
			return fmt.Errorf("usage: oberon %s %s", cmd, what)
		}
		return nil
	}
	var r req
	switch cmd {
	case "status":
		r = req{"GET", "/api/state", nil}
	case "open", "restart", "stop":
		if err := need(1, "APP"); err != nil {
			return err
		}
		r = req{"POST", "/api/apps/" + args[0] + "/" + cmd, struct{}{}}
	case "home":
		r = req{"POST", "/api/home", struct{}{}}
	case "overview":
		r = req{"POST", "/api/overview", struct{}{}}
	case "key":
		if err := need(1, "KEY"); err != nil {
			return err
		}
		r = req{"POST", "/api/key", map[string]string{"key": args[0]}}
	case "combo":
		if err := need(1, "COMBO"); err != nil {
			return err
		}
		r = req{"POST", "/api/key", map[string]string{"combo": args[0]}}
	case "text":
		if err := need(1, "TEXT"); err != nil {
			return err
		}
		r = req{"POST", "/api/text", map[string]string{"text": strings.Join(args, " ")}}
	case "screen":
		if err := need(1, "wake|off"); err != nil {
			return err
		}
		r = req{"POST", "/api/screen", map[string]string{"action": args[0]}}
	case "hold":
		if err := need(2, "REASON SECONDS"); err != nil {
			return err
		}
		ttl, err := strconv.Atoi(args[1])
		if err != nil {
			return fmt.Errorf("seconds: %w", err)
		}
		r = req{"POST", "/api/screen/hold", map[string]any{"reason": args[0], "ttl": ttl}}
	case "screensaver":
		if err := need(1, "on|off"); err != nil {
			return err
		}
		if args[0] != "on" && args[0] != "off" {
			return errors.New("usage: oberon screensaver on|off")
		}
		r = req{"POST", "/api/screensaver", map[string]bool{"on": args[0] == "on"}}
	case "pair":
		r = req{"POST", "/api/pair/start", struct{}{}}
	case "devices":
		r = req{"GET", "/api/devices", nil}
	case "unpair":
		if len(args) == 0 {
			return errors.New("usage: oberon unpair NAME|ID|--all")
		}
		if args[0] != "--all" {
			return unpairOne(strings.Join(args, " "))
		}
		r = req{"DELETE", "/api/pair?all=1", nil}
	default:
		fmt.Fprint(os.Stderr, usage)
		return fmt.Errorf("unknown command %q", cmd)
	}

	out, err := call(r.method, r.path, r.body)
	if err != nil {
		return err
	}
	switch cmd {
	case "status":
		return printStatus(out)
	case "pair":
		var p struct {
			Code string `json:"code"`
		}
		_ = json.Unmarshal(out, &p)
		fmt.Printf("Pairing code: %s (also on the TV, valid for 2 minutes)\n", p.Code)
	case "devices", "unpair":
		os.Stdout.Write(out)
	}
	return nil
}

// call sends one request to the daemon's local socket.
func call(method, path string, reqBody any) ([]byte, error) {
	sock, err := remote.SocketPath()
	if err != nil {
		return nil, err
	}
	client := &http.Client{
		Timeout: 30 * time.Second,
		Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", sock)
		}},
	}
	var body io.Reader
	if reqBody != nil {
		b, _ := json.Marshal(reqBody)
		body = strings.NewReader(string(b))
	}
	hr, _ := http.NewRequest(method, "http://oberon"+path, body)
	hr.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(hr)
	if err != nil {
		return nil, fmt.Errorf("is the daemon running? %w", err)
	}
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		var e struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(out, &e) == nil && e.Error != "" {
			return nil, errors.New(e.Error)
		}
		return nil, fmt.Errorf("%s: %s", resp.Status, out)
	}
	return out, nil
}

// unpairOne forgets the phones whose name or ID matches.
func unpairOne(which string) error {
	out, err := call("GET", "/api/devices", nil)
	if err != nil {
		return err
	}
	var devs []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if err := json.Unmarshal(out, &devs); err != nil {
		return err
	}
	n := 0
	for _, d := range devs {
		if d.ID != which && d.Name != which {
			continue
		}
		if _, err := call("DELETE", "/api/devices/"+d.ID, nil); err != nil {
			return err
		}
		fmt.Printf("forgot %s (%s)\n", d.Name, d.ID)
		n++
	}
	if n == 0 {
		return fmt.Errorf("no paired phone named %q; see oberon devices", which)
	}
	return nil
}

func printStatus(raw []byte) error {
	var s daemon.State
	if err := json.Unmarshal(raw, &s); err != nil {
		return err
	}
	view := s.View
	if view == "" {
		view = "(something else)"
	}
	fmt.Printf("showing:     %s\n", view)
	fmt.Printf("screen:      on=%v dimmed=%v screensaver=%v\n", s.ScreenOn, s.Dimmed, s.Screensaver)
	fmt.Printf("input:       keyboard=%v pointer=%v umbriel=%v\n", s.Keyboard, s.Pointer, s.Connected)
	for r, until := range s.Holds {
		fmt.Printf("hold:        %s until %s\n", r, until)
	}
	fmt.Println("apps:")
	for _, a := range s.Apps {
		state := "stopped"
		if a.Running {
			state = "running"
		}
		if a.Showing {
			state = "showing"
		}
		fmt.Printf("  %-16s %-8s %s\n", a.ID, state, a.Name)
	}
	return nil
}

// remoteURLs lists addresses a phone can use, for the home screen.
func remoteURLs(cfg *config.Config) []string {
	if cfg.PublicURL != "" {
		return []string{cfg.PublicURL}
	}
	host, port, err := net.SplitHostPort(cfg.Listen)
	if err != nil {
		return nil
	}
	ip := net.ParseIP(host)
	if ip != nil && ip.IsLoopback() {
		return nil // reached through a reverse proxy; set publicURL
	}
	if ip != nil && !ip.IsUnspecified() {
		return []string{"http://" + net.JoinHostPort(host, port)}
	}
	var out []string
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		n, ok := a.(*net.IPNet)
		if !ok || n.IP.IsLoopback() || n.IP.To4() == nil || !n.IP.IsPrivate() {
			continue
		}
		out = append(out, "http://"+net.JoinHostPort(n.IP.String(), port))
	}
	return out
}

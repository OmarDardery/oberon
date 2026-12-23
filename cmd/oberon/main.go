// Command oberon is a TV-style home screen and phone remote for the Umbriel
// Wayland compositor. One binary holds the daemon and its command line.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/OmarDardery/oberon/internal/config"
	"github.com/OmarDardery/oberon/internal/daemon"
	"github.com/OmarDardery/oberon/internal/remote"
	"github.com/OmarDardery/oberon/internal/sock"
	"github.com/OmarDardery/oberon/internal/style"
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
  oberon screen wake|off          screen power
  oberon screen idle              for idle services: off, but not during a hold
  oberon screens                  show the screens and what is on them
  oberon screens tv [SCREEN]      only the TV is on; SCREEN is the TV
  oberon screens same|each        the same picture on both, or an app on each
  oberon screens control SCREEN   the remote controls SCREEN (with "each")
  oberon hold REASON SECONDS      keep the screen on (0 seconds releases)
  oberon screensaver on|off       idle hooks for Noctalia's idle service
  oberon style                    show the style in use and the others
  oberon style NAME | reset       change the style, or go back to the config's
  oberon pair                     show a pairing code on the TV and print it
  oberon devices                  list paired phones
  oberon unpair NAME|ID|--all     forget a paired phone, or every one
  oberon store ...                install and remove apps; see oberon store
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
	case "check", "fragment":
		err = runFragment(cmd, args)
	case "store":
		err = runStore(args)
	case "store-service":
		err = runStoreService(args)
	case "terminal-service":
		err = runTerminalService(args)
	case "installer":
		err = runInstaller(args)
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

// runFragment prints the Umbriel fragment, and for `check` also a summary of the
// config. The NixOS module runs it at build time to put the fragment in
// /etc/xdg/umbriel.
func runFragment(cmd string, args []string) error {
	path, err := configPath(flag.NewFlagSet(cmd, flag.ContinueOnError), args)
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
	if cmd == "check" {
		fmt.Printf("# %s is valid: %d apps, listening on %s\n# Fragment for %s:\n\n", path, len(cfg.Apps), cfg.Listen, cfg.FragmentPath)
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
	if err := cfg.AddInstalled(); err != nil {
		log.Error("read the installed apps", "err", err)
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
	d.ReadConfig = func() (*config.Config, error) {
		next, err := config.Load(path)
		if err != nil {
			return nil, err
		}
		return next, next.AddInstalled()
	}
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
	go keepRemoteURLs(ctx, d)
	restart := make(chan error, 1)
	go reloadOnHangup(ctx, d, log, restart)
	ran := make(chan error, 1)
	go func() { ran <- d.Run(ctx, homeURL) }()
	select {
	case <-ctx.Done():
		err = <-errc
	case err = <-errc:
		stop()
	case err = <-restart:
		stop()
		<-ran
		return errors.Join(err, <-errc)
	case err = <-ran:
		// Umbriel is gone. Exit with an error: the session, or systemd's
		// restart, starts a fresh daemon that belongs to the new one.
		stop()
		return errors.Join(err, <-errc)
	}
	// Give the apps their grace period to stop.
	select {
	case <-ran:
	case <-time.After(10 * time.Second):
	}
	return err
}

// reloadOnHangup reads the config again on SIGHUP, which NixOS sends when a
// rebuild changed it. Only the apps change in place. For anything else the
// daemon ends with an error, and systemd starts the new one.
func reloadOnHangup(ctx context.Context, d *daemon.Daemon, log *slog.Logger, restart chan<- error) {
	hup := make(chan os.Signal, 1)
	signal.Notify(hup, syscall.SIGHUP)
	for {
		select {
		case <-ctx.Done():
			return
		case <-hup:
		}
		next, err := d.ReadConfig()
		if err == nil {
			err = d.Reload(ctx, next)
		}
		if errors.Is(err, config.ErrRestart) {
			restart <- err
			return
		}
		if err != nil {
			log.Error("reload the config", "err", err)
		}
	}
}

// keepRemoteURLs keeps the address on the TV current: the network may come up
// after the daemon, and addresses change.
func keepRemoteURLs(ctx context.Context, d *daemon.Daemon) {
	for {
		urls := remoteURLs(d.Config())
		d.SetRemoteURLs(urls)
		wait := 30 * time.Second
		if len(urls) == 0 {
			wait = 3 * time.Second
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
	}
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
	retry := time.Second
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
			case <-time.After(retry):
			}
			retry = min(retry*2, 5*time.Second)
			continue
		}
		retry = time.Second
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

// quietAfter is how long Umbriel waits without input before it says so. It is
// short because the daemon does the counting, see its idle.go.
const quietAfter = time.Second

// watchIdle feeds Umbriel's idle events to the daemon's idle timers, if the
// config turns them on.
func watchIdle(ctx context.Context, d *daemon.Daemon, in *wl.Input, log *slog.Logger) {
	idle := d.Config().Idle
	if idle.ScreensaverAfter == 0 && idle.ScreenOffAfter == 0 {
		return
	}
	if !in.HasIdle() {
		log.Warn("the compositor has no ext_idle_notifier_v1; idle timers are off")
		return
	}
	err := in.WatchIdle(quietAfter,
		func() { d.InputStopped(quietAfter) },
		func() {
			c, cancel := context.WithTimeout(ctx, 20*time.Second)
			defer cancel()
			d.InputResumed(c)
		})
	if err != nil {
		log.Warn("idle timer", "err", err)
	}
}

// clientArgs are the arguments that a command can't do without.
var clientArgs = map[string]string{
	"open": "APP", "restart": "APP", "stop": "APP", "key": "KEY", "combo": "COMBO", "text": "TEXT",
	"screen": "wake|off|idle", "hold": "REASON SECONDS", "screensaver": "on|off", "unpair": "NAME|ID|--all",
}

// runClient sends one request to the daemon's local socket.
func runClient(cmd string, args []string) error {
	badUsage := fmt.Errorf("usage: oberon %s %s", cmd, clientArgs[cmd])
	if len(args) < len(strings.Fields(clientArgs[cmd])) {
		return badUsage
	}
	method, path, body := "POST", "/api/"+cmd, any(struct{}{})
	switch cmd {
	case "home", "overview":
	case "status":
		method, path, body = "GET", "/api/state", nil
	case "open", "restart", "stop":
		path = "/api/apps/" + args[0] + "/" + cmd
	case "key":
		body = map[string]string{"key": args[0]}
	case "combo":
		path, body = "/api/key", map[string]string{"combo": args[0]}
	case "text":
		body = map[string]string{"text": strings.Join(args, " ")}
	case "screen":
		body = map[string]string{"action": args[0]}
	case "screens":
		var q daemon.ScreensRequest
		switch {
		case len(args) == 0:
			method, path = "GET", "/api/state"
		case args[0] == "control" && len(args) == 2:
			q.Control = args[1]
		case args[0] == "tv" && len(args) == 2:
			q.Mode, q.TV = args[0], args[1]
		case len(args) == 1:
			q.Mode = args[0]
		default:
			return errors.New("usage: oberon screens [tv [SCREEN] | same | each | control SCREEN]")
		}
		if body = q; method == "GET" {
			body = nil
		}
	case "hold":
		ttl, err := strconv.Atoi(args[1])
		if err != nil {
			return fmt.Errorf("seconds: %w", err)
		}
		path, body = "/api/screen/hold", map[string]any{"reason": args[0], "ttl": ttl}
	case "screensaver":
		if args[0] != "on" && args[0] != "off" {
			return badUsage
		}
		body = map[string]bool{"on": args[0] == "on"}
	case "style":
		switch {
		case len(args) == 0:
			method, body = "GET", nil
		case args[0] == "reset":
			method, body = "DELETE", nil
		default:
			method, body = "PATCH", map[string]string{"style": args[0]}
		}
	case "pair":
		path = "/api/pair/start"
	case "devices":
		method, body = "GET", nil
	case "unpair":
		if args[0] != "--all" {
			return unpairOne(strings.Join(args, " "))
		}
		method, path, body = "DELETE", "/api/pair?all=1", nil
	default:
		fmt.Fprint(os.Stderr, usage)
		return fmt.Errorf("unknown command %q", cmd)
	}

	var out json.RawMessage
	if err := call(method, path, body, &out); err != nil {
		return err
	}
	switch cmd {
	case "status":
		return printStatus(out)
	case "screens":
		if method == "GET" {
			return printScreens(out)
		}
	case "style":
		return printStyle(out)
	case "pair":
		var p struct {
			Code string `json:"code"`
		}
		_ = json.Unmarshal(out, &p)
		fmt.Printf("Pairing code: %s (also on the TV, valid for 2 minutes)\n", p.Code)
	case "devices", "unpair":
		fmt.Println(string(out))
	}
	return nil
}

// call sends one request to the daemon's local socket.
func call(method, path string, body, out any) error {
	socket, err := remote.SocketPath()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return sock.NewClient(socket, "is the daemon running?").Do(ctx, method, path, body, out)
}

// unpairOne forgets the phones whose name or ID matches.
func unpairOne(which string) error {
	var devs []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	if err := call("GET", "/api/devices", nil, &devs); err != nil {
		return err
	}
	n := 0
	for _, d := range devs {
		if d.ID != which && d.Name != which {
			continue
		}
		if err := call("DELETE", "/api/devices/"+d.ID, nil, nil); err != nil {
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

// printStyle lists the styles and marks the one in use.
func printStyle(raw []byte) error {
	var s style.Settings
	if err := json.Unmarshal(raw, &s); err != nil {
		return err
	}
	for _, st := range s.Styles {
		mark, note := " ", ""
		if st.ID == s.Style {
			mark = "*"
		}
		if st.ID == s.ConfigStyle {
			note = " (set in the config)"
		}
		fmt.Printf("%s %-10s %s%s\n", mark, st.ID, st.Label, note)
	}
	fmt.Printf("wallpaper: %s, dimmed %d%%\n", s.Wallpaper.Choice, s.Wallpaper.Dimmed)
	if s.Overridden {
		fmt.Println("Changed from the config; `oberon style reset` goes back.")
	}
	for _, w := range s.Warnings {
		fmt.Println("warning:", w)
	}
	return nil
}

func printScreens(raw []byte) error {
	var s daemon.State
	if err := json.Unmarshal(raw, &s); err != nil {
		return err
	}
	if s.Screens == nil {
		fmt.Println("There is one screen, or the config names one (output).")
		return nil
	}
	mode := s.Screens.Mode
	if mode == "" {
		mode = "not set, so Oberon leaves the screens alone"
	}
	fmt.Println("mode:", mode)
	for _, o := range s.Screens.List {
		mark, note := " ", "off"
		if o.ID == s.Screens.Control {
			mark = "*"
		}
		if o.On {
			note = "shows " + o.Shows
			if o.Shows == "" {
				note = "on"
			}
		}
		if o.ID == s.Screens.TV {
			note += ", the TV"
		}
		fmt.Printf("%s %-10s %s (%s)\n", mark, o.ID, o.Name, note)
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
	fmt.Printf("home page:   loaded=%v\n", s.HomeLoaded)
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
	return lanURLs(port)
}

// lanURLs lists this machine's private addresses, the one on the default
// route first: that is the network the phone is on.
func lanURLs(port string) []string {
	var ips []string
	// Connecting a UDP socket sends nothing; it only picks the route.
	if c, err := net.Dial("udp4", "192.0.2.1:9"); err == nil {
		if a, ok := c.LocalAddr().(*net.UDPAddr); ok && a.IP.IsPrivate() {
			ips = append(ips, a.IP.String())
		}
		c.Close()
	}
	ifaces, _ := net.Interfaces()
	for _, i := range ifaces {
		if i.Flags&net.FlagUp == 0 || containerIface(i.Name) {
			continue
		}
		addrs, _ := i.Addrs()
		for _, a := range addrs {
			n, ok := a.(*net.IPNet)
			if !ok || n.IP.IsLoopback() || n.IP.To4() == nil || !n.IP.IsPrivate() || slices.Contains(ips, n.IP.String()) {
				continue
			}
			ips = append(ips, n.IP.String())
		}
	}
	var out []string
	for _, ip := range ips {
		out = append(out, "http://"+net.JoinHostPort(ip, port))
	}
	return out
}

// containerIface reports whether a network interface belongs to containers or
// virtual machines on this host, which a phone can't reach.
func containerIface(name string) bool {
	for _, p := range []string{"podman", "docker", "br-", "veth", "virbr", "cni", "lxc", "incusbr", "vnet"} {
		if strings.HasPrefix(name, p) {
			return true
		}
	}
	return false
}

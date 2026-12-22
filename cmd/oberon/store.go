package main

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"

	"github.com/OmarDardery/oberon/internal/profile"
	"github.com/OmarDardery/oberon/internal/store"
)

const (
	storeSocket = "/run/oberon-store/store.sock"
	appProfile  = "/nix/var/nix/profiles/oberon/apps"
)

const storeUsage = `Usage:
  oberon store search [WORDS...]   find apps that can be installed
  oberon store install PACKAGE     install one, for example vlc
  oberon store remove PACKAGE      remove one that was installed this way
  oberon store update              fetch newer versions, for the next restart
  oberon store status              what is installed or running
  oberon store set-pin             set the PIN for installing apps (as root)

Root needs no PIN; everyone else is asked for it.
`

// system names this kind of machine the way Nix does.
func system() string {
	arch := map[string]string{"amd64": "x86_64", "arm64": "aarch64"}[runtime.GOARCH]
	return arch + "-" + runtime.GOOS
}

// runStoreService is the root service that installs apps. The NixOS module
// starts it.
func runStoreService(args []string) error {
	fs := flag.NewFlagSet("store-service", flag.ContinueOnError)
	flake := fs.String("flake", "/etc/nixos", "the folder with flake.nix")
	apps := fs.String("profile", appProfile, "the Nix profile for the apps")
	name := fs.String("configuration", "", "the name under nixosConfigurations")
	owner := fs.String("user", "tv", "the user who may ask, besides root")
	state := fs.String("state", "/var/lib/oberon-store", "the service's own folder")
	socket := fs.String("socket", storeSocket, "")
	if err := fs.Parse(args); err != nil {
		return err
	}
	u, err := user.Lookup(*owner)
	if err != nil {
		return err
	}
	uid, err := strconv.Atoi(u.Uid)
	if err != nil {
		return err
	}
	s := &store.Service{
		Flake: *flake, State: *state,
		Catalog: store.NewCatalog(system()),
		Sys:     &store.Nix{Configuration: *name, Profile: "/nix/var/nix/profiles/system", AppProfile: *apps},
		Log:     slog.New(slog.NewTextHandler(os.Stderr, nil)),
	}
	if err := s.Start(); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	return s.Serve(ctx, *socket, []int{uid})
}

func runStore(args []string) error {
	if len(args) == 0 {
		fmt.Fprint(os.Stderr, storeUsage)
		return errors.New("say what to do")
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	c := store.NewClient(storeSocket)
	cmd, args := args[0], args[1:]
	switch cmd {
	case "search":
		list, total := store.NewCatalog(system()).Search(strings.Join(args, " "), "", 0, 30)
		for _, a := range list {
			note := ""
			if a.Unfree {
				note = " (proprietary)"
			}
			fmt.Printf("%-28s %s%s: %s\n", a.ID, a.Name, note, a.Summary)
		}
		if total > len(list) {
			fmt.Printf("and %d more\n", total-len(list))
		}
		return nil
	case "set-pin":
		fs := flag.NewFlagSet("set-pin", flag.ContinueOnError)
		state := fs.String("state", "/var/lib/oberon-store", "the service's own folder")
		if err := fs.Parse(args); err != nil {
			return err
		}
		pin, err := ask("New PIN (4 to 8 digits): ")
		if err != nil {
			return err
		}
		if err := store.NewPIN(filepath.Join(*state, "pin.json")).Set(pin); err != nil {
			return err
		}
		fmt.Println("The PIN is set.")
		return nil
	case "status":
		st, err := c.Status(ctx, 0)
		if err != nil {
			return err
		}
		fmt.Printf("PIN set: %v\nrestart needed: %v\n", st.PinSet, st.Restart)
		if st.Job != nil {
			fmt.Printf("last change: %s %s: %s %s%s\n", st.Job.Kind, st.Job.Name, st.Job.Phase, st.Job.Note, st.Job.Error)
		}
		list, err := profile.Read(st.Apps)
		for _, a := range list {
			fmt.Println("  " + a.Package)
		}
		return err
	case "install", "remove", "update":
	default:
		fmt.Fprint(os.Stderr, storeUsage)
		return fmt.Errorf("unknown command %q", cmd)
	}
	if cmd != "update" && len(args) != 1 {
		return errors.New("name one app")
	}
	var a store.CatalogApp
	if cmd == "install" {
		var ok bool
		if a, ok = store.NewCatalog(system()).Get(args[0]); !ok {
			return fmt.Errorf("%q is not in the catalog; see oberon store search", args[0])
		}
		if a.Config != "" {
			return fmt.Errorf("%s changes the system itself. Add this to the Nix config:\n%s", a.Name, a.Config)
		}
		if a.Unfree {
			if ok, err := ask(a.Name + " has a proprietary licence. Install it? (yes/no) "); err != nil || ok != "yes" {
				return errors.New("not installed")
			}
		}
	}
	pin := ""
	if os.Getuid() != 0 {
		var err error
		if pin, err = ask("PIN: "); err != nil {
			return err
		}
	}
	var err error
	switch cmd {
	case "install":
		_, err = c.Install(ctx, a.ID, a.Unfree, pin)
	case "remove":
		_, err = c.Remove(ctx, args[0], pin)
	case "update":
		_, err = c.Update(ctx, pin)
	}
	if err != nil {
		return err
	}
	return follow(ctx, c)
}

// follow prints a job's progress until it ends.
func follow(ctx context.Context, c *store.Client) error {
	var rev int64
	last := ""
	for {
		st, err := c.Status(ctx, rev)
		if err != nil {
			return err
		}
		rev = st.Rev
		j := st.Job
		if j == nil {
			return errors.New("the app installer was restarted")
		}
		line := j.Phase
		if j.Phase == "downloading" {
			line = fmt.Sprintf("downloading %d%%", int(j.Progress*20)*5)
		}
		if line != last {
			fmt.Println(line)
			last = line
		}
		if j.Phase == "done" {
			fmt.Println(j.Note)
			return nil
		}
		if j.Phase == "failed" {
			return errors.New(j.Error)
		}
	}
}

func ask(prompt string) (string, error) {
	fmt.Fprint(os.Stderr, prompt)
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil && line == "" {
		return "", err
	}
	return strings.TrimSpace(line), nil
}

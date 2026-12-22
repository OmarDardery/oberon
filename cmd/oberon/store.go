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
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/OmarDardery/oberon/internal/github"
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
  oberon store update              fetch newer versions, for the next restart;
                                   when the config comes from GitHub, the same as sync
  oberon store sync                use the newest commit of the config now
  oberon store connect OWNER/REPO [CONFIGURATION]
                                   take the config from a repository on GitHub
  oberon store disconnect          use the config on this machine again
  oberon store back                undo the newest change of the system
  oberon store sign-in, sign-out   read private repositories with a GitHub account
  oberon store deploy-key          or with a key that you add to one repository
  oberon store status              what is installed or running
  oberon store set-pin             set the PIN for installing apps (as root)

Root needs no PIN; everyone else is asked for it.
`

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
	access := accessFlags(fs)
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
	access.Dir = *state
	s := &store.Service{
		Access: access,
		Flake:  *flake, State: *state,
		Catalog: store.NewCatalog(store.Platform()),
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

// accessFlags are what a program needs to read private repositories.
func accessFlags(fs *flag.FlagSet) *github.Access {
	a := &github.Access{}
	fs.StringVar(&a.ClientID, "github-client", "", "client ID of the GitHub App for signing in")
	fs.StringVar(&a.App, "github-app", "", "its short name, as in github.com/apps/NAME")
	fs.StringVar(&a.KnownHosts, "known-hosts", "", "file with GitHub's SSH host keys")
	return a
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
		list, total := store.NewCatalog(store.Platform()).Search(strings.Join(args, " "), "", 0, 30)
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
		if f := st.Source; f != nil {
			fmt.Printf("config: %s, %s at %.7s of %s\n", f, f.Output, f.Commit, time.Unix(f.Date, 0).Format("Jan 2 15:04"))
		}
		if st.GitHub.User != "" {
			fmt.Println("signed in to GitHub as", st.GitHub.User)
		}
		if st.Failed != "" {
			fmt.Println("the newest sync or update didn’t work:", st.Failed)
		}
		if st.Job != nil {
			fmt.Printf("last change: %s %s: %s %s%s\n", st.Job.Kind, st.Job.Name, st.Job.Phase, st.Job.Note, st.Job.Error)
		}
		list, err := profile.Read(st.Apps)
		for _, a := range list {
			fmt.Println("  " + a.Package)
		}
		return err
	}

	q := store.Request{}
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	switch cmd {
	case "install", "remove":
		if len(args) != 1 {
			return errors.New("name one app")
		}
		q.Package = args[0]
		a, ok := store.NewCatalog(store.Platform()).Get(args[0])
		if cmd == "remove" {
			break
		}
		if !ok {
			return fmt.Errorf("%q is not in the catalog; see oberon store search", args[0])
		}
		if a.Config != "" {
			return fmt.Errorf("%s changes the system itself. Add this to the Nix config:\n%s", a.Name, a.Config)
		}
		if a.Unfree {
			if ok, err := ask(a.Name + " has a proprietary licence. Install it? (yes/no) "); err != nil || ok != "yes" {
				return errors.New("not installed")
			}
			q.Unfree = true
		}
	case "update":
		fs.BoolVar(&q.Later, "later", false, "leave the result for the next restart")
	case "sync":
		cmd = "update"
		// The service says whether there is anything to do.
		if isNew := fs.Bool("if-new", false, "do nothing unless the repository has a new commit"); fs.Parse(args) == nil && *isNew {
			var started bool
			if err := c.Do(ctx, "sync-if-new", q, &started); err != nil || !started {
				return err
			}
			return follow(ctx, c)
		}
	case "connect":
		fs.BoolVar(&q.Key, "key", false, "read it with this machine's deploy key")
	case "disconnect", "back", "sign-in", "sign-out", "deploy-key":
	default:
		fmt.Fprint(os.Stderr, storeUsage)
		return fmt.Errorf("unknown command %q", cmd)
	}
	if err := fs.Parse(args); err != nil {
		return err
	}
	if os.Getuid() != 0 {
		var err error
		if q.PIN, err = ask("PIN: "); err != nil {
			return err
		}
	}
	switch cmd {
	case "connect":
		if fs.NArg() < 1 {
			return errors.New("name a repository, as OWNER/REPO")
		}
		q.Repo = fs.Arg(0)
		var in store.Info
		if err := c.Do(ctx, "look", q, &in); err != nil {
			return err
		}
		q.Output, q.Commit = in.Best, in.Commit
		if n := fs.Arg(1); n != "" {
			q.Output = n
			if !strings.Contains(n, ".") {
				q.Output = "nixosConfigurations." + n
			}
			if !slices.Contains(in.Outputs, q.Output) {
				return fmt.Errorf("%s has only %s", in.Repo, strings.Join(in.Outputs, ", "))
			}
		}
		fmt.Printf("%s at %.7s of %s. It has %s.\n", in.Repo, in.Commit, time.Unix(in.Date, 0).Format("Jan 2 15:04"), strings.Join(in.Outputs, ", "))
		if ok, err := ask("Use " + q.Output + "? Whoever can change that repository controls this machine. (yes/no) "); err != nil || ok != "yes" {
			return errors.New("nothing changed")
		}
	case "deploy-key":
		var key string
		err := c.Do(ctx, cmd, q, &key)
		fmt.Println(key)
		return err
	case "sign-out":
		return c.Do(ctx, "signout", q, nil)
	case "sign-in":
		if err := c.Do(ctx, "signin", q, nil); err != nil {
			return err
		}
		return waitForSignIn(ctx, c)
	}
	if err := c.Do(ctx, cmd, q, nil); err != nil {
		return err
	}
	return follow(ctx, c)
}

// waitForSignIn shows the code until someone typed it or it ran out.
func waitForSignIn(ctx context.Context, c *store.Client) error {
	var rev int64
	for code := ""; ; {
		st, err := c.Status(ctx, rev)
		if err != nil {
			return err
		}
		rev = st.Rev
		switch g := st.GitHub; {
		case g.Error != "":
			return errors.New(g.Error)
		case g.Code != "" && g.Code != code:
			code = g.Code
			fmt.Printf("Open %s and type %s\n", g.URL, g.Code)
		case g.Code == "" && g.User != "":
			fmt.Println("Signed in as", g.User)
			return nil
		}
	}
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

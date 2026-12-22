package installer

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	"github.com/OmarDardery/oberon/internal/file"
	"github.com/OmarDardery/oberon/internal/network"
	"github.com/OmarDardery/oberon/internal/nixexport"
	"github.com/OmarDardery/oberon/internal/source"
	"github.com/OmarDardery/oberon/internal/store"
)

// Someone who has a config on GitHub can install from it. It is read and
// evaluated before the disk is touched, so a mistake in it costs nothing.

// RepoChoice is a config in a repository on GitHub, at the commit that the person
// saw.
type RepoChoice struct {
	Repo   string `json:"repo"`
	Key    bool   `json:"key"`
	Output string `json:"output"`
	Commit string `json:"commit"`
}

// checked is a config that passed. dir has its flake.nix and flake.lock.
type checked struct {
	choice RepoChoice
	dir    string
}

func (in *Installer) repoEnv(ctx context.Context, c *RepoChoice) ([]string, error) {
	if c == nil {
		return nil, nil
	}
	r, err := source.Parse(c.Repo)
	if err != nil {
		return nil, err
	}
	return in.Access.Env(ctx, r.Owner, c.Key)
}

// Names for the disk that isn't there yet.
const wantRoot, wantBoot = "/dev/disk/by-label/oberon-new", "/dev/disk/by-label/oberon-new-boot"

// CheckRepo evaluates a config from GitHub for this computer and returns the
// name that it gives it.
func (in *Installer) CheckRepo(ctx context.Context, c RepoChoice) (string, error) {
	in.checking.Lock()
	defer in.checking.Unlock()
	in.checked = nil
	r, err := source.Parse(c.Repo)
	if err != nil {
		return "", err
	}
	r.Key = c.Key
	if err := source.CheckOutput(c.Output); err != nil {
		return "", err
	}
	env, err := in.Access.Env(ctx, r.Owner, r.Key)
	if err != nil {
		return "", err
	}
	dir := filepath.Join(in.State, "config")
	if err := errors.Join(os.RemoveAll(dir), os.MkdirAll(dir, 0o700)); err != nil {
		return "", err
	}
	m := Machine{Release: in.Release, Root: wantRoot, Boot: wantBoot}
	if !isDir(firmware) {
		m = Machine{Release: in.Release, Root: wantRoot, Disk: "/dev/sda"}
	}
	for name, text := range map[string]string{
		"flake.nix": source.Flake(r, c.Output), "machine.nix": m.Text(),
		"hardware-configuration.nix": "{ lib, ... }: { nixpkgs.hostPlatform = lib.mkDefault " + nixexport.String(store.Platform()) + "; }\n",
	} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			return "", err
		}
	}
	if err := in.Sys.UpdateLock(ctx, dir, env); err != nil {
		return "", store.Explain(err, r, in.Access)
	}
	f, err := source.ReadLock(dir)
	if err != nil {
		return "", err
	}
	if f.Commit != c.Commit {
		return "", errors.New("the repository has a newer commit than the one you looked at. Look again")
	}
	plan, err := in.Sys.Evaluate(ctx, dir, env)
	if err != nil {
		return "", err
	}
	if err := store.CheckPlan(plan, []string{wantRoot, wantBoot}); err != nil {
		return "", err
	}
	if n, err := network.Read(ctx); err == nil && n.WiFi != "" && !n.Wired && !plan.NetworkManager {
		return "", errors.New("this computer is on Wi-Fi, but the config doesn’t turn on NetworkManager, which would keep it connected. Set networking.networkmanager.enable = true in it, or plug in a cable")
	}
	in.checked = &checked{choice: c, dir: dir}
	return plan.Host, nil
}

// follow makes a config folder take its config from GitHub. The one that the
// answers make stays next to it, to go back to.
func (in *Installer) follow(dir string) error {
	local := filepath.Join(dir, "local")
	if err := os.MkdirAll(local, 0o755); err != nil {
		return err
	}
	for _, name := range []string{"flake.nix", "flake.lock"} {
		if err := os.Rename(filepath.Join(dir, name), filepath.Join(local, name)); err != nil {
			return err
		}
		data, err := os.ReadFile(filepath.Join(in.checked.dir, name))
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// keepKeys takes the sign-in and the keys along to the new system.
func (in *Installer) keepKeys() error {
	return keep(filepath.Join(in.Root, "var/lib/oberon-store"),
		filepath.Join(in.State, "github.json"), filepath.Join(in.State, "deploy-key"), filepath.Join(in.State, "deploy-key.pub"))
}

// keep copies private files into a folder. Those that aren't there are left out.
func keep(dir string, files ...string) error {
	for _, f := range files {
		data, err := os.ReadFile(f)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if err := file.Write(filepath.Join(dir, filepath.Base(f)), data, 0o600); err != nil {
			return err
		}
	}
	return nil
}

// Package installer puts Oberon on a computer. It runs as root on the USB
// stick's system and serves one page to the browser there.
//
// It asks a few questions, erases the one disk the person chose, writes a
// small Nix config there and lets nixos-install build it. Everything the
// config needs is on the stick, so it works without the internet.
package installer

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/OmarDardery/oberon/internal/github"
	"github.com/OmarDardery/oberon/internal/store"
)

// Installer is one run from the stick.
type Installer struct {
	// Template is a folder with the files of /etc/nixos that are the same on
	// every machine: flake.nix and flake.lock.
	Template string
	// Release goes into system.stateVersion.
	Release string
	// Size is how much the finished system takes, for the progress bar.
	Size int64
	// XKB and Zoneinfo are data folders.
	XKB, Zoneinfo string
	// KeyboardFile gets Umbriel settings, to use the chosen keyboard here.
	KeyboardFile string
	// Root is where the new system is mounted.
	Root string
	// Access reads private repositories, and Sys runs Nix. State is where the
	// new system's keys wait until there is a disk.
	Access *github.Access
	Sys    store.System
	State  string
	Log    *slog.Logger

	mu  sync.Mutex
	job Job
	log tail

	checking sync.Mutex
	checked  *checked // the config from GitHub that passed
}

// Answers are what the person chose.
type Answers struct {
	Locale   string `json:"locale"`
	Keyboard string `json:"keyboard"`
	Timezone string `json:"timezone"`
	Name     string `json:"name"`
	PIN      string `json:"pin"`
	Password string `json:"password"`
	// Disk is the ID of the disk to erase, and Erase repeats its name as the
	// person saw it on the page that asks.
	Disk  string `json:"disk"`
	Erase string `json:"erase"`
	// Repo is set when the settings come from GitHub.
	Repo *RepoChoice `json:"repo,omitempty"`
}

// Job is the installation's state.
type Job struct {
	Phase    string  `json:"phase"` // "", disk, config, copy, finish, done or failed
	Progress float64 `json:"progress"`
	Error    string  `json:"error,omitempty"`
	// Erased is true once the old contents are gone.
	Erased bool   `json:"erased,omitempty"`
	Log    string `json:"log,omitempty"`
}

var (
	namePattern   = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,30}[a-z0-9])?$`)
	localePattern = regexp.MustCompile(`^[a-z]{2,3}_[A-Z]{2}(\.UTF-8)?$`)
)

// check makes sure of everything that can be wrong before the disk is touched.
func (in *Installer) check(a Answers) error {
	if !localePattern.MatchString(a.Locale) {
		return errors.New("choose a language")
	}
	keys, err := keyboards(in.XKB)
	if err != nil {
		return err
	}
	if !has(keys, a.Keyboard) {
		return errors.New("choose a keyboard")
	}
	zones, err := timezones(in.Zoneinfo)
	if err != nil {
		return err
	}
	if !has(zones, a.Timezone) {
		return errors.New("choose a place for the clock")
	}
	if a.Repo != nil {
		in.checking.Lock()
		ok := in.checked != nil && in.checked.choice == *a.Repo
		in.checking.Unlock()
		if !ok {
			return errors.New("check the config from GitHub again")
		}
	}
	if !namePattern.MatchString(a.Name) || a.Name == "localhost" {
		return errors.New("the TV’s name may have small letters, digits and dashes, up to 32")
	}
	if !regexp.MustCompile(`^[0-9]{4,8}$`).MatchString(a.PIN) {
		return errors.New("the PIN has 4 to 8 digits")
	}
	if len(a.Password) < 8 || len(a.Password) > 200 || strings.ContainsAny(a.Password, "\n\r\x00") {
		return errors.New("the password needs at least 8 characters")
	}
	return nil
}

func has(list []Choice, id string) bool {
	for _, c := range list {
		if c.ID == id {
			return true
		}
	}
	return false
}

// Start checks the answers and starts the installation.
func (in *Installer) Start(a Answers) error {
	if err := in.check(a); err != nil {
		return err
	}
	in.mu.Lock()
	defer in.mu.Unlock()
	if in.job.Phase != "" && in.job.Phase != "failed" {
		return errors.New("the installation is already running")
	}
	// Look again now: the disk must still be the one on the page.
	disk, err := findDisk(context.Background(), a.Disk)
	if err != nil {
		return err
	}
	if a.Erase != disk.Name {
		return errors.New("confirm the disk again")
	}
	in.job = Job{Phase: "disk"}
	in.log = tail{}
	go func() {
		err := in.install(context.Background(), a, disk)
		in.mu.Lock()
		defer in.mu.Unlock()
		if err != nil {
			in.Log.Error("installation failed", "err", err)
			in.job.Phase, in.job.Error, in.job.Log = "failed", err.Error(), in.log.String()
			return
		}
		in.job.Phase, in.job.Progress = "done", 1
	}()
	return nil
}

func findDisk(ctx context.Context, id string) (Disk, error) {
	disks, err := Disks(ctx)
	if err != nil {
		return Disk{}, err
	}
	var found []Disk
	for _, d := range disks {
		if d.ID == id {
			found = append(found, d)
		}
	}
	if len(found) != 1 {
		return Disk{}, errors.New("that disk isn’t there any more, or it changed. Go back and choose again")
	}
	if found[0].No != "" {
		return Disk{}, errors.New(found[0].No)
	}
	return found[0], nil
}

// Job returns the installation's state.
func (in *Installer) Job() Job {
	in.mu.Lock()
	defer in.mu.Unlock()
	j := in.job
	if j.Phase == "copy" && in.Size > 0 {
		var st syscall.Statfs_t
		if syscall.Statfs(in.Root, &st) == nil {
			used := int64(st.Blocks-st.Bfree) * int64(st.Bsize)
			j.Progress = min(0.99, float64(used)/float64(in.Size))
		}
	}
	return j
}

func (in *Installer) phase(p string) {
	in.mu.Lock()
	in.job.Phase = p
	in.mu.Unlock()
	in.Log.Info("phase", "phase", p)
}

func (in *Installer) install(ctx context.Context, a Answers, disk Disk) error {
	efi := isDir(firmware)
	in.Log.Info("installing", "disk", disk.Path, "name", disk.Name, "efi", efi)
	if err := in.partition(ctx, disk, efi); err != nil {
		return fmt.Errorf("preparing the disk didn’t work: %w", err)
	}
	in.phase("config")
	if err := in.run(ctx, "", "nixos-generate-config", "--no-filesystems", "--root", in.Root); err != nil {
		return fmt.Errorf("looking at this computer’s parts didn’t work: %w", err)
	}
	if err := in.writeConfig(ctx, a, disk, efi); err != nil {
		return err
	}
	in.phase("copy")
	env, err := in.repoEnv(ctx, a.Repo)
	if err != nil {
		return err
	}
	if err := in.runWith(ctx, env, "", "nixos-install", "--root", in.Root, "--flake", "path:"+filepath.Join(in.Root, "etc/nixos")+"#default",
		"--no-root-passwd", "--no-channel-copy", "--option", "connect-timeout", "5", "--option", "extra-experimental-features", "nix-command flakes"); err != nil {
		return fmt.Errorf("copying the system didn’t work: %w", err)
	}
	in.phase("finish")
	if err := in.finish(ctx, a); err != nil {
		return fmt.Errorf("the last steps didn’t work: %w", err)
	}
	return nil
}

// partition erases the disk and mounts the new file systems.
func (in *Installer) partition(ctx context.Context, disk Disk, efi bool) error {
	// Left from an earlier try.
	_ = in.run(ctx, "", "umount", "-R", in.Root)
	// Volume groups and RAIDs that the stick's system found hold their disks.
	_ = in.run(ctx, "", "vgchange", "--activate", "n")
	_ = in.run(ctx, "", "mdadm", "--stop", "--scan")

	in.mu.Lock()
	in.job.Erased = true
	in.mu.Unlock()
	table := "label: gpt\n"
	if efi {
		table += "size=1GiB, type=uefi, name=oberon-boot\n"
	} else {
		table += "size=1MiB, type=21686148-6449-6E6F-744E-656564454649, name=oberon-bios\n"
	}
	table += "type=linux, name=oberon\n"
	if err := in.run(ctx, "", "wipefs", "--all", "--force", disk.Path); err != nil {
		return err
	}
	if err := in.run(ctx, table, "sfdisk", "--wipe", "always", "--wipe-partitions", "always", disk.Path); err != nil {
		return err
	}
	_ = in.run(ctx, "", "udevadm", "settle", "--timeout=30")
	parts, err := partitions(ctx, disk.Path)
	if err != nil {
		return err
	}
	if len(parts) != 2 {
		return fmt.Errorf("the disk has %d partitions, not 2", len(parts))
	}
	if err := in.run(ctx, "", "mkfs.ext4", "-F", "-q", "-L", "oberon", parts[1]); err != nil {
		return err
	}
	if efi {
		if err := in.run(ctx, "", "mkfs.vfat", "-F", "32", "-n", "BOOT", parts[0]); err != nil {
			return err
		}
	}
	_ = in.run(ctx, "", "udevadm", "settle", "--timeout=30")
	if err := os.MkdirAll(in.Root, 0o755); err != nil {
		return err
	}
	if err := in.run(ctx, "", "mount", parts[1], in.Root); err != nil {
		return err
	}
	if efi {
		boot := filepath.Join(in.Root, "boot")
		if err := os.MkdirAll(boot, 0o755); err != nil {
			return err
		}
		return in.run(ctx, "", "mount", "-o", "umask=0077", parts[0], boot)
	}
	return nil
}

func partitions(ctx context.Context, disk string) ([]string, error) {
	out, err := exec.CommandContext(ctx, "lsblk", "--json", "--output", "PATH,TYPE", "--tree", disk).Output()
	if err != nil {
		return nil, err
	}
	var all struct {
		Devices []blockDevice `json:"blockdevices"`
	}
	if err := json.Unmarshal(out, &all); err != nil {
		return nil, err
	}
	var parts []string
	for _, d := range all.Devices {
		for _, c := range d.Children {
			if c.Type == "part" {
				parts = append(parts, c.Path)
			}
		}
	}
	return parts, nil
}

// writeConfig writes /etc/nixos on the new disk.
func (in *Installer) writeConfig(ctx context.Context, a Answers, disk Disk, efi bool) error {
	dir := filepath.Join(in.Root, "etc/nixos")
	for _, name := range []string{"flake.nix", "flake.lock"} {
		data, err := os.ReadFile(filepath.Join(in.Template, name))
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(dir, name), data, 0o644); err != nil {
			return err
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "configuration.nix"), []byte(Configuration(a)), 0o644); err != nil {
		return err
	}
	parts, err := partitions(ctx, disk.Path)
	if err != nil {
		return err
	}
	m := Machine{Release: in.Release, Root: stablePath(parts[1], "uuid")}
	if efi {
		m.Boot = stablePath(parts[0], "uuid")
	} else {
		m.Disk = stablePath(disk.Path, "id")
	}
	if err := os.WriteFile(filepath.Join(dir, "machine.nix"), []byte(m.Text()), 0o644); err != nil {
		return err
	}
	if a.Repo != nil {
		return in.follow(dir)
	}
	return nil
}

// stablePath is a name for a disk or partition that stays the same when others
// come and go: by "id" or by "uuid".
func stablePath(dev, by string) string {
	links, _ := filepath.Glob("/dev/disk/by-" + by + "/*")
	for _, l := range links {
		if t, err := filepath.EvalSymlinks(l); err == nil && t == dev && !strings.HasPrefix(filepath.Base(l), "wwn-") {
			return l
		}
	}
	return dev
}

// Configuration is the text of configuration.nix.
func Configuration(a Answers) string {
	layouts, options := layout(a.Keyboard)
	var b strings.Builder
	p := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }
	p("# This TV's settings. The installer wrote this file; it is yours to edit.")
	p("# After a change, run:")
	p("#   sudo nixos-rebuild switch --flake /etc/nixos#default")
	p("#")
	p("# Every setting of NixOS works here: https://search.nixos.org/options")
	p("# Oberon's own are in its README: https://github.com/OmarDardery/oberon")
	p("#")
	p("# Nothing in it is about this computer's parts; those are in machine.nix. So")
	p("# this file can also go into a repository on GitHub: see “Your config on")
	p("# GitHub” in https://github.com/OmarDardery/oberon/blob/main/docs/os.md")
	p("{ pkgs, ... }:")
	p("{")
	p("  # Its name on the network. Phones open http://%s.local:8095", a.Name)
	p("  networking.hostName = %s;", nixString(a.Name))
	p("")
	p("  time.timeZone = %s;", nixString(a.Timezone))
	p("  i18n.defaultLocale = %s;", nixString(a.Locale))
	p("  services.xserver.xkb.layout = %s;", nixString(layouts))
	if options != "" {
		p("  # Alt+Shift switches between the two.")
		p("  services.xserver.xkb.options = %s;", nixString(options))
	}
	p("")
	p("  # Apps can be here too, next to those from “Get apps” on the TV:")
	p("  # programs.oberon.apps.vlc.package = pkgs.vlc;")
	p("  # programs.oberon.apps.youtube = { name = \"YouTube\"; icon = \"play\"; url = \"https://www.youtube.com/tv\"; };")
	p("}")
	return b.String()
}

// Machine is what machine.nix says about a computer. Boot is set with EFI, and
// Disk without.
type Machine struct{ Release, Root, Boot, Disk string }

// Text is machine.nix. It is used with configuration.nix, and with any config
// from GitHub in its place, so it has the last word about the disks.
func (m Machine) Text() string {
	var b strings.Builder
	p := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }
	p("# What belongs to this computer alone: its parts, its disk, how it starts, and a")
	p("# user for repairs. The installer wrote this file; it is yours to edit. It is used")
	p("# with configuration.nix, and also when the config comes from GitHub, where it")
	p("# replaces what that says about these things.")
	p("{ lib, ... }:")
	p("{")
	p("  imports = [ ./hardware-configuration.nix ];")
	p("")
	p("  fileSystems.\"/\" = lib.mkForce { device = %s; fsType = \"ext4\"; };", nixString(m.Root))
	if m.Boot != "" {
		p("  fileSystems.\"/boot\" = lib.mkForce {")
		p("    device = %s;", nixString(m.Boot))
		p("    fsType = \"vfat\";")
		p("    options = [ \"umask=0077\" ];")
		p("  };")
		p("  boot.loader.systemd-boot.enable = lib.mkForce true;")
		p("  boot.loader.efi.canTouchEfiVariables = lib.mkForce true;")
		p("  boot.loader.efi.efiSysMountPoint = lib.mkForce \"/boot\";")
		p("  boot.loader.grub.enable = lib.mkForce false;")
	} else {
		p("  boot.loader.grub.enable = lib.mkForce true;")
		p("  boot.loader.grub.devices = lib.mkForce [ %s ];", nixString(m.Disk))
		p("  boot.loader.grub.efiSupport = lib.mkForce false;")
		p("  boot.loader.systemd-boot.enable = lib.mkForce false;")
	}
	p("")
	p("  # For logging in with a keyboard (Ctrl+Alt+F2). The TV itself runs as another")
	p("  # user, who can't change the system.")
	p("  users.users.admin = {")
	p("    isNormalUser = true;")
	p("    extraGroups = [ \"wheel\" \"networkmanager\" ];")
	p("  };")
	p("")
	p("  # The service that installs apps, updates and syncs. Without it the TV couldn't")
	p("  # take the next change.")
	p("  programs.oberon.store = {")
	p("    enable = lib.mkForce true;")
	p("    flake = lib.mkForce \"/etc/nixos\";")
	p("    configuration = lib.mkForce \"default\";")
	p("    autoUpdate = lib.mkDefault true;")
	p("  };")
	p("")
	p("  # The version this TV was installed with. Leave it, also after updates.")
	p("  system.stateVersion = lib.mkDefault %s;", nixString(m.Release))
	p("}")
	return b.String()
}

func nixString(s string) string {
	return `"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`, "${", `\${`, "\n", `\n`).Replace(s) + `"`
}

// finish sets the password and the PIN, and takes the Wi-Fi along.
func (in *Installer) finish(ctx context.Context, a Answers) error {
	// By its full path: the new system's programs aren't on this one's PATH.
	if err := in.run(ctx, "admin:"+a.Password+"\n", "nixos-enter", "--root", in.Root, "--command", "/nix/var/nix/profiles/system/sw/bin/chpasswd"); err != nil {
		return err
	}
	if err := store.NewPIN(filepath.Join(in.Root, "var/lib/oberon-store/pin.json")).Set(a.PIN); err != nil {
		return err
	}
	if err := in.keepKeys(); err != nil {
		return err
	}
	const saved = "etc/NetworkManager/system-connections"
	files, _ := filepath.Glob("/" + saved + "/*.nmconnection")
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			return err
		}
		if err := os.MkdirAll(filepath.Join(in.Root, saved), 0o700); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(in.Root, saved, filepath.Base(f)), data, 0o600); err != nil {
			return err
		}
	}
	syscall.Sync()
	return in.run(ctx, "", "umount", "-R", in.Root)
}

// UseKeyboard switches the stick's own session to a keyboard.
func (in *Installer) UseKeyboard(keyboard string) error {
	keys, err := keyboards(in.XKB)
	if err != nil {
		return err
	}
	if !has(keys, keyboard) {
		return errors.New("choose a keyboard")
	}
	layouts, options := layout(keyboard)
	text := fmt.Sprintf("[input.keyboard]\nlayout = \"%s\"\noptions = \"%s\"\n", layouts, options)
	return os.WriteFile(in.KeyboardFile, []byte(text), 0o644)
}

// run runs a command and keeps its output for the log. The error is its last
// line that says something.
func (in *Installer) run(ctx context.Context, stdin, name string, args ...string) error {
	return in.runWith(ctx, nil, stdin, name, args...)
}

// runWith is run with more environment variables, which stay out of the log.
func (in *Installer) runWith(ctx context.Context, env []string, stdin, name string, args ...string) error {
	in.Log.Info("run", "cmd", name+" "+strings.Join(args, " "))
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = append(os.Environ(), env...)
	cmd.Stdin = strings.NewReader(stdin)
	r, w := io.Pipe()
	cmd.Stdout, cmd.Stderr = w, w
	last := make(chan string, 1)
	go func() {
		said, bad := "", ""
		br := bufio.NewReader(r)
		for {
			line, err := br.ReadString('\n')
			if line = strings.TrimSpace(line); line != "" {
				fmt.Fprintln(os.Stderr, line)
				in.mu.Lock()
				in.log.add(line)
				in.mu.Unlock()
				said = line
				if m, ok := strings.CutPrefix(line, "error: "); ok && m != "" {
					bad = m
				}
			}
			if err != nil {
				break
			}
		}
		if bad != "" {
			said = bad
		}
		last <- said
	}()
	err := cmd.Run()
	w.Close()
	said := <-last
	if err != nil {
		return fmt.Errorf("%s: %w: %s", name, err, said)
	}
	return nil
}

// tail keeps the last lines of a log.
type tail struct{ lines []string }

func (t *tail) add(l string) {
	if t.lines = append(t.lines, l); len(t.lines) > 200 {
		t.lines = t.lines[100:]
	}
}

func (t *tail) String() string {
	var b bytes.Buffer
	for _, l := range t.lines[max(0, len(t.lines)-40):] {
		b.WriteString(l + "\n")
	}
	return b.String()
}

// firmware exists when the computer started the modern way, with EFI.
var firmware = "/sys/firmware/efi"

func isDir(p string) bool { fi, err := os.Stat(p); return err == nil && fi.IsDir() }

// Reboot restarts the computer a moment later, so the page still gets its
// answer.
func (in *Installer) Reboot() {
	time.AfterFunc(500*time.Millisecond, func() { _ = exec.Command("systemctl", "reboot").Run() })
}

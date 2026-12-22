package store

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/OmarDardery/oberon/internal/config"
	"github.com/OmarDardery/oberon/internal/profile"
)

// System is what the service does to the machine. Tests use a fake.
type System interface {
	// Evaluate works out the system a config folder describes.
	// env lets it read a private repository.
	Evaluate(ctx context.Context, dir string, env []string) (Plan, error)
	// Preview says what building a target takes.
	Preview(ctx context.Context, t Target) (Preview, error)
	// Build builds it and returns its paths. progress gets 0 to 1.
	Build(ctx context.Context, t Target, size int64, progress func(float64)) ([]string, error)
	// Apps reads Oberon's config from a built system.
	Apps(system string) (*config.Config, error)
	// Installed lists the apps in the profile, and AppsVersion changes
	// whenever the list does.
	Installed() ([]profile.App, error)
	AppsVersion() string
	// AddApp, RemoveApp and UpgradeApps change the profile.
	AddApp(ctx context.Context, t Target, priority int) error
	RemoveApp(ctx context.Context, name string) error
	UpgradeApps(ctx context.Context, t Target, names []string) error
	// UpdateLock moves the config folder's inputs to their newest versions.
	UpdateLock(ctx context.Context, dir string, env []string) error
	// Offers says what the repository of a source.LookFlake has.
	Offers(ctx context.Context, dir string, env []string) (Offers, error)
	// Newest is the newest commit at a repository's address.
	Newest(ctx context.Context, url string, env []string) (string, error)
	// Online reports whether GitHub can be reached.
	Online(ctx context.Context) bool
	// Current is the running system, and Next the one the machine starts next.
	Current() string
	Next() string
	// SetNext makes a system the one the machine starts next.
	SetNext(ctx context.Context, system string) error
	// Activate switches the running machine to a system, or, with boot, only
	// makes sure the machine starts with it.
	Activate(ctx context.Context, system string, boot bool) error
	// Restart restarts the machine or turns it off.
	Restart(off bool) error
}

// Plan is an evaluated system.
type Plan struct {
	// Drv is the derivation of the system.
	Drv string `json:"drv"`
	// Oberon is false when the system has no home screen or no such service.
	Oberon bool `json:"oberon"`
	// Host is its name on the network.
	Host string `json:"host"`
	// NetworkManager is what keeps the Wi-Fi that was set up on the TV.
	NetworkManager bool `json:"networkManager"`
	// Devices are the disks that it can't start without.
	Devices []string `json:"devices"`
}

// Offers are the names of what a flake has for NixOS.
type Offers struct {
	Configurations []string `json:"configurations"`
	Modules        []string `json:"modules"`
}

// Target is something Nix can build.
type Target struct {
	What string // such as "nixpkgs#vlc"
	// Nixpkgs is the folder that "nixpkgs" stands for.
	Nixpkgs string
	// Unfree allows proprietary licences.
	Unfree bool
}

// Preview says what a build does.
type Preview struct {
	Drv      string   // the target's own derivation
	Build    []string // derivations to build here
	Download int64    // bytes
	Unpacked int64
}

// Error is a failure in words for the person at the TV. Log has the rest.
type Error struct {
	Msg string
	Log string
}

func (e *Error) Error() string { return e.Msg }

func failf(log, format string, args ...any) error {
	return &Error{Msg: fmt.Sprintf(format, args...), Log: log}
}

// Nix is the real System.
type Nix struct {
	// Configuration is the name under nixosConfigurations.
	Configuration string
	// Profile is the system's profile, and AppProfile the one with the apps.
	Profile, AppProfile string
}

// The expression the service evaluates.
const planExpr = `c:
let
  s = c.config;
  o = s.programs.oberon;
  on = c.options ? programs && c.options.programs ? oberon && c.options.programs.oberon ? store && o.enable && o.store.enable;
  has = option: options: builtins.elem option options;
  disk = d: builtins.isString d && builtins.substring 0 5 d == "/dev/";
  used = f: disk (f.device or null) && !(has "nofail" (f.options or [ ]) || has "noauto" (f.options or [ ]));
in
if !on then { oberon = false; } else {
  oberon = true;
  drv = s.system.build.toplevel.drvPath;
  host = s.networking.hostName;
  networkManager = s.networking.networkmanager.enable;
  devices = map (f: f.device) (builtins.filter used (
    builtins.attrValues s.fileSystems ++ s.swapDevices ++ builtins.attrValues s.boot.initrd.luks.devices
  ));
}`

func nixCommand(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "nix", append([]string{"--extra-experimental-features", "nix-command flakes"}, args...)...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) }
	return cmd
}

// command is nixCommand for a target. extra goes after the subcommand.
func (t Target) command(ctx context.Context, sub []string, extra ...string) *exec.Cmd {
	args := append(slices.Clone(sub), extra...)
	if t.Nixpkgs != "" {
		// "nixpkgs" stays what the profile remembers, so a later upgrade
		// finds the nixpkgs of its time.
		// Without the empty registry Nix downloads its public one first, to
		// look up a name it was just given.
		args = append(args, "--override-flake", "nixpkgs", "path:"+t.Nixpkgs, "--option", "flake-registry", "")
	}
	if t.Unfree {
		args = append(args, "--impure")
	}
	if t.What != "" {
		args = append(args, t.What)
	}
	cmd := nixCommand(ctx, args...)
	if t.Unfree {
		cmd.Env = append(os.Environ(), "NIXPKGS_ALLOW_UNFREE=1")
	}
	return cmd
}

func (n *Nix) ref(dir string) string {
	return "path:" + dir + "#nixosConfigurations." + strconv.Quote(n.Configuration)
}

// Evaluate implements System.
func (n *Nix) Evaluate(ctx context.Context, dir string, env []string) (Plan, error) {
	var p Plan
	cmd := nixCommand(ctx, "eval", "--json", "--no-write-lock-file", "--apply", planExpr, n.ref(dir))
	cmd.Env = append(os.Environ(), env...)
	var errOut bytes.Buffer
	cmd.Stderr = &errOut
	out, err := cmd.Output()
	if err != nil {
		if ctx.Err() != nil {
			return p, ctx.Err()
		}
		if offline(errOut.String()) {
			return p, failf(errOut.String(), "The TV can’t reach the internet.")
		}
		return p, failf(errOut.String(), "The configuration has an error: %s", lastError(errOut.String()))
	}
	return p, json.Unmarshal(out, &p)
}

var (
	buildHead = regexp.MustCompile(`(?m)^(?:this|these) .*will be built:$`)
	fetchHead = regexp.MustCompile(`(?m)^(?:this|these) .*will be fetched(?: \(([\d.]+) ([KMGT]?)iB download, ([\d.]+) ([KMGT]?)iB unpacked\))?:$`)
	drvLine   = regexp.MustCompile(`^\s+(/nix/store/\S+\.drv)$`)
)

// parsePreview reads what `nix build --dry-run` says.
func parsePreview(text string) Preview {
	var p Preview
	if loc := buildHead.FindStringIndex(text); loc != nil {
		for _, l := range strings.Split(strings.TrimPrefix(text[loc[1]:], "\n"), "\n") {
			m := drvLine.FindStringSubmatch(l)
			if m == nil {
				break
			}
			p.Build = append(p.Build, m[1])
		}
	}
	if m := fetchHead.FindStringSubmatch(text); m != nil {
		p.Download, p.Unpacked = bytesOf(m[1], m[2]), bytesOf(m[3], m[4])
	}
	return p
}

func bytesOf(num, unit string) int64 {
	v, _ := strconv.ParseFloat(num, 64)
	for i := strings.Index(" KMGT", unit); unit != "" && i > 0; i-- {
		v *= 1024
	}
	return int64(v)
}

// Preview implements System.
func (n *Nix) Preview(ctx context.Context, t Target) (Preview, error) {
	cmd := t.command(ctx, []string{"build", "--dry-run", "--json", "--no-link"})
	var log bytes.Buffer
	cmd.Stderr = &log
	out, err := cmd.Output()
	if err != nil {
		return Preview{}, failf(log.String(), "Nix couldn’t plan it: %s", lastError(log.String()))
	}
	pre := parsePreview(log.String())
	// With no cache in reach, Nix would build everything itself.
	if unreachable(log.String()) && pre.Download == 0 && len(pre.Build) > 0 {
		return pre, failf(log.String(), "The TV can’t reach the internet.")
	}
	var built []struct {
		Drv string `json:"drvPath"`
	}
	if err := json.Unmarshal(out, &built); err == nil && len(built) == 1 {
		pre.Drv = built[0].Drv
	}
	return pre, nil
}

// offline tells whether the network made a command fail. Its warnings don't
// count: Nix goes on without a cache that doesn't answer.
func offline(log string) bool {
	return unreachable(warnings.ReplaceAllString(ansi.ReplaceAllString(log, ""), ""))
}

var warnings = regexp.MustCompile(`(?m)^\s*warning: .*$`)

func unreachable(log string) bool {
	if strings.Contains(log, "HTTP error 4") {
		return false // someone answered
	}
	for _, s := range []string{"Could not resolve host", "Could not connect to server", "unable to download", "Couldn't resolve host", "Network is unreachable", "Connection refused", "Connection timed out"} {
		if strings.Contains(log, s) {
			return true
		}
	}
	return false
}

// Build implements System.
func (n *Nix) Build(ctx context.Context, t Target, size int64, progress func(float64)) ([]string, error) {
	cmd := t.command(ctx, []string{"build", "--no-link", "--print-out-paths", "--log-format", "internal-json", "-v"})
	pipe, err := cmd.StderrPipe()
	if err != nil {
		return nil, err
	}
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	m := newMeter(size)
	sc := bufio.NewReaderSize(pipe, 1<<20)
	for {
		line, err := sc.ReadString('\n')
		if m.line(line) {
			progress(m.fraction())
		}
		if err != nil {
			if err != io.EOF {
				_, _ = io.Copy(io.Discard, pipe)
			}
			break
		}
	}
	if err := cmd.Wait(); err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		log := m.log.String()
		switch {
		case strings.Contains(log, "No space left on device"):
			return nil, failf(log, "The disk is full.")
		case offline(log):
			return nil, failf(log, "The connection broke off during the download.")
		}
		return nil, failf(log, "Building it failed: %s", lastError(log))
	}
	paths := strings.Fields(out.String())
	if len(paths) == 0 {
		return nil, errors.New("nix built nothing")
	}
	return paths, nil
}

// Installed implements System.
func (n *Nix) Installed() ([]profile.App, error) { return profile.Read(n.AppProfile) }

// AppsVersion implements System.
func (n *Nix) AppsVersion() string { p, _ := filepath.EvalSymlinks(n.AppProfile); return p }

// profile runs `nix profile`.
func (n *Nix) profile(ctx context.Context, t Target, sub string, args ...string) error {
	if err := os.MkdirAll(filepath.Dir(n.AppProfile), 0o755); err != nil {
		return err
	}
	out, err := t.command(ctx, []string{"profile", sub, "--profile", n.AppProfile}, args...).CombinedOutput()
	if err != nil {
		return failf(string(out), "Changing the list of apps failed: %s", lastError(string(out)))
	}
	return nil
}

// AddApp implements System.
func (n *Nix) AddApp(ctx context.Context, t Target, priority int) error {
	return n.profile(ctx, t, "add", "--priority", strconv.Itoa(priority))
}

// RemoveApp implements System.
func (n *Nix) RemoveApp(ctx context.Context, name string) error {
	return n.profile(ctx, Target{}, "remove", name)
}

// UpgradeApps implements System.
func (n *Nix) UpgradeApps(ctx context.Context, t Target, names []string) error {
	return n.profile(ctx, t, "upgrade", names...)
}

// meter adds up Nix's own progress messages.
type meter struct {
	size  int64 // expected download
	files map[json.Number]bool
	got   map[json.Number]int64
	jobs  map[json.Number]bool
	built [2]int64 // done, expected
	log   strings.Builder
}

func newMeter(size int64) *meter {
	return &meter{size: size, files: map[json.Number]bool{}, got: map[json.Number]int64{}, jobs: map[json.Number]bool{}}
}

// Numbers from Nix's logging.hh.
const (
	actFileTransfer = 101
	actBuilds       = 104
	resProgress     = 105
)

// line takes one line of `--log-format internal-json` and reports whether
// it changed the progress.
func (m *meter) line(l string) bool {
	rest, ok := strings.CutPrefix(strings.TrimSpace(l), "@nix ")
	if !ok {
		return false
	}
	var e struct {
		Action string            `json:"action"`
		ID     json.Number       `json:"id"`
		Type   int               `json:"type"`
		Level  int               `json:"level"`
		Msg    string            `json:"msg"`
		Fields []json.RawMessage `json:"fields"`
	}
	if json.Unmarshal([]byte(rest), &e) != nil {
		return false
	}
	num := func(i int) int64 {
		var v int64
		if i < len(e.Fields) {
			_ = json.Unmarshal(e.Fields[i], &v)
		}
		return v
	}
	switch e.Action {
	case "msg":
		if e.Level <= 1 && m.log.Len() < 64<<10 {
			m.log.WriteString(e.Msg + "\n")
		}
	case "start":
		switch e.Type {
		case actFileTransfer:
			m.files[e.ID] = true
		case actBuilds:
			m.jobs[e.ID] = true
		}
	case "result":
		if e.Type != resProgress {
			return false
		}
		if m.files[e.ID] {
			m.got[e.ID] = num(0)
			return true
		}
		if m.jobs[e.ID] {
			m.built = [2]int64{num(0), num(1)}
			return true
		}
	}
	return false
}

// fraction is 0 to 1. The download is most of the time; when there is none,
// the builds are.
func (m *meter) fraction() float64 {
	var got int64
	for _, n := range m.got {
		got += n
	}
	build := 0.0
	if m.built[1] > 0 {
		build = float64(m.built[0]) / float64(m.built[1])
	}
	if m.size < 1<<20 {
		return build
	}
	return 0.85*min(1, float64(got)/float64(m.size)) + 0.15*build
}

// Apps implements System.
func (n *Nix) Apps(system string) (*config.Config, error) {
	return config.Load(filepath.Join(system, "etc/oberon/config.json"))
}

// UpdateLock implements System.
func (n *Nix) UpdateLock(ctx context.Context, dir string, env []string) error {
	// Nix would trust what it saw in the last hour; a person who has just
	// pushed a change wouldn't get it.
	cmd := nixCommand(ctx, "flake", "update", "--refresh", "--flake", "path:"+dir)
	cmd.Env = append(os.Environ(), env...)
	out, err := cmd.CombinedOutput()
	if log, old := stale(string(out)); err != nil || old {
		if offline(log) {
			return failf(log, "The TV can’t reach the internet.")
		}
		return failf(log, "Looking for updates failed: %s", lastError(log))
	}
	return nil
}

// stale tells whether Nix fell back to a version it had seen before. That may
// be one that was undone, so it counts as a failure, and log then has it as one.
func stale(out string) (log string, old bool) {
	log = ansi.ReplaceAllString(out, "")
	for _, end := range []string{"; using cached version", "; continuing with the most recent version"} {
		before, after, found := strings.Cut(log, end)
		if i := strings.LastIndex(before, "warning: "); found && i >= 0 {
			return before[:i] + "error: " + before[i+len("warning: "):] + after, true
		}
	}
	return log, false
}

// Offers implements System.
func (n *Nix) Offers(ctx context.Context, dir string, env []string) (Offers, error) {
	var o Offers
	err := n.ask(ctx, &o, env, "eval", "--json", "--no-write-lock-file", "path:"+dir+"#look")
	return o, err
}

// Newest implements System.
func (n *Nix) Newest(ctx context.Context, url string, env []string) (string, error) {
	var m struct {
		Revision string `json:"revision"`
	}
	err := n.ask(ctx, &m, env, "flake", "metadata", "--json", "--refresh", "--no-write-lock-file", url)
	return m.Revision, err
}

// ask runs a Nix command that answers in JSON.
func (n *Nix) ask(ctx context.Context, v any, env []string, args ...string) error {
	cmd := nixCommand(ctx, args...)
	cmd.Env = append(os.Environ(), env...)
	var log bytes.Buffer
	cmd.Stderr = &log
	out, err := cmd.Output()
	if log, old := stale(log.String()); err != nil || old {
		if offline(log) {
			return failf(log, "The TV can’t reach the internet.")
		}
		return failf(log, "Reading the repository failed: %s", lastError(log))
	}
	return json.Unmarshal(out, v)
}

// Online implements System.
func (n *Nix) Online(ctx context.Context) bool {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var d net.Dialer
	c, err := d.DialContext(ctx, "tcp", "github.com:443")
	if err == nil {
		c.Close()
	}
	return err == nil
}

// Current implements System.
func (n *Nix) Current() string { p, _ := filepath.EvalSymlinks("/run/current-system"); return p }

// Next implements System.
func (n *Nix) Next() string { p, _ := filepath.EvalSymlinks(n.Profile); return p }

// SetNext implements System.
func (n *Nix) SetNext(ctx context.Context, system string) error {
	if n.Next() == system {
		return nil
	}
	out, err := exec.CommandContext(ctx, "nix-env", "--profile", n.Profile, "--set", system).CombinedOutput()
	if err != nil {
		return failf(string(out), "The new system couldn’t be saved: %s", lastError(string(out)))
	}
	return nil
}

// Activate implements System. The switch runs in a unit of its own, as with
// nixos-rebuild, so it goes on even if this service stops.
func (n *Nix) Activate(ctx context.Context, system string, boot bool) error {
	action := "switch"
	if boot {
		action = "boot"
	}
	out, err := exec.CommandContext(ctx, "systemd-run", "--collect", "--no-ask-password", "--pipe", "--quiet",
		"--service-type=exec", "--unit=oberon-store-switch", "--wait", "-E", "LOCALE_ARCHIVE",
		filepath.Join(system, "bin/switch-to-configuration"), action).CombinedOutput()
	if err == nil {
		return nil
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 4 {
		// The new system runs, but some unit of the machine failed to
		// start. That needn't have to do with the app.
		return failedUnits(string(out))
	}
	return failf(string(out), "Switching to the new system failed: %s", lastError(string(out)))
}

// Restart implements System.
func (n *Nix) Restart(off bool) error {
	verb := "reboot"
	if off {
		verb = "poweroff"
	}
	return exec.Command("systemctl", verb).Run()
}

// failedUnits is a switch that worked apart from some units.
type failedUnits string

func (f failedUnits) Error() string { return "some services failed to start" }

var ansi = regexp.MustCompile(`\x1b\[[0-9;]*m`)

// lastError picks the line of a Nix log that says what is wrong.
func lastError(log string) string {
	log = ansi.ReplaceAllString(log, "")
	msg := ""
	if _, list, ok := strings.Cut(log, "Failed assertions:"); ok {
		// NixOS says there, over several lines, what a config lacks.
		first, _, _ := strings.Cut(strings.TrimPrefix(strings.TrimSpace(list), "- "), "\n       - ")
		log = "error: " + strings.Join(strings.Fields(first), " ")
	}
	for _, l := range strings.Split(log, "\n") {
		l = strings.TrimSpace(l)
		if m, ok := strings.CutPrefix(l, "error: "); ok && m != "" {
			msg = m
		}
	}
	if msg == "" {
		lines := strings.Fields(log)
		if len(lines) == 0 {
			return "no reason given"
		}
		all := strings.Split(strings.TrimSpace(log), "\n")
		msg = strings.TrimSpace(all[len(all)-1])
	}
	if r := []rune(msg); len(r) > 300 {
		msg = string(r[:300]) + "…"
	}
	return msg
}

// Platform names this kind of machine the way Nix does.
func Platform() string {
	arch := map[string]string{"amd64": "x86_64", "arm64": "aarch64"}[runtime.GOARCH]
	return arch + "-" + runtime.GOOS
}

func freeSpace(path string) int64 {
	var st syscall.Statfs_t
	if syscall.Statfs(path, &st) != nil {
		return 1 << 62
	}
	return int64(st.Bavail) * int64(st.Bsize)
}

func readOptional(path string) ([]byte, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return data, err
}

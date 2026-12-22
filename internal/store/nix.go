package store

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"

	"github.com/OmarDardery/oberon/internal/config"
)

// System is what the service does to the machine. Tests use a fake.
type System interface {
	// Evaluate works out the system a config folder describes.
	Evaluate(ctx context.Context, dir string) (Plan, error)
	// Preview says what building the plan takes.
	Preview(ctx context.Context, p Plan) (Preview, error)
	// Build builds it and returns its path. progress gets 0 to 1.
	Build(ctx context.Context, p Plan, size int64, progress func(float64)) (string, error)
	// Apps reads the home screen's apps from a built system.
	Apps(system string) (*config.Config, error)
	// UpdateLock moves the config folder's inputs to their newest versions.
	UpdateLock(ctx context.Context, dir string) error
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
	// Packages maps app IDs from the apps file to their derivations.
	Packages map[string]string `json:"packages"`
	// Left are app IDs whose package can't be used, with the reason.
	Left map[string]string `json:"left"`
}

// Preview says what a build does.
type Preview struct {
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
	// Profile is the system profile.
	Profile string
}

// The expression the service evaluates: the system and, for each app from the
// apps file, its package. One evaluation gives both.
const planExpr = `c: {
  drv = c.config.system.build.toplevel.drvPath;
  packages = c.config.programs.oberon.store.packages;
  left = c.config.programs.oberon.store.left;
}`

func nixCommand(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, "nix", append([]string{"--extra-experimental-features", "nix-command flakes"}, args...)...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM) }
	return cmd
}

func (n *Nix) ref(dir string) string {
	return "path:" + dir + "#nixosConfigurations." + strconv.Quote(n.Configuration)
}

// Evaluate implements System.
func (n *Nix) Evaluate(ctx context.Context, dir string) (Plan, error) {
	var p Plan
	cmd := nixCommand(ctx, "eval", "--json", "--no-write-lock-file", "--apply", planExpr, n.ref(dir))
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
func (n *Nix) Preview(ctx context.Context, p Plan) (Preview, error) {
	out, err := nixCommand(ctx, "build", "--dry-run", "--no-link", p.Drv+"^out").CombinedOutput()
	if err != nil {
		return Preview{}, failf(string(out), "Nix couldn’t plan the installation: %s", lastError(string(out)))
	}
	pre := parsePreview(string(out))
	if offline(string(out)) {
		return pre, failf(string(out), "The TV can’t reach the internet.")
	}
	return pre, nil
}

func offline(log string) bool {
	for _, s := range []string{"Could not resolve host", "Could not connect to server", "unable to download", "Couldn't resolve host", "Network is unreachable"} {
		if strings.Contains(log, s) {
			return true
		}
	}
	return false
}

// Build implements System.
func (n *Nix) Build(ctx context.Context, p Plan, size int64, progress func(float64)) (string, error) {
	cmd := nixCommand(ctx, "build", "--no-link", "--print-out-paths", "--log-format", "internal-json", "-v", p.Drv+"^out")
	pipe, err := cmd.StderrPipe()
	if err != nil {
		return "", err
	}
	var out bytes.Buffer
	cmd.Stdout = &out
	if err := cmd.Start(); err != nil {
		return "", err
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
			return "", ctx.Err()
		}
		log := m.log.String()
		switch {
		case strings.Contains(log, "No space left on device"):
			return "", failf(log, "The disk is full.")
		case offline(log):
			return "", failf(log, "The connection broke off during the download.")
		}
		return "", failf(log, "Building it failed: %s", lastError(log))
	}
	return strings.TrimSpace(out.String()), nil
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
func (n *Nix) UpdateLock(ctx context.Context, dir string) error {
	out, err := nixCommand(ctx, "flake", "update", "--flake", "path:"+dir).CombinedOutput()
	if err != nil {
		if offline(string(out)) {
			return failf(string(out), "The TV can’t reach the internet.")
		}
		return failf(string(out), "Looking for updates failed: %s", lastError(string(out)))
	}
	return nil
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

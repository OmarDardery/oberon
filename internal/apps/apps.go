// Package apps starts and stops the programs on the home screen and tells
// which Umbriel window belongs to which app.
package apps

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/OmarDardery/oberon/internal/config"
)

// Manager supervises one process per app.
type Manager struct {
	cfg *config.Config
	log *slog.Logger

	mu    sync.Mutex
	procs map[string]*proc // by app ID; "home" is the home screen
	// onChange is called after a process starts or exits.
	onChange func()
	// Env gives an app's environment variables. Default: its own from the config.
	Env func(a config.App) map[string]string
	// Output gets what the apps print. Default: stderr.
	Output io.Writer
}

type proc struct {
	cmd     *exec.Cmd
	started time.Time
	done    chan struct{}
}

// New returns a manager. onChange may be nil.
func New(cfg *config.Config, log *slog.Logger, onChange func()) *Manager {
	if onChange == nil {
		onChange = func() {}
	}
	return &Manager{cfg: cfg, log: log, procs: map[string]*proc{}, onChange: onChange, Output: os.Stderr,
		Env: func(a config.App) map[string]string { return a.Env }}
}

// Command builds the command line for an app.
func Command(cfg *config.Config, a config.App) []string {
	if !a.IsWeb() {
		return append([]string(nil), a.Command...)
	}
	return BrowserCommand(cfg, a.WaylandAppID(), a.URL, filepath.Join(cfg.StateDir, "profiles", a.ID))
}

// BrowserCommand builds a kiosk browser command with its own profile.
//
// Chromium sets the Wayland app_id from --class, but only without --app:
// with --app it reports "chrome-<url>-Default" (checked with Chromium 159 on
// a wlroots compositor), so web apps run as `--kiosk <url>`. Firefox uses
// --name. Oberon does not depend on either: a window with another app_id is
// matched by process ID and moved (see Owner).
func BrowserCommand(cfg *config.Config, appID, url, profile string) []string {
	if cfg.Browser == "firefox" {
		return []string{cfg.BrowserCommand, "--kiosk", "--no-remote", "--new-instance",
			"--profile", profile, "--name", appID, url}
	}
	return []string{cfg.BrowserCommand,
		"--kiosk", "--class=" + appID,
		"--user-data-dir=" + profile,
		"--ozone-platform=wayland",
		"--no-first-run", "--no-default-browser-check",
		"--disable-session-crashed-bubble", "--noerrdialogs",
		"--password-store=basic", "--autoplay-policy=no-user-gesture-required",
		url,
	}
}

// quietProfile turns off Chromium's offer to translate pages, before the
// first start of a profile. Its bubble covers the page in every country where
// the page isn't in the system's language, and a remote can't reach it. No
// switch turns it off (checked with Chromium 159).
func quietProfile(dir string) error {
	file := filepath.Join(dir, "Default", "Preferences")
	if _, err := os.Stat(file); err == nil {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		return err
	}
	return os.WriteFile(file, []byte(`{"translate":{"enabled":false}}`), 0o600)
}

// Start starts an app if it isn't running. args overrides the command (used
// for the home screen); env is added to the app's own env.
func (m *Manager) Start(id string, args []string, env map[string]string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if p, ok := m.procs[id]; ok && !p.exited() {
		return nil
	}
	if len(args) == 0 {
		return fmt.Errorf("app %q has no command", id)
	}
	if strings.HasPrefix(args[0], "--") {
		return errors.New("command starts with a flag")
	}
	for _, a := range args {
		if dir, ok := strings.CutPrefix(a, "--user-data-dir="); ok {
			if err := quietProfile(dir); err != nil {
				return err
			}
		}
	}
	if id != "home" {
		if a, ok := m.cfg.App(id); ok && a.IsWeb() {
			if err := os.MkdirAll(filepath.Join(m.cfg.StateDir, "profiles", id), 0o700); err != nil {
				return err
			}
		}
	}
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Env = os.Environ()
	cmd.Env = append(cmd.Env, "MOZ_ENABLE_WAYLAND=1")
	for k, v := range env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGTERM}
	logs, err := m.logPipe(id)
	if err != nil {
		return fmt.Errorf("start %s: %w", id, err)
	}
	cmd.Stdout, cmd.Stderr = logs, logs
	err = cmd.Start()
	logs.Close() // the app has its own copy
	if err != nil {
		return fmt.Errorf("start %s: %w", id, err)
	}
	p := &proc{cmd: cmd, started: time.Now(), done: make(chan struct{})}
	m.procs[id] = p
	m.log.Info("started app", "app", id, "pid", cmd.Process.Pid)
	go func() {
		err := cmd.Wait()
		close(p.done)
		m.log.Info("app exited", "app", id, "pid", cmd.Process.Pid, "err", err)
		m.onChange()
	}()
	go m.onChange()
	return nil
}

// logPipe returns a file for an app's output. Its lines go to the daemon's own
// log (the journal) with the app's ID in front. The pipe stays open for as
// long as any process of the app has it.
func (m *Manager) logPipe(id string) (*os.File, error) {
	r, w, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	go func() {
		defer r.Close()
		br := bufio.NewReaderSize(r, 4096)
		for {
			// A longer line comes in parts; each part is logged as a line.
			line, _, err := br.ReadLine()
			if err != nil {
				return
			}
			if len(line) > 0 {
				fmt.Fprintf(m.Output, "[%s] %s\n", id, line)
			}
		}
	}()
	return w, nil
}

// StartApp starts a configured app.
func (m *Manager) StartApp(id string) error {
	a, ok := m.cfg.App(id)
	if !ok {
		return fmt.Errorf("no app %q", id)
	}
	return m.Start(id, Command(m.cfg, a), m.Env(a))
}

// Stop stops an app: SIGTERM to its process group, SIGKILL after 5 s.
func (m *Manager) Stop(id string) error {
	m.mu.Lock()
	p, ok := m.procs[id]
	m.mu.Unlock()
	if !ok || p.exited() {
		return nil
	}
	pgid := p.cmd.Process.Pid
	_ = syscall.Kill(-pgid, syscall.SIGTERM)
	select {
	case <-p.done:
	case <-time.After(5 * time.Second):
		_ = syscall.Kill(-pgid, syscall.SIGKILL)
		<-p.done
	}
	return nil
}

// StopAll stops every app.
func (m *Manager) StopAll() {
	m.mu.Lock()
	ids := make([]string, 0, len(m.procs))
	for id := range m.procs {
		ids = append(ids, id)
	}
	m.mu.Unlock()
	var wg sync.WaitGroup
	for _, id := range ids {
		wg.Add(1)
		go func() { defer wg.Done(); m.Stop(id) }()
	}
	wg.Wait()
}

// Running reports whether an app's process is alive.
func (m *Manager) Running(id string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.procs[id]
	return ok && !p.exited()
}

// Exited returns a channel closed when the app's current process exits, or
// nil when it isn't running.
func (m *Manager) Exited(id string) <-chan struct{} {
	m.mu.Lock()
	defer m.mu.Unlock()
	if p, ok := m.procs[id]; ok {
		return p.done
	}
	return nil
}

func (p *proc) exited() bool {
	select {
	case <-p.done:
		return true
	default:
		return false
	}
}

// Owner returns the app ID that owns a window, by app_id first and then by
// process ancestry. It returns "" when the window is not Oberon's.
func (m *Manager) Owner(appID string, pid int) string {
	if appID == config.HomeAppID {
		return "home"
	}
	for _, a := range m.cfg.Sorted() {
		if a.WaylandAppID() == appID {
			return a.ID
		}
	}
	if pid <= 0 {
		return ""
	}
	m.mu.Lock()
	roots := map[int]string{}
	for id, p := range m.procs {
		if !p.exited() {
			roots[p.cmd.Process.Pid] = id
		}
	}
	m.mu.Unlock()
	for i, cur := 0, pid; i < 64 && cur > 1; i++ {
		if id, ok := roots[cur]; ok {
			return id
		}
		next, err := parentPID(cur)
		if err != nil {
			return ""
		}
		cur = next
	}
	return ""
}

// parentPID reads the parent of a process from /proc/<pid>/stat.
func parentPID(pid int) (int, error) {
	data, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
	if err != nil {
		return 0, err
	}
	return parseStatPPID(string(data))
}

// parseStatPPID parses the 4th field of /proc/<pid>/stat. The 2nd field is
// the command name in parentheses and may hold spaces or parentheses.
func parseStatPPID(stat string) (int, error) {
	i := strings.LastIndexByte(stat, ')')
	if i < 0 {
		return 0, errors.New("bad stat")
	}
	f := strings.Fields(stat[i+1:])
	if len(f) < 2 {
		return 0, errors.New("bad stat")
	}
	return strconv.Atoi(f[1])
}

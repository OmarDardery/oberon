// Package scripts runs the scripts that have a button on the remote: those in
// the config and those that were added on a phone.
package scripts

import (
	"cmp"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/OmarDardery/oberon/internal/file"
)

// Script is a script with a button.
type Script struct {
	ID   string `json:"id,omitempty"`
	Name string `json:"name"`
	Text string `json:"text"`
	// Ask means that the remote asks before it runs.
	Ask bool `json:"ask,omitempty"`
}

const (
	maxText = 32 << 10
	most    = 100
	// keep is how much of the end of a script's output there is to see.
	keep = 16 << 10
)

// Errors that a request can bring about.
var (
	ErrNone    = errors.New("there is no such script")
	ErrInvalid = errors.New("invalid script")
)

type invalid string

func (e invalid) Error() string      { return string(e) }
func (invalid) Is(target error) bool { return target == ErrInvalid }

// Check says whether a script can be used, and tidies it.
func (s *Script) Check() error {
	s.Name = strings.Join(strings.Fields(s.Name), " ")
	s.Text = strings.TrimRightFunc(strings.ReplaceAll(s.Text, "\r\n", "\n"), unicode.IsSpace)
	switch {
	case s.Name == "":
		return invalid("the script needs a name")
	case utf8.RuneCountInString(s.Name) > 40:
		return invalid("the name has more than 40 characters")
	case strings.TrimSpace(s.Text) == "":
		return invalid("the script is empty")
	case len(s.Text) > maxText:
		return invalid("the script is longer than 32 KB; put it into a file on the TV and run that")
	case strings.Contains(s.Text, "\x00") || strings.ContainsFunc(s.Name, unicode.IsControl):
		return invalid("the script has characters in it that don’t belong there")
	}
	s.Text += "\n"
	return nil
}

func sameName(a, b string) bool { return strings.EqualFold(a, b) }

// State is a script as the remote shows it. Its text isn't in there.
type State struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Ask  bool   `json:"ask,omitempty"`
	// Config means that it can only be changed in the config.
	Config bool `json:"config,omitempty"`
	// Last is how it runs, or how it ended: "running", "ok", "failed" or
	// "stopped", and Code what it ended with.
	Last string `json:"last,omitempty"`
	Code int    `json:"code,omitempty"`
	// At is when it started or ended.
	At *time.Time `json:"at,omitempty"`
}

// Manager keeps and runs the scripts.
type Manager struct {
	// Dir is where the ones from the phone are kept.
	Dir string
	Log *slog.Logger
	// Env gives the variables that a script gets.
	Env func() map[string]string
	// Changed is told when State has changed.
	Changed func()

	mu     sync.Mutex
	loaded bool
	fixed  []Script // from the config, by name
	added  []Script // in the order they were added
	runs   map[string]*run
}

func (m *Manager) path() string { return filepath.Join(m.Dir, "scripts.json") }

// load reads the added ones once.
func (m *Manager) load() error {
	if m.loaded {
		return nil
	}
	data, err := os.ReadFile(m.path())
	if err == nil {
		err = json.Unmarshal(data, &m.added)
	}
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("%s: %w", m.path(), err)
	}
	m.loaded = true
	return nil
}

// save keeps list as the added scripts.
func (m *Manager) save(list []Script) error {
	if err := m.load(); err != nil {
		return err // or it would write over a file that it couldn't read
	}
	data, err := json.MarshalIndent(list, "", "  ")
	if err == nil {
		err = file.Write(m.path(), data, 0o600)
	}
	if err == nil {
		m.added = list
	}
	return err
}

// Use takes over the scripts of a config. One that runs goes on, unless it is
// gone.
func (m *Manager) Use(config map[string]Script) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	err := m.load()
	m.fixed = nil
	for id, s := range config {
		s.ID = id
		m.fixed = append(m.fixed, s)
	}
	slices.SortFunc(m.fixed, func(a, b Script) int {
		return cmp.Or(cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)), cmp.Compare(a.ID, b.ID))
	})
	// The config may have taken an ID since. Keep both.
	for i, s := range m.added {
		if slices.ContainsFunc(m.fixed, func(f Script) bool { return f.ID == s.ID }) && !m.covered(s) {
			m.added[i].ID = m.freeID(s.Name)
		}
	}
	for id, r := range m.runs {
		if _, _, there := m.find(id); !there {
			go r.stop()
		}
	}
	return err
}

// covered reports whether the config has the same script, for example after an
// export. The added one is only hidden, until Settle.
func (m *Manager) covered(s Script) bool {
	return slices.ContainsFunc(m.fixed, func(f Script) bool { return sameName(f.Name, s.Name) && f.Text == s.Text })
}

// Settle forgets the added scripts that the config has taken over.
func (m *Manager) Settle() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !slices.ContainsFunc(m.added, m.covered) {
		return nil
	}
	return m.save(slices.DeleteFunc(slices.Clone(m.added), m.covered))
}

func (m *Manager) find(id string) (s Script, config, ok bool) {
	for _, s := range m.fixed {
		if s.ID == id {
			return s, true, true
		}
	}
	for _, s := range m.added {
		if s.ID == id && !m.covered(s) {
			return s, false, true
		}
	}
	return s, false, false
}

var notID = regexp.MustCompile(`[^a-z0-9]+`)

func (m *Manager) freeID(name string) string {
	base := strings.Trim(notID.ReplaceAllString(strings.ToLower(name), "-"), "-")
	if base == "" {
		base = "script"
	}
	if len(base) > 28 {
		base = strings.TrimRight(base[:28], "-")
	}
	has := func(id string) bool {
		same := func(s Script) bool { return s.ID == id }
		return slices.ContainsFunc(m.fixed, same) || slices.ContainsFunc(m.added, same)
	}
	id := base
	for n := 2; has(id); n++ {
		id = base + "-" + strconv.Itoa(n)
	}
	return id
}

// States lists the scripts: the config's by name, then the others in the order
// they were added.
func (m *Manager) States() []State {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []State
	add := func(s Script, config bool) {
		st := State{ID: s.ID, Name: s.Name, Ask: s.Ask, Config: config}
		if r := m.runs[s.ID]; r != nil {
			r.fill(&st)
		}
		out = append(out, st)
	}
	for _, s := range m.fixed {
		add(s, true)
	}
	for _, s := range m.added {
		if !m.covered(s) {
			add(s, false)
		}
	}
	return out
}

// Added are the scripts that aren't in the config.
func (m *Manager) Added() []Script {
	m.mu.Lock()
	defer m.mu.Unlock()
	return slices.DeleteFunc(slices.Clone(m.added), m.covered)
}

// Get returns an added script.
func (m *Manager) Get(id string) (Script, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, config, ok := m.find(id)
	switch {
	case !ok:
		return Script{}, ErrNone
	case config:
		return Script{}, invalid(s.Name + " comes from the config; change it there")
	}
	return s, nil
}

// Set adds a script, or changes the one with its ID.
func (m *Manager) Set(s Script) error {
	if err := s.Check(); err != nil {
		return err
	}
	if s.ID != "" {
		if _, err := m.Get(s.ID); err != nil {
			return err
		}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.load(); err != nil {
		return err
	}
	for _, o := range slices.Concat(m.fixed, m.added) {
		if o.ID != s.ID && sameName(o.Name, s.Name) {
			return invalid("there is a script named " + o.Name + " already")
		}
	}
	list := slices.Clone(m.added)
	if i := slices.IndexFunc(list, func(o Script) bool { return o.ID == s.ID }); i >= 0 {
		list[i] = s
	} else {
		if len(list) >= most {
			return invalid("there are 100 scripts already; remove one first")
		}
		s.ID = m.freeID(s.Name)
		list = append(list, s)
	}
	return m.save(list)
}

// Remove stops and removes an added script.
func (m *Manager) Remove(id string) error {
	if _, err := m.Get(id); err != nil {
		return err
	}
	m.Stop(id)
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.runs, id)
	_ = os.Remove(m.file(id))
	return m.save(slices.DeleteFunc(slices.Clone(m.added), func(s Script) bool { return s.ID == id }))
}

// Taken says what stands in the way of a script from a backup: the same one,
// another of its name that was added, or another of its name in the config.
func (m *Manager) Taken(s Script) (same bool, added string, config bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, o := range slices.Concat(m.fixed, m.added) {
		if sameName(o.Name, s.Name) {
			return o.Text == s.Text && o.Ask == s.Ask, o.ID, i < len(m.fixed)
		}
	}
	return false, "", false
}

func (m *Manager) file(id string) string { return filepath.Join(m.Dir, "scripts", id) }

// command is how a script starts: with the program that its first line names,
// or with bash.
func command(text, path string) ([]string, error) {
	first, _, _ := strings.Cut(text, "\n")
	line, ok := strings.CutPrefix(first, "#!")
	if !ok {
		line = "bash"
	}
	program, arg, _ := strings.Cut(strings.TrimSpace(line), " ")
	if _, err := os.Stat(program); err != nil || !filepath.IsAbs(program) {
		// NixOS has no /bin/bash.
		found, err := exec.LookPath(filepath.Base(program))
		if err != nil {
			return nil, invalid("the script’s first line asks for " + program + ", which isn’t on this TV")
		}
		program = found
	}
	if arg = strings.TrimSpace(arg); arg != "" {
		return []string{program, arg, path}, nil
	}
	return []string{program, path}, nil
}

// Run starts a script. It doesn't run twice at the same time. who is for the
// log.
func (m *Manager) Run(id, who string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, _, ok := m.find(id)
	if !ok {
		return ErrNone
	}
	if r := m.runs[id]; r != nil && r.running() {
		return invalid(s.Name + " is running already")
	}
	path := m.file(id)
	args, err := command(s.Text, path)
	if err != nil {
		return err
	}
	if err := file.Write(path, []byte(s.Text), 0o600); err != nil {
		return err
	}
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Dir, _ = os.UserHomeDir()
	if fi, err := os.Stat(cmd.Dir); err != nil || !fi.IsDir() {
		cmd.Dir = m.Dir
	}
	cmd.Env = os.Environ()
	for k, v := range m.Env() {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true, Pdeathsig: syscall.SIGTERM}
	out, in, err := os.Pipe()
	if err != nil {
		return err
	}
	cmd.Stdout, cmd.Stderr = in, in
	err = cmd.Start()
	in.Close()
	if err != nil {
		out.Close()
		return fmt.Errorf("start %s: %w", s.Name, err)
	}
	r := &run{pid: cmd.Process.Pid, last: "running", at: time.Now(), done: make(chan struct{})}
	if m.runs == nil {
		m.runs = map[string]*run{}
	}
	m.runs[id] = r
	m.Log.Info("a script runs", "script", id, "for", who, "pid", r.pid)
	read := make(chan struct{})
	go func() {
		defer close(read)
		defer out.Close()
		// What the script leaves running may go on writing.
		buf := make([]byte, 4096)
		for {
			n, err := out.Read(buf)
			r.write(buf[:n])
			if err != nil {
				return
			}
		}
	}()
	go func() {
		err := cmd.Wait()
		select {
		case <-read:
		case <-time.After(200 * time.Millisecond):
		}
		r.end(cmd.ProcessState.ExitCode())
		m.Log.Info("a script ended", "script", id, "pid", r.pid, "err", err)
		m.Changed()
	}()
	go m.Changed()
	return nil
}

// Stop ends a script and what it started, and waits until it has ended.
func (m *Manager) Stop(id string) {
	m.mu.Lock()
	r := m.runs[id]
	m.mu.Unlock()
	if r != nil {
		r.stop()
	}
}

// StopAll ends every script.
func (m *Manager) StopAll() {
	m.mu.Lock()
	runs := slices.Collect(maps.Values(m.runs))
	m.mu.Unlock()
	var all sync.WaitGroup
	for _, r := range runs {
		all.Go(r.stop)
	}
	all.Wait()
}

// Output is the end of what a script wrote when it last ran.
func (m *Manager) Output(id string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, _, ok := m.find(id); !ok {
		return "", ErrNone
	}
	if r := m.runs[id]; r != nil {
		return r.output(), nil
	}
	return "", nil
}

// run is one run of a script, the last one or the one that goes on.
type run struct {
	pid  int
	done chan struct{}

	mu      sync.Mutex
	out     []byte
	cut     bool
	stopped bool
	last    string
	code    int
	at      time.Time
}

func (r *run) running() bool {
	select {
	case <-r.done:
		return false
	default:
		return true
	}
}

func (r *run) write(b []byte) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.last != "running" {
		return
	}
	r.out = append(r.out, b...)
	if n := len(r.out) - keep; n > 0 {
		r.out = append(r.out[:0], r.out[n:]...)
		r.cut = true
	}
}

func (r *run) end(code int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	switch {
	case r.stopped:
		r.last = "stopped"
	case code == 0:
		r.last = "ok"
	default:
		r.last, r.code = "failed", code
	}
	r.at = time.Now()
	close(r.done)
}

func (r *run) fill(st *State) {
	r.mu.Lock()
	defer r.mu.Unlock()
	at := r.at
	st.Last, st.Code, st.At = r.last, r.code, &at
}

// stop asks everything in the script's process group to end, and makes it
// after five seconds.
func (r *run) stop() {
	r.mu.Lock()
	if r.last != "running" {
		r.mu.Unlock()
		return
	}
	r.stopped = true
	r.mu.Unlock()
	_ = syscall.Kill(-r.pid, syscall.SIGTERM)
	select {
	case <-r.done:
	case <-time.After(5 * time.Second):
	}
	// Also what the script itself left behind.
	_ = syscall.Kill(-r.pid, syscall.SIGKILL)
	<-r.done
}

var escapes = regexp.MustCompile(`\x1b(\[[0-?]*[ -/]*[@-~]|\][^\x07\x1b]*(\x07|\x1b\\)|[@-Z\\-_])`)

// output is what a person would see in a terminal: without colours, and with
// the last state of a line that was written over, such as a progress bar.
func (r *run) output() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	text := string(r.out)
	if r.cut {
		_, text, _ = strings.Cut(text, "\n") // the first line is a part of one
		if text == "" {
			text = string(r.out)
		}
	}
	lines := strings.Split(escapes.ReplaceAllString(strings.ToValidUTF8(text, "�"), ""), "\n")
	for i, l := range lines {
		l = strings.TrimRight(l, "\r")
		lines[i] = l[strings.LastIndex(l, "\r")+1:]
	}
	return strings.TrimRight(strings.Join(lines, "\n"), "\n")
}

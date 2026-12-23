package scripts

import (
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

func manager(t *testing.T, dir string) *Manager {
	m := &Manager{Dir: dir, Log: slog.New(slog.DiscardHandler), Changed: func() {}, Env: func() map[string]string { return map[string]string{"KEY": "from the env"} }}
	t.Cleanup(m.StopAll)
	return m
}

func add(t *testing.T, m *Manager, name, text string) string {
	t.Helper()
	if err := m.Set(Script{Name: name, Text: text}); err != nil {
		t.Fatal(err)
	}
	l := m.Added()
	return l[len(l)-1].ID
}

func state(m *Manager, id string) State {
	for _, s := range m.States() {
		if s.ID == id {
			return s
		}
	}
	return State{}
}

// runAll runs a script to its end.
func runAll(t *testing.T, m *Manager, id string) (State, string) {
	t.Helper()
	if err := m.Run(id, "a test"); err != nil {
		t.Fatal(err)
	}
	return wait(t, m, id)
}

func wait(t *testing.T, m *Manager, id string) (State, string) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); state(m, id).Last == "running"; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("it goes on and on")
		}
	}
	out, err := m.Output(id)
	if err != nil {
		t.Fatal(err)
	}
	return state(m, id), out
}

func TestRun(t *testing.T) {
	m := manager(t, t.TempDir())
	home := t.TempDir()
	t.Setenv("HOME", home)
	for name, c := range map[string]struct {
		text, out, last string
		code            int
	}{
		"bash":        {"a=(1 2); echo ${a[1]} $KEY; echo oops >&2", "2 from the env\noops", "ok", 0},
		"home":        {"pwd", home, "ok", 0},
		"failed":      {"echo no\nexit 3", "no", "failed", 3},
		"other path":  {"#!/nowhere/bin/bash -e\nfalse\necho no", "", "failed", 1},
		"env":         {"#!/usr/bin/env sh\necho $0 | tail -c 4", "env", "ok", 0},
		"from a PC":   {"echo a\r\necho b\r\n", "a\nb", "ok", 0},
		"progress":    {`printf '\e[32m1%%\r99%%\r\n\e]0;title\adone\e[0m'`, "99%\ndone", "ok", 0},
		"no input":    {"read x; echo \"[$x]\"", "[]", "ok", 0},
		"not UTF-8":   {`printf 'a\xffb'`, "a�b", "ok", 0},
		"left behind": {"sleep 30 & echo $!", "", "ok", 0},
	} {
		id := add(t, m, name, c.text)
		start := time.Now()
		st, out := runAll(t, m, id)
		if name == "left behind" {
			// It goes on, as with an app that a script opens.
			pid, _ := strconv.Atoi(out)
			if pid == 0 || syscall.Kill(pid, syscall.SIGKILL) != nil || time.Since(start) > 5*time.Second {
				t.Errorf("%s: %q after %s", name, out, time.Since(start))
			}
			continue
		}
		if st.Last != c.last || st.Code != c.code || out != c.out {
			t.Errorf("%s: %+v %q", name, st, out)
		}
	}
	if err := m.Run(add(t, m, "unknown", "#!/usr/bin/nonesuch\n"), ""); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "nonesuch") {
		t.Error(err)
	}
	if err := m.Run("nope", ""); !errors.Is(err, ErrNone) {
		t.Error(err)
	}
	// A user without a home, such as one of a service.
	t.Setenv("HOME", "/nowhere")
	if st, out := runAll(t, m, add(t, m, "no home", "pwd")); st.Last != "ok" || out != m.Dir {
		t.Errorf("%+v %q", st, out)
	}
	// Only the end of a long output stays, from the start of a line.
	_, out := runAll(t, m, add(t, m, "long", "seq 1 100000"))
	first, _, _ := strings.Cut(out, "\n")
	if len(out) > keep || !strings.HasSuffix(out, "\n100000") || len(first) != 5 {
		t.Errorf("%d bytes, from %q", len(out), first)
	}
}

func TestStop(t *testing.T) {
	m := manager(t, t.TempDir())
	id := add(t, m, "long", "sleep 100 & echo $!; wait")
	if err := m.Run(id, ""); err != nil {
		t.Fatal(err)
	}
	if err := m.Run(id, ""); !errors.Is(err, ErrInvalid) {
		t.Error("it runs twice:", err)
	}
	var out string
	for end := time.Now().Add(5 * time.Second); out == "" && time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		out, _ = m.Output(id)
	}
	child, _ := strconv.Atoi(out)
	m.Stop(id)
	if st, _ := wait(t, m, id); st.Last != "stopped" {
		t.Errorf("%+v", st)
	}
	gone := func(pid int) bool {
		// Without an init, nobody takes what is dead away.
		stat, err := os.ReadFile("/proc/" + strconv.Itoa(pid) + "/stat")
		return err != nil || strings.Contains(string(stat), ") Z ")
	}
	for end := time.Now().Add(5 * time.Second); !gone(child); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("what it started goes on")
		}
	}
	m.Stop(id) // nothing to stop
	m.Stop("nope")

	// One that is removed is stopped.
	if err := m.Run(id, ""); err != nil {
		t.Fatal(err)
	}
	if err := m.Remove(id); err != nil || len(m.States()) != 0 {
		t.Error(err, m.States())
	}
	if _, err := os.Stat(m.file(id)); err == nil {
		t.Error("its file is still there")
	}
}

func TestKeep(t *testing.T) {
	dir := t.TempDir()
	m := manager(t, dir)
	a, b := add(t, m, "Sync the photos", "echo 1"), add(t, m, "日本", "echo 2")
	if a != "sync-the-photos" || b != "script" {
		t.Error(a, b)
	}
	if fi, _ := os.Stat(filepath.Join(dir, "scripts.json")); fi.Mode().Perm() != 0o600 {
		t.Error(fi.Mode())
	}
	for name, s := range map[string]Script{
		"no name": {Text: "x"}, "no text": {Name: "x", Text: " \n"}, "same name": {Name: "sync THE photos", Text: "x"},
		"long": {Name: "x", Text: strings.Repeat("x", maxText+1)}, "long name": {Name: strings.Repeat("x", 41), Text: "x"}, "zero": {Name: "x", Text: "a\x00"},
	} {
		if err := m.Set(s); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if err := m.Set(Script{ID: "nope", Name: "x", Text: "x"}); !errors.Is(err, ErrNone) {
		t.Error(err)
	}
	if err := m.Set(Script{ID: b, Name: "Two", Text: "echo 3", Ask: true}); err != nil {
		t.Error(err)
	}

	// The next start, with a config that has some too.
	fixed := func(name, text string) Script {
		s := Script{Name: name, Text: text}
		if err := s.Check(); err != nil {
			t.Fatal(err)
		}
		return s
	}
	m = manager(t, dir)
	if err := m.Use(map[string]Script{"script": fixed("Another", "echo c"), a: fixed("Sync the photos", "echo 1")}); err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, s := range m.States() {
		got = append(got, s.ID+" "+s.Name+" "+strconv.FormatBool(s.Config))
	}
	// The same script is there once, and one whose ID is taken gets another.
	if want := "script Another true, sync-the-photos Sync the photos true, two Two false"; strings.Join(got, ", ") != want {
		t.Errorf("%q", got)
	}
	for _, err := range []error{m.Set(Script{ID: "script", Name: "x", Text: "x"}), m.Remove("script")} {
		if !errors.Is(err, ErrInvalid) {
			t.Error("changed one from the config:", err)
		}
	}
	if err := m.Settle(); err != nil || len(m.Added()) != 1 {
		t.Error(err, m.Added())
	}
	// The one that the config had is gone with it.
	m = manager(t, dir)
	m.Use(nil)
	if s := m.States(); len(s) != 1 || s[0].Name != "Two" || !s[0].Ask {
		t.Error(s)
	}

	// A file that can't be read stays as it is.
	os.WriteFile(filepath.Join(dir, "scripts.json"), []byte("{"), 0o600)
	m = manager(t, dir)
	if m.Use(nil) == nil || m.Set(Script{Name: "x", Text: "x"}) == nil {
		t.Error("a damaged file: no error")
	}
	if data, _ := os.ReadFile(filepath.Join(dir, "scripts.json")); string(data) != "{" {
		t.Errorf("%q", data)
	}
}

func TestConfigChanges(t *testing.T) {
	m := manager(t, t.TempDir())
	long := map[string]Script{"long": {Name: "Long", Text: "sleep 100\n"}}
	m.Use(long)
	if err := m.Run("long", ""); err != nil {
		t.Fatal(err)
	}
	m.Use(long)
	if state(m, "long").Last != "running" {
		t.Error("a new config stopped it")
	}
	r := m.runs["long"]
	m.Use(nil)
	select {
	case <-r.done:
	case <-time.After(5 * time.Second):
		t.Error("it goes on without its button")
	}
}

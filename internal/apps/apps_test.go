package apps

import (
	"bytes"
	"io"
	"log/slog"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/OmarDardery/oberon/internal/config"
)

func TestParseStatPPID(t *testing.T) {
	ppid, err := parseStatPPID("1234 (my (weird) cmd) S 99 1234 1234 0 -1")
	if err != nil || ppid != 99 {
		t.Fatalf("%d %v", ppid, err)
	}
}

func TestBrowserCommand(t *testing.T) {
	cfg := &config.Config{Browser: "chromium", BrowserCommand: "chromium", StateDir: "/s"}
	args := BrowserCommand(cfg, "oberon.x", "http://x/", "/s/p")
	want := map[string]bool{"http://x/": true, "--class=oberon.x": true, "--user-data-dir=/s/p": true, "--kiosk": true}
	for _, a := range args {
		delete(want, a)
	}
	if len(want) != 0 {
		t.Errorf("missing %v in %v", want, args)
	}
}

func TestStartOwnerStop(t *testing.T) {
	cfg, err := config.Parse([]byte(`{"stateDir":"` + t.TempDir() + `","apps":{"sleeper":{"command":["sh","-c","sleep 30 & wait"]}}}`))
	if err != nil {
		t.Fatal(err)
	}
	m := New(cfg, slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
	if err := m.StartApp("sleeper"); err != nil {
		t.Fatal(err)
	}
	if !m.Running("sleeper") {
		t.Fatal("not running")
	}
	pid := m.procs["sleeper"].cmd.Process.Pid
	if m.Owner("whatever", pid) != "sleeper" {
		t.Fatal("owner by pid failed")
	}
	if m.Owner("oberon.sleeper", 0) != "sleeper" {
		t.Fatal("owner by app_id failed")
	}
	if m.Owner("x", os.Getpid()) != "" {
		t.Fatal("test process should not belong to an app")
	}
	start := time.Now()
	m.Stop("sleeper")
	if m.Running("sleeper") || time.Since(start) > 4*time.Second {
		t.Fatal("stop failed or waited for SIGKILL")
	}
}

type syncBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuf) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}
func (s *syncBuf) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// What an app prints reaches the log with its name, also from a child that
// outlives the app's first process, and never blocks the app (review 2, M12).
func TestAppOutputIsLogged(t *testing.T) {
	m := New(&config.Config{}, slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
	out := &syncBuf{}
	m.Output = out
	script := "echo out; echo err >&2; (sleep 0.2; echo late) & exit 3"
	if err := m.Start("x", []string{"sh", "-c", script}, nil); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	<-m.Exited("x")
	if time.Since(start) > 150*time.Millisecond {
		t.Error("waited for the child's output before noticing the exit")
	}
	deadline := time.Now().Add(3 * time.Second)
	for !strings.Contains(out.String(), "[x] late\n") {
		if time.Now().After(deadline) {
			t.Fatalf("log: %q", out.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
	for _, want := range []string{"[x] out\n", "[x] err\n"} {
		if !strings.Contains(out.String(), want) {
			t.Errorf("missing %q in %q", want, out.String())
		}
	}
}

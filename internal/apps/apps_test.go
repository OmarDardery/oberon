package apps

import (
	"io"
	"log/slog"
	"os"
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
	want := map[string]bool{"--app=http://x/": true, "--class=oberon.x": true, "--user-data-dir=/s/p": true, "--kiosk": true}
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

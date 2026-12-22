package wl

import (
	"os"
	"testing"
	"time"
)

// TestLive drives a real compositor. Run it inside a Wayland session with
// OBERON_LIVE_WAYLAND=1; it types into the focused window and moves the
// pointer. CI does this against headless sway with wev (see flake checks).
func TestLive(t *testing.T) {
	if os.Getenv("OBERON_LIVE_WAYLAND") == "" {
		t.Skip("set OBERON_LIVE_WAYLAND=1 to run against the current compositor")
	}
	p, err := SocketPath()
	if err != nil {
		t.Fatal(err)
	}
	in, err := NewInput(p)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	// Clients learn about the new keyboard asynchronously (seat capabilities,
	// then wl_keyboard and focus). Keys sent before that are lost, which made
	// the check flaky on a busy CI runner.
	time.Sleep(time.Second)
	steps := []func() error{
		func() error { return in.Type("Hi é") },
		func() error { return in.Tap(ModCtrl, "v") },
		func() error { return in.Tap(0, "enter") },
		func() error { return in.Move(25, 10) },
		func() error { return in.Click(BtnLeft) },
		func() error { return in.Scroll(0, 15) },
		func() error { return in.ScrollStop() },
	}
	for i, s := range steps {
		if err := s(); err != nil {
			t.Fatalf("step %d: %v", i, err)
		}
	}
	if err := in.conn.Roundtrip(); err != nil {
		t.Fatal(err)
	}
	if !in.HasIdle() {
		t.Fatal("compositor offers no ext_idle_notifier_v1")
	}
	idled, resumed := make(chan bool, 1), make(chan bool, 1)
	if err := in.WatchIdle(500*time.Millisecond, func() { idled <- true }, func() { resumed <- true }); err != nil {
		t.Fatal(err)
	}
	select {
	case <-idled:
	case <-time.After(5 * time.Second):
		t.Fatal("no idle event")
	}
	// A virtual key press counts as activity.
	if err := in.Tap(0, "up"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-resumed:
	case <-time.After(5 * time.Second):
		t.Fatal("no resume event after a virtual key press")
	}
	time.Sleep(300 * time.Millisecond)
}

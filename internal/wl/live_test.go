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
	time.Sleep(300 * time.Millisecond)
}

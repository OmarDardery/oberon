package remote

import (
	"bufio"
	"bytes"
	"image"
	"io"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"
)

// TestPhonePage uses the phone page in a real Chromium and checks what
// reaches the TV. `nix flake check` runs it (phone-page); elsewhere set
// OBERON_CHROMIUM to a Chromium binary, with Node on the PATH.
func TestPhonePage(t *testing.T) {
	chromium := os.Getenv("OBERON_CHROMIUM")
	if chromium == "" {
		t.Skip("OBERON_CHROMIUM is not set")
	}
	e := setup(t)
	boot, _ := e.d.NewHomeBoot()
	step := runPage(t, e, chromium, "page.mjs", e.pair(), boot)
	step("ready")
	step("website")
	if _, ok := e.d.Config().App("web-youtube-com"); !ok {
		t.Errorf("the website form's own example was not added: %v", e.d.Config().Sorted())
	}
	var symbols string
	for _, r := range "!\"#$%&'()*+,-./:;<=>?@[\\]^_`{|}~" {
		symbols += ", type " + string(r)
	}
	symbols = symbols[2:]
	for _, s := range []struct{ name, want string }{
		{"composing", "type helo"},
		{"corrected", "tap 0 backspace, type lo"},
		{"enter", "tap 0 enter"},
		{"next word", "type wor, type ld "},
		{"backspace", "tap 0 backspace"},
		{"symbols", symbols},
		{"address", "type  , type me, type @, type a.b, type  "},
		{"not live", ""},
		{"sent", "type later@#%_\\`, tap 0 enter"},
	} {
		if got := step(s.name); got != s.want {
			t.Errorf("%s: the TV got %q, want %q", s.name, got, s.want)
		}
	}
	look := e.d.Look()
	step("style")
	if st := look.State(); st.ID != "vercel" {
		t.Errorf("style: %+v", st)
	}
	step("picture")
	data, _, _ := look.Picture(false)
	if c, format, err := image.DecodeConfig(bytes.NewReader(data)); err != nil || format != "jpeg" || c.Width != 3840 || c.Height != 1920 {
		t.Errorf("the phone sent a %s of %d by %d (%v)", format, c.Width, c.Height, err)
	}
	step("tv")
	if st := look.State(); st.ID != "wallpaper" || !st.Wallpaper {
		t.Errorf("tv: %+v", st)
	}
	step("reset")
	if st := look.State(); st.ID != "noctalia" || st.Overridden {
		t.Errorf("reset: %+v", st)
	}
}

// runPage runs a script from testdata against the server. The function it
// returns waits for a step of the script and returns what the TV got till then.
func runPage(t *testing.T, e *env, chromium, script string, args ...string) func(name string) string {
	cmd := exec.Command("node", append([]string{"testdata/" + script, chromium, e.srv.URL + "/"}, args...)...)
	cmd.Stderr = os.Stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	in, _ := cmd.StdinPipe()
	out, _ := cmd.StdoutPipe()
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	// Node and the browser it started, so no connection keeps the server up.
	kill := func() { _ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	watchdog := time.AfterFunc(2*time.Minute, kill)
	t.Cleanup(func() { watchdog.Stop(); kill() })
	lines := bufio.NewScanner(out)
	return func(name string) string {
		t.Helper()
		if !lines.Scan() || lines.Text() != name {
			t.Fatalf("page: got %q, want %q", lines.Text(), name)
		}
		e.in.mu.Lock()
		got := strings.Join(e.in.got, ", ")
		e.in.got = nil
		e.in.mu.Unlock()
		io.WriteString(in, "\n")
		return got
	}
}

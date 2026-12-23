package wl

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"syscall"
	"testing"
	"time"
)

// typingPage has a text field and tells the test what is in it, and which
// keys the browser saw.
const typingPage = `<!doctype html><title>Typing</title><textarea id="t" autofocus style="width:90vw;height:80vh"></textarea><script>
const t = document.getElementById('t'), keys = [];
const tell = () => fetch('/', { method: 'POST', body: JSON.stringify({ text: t.value, focus: document.hasFocus(), keys }) });
addEventListener('keydown', (e) => keys.push([e.key, e.code, (e.ctrlKey ? 'C' : '') + (e.altKey ? 'A' : '') + (e.shiftKey ? 'S' : '') + (e.metaKey ? 'M' : '')].join(' ')));
t.focus(); setInterval(tell, 100);
</script>`

type typed struct {
	Text  string
	Focus bool
	Keys  []string
}

// TestLiveBrowser types into a text field of a real Chromium. A program may
// look at a key's number and not only at its symbol, which wev doesn't show:
// Chromium does. It needs a Wayland compositor and OBERON_CHROMIUM.
func TestLiveBrowser(t *testing.T) {
	chromium := os.Getenv("OBERON_CHROMIUM")
	if os.Getenv("OBERON_LIVE_WAYLAND") == "" || chromium == "" {
		t.Skip("set OBERON_LIVE_WAYLAND=1 and OBERON_CHROMIUM to run against the current compositor")
	}
	states := make(chan typed)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			w.Header().Set("Content-Type", "text/html")
			io.WriteString(w, typingPage)
			return
		}
		var s typed
		if json.NewDecoder(r.Body).Decode(&s) == nil {
			select {
			case states <- s:
			case <-time.After(50 * time.Millisecond):
			}
		}
	}))
	defer srv.Close()

	p, err := SocketPath()
	if err != nil {
		t.Fatal(err)
	}
	in, err := NewInput(p)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()

	cmd := exec.Command(chromium, "--kiosk", "--user-data-dir="+t.TempDir(), "--ozone-platform=wayland",
		"--no-sandbox", "--disable-gpu", "--no-first-run", "--no-default-browser-check", "--password-store=basic", srv.URL)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
		_ = cmd.Wait()
	}()

	// wait returns the page's state once ok says so, or the last one.
	wait := func(timeout time.Duration, ok func(typed) bool) typed {
		var last typed
		for end := time.After(timeout); ; {
			select {
			case last = <-states:
				if ok(last) {
					return last
				}
			case <-end:
				return last
			}
		}
	}
	if s := wait(time.Minute, func(s typed) bool { return s.Focus }); !s.Focus {
		t.Fatal("the page never came up in front")
	}
	time.Sleep(time.Second) // the keyboard reaches the window a little later

	want, before := "", 0
	check := func(name, text string) {
		t.Helper()
		if err := in.Type(text); err != nil {
			t.Fatal(err)
		}
		want += text
		s := wait(3*time.Second, func(s typed) bool { return s.Text == want })
		if s.Text != want {
			t.Errorf("%s: the field has %q, want %q; keys: %q", name, s.Text, want, s.Keys[min(before, len(s.Keys)):])
			want = s.Text
		}
		before = len(s.Keys)
	}
	var all strings.Builder
	for r := rune(' '); r < 0x7f; r++ {
		all.WriteRune(r)
		check(string(r), string(r))
	}
	check("everything at once", all.String())
	// Not on a US keyboard, and more of them than fit into one keymap.
	check("other languages", "é ß ñ € “ø” Привет مرحبا שלום こんにちは @é@")
	var many strings.Builder
	for r := rune(0x4E00); r < 0x4E00+300; r++ {
		many.WriteRune(r)
	}
	check("many new characters", many.String())
	check("and back", all.String())
	// A shortcut still is one, and leaves no modifier behind.
	if err := in.Tap(ModCtrl, "a"); err != nil {
		t.Fatal(err)
	}
	want = ""
	check("after Ctrl+A", "a@b")
}

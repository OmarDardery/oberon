package wl

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

func TestStringArgPadding(t *testing.T) {
	for _, tc := range []struct {
		s    string
		size int
	}{{"", 8}, {"abc", 8}, {"abcd", 12}, {"wl_seat", 12}} {
		got := stringArg(tc.s)
		if len(got) != tc.size {
			t.Errorf("stringArg(%q) is %d bytes, want %d", tc.s, len(got), tc.size)
		}
		if n := binary.LittleEndian.Uint32(got); int(n) != len(tc.s)+1 {
			t.Errorf("stringArg(%q) length %d", tc.s, n)
		}
	}
}

func TestFixed(t *testing.T) {
	if v := int32(binary.LittleEndian.Uint32(fixedArg(-1.5))); v != -384 {
		t.Errorf("fixed(-1.5) = %d", v)
	}
}

func TestParseStringRoundTrip(t *testing.T) {
	b := append(stringArg("zwp_virtual_keyboard_manager_v1"), uintArg(7)...)
	r := reader{b: b}
	if s := r.string(); s != "zwp_virtual_keyboard_manager_v1" {
		t.Fatalf("got %q", s)
	}
	if v := r.uint(); v != 7 || r.err != nil {
		t.Fatalf("got %d %v", v, r.err)
	}
}

func TestRuneSym(t *testing.T) {
	if s := RuneSym('v'); s != "U0076" {
		t.Errorf("got %s", s)
	}
	if s := RuneSym('😀'); s != "U1F600" {
		t.Errorf("got %s", s)
	}
}

// TestKeymapCompiles checks the generated keymap with xkbcommon's own
// compiler when xkbcli is installed (it is in the Nix dev shell and checks).
func TestKeymapCompiles(t *testing.T) {
	xkbcli, err := exec.LookPath("xkbcli")
	if err != nil {
		t.Skip("xkbcli not installed")
	}
	extra := []string{RuneSym('é'), RuneSym('ع'), RuneSym('😀')}
	for r := rune(0x4E00); len(extra) < maxExtra; r++ {
		extra = append(extra, RuneSym(r))
	}
	path := filepath.Join(t.TempDir(), "keymap.xkb")
	if err := os.WriteFile(path, []byte(Keymap(extra)), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(xkbcli, "compile-keymap", "--keymap", path).CombinedOutput()
	if err != nil {
		t.Fatalf("xkbcli rejected the keymap: %v\n%s", err, out)
	}
	text := string(out)
	for _, want := range []string{"modifier_map Control", "<K1>", "eacute", "U1F600"} {
		if !strings.Contains(text, want) {
			t.Errorf("compiled keymap lacks %q", want)
		}
	}
	// U0076 must resolve to the classic "v" keysym so shortcuts work.
	if !regexp.MustCompile(`\[\s+v,\s+V\s*\]`).MatchString(text) {
		t.Errorf("U0076 did not resolve to the v keysym:\n%s", text)
	}
}

// fakeCompositor answers the registry and sync requests on one end of a
// socket pair and records every request.
type fakeCompositor struct {
	conn  *net.UnixConn
	reqs  chan request
	fds   chan int
	globs []string
	mute  atomic.Bool // stop answering sync, like a stuck compositor
}

type request struct {
	obj    uint32
	opcode uint16
	args   []byte
}

func newFake(t *testing.T, globals ...string) (*fakeCompositor, *net.UnixConn) {
	fds, err := syscall.Socketpair(syscall.AF_UNIX, syscall.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	toConn := func(fd int) *net.UnixConn {
		f := os.NewFile(uintptr(fd), "sock")
		c, err := net.FileConn(f)
		f.Close()
		if err != nil {
			t.Fatal(err)
		}
		return c.(*net.UnixConn)
	}
	fc := &fakeCompositor{conn: toConn(fds[0]), reqs: make(chan request, 64), fds: make(chan int, 4), globs: globals}
	go fc.serve()
	t.Cleanup(func() { fc.conn.Close() })
	return fc, toConn(fds[1])
}

func (f *fakeCompositor) event(obj uint32, op uint16, args ...arg) {
	size := 8
	for _, a := range args {
		size += len(a)
	}
	b := binary.LittleEndian.AppendUint32(nil, obj)
	b = binary.LittleEndian.AppendUint32(b, uint32(size)<<16|uint32(op))
	for _, a := range args {
		b = append(b, a...)
	}
	f.conn.Write(b)
}

func (f *fakeCompositor) serve() {
	hdr := make([]byte, 8)
	oob := make([]byte, 64)
	for {
		n, oobn, _, _, err := f.conn.ReadMsgUnix(hdr, oob)
		if err != nil || n < 8 {
			return
		}
		if oobn > 0 {
			msgs, _ := syscall.ParseSocketControlMessage(oob[:oobn])
			for _, m := range msgs {
				got, _ := syscall.ParseUnixRights(&m)
				for _, fd := range got {
					f.fds <- fd
				}
			}
		}
		obj := binary.LittleEndian.Uint32(hdr)
		w := binary.LittleEndian.Uint32(hdr[4:])
		body := make([]byte, int(w>>16)-8)
		if _, err := io.ReadFull(f.conn, body); err != nil {
			return
		}
		r := request{obj, uint16(w), body}
		f.reqs <- r
		switch {
		case obj == 1 && r.opcode == 1: // get_registry
			reg := binary.LittleEndian.Uint32(body)
			for i, g := range f.globs {
				f.event(reg, 0, uintArg(uint32(i+1)), stringArg(g), uintArg(2))
			}
		case obj == 1 && r.opcode == 0 && !f.mute.Load(): // sync
			cb := binary.LittleEndian.Uint32(body)
			f.event(cb, 0, uintArg(0))
		}
	}
}

func TestInputHandshakeAndKeys(t *testing.T) {
	fc, client := newFake(t, ifaceSeat, ifaceKeyboardManager, ifacePointerManager)
	c, err := newConn(client)
	if err != nil {
		t.Fatal(err)
	}
	in := &Input{conn: c, index: map[string]stroke{}, start: time.Now()}
	if err := in.setup(); err != nil {
		t.Fatal(err)
	}
	if !in.HasPointer() {
		t.Fatal("pointer not created")
	}
	select {
	case fd := <-fc.fds:
		data := make([]byte, 64*1024)
		n, _ := syscall.Pread(fd, data, 0)
		syscall.Close(fd)
		if !strings.Contains(string(data[:n]), "xkb_keymap") || data[n-1] != 0 {
			t.Fatalf("keymap fd does not hold a NUL-terminated keymap")
		}
	default:
		t.Fatal("no keymap fd was sent")
	}
	drain := func() []request {
		var out []request
		for {
			select {
			case r := <-fc.reqs:
				out = append(out, r)
			default:
				return out
			}
		}
	}
	drain()
	if err := in.Tap(ModCtrl, "v"); err != nil {
		t.Fatal(err)
	}
	if err := c.Roundtrip(); err != nil {
		t.Fatal(err)
	}
	var ops []uint16
	for _, r := range drain() {
		if r.obj == in.keyboard {
			ops = append(ops, r.opcode)
		}
	}
	// modifiers(ctrl), key down, key up, modifiers(0)
	want := []uint16{2, 1, 1, 2}
	if len(ops) != len(want) {
		t.Fatalf("keyboard requests %v, want %v", ops, want)
	}
	for i := range want {
		if ops[i] != want[i] {
			t.Fatalf("keyboard requests %v, want %v", ops, want)
		}
	}
	// "@" is Shift and the key 2, as on a US keyboard. A program that looks at
	// the key's number must not take it for another one.
	if err := errors.Join(in.Type("a@b"), c.Roundtrip()); err != nil {
		t.Fatal(err)
	}
	var got []uint32
	for _, r := range drain() {
		if r.obj == in.keyboard && r.opcode == 1 && binary.LittleEndian.Uint32(r.args[8:]) == 1 {
			got = append(got, binary.LittleEndian.Uint32(r.args[4:]))
		} else if r.obj == in.keyboard && r.opcode == 2 {
			got = append(got, 1000+binary.LittleEndian.Uint32(r.args))
		}
	}
	if want := []uint32{30, 1000 + ModShift, 3, 1000, 48}; !slices.Equal(got, want) {
		t.Fatalf("a@b: keys and modifiers (1000 and up) %v, want %v", got, want)
	}
	// A new character uploads a new keymap.
	if err := in.Type("é"); err != nil {
		t.Fatal(err)
	}
	select {
	case fd := <-fc.fds:
		syscall.Close(fd)
	default:
		t.Fatal("typing a new character did not upload a keymap")
	}
}

// drainFake reads the fake's requests and keymap fds in the background and
// returns the key codes the keyboard pressed and how many keymaps came.
func drainFake(fc *fakeCompositor, keyboard uint32) (codes func() []uint32, keymaps func() int) {
	var mu sync.Mutex
	var got []uint32
	n := 0
	go func() {
		for r := range fc.reqs {
			if r.obj == keyboard && r.opcode == 1 && len(r.args) >= 12 {
				state := binary.LittleEndian.Uint32(r.args[8:])
				if state == 1 {
					mu.Lock()
					got = append(got, binary.LittleEndian.Uint32(r.args[4:]))
					mu.Unlock()
				}
			}
		}
	}()
	go func() {
		for fd := range fc.fds {
			syscall.Close(fd)
			mu.Lock()
			n++
			mu.Unlock()
		}
	}()
	return func() []uint32 {
			mu.Lock()
			defer mu.Unlock()
			return append([]uint32(nil), got...)
		}, func() int {
			mu.Lock()
			defer mu.Unlock()
			return n
		}
}

// Every character of ASCII has a key of its own and its own Shift state, and no
// key that types characters does anything else.
func TestStrokes(t *testing.T) {
	seen := map[stroke]rune{}
	for r := rune(' '); r < 0x7f; r++ {
		k, ok := fixedStrokes[textSym(r)]
		if !ok || seen[k] != 0 {
			t.Errorf("%q: %+v, the same as %q", r, k, seen[k])
		}
		seen[k] = r
	}
	used := map[int]string{}
	for sym, code := range functionKeys {
		used[code] = sym
	}
	for _, m := range modifierKeys {
		used[m.code] = m.sym
	}
	for _, k := range charKeys {
		if used[k.code] != "" {
			t.Errorf("%s is on the same key as %s", k.plain, used[k.code])
		}
	}
	for _, sym := range NamedKeys {
		if _, ok := fixedStrokes[sym]; !ok {
			t.Errorf("no key for %s", sym)
		}
	}
}

// TestTypeManyNewCharacters types more new characters than one keymap holds:
// every key must get a real keycode.
func TestTypeManyNewCharacters(t *testing.T) {
	fc, client := newFake(t, ifaceSeat, ifaceKeyboardManager)
	c, err := newConn(client)
	if err != nil {
		t.Fatal(err)
	}
	in := &Input{conn: c, index: map[string]stroke{}, start: time.Now()}
	if err := in.setup(); err != nil {
		t.Fatal(err)
	}
	codes, keymaps := drainFake(fc, in.keyboard)
	var text []rune
	for r := rune(0x4E00); r < 0x4E00+300; r++ {
		text = append(text, r)
	}
	text = append(text, []rune("مرحبا 😀 héllo")...)
	if err := in.Type(string(text)); err != nil {
		t.Fatal(err)
	}
	if err := c.Roundtrip(); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for (len(codes()) < len(text) || keymaps() < 3) && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	got := codes()
	if len(got) != len(text) {
		t.Fatalf("%d key presses for %d characters", len(got), len(text))
	}
	for i, code := range got {
		if !slices.ContainsFunc(charKeys, func(k charKey) bool { return k.code == int(code) }) && code != 57 {
			t.Fatalf("character %d (%q) got keycode %d", i, text[i], code)
		}
	}
	if keymaps() < 3 {
		t.Fatalf("expected the text to need several keymaps, got %d", keymaps())
	}
}

func TestEnsureRefusesTooMany(t *testing.T) {
	in := &Input{index: map[string]stroke{}}
	var syms []string
	for r := rune(0x4E00); r < 0x4E00+300; r++ {
		syms = append(syms, RuneSym(r))
	}
	if err := in.ensure(syms...); err == nil {
		t.Fatal("ensure accepted more keysyms than fit")
	}
	parts := in.chunks(syms, maxExtra)
	for _, p := range parts {
		if len(p) > maxExtra {
			t.Fatalf("chunk of %d, room %d", len(p), maxExtra)
		}
	}
}

// TestGlobalsWhileAnnounced reads globals while the compositor announces new
// ones; -race catches an unlocked map.
func TestGlobalsWhileAnnounced(t *testing.T) {
	fc, client := newFake(t, ifaceSeat)
	go func() {
		for range fc.reqs {
		}
	}()
	c, err := newConn(client)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; i < 200; i++ {
			fc.event(c.registry, 0, uintArg(uint32(100+i)), stringArg(fmt.Sprintf("wl_output_%d", i)), uintArg(4))
		}
	}()
	for i := 0; i < 2000; i++ {
		c.Has("wl_output_7")
	}
	<-done
	if err := c.Roundtrip(); err != nil {
		t.Fatal(err)
	}
	if !c.Has("wl_output_199") {
		t.Fatal("new global not recorded")
	}
}

// TestRoundtripTimeout: a compositor that stops answering ends the
// connection instead of blocking input forever.
func TestRoundtripTimeout(t *testing.T) {
	old := RoundtripTimeout
	RoundtripTimeout = 200 * time.Millisecond
	defer func() { RoundtripTimeout = old }()
	fc, client := newFake(t, ifaceSeat)
	go func() {
		for range fc.reqs {
		}
	}()
	c, err := newConn(client)
	if err != nil {
		t.Fatal(err)
	}
	fc.mute.Store(true)
	start := time.Now()
	if err := c.Roundtrip(); err == nil {
		t.Fatal("roundtrip to a stuck compositor succeeded")
	}
	if time.Since(start) > 2*time.Second {
		t.Fatal("roundtrip did not time out")
	}
	select {
	case <-c.Err():
	case <-time.After(time.Second):
		t.Fatal("the connection was not reported lost")
	}
}

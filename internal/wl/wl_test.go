package wl

import (
	"encoding/binary"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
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
	syms := []string{"Shift_L", "Control_L", "Alt_L", "Super_L", "Up", "Return", "XF86AudioPlay"}
	for r := rune(0x21); r < 0x7f; r++ {
		syms = append(syms, RuneSym(r))
	}
	syms = append(syms, RuneSym('é'), RuneSym('ع'), RuneSym('😀'))
	path := filepath.Join(t.TempDir(), "keymap.xkb")
	if err := os.WriteFile(path, []byte(Keymap(syms)), 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := exec.Command(xkbcli, "compile-keymap", "--keymap", path).CombinedOutput()
	if err != nil {
		t.Fatalf("xkbcli rejected the keymap: %v\n%s", err, out)
	}
	text := string(out)
	for _, want := range []string{"modifier_map Control", "<K1>"} {
		if !strings.Contains(text, want) {
			t.Errorf("compiled keymap lacks %q", want)
		}
	}
	// U0076 must resolve to the classic "v" keysym so shortcuts work.
	if !regexp.MustCompile(`\[\s+v \]`).MatchString(text) {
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
		case obj == 1 && r.opcode == 0: // sync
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
	in := &Input{conn: c, index: map[string]int{}, start: time.Now()}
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

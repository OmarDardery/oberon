package wl

import (
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
)

// Interface names.
const (
	ifaceSeat            = "wl_seat"
	ifaceKeyboardManager = "zwp_virtual_keyboard_manager_v1"
	ifacePointerManager  = "zwlr_virtual_pointer_manager_v1"
)

// Modifier masks of the real XKB modifiers (fixed bit positions).
const (
	ModShift = 1 << 0
	ModCtrl  = 1 << 2
	ModAlt   = 1 << 3 // Mod1
	ModSuper = 1 << 6 // Mod4
)

// Linux evdev button codes.
const (
	BtnLeft   = 0x110
	BtnRight  = 0x111
	BtnMiddle = 0x112
)

// NamedKeys maps Oberon's key names to XKB keysym names.
var NamedKeys = map[string]string{
	"up": "Up", "down": "Down", "left": "Left", "right": "Right",
	"enter": "Return", "escape": "Escape", "backspace": "BackSpace", "tab": "Tab",
	"space": "space", "delete": "Delete", "home": "Home", "end": "End",
	"pageup": "Prior", "pagedown": "Next", "f5": "F5", "f11": "F11",
	"playpause": "XF86AudioPlay", "next": "XF86AudioNext", "previous": "XF86AudioPrev",
	"menu": "Menu",
}

var modifierKeys = []struct{ sym, mod string }{
	{"Shift_L", "Shift"}, {"Control_L", "Control"}, {"Alt_L", "Mod1"}, {"Super_L", "Mod4"},
}

// Input owns one virtual keyboard and one virtual pointer.
//
// The keyboard uses a keymap built by Oberon: one keycode per keysym it
// needs, the way wtype does it. Typing "é" or "ع" needs no layout: the
// character's keysym is added to the keymap and the keymap is uploaded again.
type Input struct {
	conn *Conn

	mu       sync.Mutex
	seat     uint32
	keyboard uint32
	pointer  uint32
	// idleNotifier is bound on first use.
	idleNotifier uint32
	syms         []string       // keysym names, index i is evdev code i+1
	index        map[string]int // keysym name -> evdev code
	fixed        int            // syms[:fixed] are always in the keymap
	start        time.Time
}

// NewInput connects to the compositor and creates the devices. A missing
// pointer manager is not an error (the touchpad is then off); a missing
// keyboard manager is.
func NewInput(path string) (*Input, error) {
	c, err := Connect(path)
	if err != nil {
		return nil, err
	}
	in := &Input{conn: c, index: map[string]int{}, start: time.Now()}
	if err := in.setup(); err != nil {
		c.Close()
		return nil, err
	}
	return in, nil
}

func (in *Input) setup() error {
	c := in.conn
	seat, _, err := c.bind(ifaceSeat, 1)
	if err != nil {
		return err
	}
	c.handle(seat, func(uint16, []byte) {}) // capabilities, name: not needed
	in.seat = seat

	kbm, _, err := c.bind(ifaceKeyboardManager, 1)
	if err != nil {
		return err
	}
	in.keyboard = c.newID()
	for _, m := range modifierKeys {
		in.addSym(m.sym)
	}
	for _, name := range sortedValues(NamedKeys) {
		in.addSym(name)
	}
	for r := rune(0x21); r < 0x7f; r++ {
		in.addSym(RuneSym(r))
	}
	in.fixed = len(in.syms)
	// create_virtual_keyboard(seat, id), sent in the same write as the
	// keymap: a compositor that sees the keyboard before its keymap may tell
	// clients about a keyboard with no keymap.
	create, err := encode(kbm, 0, objectArg(seat), newIDArg(in.keyboard))
	if err != nil {
		return err
	}
	if err := in.uploadKeymap(create); err != nil {
		return err
	}

	if c.Has(ifacePointerManager) {
		pm, _, err := c.bind(ifacePointerManager, 1)
		if err != nil {
			return err
		}
		in.pointer = c.newID()
		// create_virtual_pointer(seat, id)
		if err := c.send(pm, 0, nil, objectArg(seat), newIDArg(in.pointer)); err != nil {
			return err
		}
	}
	return c.Roundtrip()
}

// HasPointer reports whether the compositor offered a virtual pointer.
func (in *Input) HasPointer() bool { return in.pointer != 0 }

// Close releases the devices.
func (in *Input) Close() error { return in.conn.Close() }

// Err reports a lost connection.
func (in *Input) Err() <-chan error { return in.conn.Err() }

func (in *Input) now() uint32 { return uint32(time.Since(in.start).Milliseconds()) }

// RuneSym returns the keysym name for a character, in XKB's "U<hex>" form.
// xkbcommon resolves U0020..U007E and U00A0..U00FF to the classic Latin-1
// keysyms, so "U0076" is the same keysym as "v" and shortcuts still work.
func RuneSym(r rune) string { return fmt.Sprintf("U%04X", r) }

func (in *Input) addSym(name string) (code int, added bool) {
	if code, ok := in.index[name]; ok {
		return code, false
	}
	in.syms = append(in.syms, name)
	code = len(in.syms)
	in.index[name] = code
	return code, true
}

// maxCode keeps XKB keycodes (evdev+8) at or under 255 for Xwayland clients.
const maxCode = 247

// Keymap renders the current keymap text.
func Keymap(syms []string) string {
	var b strings.Builder
	b.WriteString("xkb_keymap {\nxkb_keycodes \"oberon\" {\n")
	fmt.Fprintf(&b, "minimum = 8;\nmaximum = %d;\n", len(syms)+8)
	for i := range syms {
		fmt.Fprintf(&b, "<K%d> = %d;\n", i+1, i+1+8)
	}
	b.WriteString("};\n")
	b.WriteString("xkb_types \"oberon\" { include \"complete\" };\n")
	b.WriteString("xkb_compatibility \"oberon\" { include \"complete\" };\n")
	b.WriteString("xkb_symbols \"oberon\" {\n")
	for i, s := range syms {
		fmt.Fprintf(&b, "key <K%d> {[ %s ]};\n", i+1, s)
	}
	for i, s := range syms {
		for _, m := range modifierKeys {
			if s == m.sym {
				fmt.Fprintf(&b, "modifier_map %s { <K%d> };\n", m.mod, i+1)
			}
		}
	}
	b.WriteString("};\n};\n")
	return b.String()
}

// uploadKeymap sends the keymap. before, if given, is sent in the same write.
func (in *Input) uploadKeymap(before ...message) error {
	text := Keymap(in.syms)
	f, err := os.CreateTemp(os.Getenv("XDG_RUNTIME_DIR"), "oberon-keymap-*")
	if err != nil {
		return err
	}
	os.Remove(f.Name())
	defer f.Close()
	data := append([]byte(text), 0)
	if _, err := f.Write(data); err != nil {
		return err
	}
	// keymap(format: xkb_v1 = 1, fd, size)
	km, err := encode(in.keyboard, 0, uintArg(1), uintArg(uint32(len(data))))
	if err != nil {
		return err
	}
	var buf []byte
	for _, m := range before {
		buf = append(buf, m...)
	}
	return in.conn.write(append(buf, km...), []int{int(f.Fd())})
}

// ensure makes sure keysyms are in the keymap, uploading a new one if needed.
// When they don't fit beside the characters added earlier, those are dropped;
// more new keysyms than fit at all is an error (Type sends them in chunks).
func (in *Input) ensure(syms ...string) error {
	var missing []string
	seen := map[string]bool{}
	for _, s := range syms {
		if _, ok := in.index[s]; ok || seen[s] {
			continue
		}
		seen[s] = true
		missing = append(missing, s)
	}
	if len(missing) == 0 {
		return nil
	}
	if in.fixed+len(missing) > maxCode {
		return fmt.Errorf("wl: %d new characters at once; at most %d fit", len(missing), maxCode-in.fixed)
	}
	if len(in.syms)+len(missing) > maxCode {
		// Start over with the fixed part. Characters typed long ago are
		// dropped; the ones needed now are added below.
		for _, old := range in.syms[in.fixed:] {
			delete(in.index, old)
		}
		in.syms = in.syms[:in.fixed]
	}
	for _, s := range missing {
		in.addSym(s)
	}
	if err := in.uploadKeymap(); err != nil {
		return err
	}
	// Let clients take the new keymap before keys that need it arrive.
	return in.conn.Roundtrip()
}

// chunks splits keysyms so that each part needs at most room keysyms that
// aren't in the fixed part of the keymap.
func (in *Input) chunks(syms []string, room int) [][]string {
	var out [][]string
	var cur []string
	extra := map[string]bool{}
	for _, s := range syms {
		code, ok := in.index[s]
		fixed := ok && code <= in.fixed
		if !fixed && !extra[s] {
			if len(extra) == room {
				out = append(out, cur)
				cur, extra = nil, map[string]bool{}
			}
			extra[s] = true
		}
		cur = append(cur, s)
	}
	if len(cur) > 0 {
		out = append(out, cur)
	}
	return out
}

func (in *Input) key(code int, pressed bool) error {
	state := uint32(0)
	if pressed {
		state = 1
	}
	// key(time, key, state)
	return in.conn.send(in.keyboard, 1, nil, uintArg(in.now()), uintArg(uint32(code)), uintArg(state))
}

func (in *Input) modifiers(mask uint32) error {
	// modifiers(depressed, latched, locked, group)
	return in.conn.send(in.keyboard, 2, nil, uintArg(mask), uintArg(0), uintArg(0), uintArg(0))
}

// Tap presses and releases a key with modifiers held. key is a name from
// NamedKeys or a single character.
func (in *Input) Tap(mods uint32, key string) error {
	sym, ok := NamedKeys[key]
	if !ok {
		rs := []rune(key)
		if len(rs) != 1 {
			return fmt.Errorf("wl: unknown key %q", key)
		}
		sym = RuneSym(rs[0])
	}
	in.mu.Lock()
	defer in.mu.Unlock()
	if err := in.ensure(sym); err != nil {
		return err
	}
	code, ok := in.index[sym]
	if !ok {
		return fmt.Errorf("wl: no keycode for %s", sym)
	}
	if mods != 0 {
		if err := in.modifiers(mods); err != nil {
			return err
		}
	}
	err := errors.Join(in.key(code, true), in.key(code, false))
	if mods != 0 {
		err = errors.Join(err, in.modifiers(0))
	}
	return err
}

// Type types text character by character. Newlines become Enter and tabs Tab.
func (in *Input) Type(text string) error {
	in.mu.Lock()
	defer in.mu.Unlock()
	var syms []string
	for _, r := range text {
		if s := textSym(r); s != "" {
			syms = append(syms, s)
		}
	}
	// Upload one keymap per chunk of new characters that fits, so a long
	// mixed-script text never reaches a key with no keycode.
	for _, part := range in.chunks(syms, maxCode-in.fixed) {
		if err := in.ensure(part...); err != nil {
			return err
		}
		for _, s := range part {
			code, ok := in.index[s]
			if !ok {
				return fmt.Errorf("wl: no keycode for %s", s)
			}
			if err := errors.Join(in.key(code, true), in.key(code, false)); err != nil {
				return err
			}
		}
	}
	return nil
}

func textSym(r rune) string {
	switch {
	case r == '\n' || r == '\r':
		return "Return"
	case r == '\t':
		return "Tab"
	case r == ' ':
		return "space"
	case unicode.IsControl(r):
		return ""
	}
	return RuneSym(r)
}

// Move moves the pointer by a relative amount, in logical pixels.
func (in *Input) Move(dx, dy float64) error {
	if in.pointer == 0 {
		return errNoPointer
	}
	in.mu.Lock()
	defer in.mu.Unlock()
	return errors.Join(
		in.conn.send(in.pointer, 0, nil, uintArg(in.now()), fixedArg(dx), fixedArg(dy)),
		in.frame(),
	)
}

// Click presses and releases a button (BtnLeft, BtnRight, BtnMiddle).
func (in *Input) Click(button uint32) error {
	return errors.Join(in.Button(button, true), in.Button(button, false))
}

// Button presses or releases a button, for drags.
func (in *Input) Button(button uint32, pressed bool) error {
	if in.pointer == 0 {
		return errNoPointer
	}
	state := uint32(0)
	if pressed {
		state = 1
	}
	in.mu.Lock()
	defer in.mu.Unlock()
	return errors.Join(
		in.conn.send(in.pointer, 2, nil, uintArg(in.now()), uintArg(button), uintArg(state)),
		in.frame(),
	)
}

// Scroll scrolls by a finger-style amount. Positive dy scrolls down.
func (in *Input) Scroll(dx, dy float64) error {
	if in.pointer == 0 {
		return errNoPointer
	}
	in.mu.Lock()
	defer in.mu.Unlock()
	t := in.now()
	// axis_source(finger = 1)
	err := in.conn.send(in.pointer, 5, nil, uintArg(1))
	if dy != 0 {
		err = errors.Join(err, in.conn.send(in.pointer, 3, nil, uintArg(t), uintArg(0), fixedArg(dy)))
	}
	if dx != 0 {
		err = errors.Join(err, in.conn.send(in.pointer, 3, nil, uintArg(t), uintArg(1), fixedArg(dx)))
	}
	return errors.Join(err, in.frame())
}

// ScrollStop ends a finger scroll so kinetic scrolling can start.
func (in *Input) ScrollStop() error {
	if in.pointer == 0 {
		return errNoPointer
	}
	in.mu.Lock()
	defer in.mu.Unlock()
	t := in.now()
	return errors.Join(
		in.conn.send(in.pointer, 5, nil, uintArg(1)),
		in.conn.send(in.pointer, 6, nil, uintArg(t), uintArg(0)),
		in.conn.send(in.pointer, 6, nil, uintArg(t), uintArg(1)),
		in.frame(),
	)
}

func (in *Input) frame() error { return in.conn.send(in.pointer, 4, nil) }

var errNoPointer = errors.New("wl: the compositor offers no virtual pointer")

func sortedValues(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for _, v := range m {
		out = append(out, v)
	}
	sort.Strings(out)
	return out
}

const ifaceIdleNotifier = "ext_idle_notifier_v1"

// WatchIdle asks the compositor to report when the seat has had no input for
// timeout, through ext_idle_notifier_v1. onIdle and onResume run on their own
// goroutines. Umbriel counts keyboard input, virtual keyboards included, as
// activity, so remote presses end an idle period too. While an app inhibits
// idle (a playing video), no idle event comes.
func (in *Input) WatchIdle(timeout time.Duration, onIdle, onResume func()) error {
	c := in.conn
	in.mu.Lock()
	defer in.mu.Unlock()
	if in.idleNotifier == 0 {
		id, _, err := c.bind(ifaceIdleNotifier, 1)
		if err != nil {
			return err
		}
		in.idleNotifier = id
	}
	n := c.newID()
	c.handle(n, func(op uint16, _ []byte) {
		switch op {
		case 0: // idled
			go onIdle()
		case 1: // resumed
			go onResume()
		}
	})
	ms := uint32(min(timeout.Milliseconds(), int64(^uint32(0))))
	// get_idle_notification(id, timeout, seat)
	return c.send(in.idleNotifier, 1, nil, newIDArg(n), uintArg(ms), objectArg(in.seat))
}

// HasIdle reports whether the compositor offers ext_idle_notifier_v1.
func (in *Input) HasIdle() bool { return in.conn.Has(ifaceIdleNotifier) }

package wl

import (
	"fmt"
	"maps"
	"slices"
	"strings"
)

// The virtual keyboard is a US keyboard: every key has the number (evdev code)
// that it has on a real one. Programs look at the number too. Chromium takes
// 56 for Alt and 87 for F11, whatever the keymap says, and ignores numbers that
// it doesn't know. So a character may only be on a key that types characters.

// stroke is how to type a keysym: a key, the modifiers it needs, and the group
// of the keymap that it is in.
type stroke struct {
	code  int
	mods  uint32
	group uint32
}

// A US keyboard's rows of characters: the code of the first key, and what the
// keys give without and with Shift.
var rows = []struct {
	first        int
	plain, shift string
}{
	{2, "1234567890-=", "!@#$%^&*()_+"},
	{16, "qwertyuiop[]", "QWERTYUIOP{}"},
	{30, "asdfghjkl;'`", `ASDFGHJKL:"~`},
	{43, `\zxcvbnm,./`, "|ZXCVBNM<>?"},
}

// Keys without a character, by keysym name.
var functionKeys = map[string]int{
	"Escape": 1, "BackSpace": 14, "Tab": 15, "Return": 28, "space": 57,
	"F5": 63, "F11": 87, "Home": 102, "Up": 103, "Prior": 104, "Left": 105,
	"Right": 106, "End": 107, "Down": 108, "Next": 109, "Delete": 111, "Menu": 127,
	"XF86AudioNext": 163, "XF86AudioPlay": 164, "XF86AudioPrev": 165,
}

var modifierKeys = []struct {
	code     int
	sym, mod string
}{
	{42, "Shift_L", "Shift"}, {29, "Control_L", "Control"}, {56, "Alt_L", "Mod1"}, {125, "Super_L", "Mod4"},
}

// charKey is a key that types characters.
type charKey struct {
	code         int
	plain, shift string // keysym names
}

var (
	charKeys     []charKey
	fixedStrokes = map[string]stroke{}
)

func init() {
	for _, r := range rows {
		for i := range r.plain {
			k := charKey{r.first + i, RuneSym(rune(r.plain[i])), RuneSym(rune(r.shift[i]))}
			charKeys = append(charKeys, k)
			fixedStrokes[k.plain] = stroke{code: k.code}
			fixedStrokes[k.shift] = stroke{code: k.code, mods: ModShift}
		}
	}
	for sym, code := range functionKeys {
		fixedStrokes[sym] = stroke{code: code}
	}
	maxExtra = extraGroups * len(charKeys)
}

// Any other character is on the same keys, in the groups after the first: XKB
// has four, which are otherwise for people who switch between layouts.
const extraGroups = 3

var maxExtra int // how many fit

func extraStroke(i int) stroke {
	return stroke{code: charKeys[i%len(charKeys)].code, group: uint32(1 + i/len(charKeys))}
}

// Keymap renders the keymap with the given extra keysyms.
func Keymap(extra []string) string {
	codes := map[int]string{} // what the key is, by its code
	for _, k := range charKeys {
		codes[k.code] = fmt.Sprintf("[ %s, %s ]", k.plain, k.shift)
	}
	for i, sym := range extra {
		codes[extraStroke(i).code] += fmt.Sprintf(", [ %s ]", sym)
	}
	for sym, code := range functionKeys {
		codes[code] = fmt.Sprintf("[ %s ]", sym)
	}
	for _, m := range modifierKeys {
		codes[m.code] = fmt.Sprintf("[ %s ]", m.sym)
	}
	order := slices.Sorted(maps.Keys(codes))

	var b strings.Builder
	b.WriteString("xkb_keymap {\nxkb_keycodes \"oberon\" {\nminimum = 8;\nmaximum = 255;\n")
	for _, c := range order {
		fmt.Fprintf(&b, "<K%d> = %d;\n", c, c+8)
	}
	b.WriteString("};\n")
	b.WriteString("xkb_types \"oberon\" { include \"complete\" };\n")
	b.WriteString("xkb_compatibility \"oberon\" { include \"complete\" };\n")
	b.WriteString("xkb_symbols \"oberon\" {\n")
	for _, c := range order {
		fmt.Fprintf(&b, "key <K%d> { %s };\n", c, codes[c])
	}
	for _, m := range modifierKeys {
		fmt.Fprintf(&b, "modifier_map %s { <K%d> };\n", m.mod, m.code)
	}
	b.WriteString("};\n};\n")
	return b.String()
}

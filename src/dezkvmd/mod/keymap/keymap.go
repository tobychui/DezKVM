package keymap

/*
	keymap - what a USB keyboard sends for a text or a named key

	A layout says which key gives which character. The remote computer has to
	use the same one. The numbers of the keys are those of the USB HID usage
	table, which go by the place of a key and not by what is printed on it.
*/

import (
	"fmt"
	"slices"
	"strings"
)

// Modifier keys, as bits of a keyboard report.
const (
	LeftCtrl   = 0x01
	LeftShift  = 0x02
	LeftAlt    = 0x04
	LeftWin    = 0x08
	RightCtrl  = 0x10
	RightShift = 0x20
	RightAlt   = 0x40
	RightWin   = 0x80
)

const (
	keyEnter = 0x28
	keyTab   = 0x2B
	keySpace = 0x2C

	// MaxKeys is how many keys a report can hold besides the modifiers.
	MaxKeys = 6
)

// Stroke is one key with the modifiers that are held meanwhile.
type Stroke struct {
	Modifiers uint8
	Key       uint8
	Accent    bool // gives nothing by itself, the character comes with the next key
}

// Layout maps characters to keys.
type Layout struct {
	ID   string `json:"id"`
	Name string `json:"name"`

	// What is on the keys, by their name in browsers: without Shift, with
	// it, and with AltGr
	Labels map[string][3]string `json:"keys"`

	keys     map[rune]key
	composed map[rune][2]Stroke // an accent and a letter
}

type key struct {
	Stroke
	accent rune // 0, or one of the two signs below
}

const (
	accentKey        = '†'
	windowsAccentKey = '‡' // a normal key on Linux
)

type place struct {
	code  string
	usage uint8
}

// The keys of the four rows, from left to right
var rows = [4][]place{
	{{"Backquote", 0x35}, {"Digit1", 0x1E}, {"Digit2", 0x1F}, {"Digit3", 0x20}, {"Digit4", 0x21}, {"Digit5", 0x22}, {"Digit6", 0x23},
		{"Digit7", 0x24}, {"Digit8", 0x25}, {"Digit9", 0x26}, {"Digit0", 0x27}, {"Minus", 0x2D}, {"Equal", 0x2E}, {"IntlYen", 0x89}},
	{{"KeyQ", 0x14}, {"KeyW", 0x1A}, {"KeyE", 0x08}, {"KeyR", 0x15}, {"KeyT", 0x17}, {"KeyY", 0x1C}, {"KeyU", 0x18},
		{"KeyI", 0x0C}, {"KeyO", 0x12}, {"KeyP", 0x13}, {"BracketLeft", 0x2F}, {"BracketRight", 0x30}},
	{{"KeyA", 0x04}, {"KeyS", 0x16}, {"KeyD", 0x07}, {"KeyF", 0x09}, {"KeyG", 0x0A}, {"KeyH", 0x0B}, {"KeyJ", 0x0D},
		{"KeyK", 0x0E}, {"KeyL", 0x0F}, {"Semicolon", 0x33}, {"Quote", 0x34}, {"Backslash", 0x31}},
	{{"IntlBackslash", 0x64}, {"KeyZ", 0x1D}, {"KeyX", 0x1B}, {"KeyC", 0x06}, {"KeyV", 0x19}, {"KeyB", 0x05}, {"KeyN", 0x11},
		{"KeyM", 0x10}, {"Comma", 0x36}, {"Period", 0x37}, {"Slash", 0x38}, {"IntlRo", 0x87}},
}

// newLayout takes what layouts.go says about a layout.
func newLayout(id, name string, plain, shifted [4]string, altGr string) *Layout {
	l := &Layout{ID: id, Name: name, Labels: map[string][3]string{}, composed: map[rune][2]Stroke{},
		keys: map[rune]key{'\n': {Stroke: Stroke{Key: keyEnter}}, '\t': {Stroke: Stroke{Key: keyTab}}, ' ': {Stroke: Stroke{Key: keySpace}}}}
	places := [2]map[rune]place{{}, {}} // by what the keys give without and with Shift
	accentKeys := map[rune]Stroke{}
	set := func(level int, p place, c, accent rune) {
		s := Stroke{Modifiers: [3]uint8{0, LeftShift, RightAlt}[level], Key: p.usage}
		// If two keys give the same, the one without accents counts, or the first
		if old, ok := l.keys[c]; !ok || old.accent != 0 && accent == 0 {
			l.keys[c] = key{s, accent}
		}
		if _, ok := accentKeys[c]; !ok && accent == accentKey {
			accentKeys[c] = Stroke{s.Modifiers, s.Key, true}
		}
		if level < 2 {
			places[level][c] = p
		}
		labels := l.Labels[p.code]
		labels[level] = string(c)
		l.Labels[p.code] = labels
	}
	for level, lines := range [2][4]string{plain, shifted} {
		for r, line := range lines {
			n, accent := 0, rune(0)
			for _, c := range line {
				if c == accentKey || c == windowsAccentKey {
					accent = c
					continue
				}
				if c != ' ' {
					set(level, rows[r][n], c, accent)
				}
				n, accent = n+1, 0
			}
		}
	}
	for _, pair := range strings.Fields(altGr) {
		c := []rune(pair)
		p, ok := places[0][c[0]]
		if !ok { // Shift and AltGr
			p = places[1][c[0]]
			l.keys[c[1]] = key{Stroke: Stroke{Modifiers: LeftShift | RightAlt, Key: p.usage}}
			continue
		}
		accent := rune(0)
		if len(c) == 3 {
			accent = c[1]
		}
		set(2, p, c[len(c)-1], accent)
	}
	for c, accent := range accentKeys {
		pairs := []rune(accents[c])
		for n := 0; n+1 < len(pairs); n += 2 {
			if _, ok := l.keys[pairs[n+1]]; !ok {
				l.composed[pairs[n+1]] = [2]Stroke{accent, l.keys[pairs[n]].Stroke}
			}
		}
	}
	return l
}

// changes says whether an accent key makes something else of the letter after it.
func (l *Layout) changes(accent, letter rune) bool {
	pairs := accents[accent]
	if l.ID == "pl" {
		pairs = polishTilde
	}
	for n, c := range []rune(pairs) {
		if n%2 == 0 && c == letter {
			return true
		}
	}
	return false
}

// Strokes returns the keys for a text, and the characters that no key gives.
func (l *Layout) Strokes(text string) (strokes []Stroke, missing string) {
	characters := []rune(strings.NewReplacer("\r\n", "\n", "\r", "\n").Replace(text))
	for n, c := range characters {
		k, ok := l.keys[c]
		if !ok {
			if two, ok := l.composed[c]; ok {
				strokes = append(strokes, two[:]...)
			} else if !strings.ContainsRune(missing, c) {
				missing += string(c)
			}
			continue
		}
		wait := k.accent != 0
		if k.accent == windowsAccentKey && n+1 < len(characters) {
			// Linux does not need the space, and Windows neither before
			// most characters. So ~/ is right on both.
			next, ok := l.keys[characters[n+1]]
			wait = !ok || next.accent != 0 || characters[n+1] == ' ' || l.changes(c, characters[n+1])
		}
		if wait {
			strokes = append(strokes, Stroke{k.Modifiers, k.Key, true}, Stroke{Key: keySpace})
		} else {
			strokes = append(strokes, k.Stroke)
		}
	}
	return strokes, missing
}

// Character returns what a key gives, 0 if it gives none.
func (l *Layout) Character(s Stroke) rune {
	if s.Modifiers&RightAlt == 0 {
		s.Modifiers = (s.Modifiers | s.Modifiers>>4) & 0x0F // left or right makes no difference
	}
	for c, k := range l.keys {
		if k.Stroke == s {
			return c
		}
	}
	return 0
}

/* ---- Named keys ---- */

var modifierNames = map[string]uint8{
	"ctrl": LeftCtrl, "control": LeftCtrl, "rightctrl": RightCtrl, "controlleft": LeftCtrl, "controlright": RightCtrl,
	"shift": LeftShift, "rightshift": RightShift, "shiftleft": LeftShift, "shiftright": RightShift,
	"alt": LeftAlt, "option": LeftAlt, "altgr": RightAlt, "rightalt": RightAlt, "altleft": LeftAlt, "altright": RightAlt,
	"win": LeftWin, "windows": LeftWin, "super": LeftWin, "cmd": LeftWin, "command": LeftWin, "meta": LeftWin,
	"rightwin": RightWin, "metaleft": LeftWin, "metaright": RightWin,
}

var keyNames = map[string]uint8{
	"enter": keyEnter, "return": keyEnter, "esc": 0x29, "escape": 0x29, "backspace": 0x2A, "tab": keyTab, "space": keySpace,
	"capslock": 0x39, "printscreen": 0x46, "prtsc": 0x46, "scrolllock": 0x47, "pause": 0x48, "break": 0x48,
	"insert": 0x49, "ins": 0x49, "home": 0x4A, "pageup": 0x4B, "pgup": 0x4B, "delete": 0x4C, "del": 0x4C,
	"end": 0x4D, "pagedown": 0x4E, "pgdn": 0x4E, "right": 0x4F, "left": 0x50, "down": 0x51, "up": 0x52,
	"arrowright": 0x4F, "arrowleft": 0x50, "arrowdown": 0x51, "arrowup": 0x52,
	"numlock": 0x53, "menu": 0x65, "contextmenu": 0x65, "numpadenter": 0x58,
}

// Names of characters, whose keys depend on the layout
var characterNames = map[string]rune{
	"plus": '+', "minus": '-', "comma": ',', "period": '.', "dot": '.', "slash": '/', "backslash": '\\', "semicolon": ';', "quote": '\'',
	"backquote": '`', "equal": '=', "bracketleft": '[', "bracketright": ']',
}

func init() {
	for n := uint8(1); n <= 12; n++ {
		keyNames[fmt.Sprintf("f%d", n)] = 0x39 + n
	}
	for n := uint8(0); n < 26; n++ {
		keyNames["key"+string(rune('a'+n))] = 0x04 + n
	}
	for n := uint8(0); n < 10; n++ {
		keyNames[fmt.Sprintf("digit%d", n)] = 0x1E + (n+9)%10
	}
}

// Combination is a set of keys that are held together.
type Combination struct {
	Modifiers uint8
	Keys      []uint8
}

// ParseCombination reads keys that are joined with +, such as Ctrl+Alt+Delete
// or F12. A single character stands for its key.
func (l *Layout) ParseCombination(text string) (Combination, error) {
	var c Combination
	names := strings.Split(text, "+")
	if strings.HasSuffix(text, "+") { // the + key itself: "Ctrl++" or "+"
		names = append(names[:max(0, len(names)-2)], "plus")
	}
	for _, name := range names {
		name = strings.TrimSpace(name)
		plain := strings.ToLower(strings.NewReplacer(" ", "", "_", "").Replace(name))
		if m, ok := modifierNames[plain]; ok {
			c.Modifiers |= m
			continue
		}
		key, ok := keyNames[plain]
		if !ok {
			character, named := characterNames[plain]
			if !named && len([]rune(plain)) == 1 {
				character = []rune(plain)[0]
			}
			k := l.keys[character]
			key, ok = k.Key, k.Key != 0
			c.Modifiers |= k.Modifiers
		}
		if !ok {
			return c, fmt.Errorf("there is no key %q. Examples: Enter, Esc, Tab, Up, PageDown, F2, Delete, Win, Ctrl+C, Alt+Tab, Ctrl+Alt+Delete", name)
		}
		if !slices.Contains(c.Keys, key) {
			c.Keys = append(c.Keys, key)
		}
	}
	if len(c.Keys) > MaxKeys {
		return c, fmt.Errorf("a keyboard can only hold %d keys besides Ctrl, Shift, Alt and Win", MaxKeys)
	}
	return c, nil
}

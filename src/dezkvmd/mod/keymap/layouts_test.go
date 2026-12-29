package keymap

import (
	"slices"
	"strings"
	"testing"
)

// The usual characters of a terminal
var ascii = func() (text string) {
	for c := ' '; c <= '~'; c++ {
		text += string(c)
	}
	return
}()

func TestEveryLayoutHasTheUsualCharacters(t *testing.T) {
	seen := map[string]bool{}
	for _, l := range Layouts {
		if seen[l.ID] || l.Name == "" || Find(l.ID) != l || !Known(l.ID) {
			t.Errorf("%q (%s) cannot be found by its ID", l.ID, l.Name)
		}
		seen[l.ID] = true
		want := ""
		if l.ID == "it" {
			want = "`~" // Windows has no key for them
		}
		if _, missing := l.Strokes(ascii); missing != want {
			t.Errorf("%s has no key for %q, expected %q", l.Name, missing, want)
		}
		for code := range l.Labels {
			if !slices.ContainsFunc(rows[:], func(row []place) bool {
				return slices.ContainsFunc(row, func(p place) bool { return p.code == code })
			}) {
				t.Errorf("%s has a key %q that does not exist", l.Name, code)
			}
		}
	}
	if Find("klingon") != US || Find("") != US || Known("klingon") || Known("") {
		t.Error("an unknown layout has to be the US one")
	}
}

func TestLettersOfTheCountries(t *testing.T) {
	for id, letters := range map[string]string{
		"de": "äöüßÄÖÜ€§°µ²³éèêáàâ", "ch": "äöüéèàçÄÖÜ€§°", "fr": "éèàùçâêîôûëïü€§°µ²", "es": "ñÑçáéíóúüÁÉÍÓÚ¿¡€ºª",
		"it": "èéàòùìç€§°", "se": "åäöÅÄÖ€§½éü", "no": "æøåÆØÅ€§é", "dk": "æøåÆØÅ€§½é", "br": "çÇãõáéíóúâêôàü§", "pl": "ąćęłńóśźżĄĆĘŁŃÓŚŹŻ",
		"gb": "£¬€", "us-intl": "äöüßñçéèêë€",
	} {
		if !Known(id) {
			t.Errorf("there is no layout %q", id)
		} else if _, missing := Find(id).Strokes(letters); missing != "" {
			t.Errorf("%s has no key for %q", id, missing)
		}
	}
	if _, missing := Find("jp").Strokes("a¥日本"); missing != "¥日本" {
		t.Errorf("Japanese: missing %q", missing) // \ and ¥ are the same key there, and it gives \
	}
}

func TestStrokesOfLayouts(t *testing.T) {
	space, enter := Stroke{Key: keySpace}, Stroke{Key: keyEnter}
	key := func(modifiers, key uint8) Stroke { return Stroke{Modifiers: modifiers, Key: key} }
	accent := func(modifiers, key uint8) Stroke { return Stroke{modifiers, key, true} }
	for _, test := range []struct {
		layout, text string
		want         []Stroke
	}{
		{"de", "zY", []Stroke{key(0, 0x1C), key(LeftShift, 0x1D)}},
		{"de", "@\\|", []Stroke{key(RightAlt, 0x14), key(RightAlt, 0x2D), key(RightAlt, 0x64)}},
		{"de", "^", []Stroke{accent(0, 0x35), space}},
		{"de", "ê", []Stroke{accent(0, 0x35), key(0, 0x08)}},
		{"fr", "^ê", []Stroke{key(RightAlt, 0x26), accent(0, 0x2F), key(0, 0x08)}}, // ^ is on two keys
		{"jp", "@\"_|\\", []Stroke{key(0, 0x2F), key(LeftShift, 0x1F), key(LeftShift, 0x87), key(LeftShift, 0x89), key(0, 0x87)}},
		{"gb", "\"@#~", []Stroke{key(LeftShift, 0x1F), key(LeftShift, 0x34), key(0, 0x31), key(LeftShift, 0x31)}},
		// The tilde is an accent key on Windows but not on Linux: a space
		// only comes after it where Windows needs one
		{"fr", "~/", []Stroke{key(RightAlt, 0x1F), key(LeftShift, 0x37)}},
		{"fr", "~n", []Stroke{accent(RightAlt, 0x1F), space, key(0, 0x11)}},
		{"fr", "~\n", []Stroke{key(RightAlt, 0x1F), enter}},
		{"fr", "~", []Stroke{accent(RightAlt, 0x1F), space}},
	} {
		if got, missing := Find(test.layout).Strokes(test.text); !slices.Equal(got, test.want) || missing != "" {
			t.Errorf("%s %q: got %v and %q, want %v", test.layout, test.text, got, missing, test.want)
		}
	}
}

func TestCombinationsOfLayouts(t *testing.T) {
	for _, test := range []struct {
		layout, text string
		modifiers    uint8
		key          uint8
	}{
		{"de", "Ctrl+Z", LeftCtrl, 0x1C}, {"us", "Ctrl+Z", LeftCtrl, 0x1D}, {"fr", "Ctrl+A", LeftCtrl, 0x14},
		{"de", "Ctrl+KeyZ", LeftCtrl, 0x1D}, // the names of browsers go by the place
		{"de", "Ctrl++", LeftCtrl, 0x30}, {"de", "Ctrl+minus", LeftCtrl, 0x38}, {"jp", "Alt+@", LeftAlt, 0x2F}, {"de", "Alt+F4", LeftAlt, 0x3D},
	} {
		got, err := Find(test.layout).ParseCombination(test.text)
		if err != nil || got.Modifiers != test.modifiers || !slices.Equal(got.Keys, []uint8{test.key}) {
			t.Errorf("%s %s: got %v, %v", test.layout, test.text, got, err)
		}
	}
}

func TestLabels(t *testing.T) {
	de := Find("de")
	if got := de.Labels["KeyQ"]; got != [3]string{"q", "Q", "@"} {
		t.Errorf("the German Q key shows %v", got)
	}
	for _, l := range Layouts {
		for code, labels := range l.Labels {
			if strings.ContainsAny(strings.Join(labels[:], ""), string([]rune{accentKey, windowsAccentKey})) && l.ID != "dk" {
				t.Errorf("%s: a sign of the tables is on the key %s: %v", l.Name, code, labels)
			}
		}
	}
}

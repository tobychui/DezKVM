package keymap

import (
	"slices"
	"testing"
)

func TestTextKeepsEveryCharacter(t *testing.T) {
	text := "\t\n"
	for c := ' '; c <= '~'; c++ {
		text += string(c)
	}
	strokes, missing := US.Strokes(text)
	if missing != "" || len(strokes) != len(text) {
		t.Fatalf("%d of %d characters have a key, missing %q", len(strokes), len(text), missing)
	}
	back := ""
	for _, s := range strokes {
		back += string(US.Character(s))
	}
	if back != text {
		t.Fatalf("typed %q, got %q", text, back)
	}
}

func TestTextWithoutKeys(t *testing.T) {
	strokes, missing := US.Strokes("a\r\né中é")
	if want := []Stroke{{Key: 0x04}, {Key: keyEnter}}; !slices.Equal(strokes, want) || missing != "é中" {
		t.Fatalf("got %v and %q", strokes, missing)
	}
}

func TestCombinations(t *testing.T) {
	for text, want := range map[string]Combination{
		"Ctrl+Alt+Delete":            {LeftCtrl | LeftAlt, []uint8{0x4C}},
		"ControlLeft+AltLeft+Delete": {LeftCtrl | LeftAlt, []uint8{0x4C}},
		"win":                        {LeftWin, nil},
		"Win + R":                    {LeftWin, []uint8{0x15}},
		"MetaLeft+KeyL":              {LeftWin, []uint8{0x0F}},
		"F12":                        {0, []uint8{0x45}},
		"Digit0":                     {0, []uint8{0x27}},
		"Page Down":                  {0, []uint8{0x4E}},
		"A":                          {0, []uint8{0x04}}, // capital letters are how keys are written
		"?":                          {LeftShift, []uint8{0x38}},
		"Ctrl++":                     {LeftCtrl | LeftShift, []uint8{0x2E}},
		"+":                          {LeftShift, []uint8{0x2E}},
		"Ctrl+Shift+Esc":             {LeftCtrl | LeftShift, []uint8{0x29}},
	} {
		got, err := US.ParseCombination(text)
		if err != nil || got.Modifiers != want.Modifiers || !slices.Equal(got.Keys, want.Keys) {
			t.Errorf("%q: got %v, %v, want %v", text, got, err, want)
		}
	}
	for _, text := range []string{"", "Hyper+X", "Ctrl+Hello", "a+b+c+d+e+f+g"} {
		if got, err := US.ParseCombination(text); err == nil {
			t.Errorf("%q was accepted: %v", text, got)
		}
	}
}

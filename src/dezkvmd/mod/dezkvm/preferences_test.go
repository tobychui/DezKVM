package dezkvm

import "testing"

func TestMagicKeyOfEarlierVersions(t *testing.T) {
	for stored, want := range map[string]string{
		``:                      "ShiftRight",
		`{"machine":"windows"}`: "ShiftRight",
		`{"magic_key":"off"}`:   "off",
		`{"magic_key":"F9"}`:    "F9",
		`{"magic_key":"F9","key_stacking_enabled":true,"stack_toggle_key":"Pause"}`: "F9",
		// It was off by default, so nobody has to have chosen that
		`{"key_stacking_enabled":false,"stack_toggle_key":"ShiftRight"}`:  "ShiftRight",
		`{"key_stacking_enabled":true,"stack_toggle_key":"ControlRight"}`: "ControlRight",
		`{"key_stacking_enabled":true,"stack_toggle_key":""}`:             "ShiftRight",
	} {
		prefs, err := readPreferences([]byte(stored))
		if err != nil || prefs.MagicKey != want || checkPreferences(prefs) != nil {
			t.Errorf("%s: %q, want %q (%v, %v)", stored, prefs.MagicKey, want, err, checkPreferences(prefs))
		}
	}
	prefs := *DefaultPreferences()
	for _, wrong := range []string{"", "<b>", "Shift Right"} {
		if prefs.MagicKey = wrong; checkPreferences(prefs) == nil {
			t.Errorf("%q is taken", wrong)
		}
	}
}

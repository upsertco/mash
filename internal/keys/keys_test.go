package keys

import (
	"testing"

	tea "charm.land/bubbletea/v2"
)

func mustParse(t *testing.T, s string) Key {
	t.Helper()
	k, ok := Parse(s)
	if !ok {
		t.Fatalf("Parse(%q) failed", s)
	}
	return k
}

func TestKeyNamesParse(t *testing.T) {
	good := map[string]Key{
		"a":      {Rune: 'a'},
		"B":      {Rune: 'B'},
		"ctrl+b": {Rune: 'b', Ctrl: true},
		"é":      {Rune: 'é'},
	}
	for s, want := range good {
		if got := mustParse(t, s); got != want {
			t.Errorf("Parse(%q) = %+v, want %+v", s, got, want)
		}
	}
	for _, s := range []string{"ctrl+", "", "ab", "ctrl+ab", "shift+a", "\xff"} {
		if _, ok := Parse(s); ok {
			t.Errorf("Parse(%q) should fail", s)
		}
	}
}

func TestKeysThatCanNeverFireAreNotKeys(t *testing.T) {
	for _, s := range []string{"\t", "\n", "\x1b", "\x7f", "ctrl+\t", "ctrl+\x7f", "ctrl+B", "ctrl+i", "ctrl+m", "ctrl+[", "ctrl+h"} {
		if _, ok := Parse(s); ok {
			t.Errorf("Parse(%q) should fail", s)
		}
	}
	mustParse(t, "ctrl+j")
}

func TestFixedKeys(t *testing.T) {
	for _, s := range []string{"j", "/", "?", "1", " ", "ctrl+d"} {
		if !mustParse(t, s).IsFixed() {
			t.Errorf("%q should be fixed", s)
		}
	}
	for _, s := range []string{"a", "t", "B", "ctrl+b", "ctrl+s"} {
		if mustParse(t, s).IsFixed() {
			t.Errorf("%q shouldn't be fixed", s)
		}
	}
}

func TestMatches(t *testing.T) {
	tests := []struct {
		key  string
		msg  tea.KeyPressMsg
		want bool
	}{
		{"ctrl+b", tea.KeyPressMsg{Code: 'b', Mod: tea.ModCtrl}, true},
		{"ctrl+b", tea.KeyPressMsg{Code: 'b', Text: "b"}, false},
		{"ctrl+b", tea.KeyPressMsg{Code: 'b', Mod: tea.ModCtrl | tea.ModAlt}, false},
		// Caps lock doesn't stop a ctrl key.
		{"ctrl+b", tea.KeyPressMsg{Code: 'b', Mod: tea.ModCtrl | tea.ModCapsLock}, true},
		// ctrl+s reaches the app (raw mode turns off XOFF).
		{"ctrl+s", tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl}, true},
		{"ctrl+s", tea.KeyPressMsg{Code: 's', Text: "s"}, false},
		// S (shift+s) and s are different keys.
		{"S", tea.KeyPressMsg{Code: 's', ShiftedCode: 'S', Mod: tea.ModShift, Text: "S"}, true},
		{"S", tea.KeyPressMsg{Code: 's', Text: "s"}, false},
		{"s", tea.KeyPressMsg{Code: 's', ShiftedCode: 'S', Mod: tea.ModShift, Text: "S"}, false},
		{"s", tea.KeyPressMsg{Code: 's', Text: "s"}, true},
		// Legacy terminals send a capital with no modifiers.
		{"S", tea.KeyPressMsg{Code: 'S', Text: "S"}, true},
		// Kitty without associated text still says what shift made.
		{"S", tea.KeyPressMsg{Code: 's', ShiftedCode: 'S', Mod: tea.ModShift}, true},
		{"?", tea.KeyPressMsg{Code: '/', ShiftedCode: '?', Mod: tea.ModShift, Text: "?"}, true},
		{"t", tea.KeyPressMsg{Code: 't', Mod: tea.ModAlt}, false},
		{"t", tea.KeyPressMsg{Code: 't', Mod: tea.ModCtrl}, false},
		{" ", tea.KeyPressMsg{Code: tea.KeySpace, Text: " "}, true},
	}
	for _, tt := range tests {
		if got := mustParse(t, tt.key).Matches(tt.msg); got != tt.want {
			t.Errorf("%q.Matches(%q) = %v, want %v", tt.key, tt.msg.String(), got, tt.want)
		}
	}
}

func TestString(t *testing.T) {
	for _, s := range []string{"ctrl+b", "a", "S"} {
		if got := mustParse(t, s).String(); got != s {
			t.Errorf("got %q, want %q", got, s)
		}
	}
	// The name agrees with how Bubble Tea names the same press.
	if got := mustParse(t, "ctrl+b").String(); got != (tea.KeyPressMsg{Code: 'b', Mod: tea.ModCtrl}).String() {
		t.Errorf("ctrl+b named %q by Bubble Tea", got)
	}
}

func TestAKeysShortNameWritesCtrlAsACaret(t *testing.T) {
	for s, want := range map[string]string{"ctrl+b": "^b", "a": "a", "S": "S"} {
		if got := mustParse(t, s).Short(); got != want {
			t.Errorf("%s: short name %q, want %q", s, got, want)
		}
	}
}

func TestDefaultBindingsParse(t *testing.T) {
	for _, b := range DefaultBindings() {
		if k := mustParse(t, b.Key); k.IsFixed() {
			t.Errorf("default %q is a fixed key", b.Key)
		}
	}
}

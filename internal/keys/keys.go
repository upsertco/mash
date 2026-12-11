// Package keys reads key names for config keybindings: one character, or
// "ctrl+" and one character. Anything fancier is rejected so a binding is
// easy to read.
package keys

import (
	"strings"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
)

// Key is a key a binding can be spelled as.
type Key struct {
	Rune rune
	Ctrl bool
}

// Lock keys change what a key types but aren't part of a binding.
const locks = tea.ModCapsLock | tea.ModNumLock | tea.ModScrollLock

// Matches reports whether a terminal key press is this key.
//
// A plain key matches what the press typed, so "S" is shift+s (and not s),
// and "?" is whatever the keyboard needs to type a question mark. A ctrl
// key matches ctrl and that letter with no other modifier. Bubble Tea's raw
// mode turns off XON/XOFF flow control, so ctrl+s and ctrl+q arrive like
// any other key.
func (k Key) Matches(msg tea.KeyPressMsg) bool {
	mod := msg.Mod &^ locks
	if k.Ctrl {
		return mod == tea.ModCtrl && (msg.Code == k.Rune || msg.BaseCode == k.Rune)
	}
	if mod&^tea.ModShift != 0 {
		return false
	}
	if msg.Text != "" {
		return msg.Text == string(k.Rune)
	}
	if mod == tea.ModShift && msg.ShiftedCode != 0 {
		return msg.ShiftedCode == k.Rune
	}
	return mod == 0 && msg.Code == k.Rune
}

// Parse reads a key name such as "a", "B" or "ctrl+b". It returns false if
// the name is malformed, or if the key could never fire: control
// characters, ctrl+ with a capital (terminals report the lowercase letter),
// and the ctrl keys terminals send as tab, enter, esc and backspace.
func Parse(s string) (Key, bool) {
	rest, ctrl := strings.CutPrefix(s, "ctrl+")
	r, size := utf8.DecodeRuneInString(rest)
	if rest == "" || r == utf8.RuneError || size != len(rest) {
		return Key{}, false
	}
	if r < 0x20 || r == 0x7f {
		return Key{}, false
	}
	if ctrl {
		if r >= 'A' && r <= 'Z' {
			return Key{}, false
		}
		switch r {
		case 'i', 'm', '[', 'h':
			return Key{}, false
		}
	}
	return Key{Rune: r, Ctrl: ctrl}, true
}

// IsFixed reports whether the key is one of mash's own and so can't be
// rebound.
func (k Key) IsFixed() bool {
	if k.Ctrl {
		return k.Rune == 'c' || k.Rune == 'd' || k.Rune == 'u'
	}
	switch k.Rune {
	case ' ', 'j', 'k', 'h', 'l', 'g', 'G', '[', ']', '/', 'F', 's', 'p', 'r', '?', 'q':
		return true
	}
	return k.Rune >= '1' && k.Rune <= '9'
}

// String is the key's name, as config writes it.
func (k Key) String() string {
	if k.Ctrl {
		return "ctrl+" + string(k.Rune)
	}
	return string(k.Rune)
}

// Short is the key's name where room is tight, such as the actions menu's
// column of keys: ctrl+s is "^s", as terminals have long written it.
func (k Key) Short() string {
	if k.Ctrl {
		return "^" + string(k.Rune)
	}
	return string(k.Rune)
}

// Binding is a key bound to the slug of an action, as config writes it.
type Binding struct {
	Key    string `toml:"key"`
	Action string `toml:"action"`
}

// DefaultBindings are used when the config has none. A function so callers
// can't change the shared list.
func DefaultBindings() []Binding {
	return []Binding{
		{Key: "a", Action: "assign"},
		{Key: "S", Action: "status"},
		{Key: "P", Action: "priority"},
		{Key: "D", Action: "sla"},
		{Key: "M", Action: "milestone"},
		{Key: "T", Action: "team"},
		{Key: "c", Action: "comment"},
		{Key: "R", Action: "reply"},
		{Key: "e", Action: "react"},
		{Key: "b", Action: "bookmark"},
	}
}

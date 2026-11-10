// Package emoji holds emoji names. Linear stores a reaction as a
// Slack-style name ("+1", "tada"), not the emoji itself, so we keep a table
// to turn names into something drawable and to let config use either form.
package emoji

import "strings"

type Emoji struct {
	// What Linear calls it ("+1").
	Name string
	// What it looks like ("👍").
	Glyph string
}

// table is common emoji. The first entry for a glyph is the name we send to
// Linear; later ones with the same glyph are aliases people might type.
var table = []Emoji{
	{"+1", "👍"},
	{"thumbsup", "👍"},
	{"-1", "👎"},
	{"thumbsdown", "👎"},
	{"heart", "❤️"},
	{"tada", "🎉"},
	{"eyes", "👀"},
	{"rocket", "🚀"},
	{"white_check_mark", "✅"},
	{"heavy_check_mark", "✔️"},
	{"x", "❌"},
	{"joy", "😂"},
	{"smile", "😄"},
	{"laughing", "😆"},
	{"slightly_smiling_face", "🙂"},
	{"upside_down_face", "🙃"},
	{"wink", "😉"},
	{"sweat_smile", "😅"},
	{"heart_eyes", "😍"},
	{"partying_face", "🥳"},
	{"thinking_face", "🤔"},
	{"thinking", "🤔"},
	{"grimacing", "😬"},
	{"confused", "😕"},
	{"cry", "😢"},
	{"sob", "😭"},
	{"scream", "😱"},
	{"rage", "😡"},
	{"melting_face", "🫠"},
	{"saluting_face", "🫡"},
	{"skull", "💀"},
	{"pray", "🙏"},
	{"clap", "👏"},
	{"raised_hands", "🙌"},
	{"facepunch", "👊"},
	{"punch", "👊"},
	{"ok_hand", "👌"},
	{"wave", "👋"},
	{"muscle", "💪"},
	{"handshake", "🤝"},
	{"point_up", "☝️"},
	{"raised_hand", "✋"},
	{"100", "💯"},
	{"fire", "🔥"},
	{"zap", "⚡"},
	{"star", "⭐"},
	{"sparkles", "✨"},
	{"bulb", "💡"},
	{"bug", "🐛"},
	{"warning", "⚠️"},
	{"rotating_light", "🚨"},
	{"memo", "📝"},
	{"pushpin", "📌"},
	{"hourglass", "⌛"},
	{"coffee", "☕"},
	{"beers", "🍻"},
	{"ship", "🚢"},
	{"heavy_plus_sign", "➕"},
	{"question", "❓"},
	{"exclamation", "❗"},
	{"green_heart", "💚"},
	{"blue_heart", "💙"},
	{"purple_heart", "💜"},
	{"broken_heart", "💔"},
	{"see_no_evil", "🙈"},
	{"shrug", "🤷"},
	{"facepalm", "🤦"},
	{"mag", "🔍"},
	{"lock", "🔒"},
	{"link", "🔗"},
	{"calendar", "📅"},
	{"chart_with_upwards_trend", "📈"},
	{"construction", "🚧"},
	{"no_entry", "⛔"},
	{"white_circle", "⚪"},
	{"red_circle", "🔴"},
	{"large_green_circle", "🟢"},
}

// Glyph is what a reaction named name looks like, if we know it.
func Glyph(name string) (string, bool) {
	for _, e := range table {
		if e.Name == name {
			return e.Glyph, true
		}
	}
	return "", false
}

// FromConfig reads an emoji from config: a name ("tada", ":tada:") or the
// emoji itself ("🎉"). It returns the canonical entry, whose Name is what
// Linear uses, or false if we don't know it.
func FromConfig(s string) (Emoji, bool) {
	bare := strings.Trim(s, ":")
	for _, e := range table {
		if e.Name == bare || sameGlyph(e.Glyph, s) {
			return canonical(e.Glyph), true
		}
	}
	return Emoji{}, false
}

// canonical is the first entry for a glyph.
func canonical(g string) Emoji {
	for _, e := range table {
		if e.Glyph == g {
			return e
		}
	}
	panic("emoji: glyph not in table: " + g)
}

// sameGlyph treats "❤️" and "❤" as the same emoji: the trailing U+FE0F only
// asks for the colored form, and people type it either way.
func sameGlyph(a, b string) bool {
	return strings.TrimSuffix(a, "️") == strings.TrimSuffix(b, "️")
}

// Defaults is the emoji offered when nothing is configured. A function so
// callers can't change the shared list.
func Defaults() []string {
	return []string{"+1", "heart", "tada", "eyes", "rocket", "white_check_mark"}
}

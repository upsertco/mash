package mention

import (
	"strings"
	"testing"
)

func TestAt(t *testing.T) {
	for _, tc := range []struct {
		line string // | marks the cursor
		want Token
	}{
		{"hi @dr|", Token{Person, 3, "dr"}},
		{"@|", Token{Person, 0, ""}},
		{"(@ada.l|", Token{Person, 1, "ada.l"}},
		{"see #web|hook", Token{Issue, 4, "web"}},
		{"#117|", Token{Issue, 0, "117"}},
		{"see PMS-11|", Token{Issue, 4, "PMS-11"}},
		{"PMS-|", Token{Issue, 0, "PMS-"}},
		{"see #webhook cert|", Token{Issue, 4, "webhook cert"}},
		{"#webhook |", Token{Issue, 0, "webhook "}},
		{"#a b c d e|", Token{}},
		{"# x|", Token{}},
		{"#a, b|", Token{}},
		// Not a trigger: mid-word, lower-case words with a dash, finished words.
		{"me@dr|", Token{}},
		{"re-run|", Token{}},
		{"pms-11|", Token{}},
		{"hi @dr |", Token{}},
		{"plain|", Token{}},
		{"|", Token{}},
	} {
		i := strings.IndexByte(tc.line, '|')
		line := []rune(tc.line[:i] + tc.line[i+1:])
		col := len([]rune(tc.line[:i]))
		if got := At(line, col); got != tc.want {
			t.Errorf("At(%q) = %+v, want %+v", tc.line, got, tc.want)
		}
	}
}

func TestOrg(t *testing.T) {
	if got := Org("https://linear.app/acme/issue/PMS-1/x"); got != "acme" {
		t.Errorf("got %q", got)
	}
	if got := Org("https://example.com/acme/issue"); got != "" {
		t.Errorf("got %q", got)
	}
}

func TestLinksBothWays(t *testing.T) {
	known := func(h string) (string, bool) {
		switch strings.ToLower(h) {
		case "drew":
			return "drew", true
		case "ada.l":
			return "ada.l", true
		}
		return "", false
	}
	in := "@Drew and @ada.l. Mail me@x.com, ask @nobody\n`@drew` stays\n```\n@drew\n```\n(@drew)"
	want := "https://linear.app/acme/profiles/drew and https://linear.app/acme/profiles/ada.l. " +
		"Mail me@x.com, ask @nobody\n`@drew` stays\n```\n@drew\n```\n(https://linear.app/acme/profiles/drew)"
	got := ToLinear(in, "acme", known)
	if got != want {
		t.Fatalf("ToLinear:\n got %q\nwant %q", got, want)
	}
	if back := FromLinear(got); !strings.HasPrefix(back, "@drew and @ada.l. Mail") {
		t.Fatalf("FromLinear: %q", back)
	}
	if got := ToLinear("@drew", "", known); got != "@drew" {
		t.Fatalf("no org: %q", got)
	}
}

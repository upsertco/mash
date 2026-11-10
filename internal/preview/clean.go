package preview

import (
	"strings"

	xansi "github.com/charmbracelet/x/ansi"
)

// tabStop is how far apart tab stops are.
const tabStop = 8

// CleanLine makes text from Linear or a command safe to measure and draw
// as one line: a tab becomes spaces up to the next tab stop (counted from
// the start of s), and other control characters, line breaks included,
// are dropped. Width counting sees a tab as no cells while the terminal
// moves the cursor, so a tab left in cuts the end of the text off. Other
// control characters take no cells either, so they're dropped.
// Escape sequences (styles, links) are kept.
func CleanLine(s string) string {
	if !needsClean(s) {
		return s
	}
	var b strings.Builder
	col := 0
	var state byte
	for len(s) > 0 {
		seq, width, n, next := xansi.DecodeSequence(s, state, nil)
		state = next
		s = s[n:]
		switch {
		case seq == "\t":
			pad := tabStop - col%tabStop
			b.WriteString(strings.Repeat(" ", pad))
			col += pad
		case len(seq) == 1 && isControl(seq[0]):
		default:
			b.WriteString(seq)
			col += width
		}
	}
	return b.String()
}

// CleanLines is CleanLine for each line of text, keeping the line breaks.
func CleanLines(text string) string {
	if !needsClean(strings.ReplaceAll(text, "\n", "")) {
		return text
	}
	lines := strings.Split(text, "\n")
	for i, l := range lines {
		lines[i] = CleanLine(l)
	}
	return strings.Join(lines, "\n")
}

func isControl(c byte) bool { return c < 0x20 || c == 0x7f }

// needsClean reports whether s has a control character other than the
// ESC that starts an escape sequence.
func needsClean(s string) bool {
	for i := 0; i < len(s); i++ {
		if c := s[i]; isControl(c) && c != 0x1b {
			return true
		}
	}
	return false
}

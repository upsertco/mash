package app

import (
	"strings"

	"charm.land/lipgloss/v2"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"

	"github.com/delianides/linear-tui/internal/preview"
)

// screen is one frame being drawn: a cell canvas the regions and boxes
// print into, later ones over earlier ones. Text is clipped to where it's
// printed.
type screen struct {
	c    *lipgloss.Canvas
	w, h int
}

// cleanLine makes text from Linear, a command or config safe to measure
// and draw on one line: tabs become spaces, other control characters go.
func cleanLine(s string) string { return preview.CleanLine(s) }

// wrapText word-wraps text to w cells, tabs expanded first, as lines.
func wrapText(text string, w int) []string {
	return strings.Split(ansi.Wrap(preview.CleanLines(text), max(1, w), ""), "\n")
}

func newScreen(w, h int) *screen {
	return &screen{c: lipgloss.NewCanvas(w, h), w: w, h: h}
}

func (s *screen) render() string { return s.c.Render() }

// print draws one line of text at x, y, cut to maxW cells. It returns the
// column after the text and whether all of it fit. Tabs are expanded and
// other control characters dropped first (see cleanLine).
func (s *screen) print(x, y, maxW int, text string, st lipgloss.Style) (end int, fit bool) {
	text = cleanLine(text)
	if maxW <= 0 || y < 0 || y >= s.h {
		return x, text == ""
	}
	w := ansi.StringWidth(text)
	fit = w <= maxW
	if !fit {
		text = ansi.Truncate(text, maxW, "")
		w = ansi.StringWidth(text)
	}
	if w == 0 {
		return x, fit
	}
	uv.NewStyledString(st.Render(text)).Draw(s.c, uv.Rect(x, y, w, 1))
	return x + w, fit
}

// fill paints an area with spaces in st (its background, usually).
func (s *screen) fill(x, y, w, h int, st lipgloss.Style) {
	if w <= 0 {
		return
	}
	line := st.Render(strings.Repeat(" ", w))
	for row := y; row < y+h; row++ {
		if row >= 0 && row < s.h {
			uv.NewStyledString(line).Draw(s.c, uv.Rect(x, row, w, 1))
		}
	}
}

// block draws a multi-line string into an area, clipping it there.
func (s *screen) block(x, y, w, h int, content string) {
	if w <= 0 || h <= 0 {
		return
	}
	uv.NewStyledString(content).Draw(s.c, uv.Rect(x, y, w, h))
}

// box clears an area and draws a rounded border around it in st. The
// inside is x+1, y+1, w-2, h-2.
func (s *screen) box(x, y, w, h int, st lipgloss.Style) {
	if w < 2 || h < 2 {
		return
	}
	s.fill(x, y, w, h, lipgloss.NewStyle())
	mid := strings.Repeat("─", w-2)
	s.print(x, y, w, "╭"+mid+"╮", st)
	s.print(x, y+h-1, w, "╰"+mid+"╯", st)
	for row := y + 1; row < y+h-1; row++ {
		s.print(x, row, 1, "│", st)
		s.print(x+w-1, row, 1, "│", st)
	}
}

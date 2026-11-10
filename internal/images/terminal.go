package images

import (
	"strings"

	tea "charm.land/bubbletea/v2"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

// Supported reports whether the terminal draws kitty Unicode placeholders,
// judged from the environment (pass os.Getenv).
//
// The environment is used rather than a graphics query (a=q): Bubble Tea
// does pass the answer through as a uv.KittyGraphicsEvent, but terminals
// that answer the query don't all draw placeholders (WezTerm and Konsole
// draw kitty images but not placeholders), and a terminal that doesn't
// answer at all can only be told from a slow one with a timeout. So this
// names the terminals known to draw placeholders: kitty (0.28+), Ghostty
// (and cmux, which is built on it), and Rex (since v0.1.0-preview.19).
//
// Inside tmux or screen the answer is no, even when the outer terminal is
// kitty (its variables leak in): the transmit would need wrapping in tmux's
// passthrough, which isn't done.
func Supported(getenv func(string) string) bool {
	term := getenv("TERM")
	if getenv("TMUX") != "" || getenv("STY") != "" ||
		strings.HasPrefix(term, "tmux") || strings.HasPrefix(term, "screen") {
		return false
	}
	switch {
	case term == "xterm-kitty", getenv("KITTY_WINDOW_ID") != "":
		return true
	case term == "xterm-ghostty", getenv("TERM_PROGRAM") == "ghostty",
		getenv("GHOSTTY_RESOURCES_DIR") != "":
		return true
	case getenv("TERM_PROGRAM") == "rex":
		return true
	}
	return false
}

// RequestCellSize asks the terminal for its cell size in pixels (CSI 16 t).
// Send it with tea.Raw; the answer arrives as a message CellSizeFromMsg
// understands. Terminals that don't know the request ignore it.
var RequestCellSize = ansi.WindowOp(16)

// CellSizeFromMsg picks the cell size out of the terminal's answer to
// RequestCellSize. Bubble Tea doesn't have a message of its own for it, so
// it hands Update the raw Ultraviolet event.
func CellSizeFromMsg(msg tea.Msg) (CellSize, bool) {
	if e, ok := msg.(uv.CellSizeEvent); ok && e.Width > 0 && e.Height > 0 {
		return CellSize{Width: e.Width, Height: e.Height}, true
	}
	return CellSize{}, false
}

package app

import (
	"fmt"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/upsertco/mash/internal/picker"
	"github.com/upsertco/mash/internal/preview"
)

// The boxes over the list. Each clears its own area first, so it covers
// whatever is under it, pictures included (their cells are text).

// drawOverlay draws the box for the current mode, over everything else.
func (m *Model) drawOverlay(s *screen) {
	switch m.mode {
	case modeHelp:
		m.drawHelp(s)
	case modePick:
		m.drawPicker(s)
	case modeCompose:
		m.drawCompose(s)
	case modeMenu:
		m.drawMenu(s)
	case modeSummary:
		m.drawSummary(s)
	case modeFind:
		m.drawFind(s)
	}
}

// centered is a box w×h in the middle of the screen.
func (m *Model) centered(w, h int) rect {
	return rect{x: max(0, (m.width-w)/2), y: max(0, (m.height-h)/2), w: w, h: h}
}

// inside is the area within a box's border.
func inside(r rect) rect { return rect{x: r.x + 1, y: r.y + 1, w: r.w - 2, h: r.h - 2} }

// drawSummary shows what an action is about to change on one ticket, in
// a box, while the footer asks whether to apply it.
func (m *Model) drawSummary(s *screen) {
	r := m.run
	if r == nil || r.plan == nil {
		return
	}
	text := fmt.Sprintf("%s: %s", r.ticket.Identifier, strings.Join(r.plan.Summary, " · "))
	m.drawParagraph(s, " Apply? ", text)
}

// drawParagraph draws wrapped text in a titled box in the middle of the
// screen, as tall as the text, up to what fits.
func (m *Model) drawParagraph(s *screen, title, text string) {
	width := min(max(0, m.width-4), 84)
	textW := max(1, width-4)
	lines := wrapText(text, textW)
	rows := max(1, len(lines))
	textH := min(rows, max(0, m.height-6))
	outer := m.centered(width, textH+2)
	s.box(outer.x, outer.y, outer.w, outer.h, accentText)
	s.print(outer.x+2, outer.y, outer.w-2, title, titleStyle)
	for i := 0; i < textH; i++ {
		s.print(outer.x+2, outer.y+1+i, textW, lines[i], none)
	}
	// Too long to show it all: say how much is cut, on the bottom border.
	if rows > textH {
		s.print(outer.x+2, outer.y+outer.h-1, outer.w-2, fmt.Sprintf(" %d more lines ", rows-textH), dim)
	}
}

// menuGeometry is the action menu's box, sized for the full list so it
// doesn't jump around as you type. keyCol is the room the column of keys
// takes, its gap included: 0 when no action has a key.
func (m *Model) menuGeometry(all []MenuEntry) (outer rect, keyCol, nameW int) {
	descW := 0
	for _, e := range all {
		keyCol = max(keyCol, ansi.StringWidth(e.Key))
		nameW = max(nameW, ansi.StringWidth(cleanLine(e.Slug)))
		descW = max(descW, ansi.StringWidth(cleanLine(e.Description)))
	}
	if keyCol > 0 {
		keyCol += 2
	}
	want := 3 + keyCol + nameW + 2 + max(descW, 1) + 2
	// The keys widen the box rather than take room from the descriptions.
	width := min(max(0, m.width-4), max(36, min(want, 72+keyCol)))
	full := len(all) + 1 // and the divider
	rows := min(max(0, m.height-5), full)
	return m.centered(width, rows+3), keyCol, nameW // borders and the search line
}

// drawMenu draws the actions menu: a search box, then the actions, each
// with the key that runs it from the list to its left. With nothing typed:
// built-ins, a divider, then config's in order; with a search: the fuzzy
// matches, best first. The cursor row is highlighted.
func (m *Model) drawMenu(s *screen) {
	ticket := ""
	if issue, ok := m.selected(); ok {
		ticket = issue.Identifier
	}
	all := menuEntries(m.cfg)
	shown := m.menuView()
	searching := strings.Trim(m.input.Value(), " ") != ""

	builtins := 0
	for _, e := range shown {
		if e.Builtin {
			builtins++
		}
	}
	divider := !searching && builtins > 0 && builtins < len(shown)

	outer, keyCol, nameW := m.menuGeometry(all)
	slugCol := 3 + keyCol
	s.box(outer.x, outer.y, outer.w, outer.h, accentText)
	title := " Actions "
	if ticket != "" {
		title = fmt.Sprintf(" Actions · %s ", ticket)
	}
	s.print(outer.x+2, outer.y, outer.w-2, title, titleStyle)

	box := inside(outer)
	s.print(box.x+1, box.y, box.w-1, "›", titleStyle)
	s.print(box.x+3, box.y, box.w-4, m.input.View(), none)

	list := rect{x: box.x, y: box.y + 1, w: box.w, h: max(0, box.h-1)}
	if len(shown) == 0 {
		s.print(list.x, list.y, list.w, "  No match.", dim)
		return
	}
	extra := 0
	if divider {
		extra = 1
	}
	total := len(shown) + extra
	// Scroll just enough to keep the cursor in view.
	cursorRow := m.menuChoice
	if divider && m.menuChoice >= builtins {
		cursorRow++
	}
	first := max(0, cursorRow+1-list.h)
	for r := first; r < total && r-first < list.h; r++ {
		y := list.y + r - first
		if divider && r == builtins {
			s.print(list.x+3, y, list.w-3, "───────", dim)
			continue
		}
		i := r
		if divider && r > builtins {
			i = r - 1
		}
		e := shown[i]
		on := i == m.menuChoice
		name := none
		if on {
			name = selText
			s.print(list.x, y, 1, "▌", none.Foreground(accent))
		}
		// Gray on every row: the cursor row's slug is the one bold line.
		s.print(list.x+3, y, list.w-3, e.Key, dim)
		if e.Builtin && e.Description == "" {
			s.print(list.x+slugCol, y, list.w-slugCol, e.Slug+"…", name)
			continue
		}
		s.print(list.x+slugCol, y, list.w-slugCol, e.Slug, name)
		descCol := slugCol + nameW + 2
		s.print(list.x+descCol, y, list.w-descCol, e.Description, dim)
	}
}

// pickerRows is how many options show at once; the rest scroll.
const pickerRows = 6

// pickerGeometry is the picker's box.
func (m *Model) pickerGeometry(v pickView) rect {
	rows := 1
	if v.state == pickReady {
		rows = max(1, min(v.total, pickerRows))
	}
	width := min(max(0, m.width-4), 56)
	height := min(max(0, m.height-2), rows+3)
	return m.centered(width, height)
}

// drawPicker draws the assign or status picker: a box in the middle, what
// you've typed on top and the options under it. The cursor row is
// highlighted; what the issue has now is marked "now".
func (m *Model) drawPicker(s *screen) {
	p := m.pick
	if p == nil {
		return
	}
	v := m.pickView()
	outer := m.pickerGeometry(v)
	s.box(outer.x, outer.y, outer.w, outer.h, accentText)
	var title string
	switch {
	case p.title != "":
		title = fmt.Sprintf(" %s: %s ", p.identifier, p.title)
	case p.kind == picker.Assignee:
		title = fmt.Sprintf(" Assign %s ", p.identifier)
	default:
		title = fmt.Sprintf(" Status of %s ", p.identifier)
	}
	s.print(outer.x+2, outer.y, outer.w-2, title, titleStyle)

	box := inside(outer)
	s.print(box.x+1, box.y, box.w-1, "›", titleStyle)
	s.print(box.x+3, box.y, box.w-4, m.input.View(), none)

	list := rect{x: box.x, y: box.y + 1, w: box.w, h: max(0, box.h-1)}
	switch v.state {
	case pickLoading:
		s.print(list.x, list.y, list.w, "  Loading…", dim)
		return
	case pickFailed:
		s.print(list.x, list.y, list.w, "  Couldn't load: "+v.err, errStyle)
		return
	}
	if len(v.options) == 0 {
		s.print(list.x, list.y, list.w, "  No match.", dim)
		return
	}
	// Scroll just enough to keep the cursor in view.
	first := max(0, p.choice+1-list.h)
	for i := first; i < len(v.options) && i-first < list.h; i++ {
		o := v.options[i]
		y := list.y + i - first
		on := i == p.choice
		if on {
			s.print(list.x, y, 1, "▌", none.Foreground(accent))
		}
		// A status keeps its color; anything else is bold white when picked.
		label := none
		if on {
			label = selText
		}
		if p.kind == picker.Status {
			label = preview.StateStyle(o.StateType, o.Color).Bold(on)
		}
		end, _ := s.print(list.x+3, y, list.w-3, o.Label, label)
		if o.Detail != "" {
			end, _ = s.print(end, y, list.x+list.w-end, "  "+o.Detail, dim)
		}
		if o.Current && end-list.x+6 < list.w {
			s.print(list.x+list.w-4, y, 3, "now", none.Foreground(accent))
		}
	}
}

// helpKeys is the help screen's key list.
var helpKeys = [][2]string{
	{"j/k ↑/↓", "move"},
	{"pgdn/pgup", "page the list down / up"},
	{"ctrl-d/u", "scroll the preview (or wheel over it)"},
	{"g / G", "top / bottom"},
	{"[ ] h l tab", "previous / next tab"},
	{"1-9", "jump to tab"},
	{"/", "filter this tab (enter keeps, esc clears)"},
	{"F", "search the whole workspace by words or ID"},
	{"esc", "clear filter"},
	{"s", "next sort: Linear, SLA, milestone, priority, updated"},
	{"p", "toggle preview"},
	{"enter", "full-screen preview (j/k scroll, esc back)"},
	{"space", "actions menu (type to search, enter runs)"},
	{"esc / q", "cancel an action's summary (enter applies)"},
	{"r", "refresh this tab"},
	{"?", "this help"},
	{"q / ctrl-c", "quit"},
}

func (m *Model) drawHelp(s *screen) {
	ic := preview.Icons
	iconKey := []string{
		ic.Assignee + " assignee   " + ic.Team + " team   " + ic.Project + " project   " + ic.Milestone + " milestone",
		ic.Cycle + " cycle   " + ic.SLA + " SLA   " + ic.Branch + " branch   " + ic.High + " priority",
	}
	height := min(m.height, len(helpKeys)+len(iconKey)+len(m.cfg.Bindings)+8)
	width := min(m.width, 64)
	outer := m.centered(width, height)
	s.box(outer.x, outer.y, outer.w, outer.h, accentText)
	box := inside(outer)
	row := box.y
	// Rows past the box's bottom are cut off.
	line := func(x int, text string, st lipgloss.Style) {
		if row < box.y+box.h {
			s.print(box.x+x, row, box.w-x, text, st)
		}
	}
	helpRow := func(key, desc string) {
		line(2, key, accentText)
		line(16, desc, none)
		row++
	}
	line(0, " Keys", none.Bold(true))
	row++
	for _, k := range helpKeys {
		helpRow(k[0], k[1])
	}
	row++
	line(0, " Preview icons", none.Bold(true))
	row++
	for _, l := range iconKey {
		line(2, l, dim)
		row++
	}
	row++
	line(0, " Keybindings", none.Bold(true))
	row++
	for _, b := range m.cfg.Bindings {
		helpRow(b.Key.String(), "→ "+b.Action)
	}
}

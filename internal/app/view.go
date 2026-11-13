package app

import (
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/delianides/linear-tui/internal/columns"
	"github.com/delianides/linear-tui/internal/issuesort"
	"github.com/delianides/linear-tui/internal/model"
	"github.com/delianides/linear-tui/internal/picker"
	"github.com/delianides/linear-tui/internal/preview"
)

// 256-color palette indices; they read well on dark terminals.
var (
	accent   = preview.Accent // purple
	dim      = preview.Dim
	errStyle = preview.ErrText
	selBg    = lipgloss.ANSIColor(236)
	// The picked row in the action menu and the pickers.
	selText    = lipgloss.NewStyle().Foreground(lipgloss.ANSIColor(15)).Bold(true)
	idStyle    = lipgloss.NewStyle().Foreground(lipgloss.ANSIColor(75)) // blue
	okStyle    = lipgloss.NewStyle().Foreground(lipgloss.ANSIColor(114))
	plainStyle = lipgloss.NewStyle().Foreground(lipgloss.ANSIColor(250))
	titleStyle = lipgloss.NewStyle().Foreground(accent).Bold(true)
	accentText = lipgloss.NewStyle().Foreground(accent)
	// The active tab, the emoji under the cursor.
	invertStyle = lipgloss.NewStyle().Foreground(lipgloss.ANSIColor(0)).Background(accent).Bold(true)
	keyStyle    = selText // footer keys
	none        = lipgloss.NewStyle()
)

// View draws the frame. Everything it reads was laid out by Update.
func (m *Model) View() tea.View {
	m.composeCursor = nil
	v := tea.NewView(m.render())
	if m.mode == modeCompose {
		v.Cursor = m.composeCursor
	}
	v.AltScreen = true
	// For the scroll wheel. (Hold Shift to select text.)
	v.MouseMode = tea.MouseModeCellMotion
	return v
}

func (m *Model) render() string {
	if !m.drawable() {
		return ""
	}
	s := newScreen(m.width, m.height)
	now := m.now()
	m.drawTabBar(s)

	// A blank row between the tabs and what's under them.
	body := rect{x: 0, y: 2, w: m.width, h: m.height - 3}
	footerY := m.height - 1
	t := m.activeTab()
	if m.fullscreen {
		if t != nil {
			if pane, ok := m.previewPane(); ok {
				m.drawPreview(s, pane)
			} else {
				// Nothing to read yet: loading, failed, or an empty tab.
				drawList(s, t, body, now)
			}
		}
	} else {
		pw := m.previewWidth()
		list := rect{x: body.x, y: body.y, w: body.w - pw, h: body.h}
		if t != nil {
			drawList(s, t, list, now)
			if pw > 0 {
				for row := body.y; row < body.y+body.h; row++ {
					s.print(m.width-pw, row, 1, "│", dim)
				}
				if pane, ok := m.previewPane(); ok {
					m.drawPreview(s, pane)
				}
			}
		} else {
			s.print(list.x, list.y+1, list.w, "  Loading tabs…", dim)
		}
	}
	m.drawFooter(s, footerY)
	m.drawOverlay(s)
	return s.render()
}

// ------------------------------------------------------------ tab bar

func countText(t *Tab) string {
	switch t.state {
	case tabFailed:
		return "!"
	case tabLoaded:
		plus := ""
		if t.capped() {
			plus = "+"
		}
		if t.filter != "" {
			return fmt.Sprintf("%d/%d%s", t.matchCount, len(t.issues()), plus)
		}
		return fmt.Sprintf("%d%s", len(t.issues()), plus)
	}
	if t.data == nil {
		return "…"
	}
	return fmt.Sprintf("%d…", len(t.issues()))
}

func (m *Model) drawTabBar(s *screen) {
	// Make every label first, so the bar can scroll to keep the active tab
	// on screen when there are more tabs than fit.
	labels := make([]string, len(m.tabs))
	for i, t := range m.tabs {
		// Starred: it came from your Linear favorites (or config).
		star := ""
		if k := t.spec.Source.Kind; k == model.SourceView || k == model.SourceProject {
			star = "★ "
		}
		labels[i] = cleanLine(fmt.Sprintf(" %d %s%s (%s) ", i+1, star, t.label(), countText(t)))
	}
	first := 0
	for ; first < m.active; first++ {
		w := 0
		for _, l := range labels[first : m.active+1] {
			w += ansi.StringWidth(l) + 1
		}
		if w <= m.width {
			break
		}
	}
	col := 0
	for i := first; i < len(labels); i++ {
		st := dim
		if i == m.active {
			st = invertStyle
		}
		end, fit := s.print(col, 0, m.width-col, labels[i], st)
		if !fit {
			break
		}
		col = end + 1
	}
}

// ------------------------------------------------------------ list

func drawList(s *screen, t *Tab, r rect, now time.Time) {
	issues := t.issues()
	if t.state == tabFailed {
		y := drawMessage(s, r, r.y+1, "  Couldn't load: "+t.errorMessage(), errStyle)
		s.print(r.x, y, r.w, "  Press r to retry.", dim)
		return
	}
	if t.data == nil {
		s.print(r.x, r.y+1, r.w, "  Loading…", dim)
		return
	}
	if t.matchCount == 0 {
		msg := "  No issues."
		if t.spec.Source.Kind == model.SourceBookmarks {
			msg = "  No bookmarks yet. Press b on an issue in any tab to add it here."
		}
		if len(issues) > 0 {
			// The filter shown raw, as typed.
			msg = "  No issues match \"" + t.filter + "\"."
		}
		drawMessage(s, r, r.y+1, msg, dim)
		return
	}

	// Each column is as wide as its widest cell (up to a cap), measured
	// over all the tab's issues so widths don't jump while scrolling. The
	// title takes whatever is left.
	cols := t.spec.Columns
	natural := columns.NaturalWidths(cols, issues, func(c model.Column, issue *model.Issue) string {
		text, _ := cell(c, *issue, false, now)
		return text
	})
	placed := columns.Layout(cols, natural, r.w)
	for _, p := range placed {
		s.print(r.x+p.Col, r.y, p.Width, columns.Header(p.Column), dim)
	}
	// Which sort is active: right-aligned over the title, when there's room.
	sortLabel := fmt.Sprintf("sort: %s (s)", t.sortBy.Label())
	for _, p := range placed {
		if p.Column != model.ColTitle {
			continue
		}
		at := max(0, p.Col+p.Width-ansi.StringWidth(sortLabel))
		if at > p.Col+len(columns.Header(model.ColTitle))+1 {
			s.print(r.x+at, r.y, r.w-at, sortLabel, dim)
		}
	}
	// Views can mix projects, so their milestone headers name the project too.
	showProject := t.spec.Source.Kind != model.SourceProject

	rows := r.h - 1
	if rows <= 0 {
		return
	}
	end := min(len(t.rows), t.scroll+rows)
	for pos := t.scroll; pos < end; pos++ {
		y := r.y + pos - t.scroll + 1
		row := t.rows[pos]
		if row.Header != nil {
			drawGroupHeader(s, r.x, y, r.w, *row.Header, showProject)
			continue
		}
		issue := issues[row.Issue]
		sel := pos == t.cursor
		bg := none
		marker := "  "
		if sel {
			bg = none.Background(selBg)
			s.fill(r.x, y, r.w, 1, bg)
			marker = "▌ "
		}
		s.print(r.x, y, r.w, marker, bg.Foreground(accent))
		for _, p := range placed {
			text, st := cell(p.Column, issue, sel, now)
			if sel {
				st = st.Background(selBg)
			}
			s.print(r.x+p.Col, y, p.Width, text, st)
		}
	}
}

// drawMessage draws text from row y down, wrapped over the rows left in
// r, and returns the row under it.
func drawMessage(s *screen, r rect, y int, text string, st lipgloss.Style) int {
	for _, line := range wrapText(text, r.w) {
		if y >= r.y+r.h {
			break
		}
		s.print(r.x, y, r.w, line, st)
		y++
	}
	return y
}

func priorityText(p uint8) (string, lipgloss.Style) {
	st := preview.PriorityStyle(p)
	switch p {
	case 1:
		return "!!!", st
	case 2:
		return "!! ", st
	case 3:
		return "!  ", st
	case 4:
		return "·  ", st
	}
	return "   ", st
}

// cell is what one column shows for an issue, and how it looks, cleaned
// so it measures what it draws.
func cell(c model.Column, issue model.Issue, selected bool, now time.Time) (string, lipgloss.Style) {
	text, st := rawCell(c, issue, selected, now)
	return cleanLine(text), st
}

func rawCell(c model.Column, issue model.Issue, selected bool, now time.Time) (string, lipgloss.Style) {
	switch c {
	case model.ColID:
		return issue.Identifier, idStyle
	case model.ColTitle:
		return issue.Title, none.Bold(selected)
	case model.ColStatus:
		return issue.Status, preview.StateStyle(issue.StateType, issue.StateColor)
	case model.ColPriority:
		return priorityText(issue.Priority)
	case model.ColSLA:
		sla, ok := columns.SLAText(issue.SLABreachesAt, now)
		if !ok {
			return "", plainStyle
		}
		switch sla.State {
		case columns.SLABreached:
			return sla.Text, preview.SLAStyle(issuesort.SLARed).Bold(true)
		case columns.SLASoon:
			return sla.Text, preview.SLAStyle(issuesort.SLARed)
		case columns.SLAWarn:
			return sla.Text, preview.SLAStyle(issuesort.SLAYellow)
		}
		return sla.Text, preview.SLAStyle(issuesort.SLAGreen)
	case model.ColAge:
		return columns.Ago(issue.CreatedAt, now), plainStyle
	case model.ColUpdated:
		return columns.Ago(issue.UpdatedAt, now), dim
	case model.ColProject:
		return issue.Project, dim
	case model.ColMilestone:
		if issue.Milestone == nil {
			return "", dim
		}
		return issue.Milestone.Name, dim
	case model.ColTeam:
		return issue.Team, dim
	case model.ColCycle:
		return issue.Cycle, dim
	case model.ColAssignee:
		return issue.Assignee, plainStyle
	}
	return "", none
}

func drawGroupHeader(s *screen, x, y, w int, h issuesort.Header, showProject bool) {
	name := h.Milestone
	if name == "" {
		name = "No milestone"
	}
	text := fmt.Sprintf("── %s (%d) ", name, h.Count)
	if showProject && h.Project != "" && h.Milestone != "" {
		text = fmt.Sprintf("── %s · %s (%d) ", h.Project, name, h.Count)
	}
	end, _ := s.print(x+2, y, w-2, text, titleStyle)
	// Rule out to the edge.
	if rest := x + w - end; rest > 0 {
		s.print(end, y, rest, strings.Repeat("─", rest), dim)
	}
}

// ------------------------------------------------------------ preview

func (m *Model) drawPreview(s *screen, pane rect) {
	c := m.previewContent(pane)
	if m.preview.built && c.w > 0 && c.h > 0 {
		s.block(c.x, c.y, c.w, c.h, m.preview.doc.View(m.preview.scroll, c.h))
	}
	// Even with no room for the text: it's how you pick.
	if m.mode == modeReact {
		m.drawReactPanel(s, rect{x: pane.x + 1, y: c.y + c.h, w: c.w, h: reactPanelHeight})
	}
}

// drawReactPanel draws the configured emoji, numbered. The one under the
// cursor is inverted; ones you've already put on this comment are
// highlighted.
func (m *Model) drawReactPanel(s *screen, r rect) {
	s.box(r.x, r.y, r.w, r.h, accentText)
	s.print(r.x+2, r.y, r.w-2, " React ", titleStyle)

	var a *model.Activity
	var c *model.Comment
	if issue, ok := m.selected(); ok {
		if a = m.readyActivity(issue.UUID); a != nil {
			c = a.Comment(m.reactTarget)
		}
	}
	inner := rect{x: r.x + 1, y: r.y + 1, w: r.w - 2}
	col := 1
	for i, e := range m.cfg.Reactions {
		mine := c != nil && c.ReactionBy(a.ViewerID, e.Name) != nil
		st := none
		switch {
		case i == m.reactChoice:
			st = invertStyle
		case mine:
			st = accentText.Background(lipgloss.ANSIColor(237))
		}
		end, fit := s.print(inner.x+col, inner.y, inner.w-col, fmt.Sprintf(" %d %s ", i+1, e.Glyph), st)
		if !fit {
			break
		}
		col = end - inner.x + 1
	}
	const legend = "highlighted = yours"
	if col+len(legend)+2 < inner.w {
		s.print(inner.x+inner.w-len(legend)-1, inner.y, len(legend), legend, dim)
	}
}

// ------------------------------------------------------------ footer

// hints draws "key label" pairs along the footer.
type hints struct {
	s   *screen
	y   int
	col int
}

func (h *hints) put(key, label string) {
	end, _ := h.s.print(h.col, h.y, h.s.w-h.col, key, keyStyle)
	h.col, _ = h.s.print(end, h.y, h.s.w-end, " "+label+"   ", dim)
}

func (m *Model) loadingActive() bool {
	t := m.activeTab()
	return t != nil && t.state == tabLoading
}

func (m *Model) drawFooter(s *screen, y int) {
	if m.mode == modeFilter {
		s.print(0, y, 1, "/", titleStyle)
		s.print(2, y, m.width-30, m.input.View(), none)
		s.print(max(0, m.width-22), y, 22, "enter keep  esc clear", dim)
		return
	}
	h := &hints{s: s, y: y, col: 1}
	switch m.mode {
	case modePick:
		verb := "pick"
		if p := m.pick; p != nil && !p.forRun {
			verb = "set status"
			if p.kind == picker.Assignee {
				verb = "assign"
			}
		}
		h.put("type", "narrow")
		h.put("↑/↓", "move")
		h.put("enter", verb)
		h.put("esc", "cancel")
		return
	case modeReply:
		h.put("j/k", "pick a comment")
		h.put("enter", "reply to it")
		h.put("esc", "cancel")
		return
	case modeCompose:
		switch m.status.Kind {
		case statusInfo:
			s.print(1, y, m.width-1, m.status.Text, dim)
			return
		case statusErr:
			s.print(1, y, m.width-1, m.status.Text, errStyle)
			return
		}
		if c := m.compose; c != nil && c.closing {
			h.col, _ = s.print(h.col, y, m.width-h.col, "Save this as a draft?   ", none)
			h.put("y", "save")
			h.put("n", "discard")
			h.put("esc", "keep writing")
			return
		}
		if c := m.compose; c != nil && c.previewing {
			h.put("ctrl+enter", "post")
			h.put("esc/ctrl+r", "back to writing")
			return
		}
		if m.suggesting() {
			h.put("↑/↓", "move")
			h.put("tab", "insert")
			h.put("esc", "close list")
			return
		}
		h.put("ctrl+enter", "post")
		// Fits 80 columns.
		h.put("@ #", "link")
		h.put("ctrl+r", "preview")
		h.put("ctrl+e", "editor")
		h.put("esc", "close")
		return
	case modeMenu:
		h.put("type", "search")
		h.put("↑/↓", "move")
		h.put("enter", "run")
		h.put("esc", "close")
		return
	case modeSummary:
		h.put("enter", "apply")
		h.put("esc", "cancel")
		return
	case modeFind:
		h.put("type", "search")
		h.put("↑/↓", "move")
		if m.find != nil && m.find.dupOf != nil {
			h.put("enter", "mark duplicate")
			h.put("esc", "cancel")
			return
		}
		h.put("enter", "open")
		h.put("esc", "close")
		return
	case modeReact:
		h.put("1-9", "react (yours again: take back)")
		h.put("←/→ enter", "pick")
		h.put("j/k", "other comment")
		h.put("esc", "close")
		return
	}
	switch m.status.Kind {
	case statusInfo, statusOK, statusErr:
		st := dim
		switch m.status.Kind {
		case statusOK:
			st = okStyle
		case statusErr:
			st = errStyle
		}
		s.print(1, y, m.width-1, m.status.Text, st)
		return
	}
	refresh := "refresh"
	if m.loadingActive() {
		refresh = "refreshing…"
	}
	if m.fullscreen {
		h.put("esc", "back to list")
		h.put("j/k", "scroll")
		h.put("space", "actions")
		h.put("r", refresh)
		h.put("?", "help")
		return
	}
	h.put("/", "filter")
	h.put("s", "sort")
	h.put("r", refresh)
	h.put("p", "preview")
	h.put("enter", "full screen")
	h.put("space", "actions")
	h.put("?", "help")
}

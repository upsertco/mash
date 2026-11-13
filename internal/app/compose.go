package app

import (
	"slices"
	"strings"
	"time"

	"charm.land/bubbles/v2/textarea"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/delianides/linear-tui/internal/mention"
	"github.com/delianides/linear-tui/internal/model"
	"github.com/delianides/linear-tui/internal/preview"
)

// The comment box (mode compose): a text box over the list, with the
// comment a reply answers above it, and a list under the cursor while you
// type @someone or an issue reference.

const (
	// The text box starts this tall and grows with the text up to
	// composeMaxRows, then scrolls.
	composeMinRows = 3
	composeMaxRows = 10
	// How much of the comment a reply answers shows; the rest is cut.
	quoteRows = 6
	// How many suggestions show at once.
	suggestRows = 6
	// How long typing has to pause before an issue search goes to Linear.
	searchPause = 250 * time.Millisecond
)

var (
	// The quoted comment: a little darker than any other text, with names
	// brighter so they stand out.
	quoteText = lipgloss.NewStyle().Foreground(lipgloss.ANSIColor(242))
	quoteName = lipgloss.NewStyle().Foreground(lipgloss.ANSIColor(15)).Bold(true)
)

// searchResult is Linear's answer for one search term.
type searchResult struct {
	refs    []model.IssueRef
	loading bool
	failed  bool
}

func newCommentArea(placeholder string) textarea.Model {
	a := textarea.New()
	a.Prompt = ""
	a.ShowLineNumbers = false
	a.Placeholder = placeholder
	a.DynamicHeight = true
	a.MinHeight = composeMinRows
	a.MaxHeight = composeMaxRows
	// MaxHeight only sizes the box; this is what stops input, and a
	// comment has no real limit.
	a.MaxContentHeight = 100000
	a.SetVirtualCursor(false)
	st := a.Styles()
	for _, s := range []*textarea.StyleState{&st.Focused, &st.Blurred} {
		s.Base = none
		s.Text = none
		s.CursorLine = none
		s.EndOfBuffer = none
		s.Placeholder = dim
	}
	st.Cursor.Blink = false
	a.SetStyles(st)
	a.Focus()
	return a
}

// composeGeometry is the comment box and its text box's width.
func (m *Model) composeGeometry() (outer rect, textW int) {
	c := m.compose
	width := min(max(0, m.width-4), max(56, m.width*6/10), 100)
	textW = max(1, width-4)
	quote := len(m.quoteLines(textW))
	areaH := composeMinRows
	if c != nil {
		areaH = c.area.Height()
		if c.previewing {
			areaH = min(max(len(m.previewLines(textW)), areaH), c.area.MaxHeight)
		}
	}
	return m.centered(width, quote+areaH+2), textW
}

// previewLines is the text as it will look once posted: rendered
// Markdown, with each @handle that will become a mention in bold and each
// #number as the identifier it will become.
func (m *Model) previewLines(w int) []string {
	text := strings.TrimSpace(m.compose.area.Value())
	if text == "" {
		return []string{dim.Render("Nothing written yet.")}
	}
	text = mention.IssueNumbers(text, m.compose.teamKey)
	return preview.MarkdownLines(mention.Bold(text, m.knownHandle), w, false)
}

// sizeCompose fits the text box to the comment box, before keys reach it,
// so it wraps where it's drawn. The box grows with the text up to what
// fits on screen.
func (m *Model) sizeCompose() {
	c := m.compose
	if c == nil {
		return
	}
	_, textW := m.composeGeometry()
	room := m.height - 4 - len(m.quoteLines(textW))
	c.area.MaxHeight = max(1, min(composeMaxRows, room))
	c.area.MinHeight = min(composeMinRows, c.area.MaxHeight)
	if c.area.Width() != textW {
		c.area.SetWidth(textW)
	}
	// Width and the limits only take effect on the next change otherwise.
	c.area.SetHeight(c.area.Height())
}

// quoteLines is what the box shows above the text box for a reply: who
// and when, the comment rendered quietly (cut to quoteRows), and a
// divider. nil for a new comment.
func (m *Model) quoteLines(w int) []string {
	c := m.compose
	if c == nil || c.note.ReplyTo == nil {
		return nil
	}
	r := c.note.ReplyTo
	head := quoteName.Render(r.Author)
	if r.Ago != "" {
		head += quoteText.Render(" · " + r.Ago)
	}
	src := mention.Bold(mention.FromLinear(r.Body), nil)
	body := preview.MarkdownLines(src, w, true)
	for len(body) > 0 && strings.TrimSpace(ansi.Strip(body[len(body)-1])) == "" {
		body = body[:len(body)-1]
	}
	if len(body) > quoteRows {
		body = append(body[:quoteRows-1], quoteText.Render("…"))
	}
	lines := append([]string{head}, body...)
	return append(lines, dim.Render(strings.Repeat("─", w)))
}

// drawCompose draws the comment box and, while there's something to
// suggest, the list under the cursor. Ctrl+R shows the text rendered in
// place of the text box.
func (m *Model) drawCompose(s *screen) {
	c := m.compose
	if c == nil || m.editing {
		return
	}
	outer, textW := m.composeGeometry()
	s.box(outer.x, outer.y, outer.w, outer.h, accentText)
	title := " Comment · " + c.note.Identifier + " "
	if c.parentID != "" {
		title = " Reply · " + c.note.Identifier + " "
	}
	end, _ := s.print(outer.x+2, outer.y, outer.w-2, title, titleStyle)
	switch {
	case c.closing:
		s.print(end, outer.y, outer.x+outer.w-1-end, "· save as a draft? ", accentText)
	case c.previewing:
		s.print(end, outer.y, outer.x+outer.w-1-end, "· preview ", accentText)
	}

	x, y := outer.x+2, outer.y+1
	for _, l := range m.quoteLines(textW) {
		s.block(x, y, textW, 1, l)
		y++
	}
	m.composeCursor = nil
	if c.previewing {
		lines := m.previewLines(textW)
		rows := outer.y + outer.h - 1 - y
		if len(lines) > rows {
			lines = append(lines[:max(0, rows-1)], dim.Render("…"))
		}
		for _, l := range lines {
			s.block(x, y, textW, 1, l)
			y++
		}
		return
	}
	s.block(x, y, textW, c.area.Height(), c.area.View())
	if cur := c.area.Cursor(); cur != nil {
		cur.Position.X += x
		cur.Position.Y += y
		m.composeCursor = cur
		m.drawSuggestions(s, cur.Position.X, cur.Position.Y)
	}
}

// ------------------------------------------------------------ keys

func (m *Model) onComposeKey(msg tea.KeyPressMsg) {
	c := m.compose
	if c == nil {
		m.mode = modeNormal
		return
	}
	// A message shows in the footer until the next key.
	if m.status.Kind != statusOK {
		m.status.Kind = statusNone
	}
	if c.closing {
		switch {
		case is(msg, "y", "enter"):
			m.putAway()
		case is(msg, "n"):
			m.discardCompose()
		case is(msg, "esc"):
			c.closing = false
		}
		return
	}
	list, _ := m.suggestions()
	open := m.suggesting()
	if c.previewing && !is(msg, "ctrl+enter", "ctrl+s") {
		// Back to writing; a key that types does so too.
		c.previewing = false
		if is(msg, "esc", "ctrl+r") {
			return
		}
	}
	switch {
	case is(msg, "ctrl+r"):
		c.previewing = true
	case is(msg, "ctrl+enter", "ctrl+s"):
		m.postComment()
	case is(msg, "ctrl+e"):
		m.drafts[c.key] = c.area.Value()
		m.openEditor()
	case open && is(msg, "up", "ctrl+p"):
		c.choice = max(0, c.choice-1)
	case open && is(msg, "down", "ctrl+n"):
		c.choice = min(max(0, len(list)-1), c.choice+1)
	case open && len(list) > 0 && is(msg, "tab", "enter"):
		m.insertSuggestion(list[min(c.choice, len(list)-1)])
	case open && is(msg, "esc"):
		// Closed for this word; typing a new one opens it again.
		c.closed = c.token
		c.closedRow = c.area.Line()
	case is(msg, "esc"):
		if m.worthKeeping() {
			c.closing = true
		} else {
			m.putAway()
		}
	case is(msg, "ctrl+v"):
		read := m.readClipboard
		m.spawn(func() tea.Msg {
			text, err := read()
			if err != nil || text == "" {
				return nil
			}
			return tea.PasteMsg{Content: text}
		})
	default:
		m.editCompose(msg)
	}
}

// editCompose hands a key or a paste to the text box, then looks at the
// word at the cursor again.
func (m *Model) editCompose(msg tea.Msg) {
	c := m.compose
	var cmd tea.Cmd
	c.area, cmd = c.area.Update(msg)
	m.spawn(cmd)
	m.composeMoved()
}

// composeMoved reads the word at the cursor after a change, and asks
// Linear about an issue reference once typing pauses.
func (m *Model) composeMoved() {
	c := m.compose
	tok := mention.At([]rune(currentLine(c.area)), c.area.Column())
	if tok != c.token {
		c.choice = 0
	}
	c.token = tok
	if term := m.searchTerm(); term != "" && c.searched[term] == nil {
		c.searchID++
		m.spawn(m.tick(searchPause, searchDueMsg{id: c.searchID, term: term}))
	}
}

func currentLine(a textarea.Model) string {
	lines := strings.Split(a.Value(), "\n")
	if row := a.Line(); row < len(lines) {
		return lines[row]
	}
	return ""
}

// worthKeeping reports whether the box holds more than it opened with
// for a new comment or reply: nothing, or the mention a reply starts
// with. Esc asks before closing a box that does.
func (m *Model) worthKeeping() bool {
	c := m.compose
	return strings.TrimSpace(c.area.Value()) != strings.TrimSpace(c.prefill)
}

// discardCompose closes the box and drops what's written, along with
// any draft it was.
func (m *Model) discardCompose() {
	c := m.compose
	m.closeCompose()
	delete(m.drafts, c.key)
	m.setStatus(statusInfo, "draft discarded")
}

// putAway closes the box, keeping what's written as a draft for next time.
func (m *Model) putAway() {
	c := m.compose
	text := c.area.Value()
	reply := c.parentID != ""
	keep := m.worthKeeping()
	m.closeCompose()
	if !keep {
		delete(m.drafts, c.key)
		return
	}
	m.drafts[c.key] = text
	if reply {
		m.setStatus(statusInfo, "draft kept; R on that thread opens it again")
	} else {
		m.setStatus(statusInfo, "draft kept; c opens it again")
	}
}

// ------------------------------------------------------------ suggestions

// suggestion is one row of the list under the cursor.
type suggestion struct {
	// What replaces the word being typed.
	insert string
	label  string
	detail string
	// For an issue: its status, for the shape and color.
	issue bool
	state model.StateType
	color *model.RGB
}

// suggesting reports whether the list is showing.
func (m *Model) suggesting() bool {
	c := m.compose
	if c == nil || c.previewing || c.token.Kind == mention.None {
		return false
	}
	if c.token == c.closed && c.area.Line() == c.closedRow {
		return false
	}
	list, note := m.suggestions()
	return len(list) > 0 || note != ""
}

// suggestions is what the word at the cursor could be, best first, and a
// note for the list's last row ("Searching…"), if any.
func (m *Model) suggestions() ([]suggestion, string) {
	c := m.compose
	if c == nil {
		return nil, ""
	}
	switch c.token.Kind {
	case mention.Person:
		return m.peopleFor(c.token.Query)
	case mention.Issue:
		return m.issuesFor(c.token.Query)
	}
	return nil, ""
}

// people is everyone the box can mention: the issue's team first, then
// the rest of the workspace. nil until the team's choices are in.
func (m *Model) people() ([]model.Person, bool) {
	slot := m.choices[m.compose.teamID]
	if slot == nil || slot.result == nil {
		return nil, slot != nil && slot.loading
	}
	if slot.result.err != nil {
		return nil, false
	}
	ch := slot.result.choices
	return append(slices.Clip(ch.People), ch.Others...), false
}

// peopleFor is who "@query" could be. The people on the ticket come
// first, most recently active first; then everyone else: handles that
// start with it, then names with a word that does, then either containing
// it. A bare @ lists only the people on the ticket, when there are any.
func (m *Model) peopleFor(query string) ([]suggestion, string) {
	all, loading := m.people()
	if all == nil {
		if loading {
			return nil, "Loading people…"
		}
		return nil, ""
	}
	q := strings.ToLower(query)
	onTicket := m.participants(all)
	var ranks [4][]suggestion
	for _, p := range all {
		handle, name := strings.ToLower(p.DisplayName), strings.ToLower(p.Name)
		rank := -1
		switch {
		case strings.HasPrefix(handle, q):
			rank = 1
		case wordPrefix(name, q):
			rank = 2
		case strings.Contains(handle, q) || strings.Contains(name, q):
			rank = 3
		}
		if rank < 0 {
			continue
		}
		sg := suggestion{insert: "@" + p.DisplayName + " ", label: p.DisplayName, detail: p.Name}
		if _, ok := onTicket[handle]; ok {
			ranks[0] = append(ranks[0], sg)
		} else if q != "" || len(onTicket) == 0 {
			ranks[rank] = append(ranks[rank], sg)
		}
	}
	slices.SortStableFunc(ranks[0], func(a, b suggestion) int {
		return onTicket[strings.ToLower(a.label)] - onTicket[strings.ToLower(b.label)]
	})
	out := slices.Concat(ranks[0], ranks[1], ranks[2], ranks[3])
	return out[:min(len(out), suggestRows)], ""
}

// participants is who's on the ticket, by lower-cased handle, each with
// their place in line (0 first): whoever acted on it most recently first,
// then the assignee if they never did. Not you, and not agents: they're
// still found by name, just not put first.
func (m *Model) participants(all []model.Person) map[string]int {
	c := m.compose
	skip := map[string]bool{}
	for _, p := range all {
		if p.App {
			skip[strings.ToLower(p.DisplayName)] = true
		}
	}
	var you string
	if slot := m.choices[c.teamID]; slot != nil && slot.result != nil {
		for _, p := range all {
			if p.ID == slot.result.choices.ViewerID {
				you = strings.ToLower(p.DisplayName)
			}
		}
	}
	var order []string
	add := func(name string) {
		h := strings.ToLower(name)
		if h == "" || h == you || skip[h] {
			return
		}
		order = slices.DeleteFunc(order, func(o string) bool { return o == h })
		order = append(order, h)
	}
	if act := m.readyActivity(c.uuid); act != nil {
		// Oldest first, so the latest move puts someone last; reversed below.
		for _, e := range act.Entries {
			add(e.Actor)
		}
	}
	slices.Reverse(order)
	if a := strings.ToLower(c.assignee); a != "" && !slices.Contains(order, a) && a != you && !skip[a] {
		order = append(order, a)
	}
	out := make(map[string]int, len(order))
	for i, h := range order {
		out[h] = i
	}
	return out
}

func wordPrefix(text, q string) bool {
	for _, w := range strings.Fields(text) {
		if strings.HasPrefix(w, q) {
			return true
		}
	}
	return false
}

// searchTerm is what to ask Linear for the issue reference at the cursor:
// the words after #, or an identifier ("#117" means one on this issue's
// team). "" while there's too little to search.
func (m *Model) searchTerm() string {
	c := m.compose
	if c == nil || c.token.Kind != mention.Issue {
		return ""
	}
	q := strings.TrimSpace(c.token.Query)
	switch {
	case q == "" || strings.HasSuffix(q, "-"):
		return ""
	case isDigits(q):
		return c.teamKey + "-" + q
	case !strings.Contains(q, " ") && strings.ContainsRune(q, '-') && isDigits(q[strings.LastIndexByte(q, '-')+1:]):
		return strings.ToUpper(q)
	case len([]rune(q)) < 2:
		return ""
	}
	return q
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// issuesFor is the issues ltui already has that match, then what Linear's
// search found for the same words.
func (m *Model) issuesFor(query string) ([]suggestion, string) {
	c := m.compose
	q := strings.ToLower(strings.TrimSpace(query))
	var out []suggestion
	seen := map[string]bool{c.note.Identifier: true}
	add := func(r model.IssueRef) {
		if seen[r.Identifier] || len(out) >= suggestRows {
			return
		}
		seen[r.Identifier] = true
		out = append(out, suggestion{
			insert: r.Identifier + " ", label: r.Identifier, detail: r.Title,
			issue: true, state: r.StateType, color: r.StateColor,
		})
	}
	if q != "" {
		for _, t := range m.tabs {
			for _, is := range t.issues() {
				if localMatch(is, q, c.teamKey) {
					add(model.IssueRef{Identifier: is.Identifier, Title: is.Title, StateType: is.StateType, StateColor: is.StateColor})
				}
			}
		}
	}
	note := ""
	if term := m.searchTerm(); term != "" {
		switch r := c.searched[term]; {
		case r == nil || r.loading:
			note = "Searching Linear…"
		case r.failed:
			note = "Couldn't search Linear"
		default:
			for _, ref := range r.refs {
				add(ref)
			}
		}
	}
	return out, note
}

// localMatch: an identifier starting with what's typed ("pms-11", or
// "117" on this team), or a title containing it.
func localMatch(is model.Issue, q, teamKey string) bool {
	id := strings.ToLower(is.Identifier)
	if isDigits(q) {
		return strings.HasPrefix(id, strings.ToLower(teamKey)+"-"+q)
	}
	return strings.HasPrefix(id, q) || (len(q) >= 2 && strings.Contains(strings.ToLower(is.Title), q))
}

// insertSuggestion replaces the word being typed with the pick.
func (m *Model) insertSuggestion(sg suggestion) {
	c := m.compose
	for range c.area.Column() - c.token.Start {
		c.area, _ = c.area.Update(tea.KeyPressMsg{Code: tea.KeyBackspace})
	}
	c.area.InsertString(sg.insert)
	if !sg.issue {
		c.handles[strings.ToLower(sg.label)] = sg.label
	}
	m.composeMoved()
}

func (m *Model) onSearchDue(msg searchDueMsg) {
	c := m.compose
	if c == nil || msg.id != c.searchID || c.searched[msg.term] != nil {
		return
	}
	c.searched[msg.term] = &searchResult{loading: true}
	ctx, client, term := m.ctx, m.client, msg.term
	m.spawn(func() tea.Msg {
		refs, err := client.SearchIssues(ctx, term)
		return searchDoneMsg{term: term, refs: refs, err: err}
	})
}

// onSearchDone keeps Linear's answer for its term. The list only shows the
// answer for what's typed now, so one for words since changed waits
// unseen in case they come back.
func (m *Model) onSearchDone(msg searchDoneMsg) {
	c := m.compose
	if c == nil {
		return
	}
	c.searched[msg.term] = &searchResult{refs: msg.refs, failed: msg.err != nil}
}

// drawSuggestions draws the list under the cursor at x, y (or over it,
// when there's no room below).
func (m *Model) drawSuggestions(s *screen, x, y int) {
	if !m.suggesting() {
		return
	}
	c := m.compose
	list, note := m.suggestions()
	rows := len(list)
	if note != "" {
		rows++
	}
	width := min(max(0, m.width-2), 60)
	h := rows + 2
	// Names line up under the word they replace.
	left := x - (c.area.Column() - c.token.Start) - 3
	left = max(0, min(left, m.width-width))
	top := y + 1
	if top+h > m.height-1 {
		top = max(0, y-h)
	}
	s.box(left, top, width, h, dim)
	inner := inside(rect{x: left, y: top, w: width, h: h})
	for i, sg := range list {
		row := inner.y + i
		on := i == c.choice
		if on {
			s.print(inner.x, row, 1, "▌", none.Foreground(accent))
		}
		col := inner.x + 2
		label := none
		if on {
			label = selText
		}
		if sg.issue {
			shape := preview.StateStyle(sg.state, sg.color)
			col, _ = s.print(col, row, 2, preview.StateShape(sg.state), shape)
			col++
			label = idStyle.Bold(on)
		}
		end, _ := s.print(col, row, inner.x+inner.w-col, sg.label, label)
		s.print(end+2, row, inner.x+inner.w-end-2, sg.detail, dim)
	}
	if note != "" {
		s.print(inner.x+2, inner.y+len(list), inner.w-2, note, dim)
	}
}

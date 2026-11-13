package app

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/delianides/linear-tui/internal/fuzzy"
	"github.com/delianides/linear-tui/internal/linear"
	"github.com/delianides/linear-tui/internal/model"
	"github.com/delianides/linear-tui/internal/preview"
	"github.com/delianides/linear-tui/internal/resolve"
)

// The search box (F, mode find): type words and/or issue IDs, and the
// issues that match show as you type: the ones ltui has straight away,
// fuzzily, then Linear's search of the whole workspace once typing pauses.
// Enter reads the picked issue full screen (the peek) without adding it
// to any tab; esc goes back.
//
// The same box picks the issue another one duplicates, when you set a
// duplicate status: Enter picks it instead.

const (
	// How many results show at once; the rest scroll.
	findRows = 10
	// How many results the list holds.
	findMax = 50
	// How long typing has to pause before Linear is asked.
	findPause = 250 * time.Millisecond
	// The fewest digits a bare number needs to mean an issue on your team.
	findMinDigits = 3
)

// finder is the open search box.
type finder struct {
	choice int
	// The team a bare number ("11701") means: the selected issue's.
	teamKey string
	// Linear's answers, by the query they were for, and the latest
	// search's id: only the latest pause goes on to ask.
	results  map[string]*findResult
	searchID int
	// Set when the box picks the issue dupOf's issue duplicates.
	dupOf *dupFor
}

// dupFor is an issue being marked a duplicate, waiting for the issue it
// duplicates.
type dupFor struct {
	uuid       string
	identifier string
	// From the status picker (S): the duplicate status picked, set once the
	// link is made. "" for an action's run, which goes on to its summary.
	stateID   string
	stateName string
}

type findResult struct {
	issues  []model.Issue
	loading bool
	err     string
}

// findDueMsg: typing paused; ask Linear unless a newer pause started.
type findDueMsg struct {
	id    int
	query string
}

// findDoneMsg is Linear's answer for a query.
type findDoneMsg struct {
	query  string
	issues []model.Issue
	err    error
}

// peekFetchedMsg is the peeked issue fetched again after a change to it.
type peekFetchedMsg struct {
	uuid  string
	issue model.Issue
	err   error
}

// startFind (F) opens the search box, empty.
func (m *Model) startFind() {
	f := &finder{results: map[string]*findResult{}}
	if issue, ok := m.selected(); ok {
		f.teamKey = teamKey(issue.Identifier)
	}
	m.find = f
	m.resetInput("")
	m.mode = modeFind
}

// startOriginal opens the search box to pick the issue d's issue
// duplicates.
func (m *Model) startOriginal(d dupFor) {
	m.find = &finder{results: map[string]*findResult{}, teamKey: teamKey(d.identifier), dupOf: &d}
	m.resetInput("")
	m.mode = modeFind
}

func (m *Model) closeFind() {
	m.find = nil
	if m.mode == modeFind {
		m.mode = modeNormal
	}
}

func (m *Model) onFindKey(msg tea.KeyPressMsg) {
	f := m.find
	if f == nil {
		m.mode = modeNormal
		return
	}
	list, _ := m.findView()
	switch {
	case is(msg, "esc"):
		m.closeFind()
		if d := f.dupOf; d != nil {
			if d.stateID == "" {
				m.cancelRun()
			} else {
				m.setStatus(statusInfo, d.identifier+": not marked a duplicate; nothing changed")
			}
		}
	case is(msg, "up", "ctrl+p", "shift+tab"):
		f.choice = max(0, f.choice-1)
	case is(msg, "down", "ctrl+n", "tab"):
		f.choice = min(max(0, len(list)-1), f.choice+1)
	case is(msg, "enter"):
		if len(list) == 0 {
			return
		}
		issue := list[min(f.choice, len(list)-1)]
		m.closeFind()
		if f.dupOf != nil {
			m.pickOriginal(*f.dupOf, issue)
			return
		}
		m.openPeek(issue)
	default:
		m.editInput(msg)
		m.findEdited()
	}
}

// findEdited follows a change to what's typed: back to the best match, and
// Linear asked once typing pauses.
func (m *Model) findEdited() {
	f := m.find
	if f == nil {
		return
	}
	f.choice = 0
	q := strings.TrimSpace(m.input.Value())
	if q == "" || f.results[q] != nil {
		return
	}
	f.searchID++
	m.spawn(m.tick(findPause, findDueMsg{id: f.searchID, query: q}))
}

// findQuery is what's typed, split into issue IDs ("PMS-117", or a bare
// number on your team) and the words around them.
type findQuery struct {
	ids   []string
	words string
}

var identifier = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9]*-[0-9]+$`)

func parseFind(q, teamKey string) findQuery {
	var out findQuery
	var words []string
	for _, w := range strings.Fields(q) {
		switch {
		case identifier.MatchString(w):
			out.ids = append(out.ids, strings.ToUpper(w))
		case teamKey != "" && len(w) >= findMinDigits && isDigits(w):
			out.ids = append(out.ids, teamKey+"-"+w)
		default:
			words = append(words, w)
		}
	}
	out.words = strings.Join(words, " ")
	return out
}

func (m *Model) onFindDue(msg findDueMsg) {
	f := m.find
	if f == nil || msg.id != f.searchID || f.results[msg.query] != nil {
		return
	}
	f.results[msg.query] = &findResult{loading: true}
	fq := parseFind(msg.query, f.teamKey)
	ctx, client, query := m.ctx, m.client, msg.query
	m.spawn(func() tea.Msg {
		var found []model.Issue
		for _, id := range fq.ids {
			res, err := client.Issues(ctx, model.Source{Kind: model.SourceIssue, ID: id})
			if errors.Is(err, linear.ErrNotFound) {
				continue
			}
			if err != nil {
				return findDoneMsg{query: query, err: err}
			}
			found = append(found, res.Issues...)
		}
		if len([]rune(fq.words)) >= 2 {
			res, err := client.Issues(ctx, model.Source{Kind: model.SourceSearch, ID: fq.words})
			if err != nil {
				return findDoneMsg{query: query, issues: found, err: err}
			}
			found = append(found, res.Issues...)
		}
		return findDoneMsg{query: query, issues: found}
	})
}

// onFindDone keeps Linear's answer for its query. The list only shows the
// answer for what's typed now, so one for words since changed waits
// unseen in case they come back.
func (m *Model) onFindDone(msg findDoneMsg) {
	f := m.find
	if f == nil {
		return
	}
	r := &findResult{issues: msg.issues}
	if msg.err != nil {
		r.err = msg.err.Error()
	}
	f.results[msg.query] = r
}

// findView is the list for what's typed, best first, and a note for its
// last row ("Searching Linear…"), if any. The issues you named by ID come
// first, then what ltui has that matches fuzzily, then what Linear found.
func (m *Model) findView() ([]model.Issue, string) {
	f := m.find
	q := strings.TrimSpace(m.input.Value())
	if f == nil || q == "" {
		return nil, "Type words or an issue ID, like PMS-11701."
	}
	fq := parseFind(q, f.teamKey)
	r := f.results[q]

	var out []model.Issue
	seen := map[string]bool{}
	if f.dupOf != nil {
		// It can't duplicate itself.
		seen[f.dupOf.uuid] = true
	}
	add := func(iss model.Issue) {
		if !seen[iss.UUID] && len(out) < findMax {
			seen[iss.UUID] = true
			out = append(out, iss)
		}
	}
	var local []model.Issue
	for _, t := range m.tabs {
		local = append(local, t.issues()...)
	}
	for _, id := range fq.ids {
		for _, iss := range local {
			if iss.Identifier == id {
				add(iss)
			}
		}
		if r != nil {
			for _, iss := range r.issues {
				if iss.Identifier == id {
					add(iss)
				}
			}
		}
	}
	// Fuzzy on the words, or on everything typed when it's all words (so
	// "pms-117" still finds PMS-11701 by its start).
	fuzzyQ := fq.words
	if len(fq.ids) == 0 {
		fuzzyQ = q
	}
	if fuzzyQ != "" {
		texts := make([]string, len(local))
		for i, iss := range local {
			texts[i] = iss.Identifier + " " + iss.Title
		}
		for _, i := range fuzzy.Rank(fuzzyQ, texts) {
			add(local[i])
		}
	}
	if r != nil {
		for _, iss := range r.issues {
			add(iss)
		}
	}

	switch {
	case r == nil || r.loading:
		return out, "Searching Linear…"
	case r.err != "":
		return out, "Couldn't search Linear: " + r.err
	case len(out) == 0:
		return nil, "Nothing matches."
	}
	return out, ""
}

// findGeometry is the search box.
func (m *Model) findGeometry() rect {
	width := min(max(0, m.width-4), 90)
	rows := min(max(1, m.height-6), findRows)
	return m.centered(width, rows+3) // borders and the input line
}

// drawFind draws the search box: what's typed on top, the results under it,
// the picked one highlighted.
func (m *Model) drawFind(s *screen) {
	f := m.find
	if f == nil {
		return
	}
	outer := m.findGeometry()
	s.box(outer.x, outer.y, outer.w, outer.h, accentText)
	title := " Search Linear "
	if f.dupOf != nil {
		title = " " + f.dupOf.identifier + " is a duplicate of… "
	}
	s.print(outer.x+2, outer.y, outer.w-2, title, titleStyle)
	box := inside(outer)
	s.print(box.x+1, box.y, box.w-1, "›", titleStyle)
	s.print(box.x+3, box.y, box.w-4, m.input.View(), none)

	list, note := m.findView()
	rows := rect{x: box.x, y: box.y + 1, w: box.w, h: box.h - 1}
	idW := 0
	for _, iss := range list {
		idW = max(idW, len([]rune(iss.Identifier)))
	}
	shown := rows.h
	if note != "" {
		shown--
	}
	first := max(0, f.choice+1-shown)
	y := rows.y
	for i := first; i < len(list) && y < rows.y+shown; i++ {
		iss := list[i]
		on := i == f.choice
		if on {
			s.print(rows.x, y, 1, "▌", none.Foreground(accent))
		}
		col := rows.x + 2
		col, _ = s.print(col, y, 2, preview.StateShape(iss.StateType), preview.StateStyle(iss.StateType, iss.StateColor))
		col++
		s.print(col, y, idW, iss.Identifier, idStyle.Bold(on))
		col += idW + 2
		title := none
		if on {
			title = selText
		}
		s.print(col, y, rows.x+rows.w-col, iss.Title, title)
		y++
	}
	if note != "" {
		s.print(rows.x+2, y, rows.w-2, note, dim)
	}
	if len(list) > shown {
		s.print(outer.x+outer.w-12, outer.y+outer.h-1, 10, fmt.Sprintf(" %d/%d ", f.choice+1, len(list)), dim)
	}
}

// pickOriginal marks d's issue a duplicate of original: for a run, the run
// goes on to its summary; from the status picker, it's sent now.
func (m *Model) pickOriginal(d dupFor, original model.Issue) {
	orig := &resolve.Original{UUID: original.UUID, Identifier: original.Identifier}
	if d.stateID == "" {
		r := m.run
		if r == nil {
			return
		}
		r.original = orig
		m.advance(byKey)
		return
	}
	if m.updating {
		m.setStatus(statusInfo, "still sending the last change")
		return
	}
	done := fmt.Sprintf("%s → %s of %s", d.identifier, d.stateName, orig.Identifier)
	m.setStatus(statusInfo, done+"…")
	ctx, client := m.ctx, m.client
	m.spawn(func() tea.Msg {
		// The link first: a duplicate status with nothing to say what it
		// duplicates is what this is here to stop.
		if err := client.MarkDuplicate(ctx, d.uuid, orig.UUID); err != nil {
			return updatedMsg{done: done, doing: fmt.Sprintf("mark %s a duplicate of %s", d.identifier, orig.Identifier), err: err}
		}
		if err := client.Move(ctx, d.uuid, d.stateID); err != nil {
			return updatedMsg{done: done, doing: fmt.Sprintf("move %s to %s (it is linked as a duplicate of %s)", d.identifier, d.stateName, orig.Identifier), err: err}
		}
		return updatedMsg{done: done}
	})
	m.updating = true
}

// ------------------------------------------------------------ the peek

// openPeek reads issue full screen, in place of the list, without adding
// it to a tab. Esc goes back to how things were.
func (m *Model) openPeek(issue model.Issue) {
	if m.peek == nil {
		m.peekBack = m.fullscreen
	}
	m.peek = &issue
	m.fullscreen = true
}

func (m *Model) closePeek() {
	if m.peek == nil {
		return
	}
	m.peek = nil
	m.fullscreen = m.peekBack
}

// refreshPeek fetches the peeked issue again, after a change to it.
func (m *Model) refreshPeek() {
	if m.peek == nil {
		return
	}
	ctx, client, uuid := m.ctx, m.client, m.peek.UUID
	m.spawn(func() tea.Msg {
		res, err := client.Issues(ctx, model.Source{Kind: model.SourceIssue, ID: uuid})
		msg := peekFetchedMsg{uuid: uuid, err: err}
		if err == nil && len(res.Issues) == 1 {
			msg.issue = res.Issues[0]
		} else if err == nil {
			msg.err = errors.New("not found")
		}
		return msg
	})
}

func (m *Model) onPeekFetched(msg peekFetchedMsg) {
	if m.peek == nil || m.peek.UUID != msg.uuid || msg.err != nil {
		return
	}
	m.peek = &msg.issue
}

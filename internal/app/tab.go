package app

import (
	"github.com/delianides/linear-tui/internal/filter"
	"github.com/delianides/linear-tui/internal/issuesort"
	"github.com/delianides/linear-tui/internal/linear"
	"github.com/delianides/linear-tui/internal/model"
	"github.com/delianides/linear-tui/internal/tabs"
)

type tabState int

const (
	tabIdle tabState = iota
	tabLoading
	tabLoaded
	tabFailed
)

// tabData is a tab's last answer from Linear: its issues, or why it failed.
type tabData struct {
	issues []model.Issue
	capped bool
	err    string
	failed bool
}

// Tab is one tab: its issues, filter, sort and selection.
type Tab struct {
	spec tabs.TabSpec
	// The name Linear returned for the view or project.
	name  string
	state tabState
	// Bumped on every refresh so a slow, stale response is ignored.
	generation int
	data       *tabData
	// Index into rows of the selected row. Always an issue row when there
	// are any; never a header.
	cursor int
	// First visible row in the list (for scrolling).
	scroll int
	filter string
	sortBy model.SortBy
	// What the list shows: issues that pass the filter, in sort order,
	// with header rows when grouped.
	rows []issuesort.Row
	// How many issues pass the filter (rows minus headers).
	matchCount int
}

func newTab(spec tabs.TabSpec) *Tab {
	return &Tab{spec: spec, sortBy: spec.Sort}
}

func (t *Tab) label() string {
	if !t.spec.FixedLabel && t.name != "" {
		return t.name
	}
	return t.spec.Label
}

func (t *Tab) issues() []model.Issue {
	if t.data == nil {
		return nil
	}
	return t.data.issues
}

func (t *Tab) capped() bool { return t.data != nil && t.data.capped }

func (t *Tab) errorMessage() string {
	if t.data == nil || !t.data.failed {
		return ""
	}
	return t.data.err
}

func (t *Tab) selected() (model.Issue, bool) {
	if t.cursor < 0 || t.cursor >= len(t.rows) || t.rows[t.cursor].Header != nil {
		return model.Issue{}, false
	}
	return t.issues()[t.rows[t.cursor].Issue], true
}

func (t *Tab) selectedUUID() string {
	if issue, ok := t.selected(); ok {
		return issue.UUID
	}
	return ""
}

// setResult takes a fetch's answer.
func (t *Tab) setResult(res linear.IssuesResult, err error) {
	if err != nil {
		t.data = &tabData{failed: true, err: err.Error()}
		return
	}
	t.data = &tabData{issues: res.Issues, capped: res.Capped}
}

// rebuild remakes rows from the filter and sort. If keep is still listed,
// select it; otherwise select the first issue.
func (t *Tab) rebuild(keep string) {
	var matching []int
	for i, issue := range t.issues() {
		if filter.Matches(issue, t.filter) {
			matching = append(matching, i)
		}
	}
	t.matchCount = len(matching)
	t.rows = issuesort.Arrange(t.issues(), matching, t.sortBy)

	t.cursor = 0
	if pos, ok := t.firstIssueRow(); ok {
		t.cursor = pos
	}
	if keep == "" {
		return
	}
	for pos, row := range t.rows {
		if row.Header == nil && t.issues()[row.Issue].UUID == keep {
			t.cursor = pos
			break
		}
	}
}

// rebuildNear is rebuild, but when keep is gone (say a refresh after moving
// it out of this tab), stay at row near rather than jumping to the top, so
// you can carry on down the list.
func (t *Tab) rebuildNear(keep string, near int) {
	t.rebuild(keep)
	if keep == "" || t.selectedUUID() == keep {
		return
	}
	for pos := min(near, len(t.rows)); pos < len(t.rows); pos++ {
		if t.rows[pos].Header == nil {
			t.cursor = pos
			return
		}
	}
	t.cursor = 0
	if pos, ok := t.lastIssueRow(); ok {
		t.cursor = pos
	}
}

func (t *Tab) firstIssueRow() (int, bool) {
	for pos, row := range t.rows {
		if row.Header == nil {
			return pos, true
		}
	}
	return 0, false
}

func (t *Tab) lastIssueRow() (int, bool) {
	for pos := len(t.rows) - 1; pos >= 0; pos-- {
		if t.rows[pos].Header == nil {
			return pos, true
		}
	}
	return 0, false
}

// moveBy moves the selection by delta issues, skipping header rows and
// stopping at either end.
func (t *Tab) moveBy(delta int) {
	remaining := max(delta, -delta)
	pos := t.cursor
	for remaining > 0 {
		next := pos + 1
		if delta < 0 {
			if pos == 0 {
				break
			}
			next = pos - 1
		}
		if next >= len(t.rows) {
			break
		}
		pos = next
		if t.rows[pos].Header == nil {
			t.cursor = pos
			remaining--
		}
	}
}

// keepCursorVisible scrolls the list so the cursor is inside the rows
// that fit.
func (t *Tab) keepCursorVisible(rows int) {
	if rows <= 0 {
		return
	}
	if t.cursor < t.scroll {
		t.scroll = t.cursor
	}
	if t.cursor >= t.scroll+rows {
		t.scroll = t.cursor + 1 - rows
	}
	// When the first issue is selected, also show the group header above it.
	if t.cursor == t.scroll && t.scroll > 0 && t.rows[t.scroll-1].Header != nil {
		t.scroll--
	}
	t.scroll = max(0, min(t.scroll, len(t.rows)-rows))
}

package app

// Tests of the app's state and events, then of what it draws.

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/upsertco/mash/internal/action"
	"github.com/upsertco/mash/internal/config"
	"github.com/upsertco/mash/internal/issuesort"
	"github.com/upsertco/mash/internal/linear"
	"github.com/upsertco/mash/internal/model"
	"github.com/upsertco/mash/internal/resolve"
	"github.com/upsertco/mash/internal/tabs"
)

func TestLastLine(t *testing.T) {
	if got, ok := lastLine("ok\nboom\n\n"); !ok || got != "boom" {
		t.Fatalf("lastLine = %q, %v", got, ok)
	}
	if _, ok := lastLine("  \n"); ok {
		t.Fatal("a blank text has no last line")
	}
}

func TestMovingTheSelectionSkipsGroupHeadersAndStopsAtTheEnds(t *testing.T) {
	tab := newTab(tabs.TabSpec{Label: "t", Source: myIssues, Sort: model.SortMilestone})
	h := issuesort.Row{Header: &issuesort.Header{}}
	// [H] 0 1 [H] 2
	tab.rows = []issuesort.Row{h, {Issue: 0}, {Issue: 1}, h, {Issue: 2}}

	tab.cursor, _ = tab.firstIssueRow()
	want := func(cursor int) {
		t.Helper()
		if tab.cursor != cursor {
			t.Fatalf("cursor = %d, want %d", tab.cursor, cursor)
		}
	}
	want(1)
	tab.moveBy(-1) // nothing above but a header
	want(1)
	tab.moveBy(2) // 1 -> 2 -> (skip header) 4
	want(4)
	tab.moveBy(10)
	want(4)
	tab.moveBy(-1)
	want(2)
	if last, _ := tab.lastIssueRow(); last != 4 {
		t.Fatalf("last issue row = %d", last)
	}
}

func TestMenuListsBuiltinsThenConfigActions(t *testing.T) {
	cfg := testConfig(t, "")
	entries := menuEntries(cfg)

	builtins := []string{"assign", "status", "priority", "sla", "milestone", "team", "comment", "reply", "react", "bookmark"}
	if len(entries) != len(builtins)+len(cfg.Actions) {
		t.Fatalf("%d entries", len(entries))
	}
	for i, want := range builtins {
		if entries[i].Slug != want || !entries[i].Builtin {
			t.Fatalf("entry %d = %+v, want built-in %s", i, entries[i], want)
		}
	}
	want := [][2]string{
		{"misrouted", "team…, + Misrouted"},
		{"blocked", "→ Blocked, + Blocked: Other"},
		{"triage", "assign → me, echo {{id}}"},
		{"worktree", "wt switch --create {{branch}}"},
		{"open", "open {{url}}"},
		{"copy-id", "printf %s {{id}} | pbcopy"},
		{"copy-branch", "printf %s {{branch}} | pbcopy"},
		{"copy-url", "printf %s {{url}} | pbcopy"},
	}
	rest := entries[len(builtins):]
	if len(rest) != len(want) {
		t.Fatalf("%d config entries, want %d", len(rest), len(want))
	}
	for i, w := range want {
		if rest[i].Slug != w[0] || rest[i].Description != w[1] || rest[i].Builtin {
			t.Fatalf("entry %+v, want %v", rest[i], w)
		}
	}
}

func TestSearchingTheMenuRanksSlugMatchesFirstThenDescriptionMatches(t *testing.T) {
	entries := menuEntries(testConfig(t, ""))

	// Nothing typed: everything, in menu order.
	all := searchMenu(entries, "  ")
	if len(all) != len(entries) || all[0].Slug != "assign" {
		t.Fatalf("blank search = %v", all)
	}
	// Letters in order, not side by side.
	if got := searchMenu(entries, "blk"); got[0].Slug != "blocked" {
		t.Fatalf("blk = %v", got)
	}
	// "cpb": copy-branch beats copy-id (no b) and anything else.
	if got := searchMenu(entries, "cpb"); got[0].Slug != "copy-branch" {
		t.Fatalf("cpb = %v", got)
	}
	// Found only in a description ("pbcopy"), after every slug match.
	got := searchMenu(entries, "pbcopy")
	if len(got) != 3 || got[0].Slug != "copy-id" {
		t.Fatalf("pbcopy = %v", got)
	}
	if got := searchMenu(entries, "zzzz"); len(got) != 0 {
		t.Fatalf("zzzz = %v", got)
	}
}

func TestGlobalBindingsFindTheirAction(t *testing.T) {
	cfg := testConfig(t, "")
	for _, c := range []struct {
		key  tea.KeyPressMsg
		want string
	}{
		{press("a"), "assign"},
		{press("S"), "status"},
		{press("t"), "triage"},
		{press("ctrl+b"), "blocked"},
		// React keeps e.
		{press("e"), "react"},
		{press("j"), ""},
		// ctrl+a isn't a.
		{press("ctrl+a"), ""},
	} {
		got, _ := cfg.BoundAction(c.key)
		if got != c.want {
			t.Errorf("%v → %q, want %q", c.key, got, c.want)
		}
	}
}

func TestEnterIsIgnoredForAMomentOnABoxThatAppearedOnItsOwn(t *testing.T) {
	at := func(ms int) time.Time { return time.Unix(0, 0).Add(time.Duration(ms) * time.Millisecond) }
	if !enterAccepted(time.Time{}, at(0)) {
		t.Error("a box a key opened takes enter at once")
	}
	if enterAccepted(at(1000), at(1000)) || enterAccepted(at(1000), at(1299)) {
		t.Error("enter within 300ms is ignored")
	}
	if !enterAccepted(at(1000), at(1300)) || !enterAccepted(at(1000), at(5000)) {
		t.Error("enter after 300ms is taken")
	}
}

func TestTheSummaryAlwaysIgnoresAQuickEnterAPickerOnlyWhenDataOpenedIt(t *testing.T) {
	if !guardsEnter(boxSummary, byKey) || !guardsEnter(boxSummary, byData) || !guardsEnter(boxPicker, byData) {
		t.Error("should guard")
	}
	if guardsEnter(boxPicker, byKey) {
		t.Error("a picker a key opened shouldn't guard")
	}
}

func TestALooseMatchShowsTheSummaryEvenWhenTheActionSkipsIt(t *testing.T) {
	steps := []action.Step{{Kind: action.StepStatus, Value: "Blocked"}}
	no := false
	quiet := action.Action{Slug: "blocked", Steps: steps, Confirm: &no}
	asks := action.Action{Slug: "blocked", Steps: steps}
	s := "s"
	exact := resolve.Plan{Changes: model.Changes{StateID: &s}}
	loose := exact
	loose.Loose = true
	if showsSummary(quiet, exact) {
		t.Error("quiet exact shows the summary")
	}
	if !showsSummary(quiet, loose) || !showsSummary(asks, exact) {
		t.Error("should show the summary")
	}
}

func TestCommandsSeeWhatTheUpdateLeftOrTheIssueAsItWasWhereLinearDidntSay(t *testing.T) {
	before := model.Issue{
		UUID: "u", Identifier: "PMS-1", Title: "t", URL: "https://linear.app/x/issue/PMS-1",
		Branch: "me/pms-1", Team: "PMS", Status: "Triage", StateType: model.StateTriage,
	}
	moved := afterUpdate(before, linear.Updated{Identifier: "INT-7", URL: "https://linear.app/x/issue/INT-7", Branch: "me/int-7", Team: "INT", Status: "Backlog"})
	if moved.Identifier != "INT-7" || moved.Branch != "me/int-7" || moved.Status != "Backlog" {
		t.Fatalf("moved = %+v", moved)
	}
	if unknown := afterUpdate(before, linear.Updated{}); unknown != before {
		t.Fatalf("unknown = %+v", unknown)
	}
}

func TestTheTicketARunResolvesAgainstIsTheIssueAsLinearHasItNow(t *testing.T) {
	tk := resolve.TicketNow("PMS-1", model.IssueNow{
		TeamID: "int", TeamKey: "INT", StateID: "s-b", StateName: "Backlog", StateType: model.StateBacklog,
		AssigneeID: "u-ada", Priority: 1,
		Current: model.IssueLabels{Labels: []model.Label{{ID: "l1", Name: "Bug"}}, CycleID: "cy"},
	})
	if tk.Identifier != "PMS-1" || tk.TeamID != "int" || tk.TeamKey != "INT" || tk.StateID != "s-b" ||
		tk.StateName != "Backlog" || tk.StateType != model.StateBacklog || tk.AssigneeID != "u-ada" ||
		tk.Priority != 1 || tk.Current.Labels[0].Name != "Bug" || tk.Current.CycleID != "cy" {
		t.Fatalf("ticket = %+v", tk)
	}
}

func TestStartingAnActionOverARunStillLoadingSaysThatRunWasCancelled(t *testing.T) {
	m := New(t.Context(), Options{Config: testConfig(t, "")})
	m.run = &run{action: action.Action{Slug: "blocked"}, waiting: waitLabels}
	// No tab, so the status picker opens nothing and leaves the footer be.
	m.startAction("status")
	if m.run != nil {
		t.Fatal("the run is still there")
	}
	if m.status.Text != "blocked: cancelled" {
		t.Fatalf("status = %q", m.status.Text)
	}
}

func TestAPlanWithNothingToChangeSendsNoUpdate(t *testing.T) {
	if !(model.Changes{}).Empty() {
		t.Error("no changes isn't empty")
	}
	for _, c := range []model.Changes{
		{ClearCycle: true},
		{Assignee: &model.AssigneeChange{Clear: true}},
		{RemoveLabelIDs: []string{"l"}},
	} {
		if c.Empty() {
			t.Errorf("%+v is empty", c)
		}
	}
}

func TestTabsMatchBySource(t *testing.T) {
	if myIssues != (model.Source{Kind: model.SourceMyIssues}) {
		t.Error("my issues")
	}
	if (model.Source{Kind: model.SourceView, ID: "a"}) != (model.Source{Kind: model.SourceView, ID: "a"}) {
		t.Error("same view")
	}
	if (model.Source{Kind: model.SourceView, ID: "a"}) == (model.Source{Kind: model.SourceProject, ID: "a"}) {
		t.Error("a view isn't a project")
	}
}

// ------------------------------------------------------------ drawing

// drawn is the app's frame at w×h, as plain text rows.
func drawn(m *Model, w, h int) []string {
	m.width, m.height = w, h
	m.layout()
	s := newScreen(w, h)
	m.drawOverlay(s)
	return strings.Split(ansi.Strip(s.render()), "\n")
}

func anyRowHas(rows []string, needle string) bool {
	for _, r := range rows {
		if strings.Contains(r, needle) {
			return true
		}
	}
	return false
}

// uiConfig is the drawing tests' config: one action, plus the defaults.
func uiConfig(t *testing.T) config.Config {
	t.Helper()
	cfg, err := config.Parse(`
[[actions]]
slug = "misrouted"
steps = [{ ask = "team" }, { add_labels = ["Misrouted"] }]
`, "config.toml")
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func TestMenuShowsASearchBoxThenEachActionsSlugAndDescription(t *testing.T) {
	m := New(t.Context(), Options{Config: uiConfig(t)})
	m.mode = modeMenu

	rows := drawn(m, 60, 24)
	for _, want := range []string{"│ ›", "assign…", "misrouted", "team…, + Misrouted", "open {{url}}", "│   ───────"} {
		if !anyRowHas(rows, want) {
			t.Fatalf("menu lacks %q:\n%s", want, strings.Join(rows, "\n"))
		}
	}

	// Typing narrows the list, best match first, with no divider.
	m.input.SetValue("msr")
	rows = drawn(m, 60, 24)
	// Nothing is bound to misrouted, so its place in the key column is blank.
	if !anyRowHas(rows, "▌     misrouted") || anyRowHas(rows, "assign…") || anyRowHas(rows, "│   ───────") {
		t.Fatalf("narrowed menu:\n%s", strings.Join(rows, "\n"))
	}

	m.input.SetValue("msrzzz")
	if rows = drawn(m, 60, 24); !anyRowHas(rows, "No match.") {
		t.Fatalf("no match:\n%s", strings.Join(rows, "\n"))
	}
}

func TestSummaryBoxShowsThePlan(t *testing.T) {
	m := New(t.Context(), Options{Config: uiConfig(t)})
	m.run = &run{
		ticket: resolve.Ticket{Identifier: "PMS-1"},
		plan:   &resolve.Plan{Summary: []string{"team → INT", "+ label Misrouted"}},
	}
	m.mode = modeSummary
	if rows := drawn(m, 60, 24); !anyRowHas(rows, "PMS-1: team → INT · + label Misrouted") {
		t.Fatalf("summary:\n%s", strings.Join(rows, "\n"))
	}
}

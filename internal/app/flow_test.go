package app

// Tests that drive the app through Update, like a user would.

import (
	"bytes"
	"errors"
	"image"
	"image/png"
	"os"
	"os/exec"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/upsertco/mash/internal/linear"
	"github.com/upsertco/mash/internal/model"
)

func TestTheListLoadsAndTheSelectionMoves(t *testing.T) {
	h := loaded(t, testConfig(t, ""), issue(1, "First thing"), issue(2, "Second thing"), issue(3, "Third thing"))
	h.wantScreen(" 1 My Issues (3) ")
	h.wantScreen("▌ PMS-1")
	h.wantScreen("sort: Linear order (s)")
	h.keys("j")
	h.wantScreen("▌ PMS-2")
	h.keys("G")
	h.wantScreen("▌ PMS-3")
	h.keys("g", "k")
	h.wantScreen("▌ PMS-1")
	h.send(tea.MouseWheelMsg{Button: tea.MouseWheelDown})
	h.wantScreen("▌ PMS-2")
	h.wantScreen(" / filter ")
}

func TestAStaleRefreshIsIgnored(t *testing.T) {
	h := loaded(t, testConfig(t, ""), issue(1, "Old"))
	tab := h.m.activeTab()
	gen := tab.generation
	h.m.reload(h.m.active) // a newer refresh is on its way
	h.m.pending = nil
	h.send(fetchedMsg{source: myIssues, generation: gen, issues: linear.IssuesResult{Issues: []model.Issue{issue(9, "Stale")}}})
	h.wantNotScreen("Stale")
	h.send(fetchedMsg{source: myIssues, generation: tab.generation, issues: linear.IssuesResult{Issues: []model.Issue{issue(2, "Fresh")}}})
	h.wantScreen("Fresh")
}

func TestAFailedRefreshKeepsTheIssuesOnScreen(t *testing.T) {
	h := loaded(t, testConfig(t, ""), issue(1, "Kept"))
	h.client.issuesErr = errors.New("HTTP 500")
	h.keys("r")
	h.wantScreen("Kept")
	h.wantStatus("couldn't refresh My Issues: HTTP 500")
	// An error stays until the next key.
	h.keys("j")
	h.wantNotScreen("HTTP 500")
}

func TestFilteringNarrowsAndEscClears(t *testing.T) {
	h := loaded(t, testConfig(t, ""), issue(1, "Apples"), issue(2, "Bananas"))
	h.keys("/")
	h.typeText("ban")
	h.wantScreen("/ ban")
	h.wantScreen("(1/2)")
	h.wantNotScreen("Apples")
	h.keys("enter")
	h.wantNotScreen("Apples")
	h.keys("esc")
	h.wantScreen("Apples")
	h.keys("/")
	h.typeText("zzz")
	h.wantScreen(`No issues match "zzz".`)
}

func TestTheRefreshTimerRefreshesOnlyWhenCurrent(t *testing.T) {
	h := loaded(t, testConfig(t, ""), issue(1, "A"))
	before := h.client.called("Issues")
	h.send(refreshDueMsg{id: h.m.refreshID - 1}) // replaced by a later restart
	if h.client.called("Issues") != before {
		t.Fatal("an old timer refreshed")
	}
	fire[refreshDueMsg](h)
	if h.client.called("Issues") != before+1 {
		t.Fatal("the current timer didn't refresh")
	}
}

func TestQuitting(t *testing.T) {
	h := loaded(t, testConfig(t, ""), issue(1, "A"))
	if h.m.UserQuit() {
		t.Fatal("the user hasn't quit yet")
	}
	h.keys("q")
	if !h.quit {
		t.Fatal("q didn't quit")
	}
	if h.m.ctx.Err() == nil {
		t.Fatal("background work wasn't cancelled")
	}
	if !h.m.UserQuit() {
		t.Fatal("q wasn't the user quitting")
	}
}

func TestHelpShowsKeysAndBindingsAndAnyKeyClosesIt(t *testing.T) {
	h := loaded(t, testConfig(t, ""), issue(1, "A"))
	h.send(tea.WindowSizeMsg{Width: 120, Height: 40})
	h.keys("?")
	h.wantScreen("Keys")
	h.wantScreen("ctrl+b        → blocked")
	h.keys("x")
	h.wantNotScreen("Keybindings")
}

func TestAssigningSendsTheChangeAndRefreshes(t *testing.T) {
	h := loaded(t, testConfig(t, ""), issue(1, "A"))
	h.keys("a")
	h.wantScreen(" Assign PMS-1 ")
	// The cursor starts on Me.
	h.wantScreen("▌  Me")
	before := h.client.called("Issues")
	h.keys("enter")
	if len(h.client.assigned) != 1 || h.client.assigned[0] != "u1 me" {
		t.Fatalf("assigned = %v", h.client.assigned)
	}
	h.wantStatus("Assigned PMS-1 to you")
	if h.client.called("Issues") != before+1 {
		t.Fatal("no refresh after the change")
	}
}

func TestPickingTheCurrentStatusSendsNothing(t *testing.T) {
	h := loaded(t, testConfig(t, ""), issue(1, "A"))
	h.keys("S")
	h.wantScreen(" Status of PMS-1 ")
	h.wantScreen("now")
	h.keys("enter")
	h.wantStatus("PMS-1 is already Triage")
	if len(h.client.moved) != 0 {
		t.Fatal("sent a move")
	}
	h.keys("S")
	h.typeText("blo")
	h.keys("enter")
	if len(h.client.moved) != 1 || h.client.moved[0] != "u1 s-blocked" {
		t.Fatalf("moved = %v", h.client.moved)
	}
	h.wantStatus("PMS-1 → Blocked")
}

func TestAQuietActionAppliesWithoutASummary(t *testing.T) {
	h := loaded(t, testConfig(t, ""), issue(1, "A"))
	h.client.now = model.IssueNow{TeamID: "pms", TeamKey: "PMS", StateID: "s-triage", StateName: "Triage", StateType: model.StateTriage}
	h.keys("ctrl+b")
	if len(h.client.applied) != 1 {
		t.Fatalf("applied %d times; status %q", len(h.client.applied), h.m.status.Text)
	}
	ch := h.client.applied[0]
	if ch.StateID == nil || *ch.StateID != "s-blocked" || len(ch.AddLabelIDs) != 1 || ch.AddLabelIDs[0] != "l-other" {
		t.Fatalf("changes = %+v", ch)
	}
	if !strings.HasPrefix(h.m.status.Text, "✓ blocked: PMS-1: ") {
		t.Fatalf("status = %q", h.m.status.Text)
	}
}

func TestAPickerThatDataOpenedIgnoresAQuickEnterAndTheSummaryToo(t *testing.T) {
	h := loaded(t, testConfig(t, ""), issue(1, "A"))
	h.client.now = model.IssueNow{TeamID: "pms", TeamKey: "PMS", StateID: "s-triage", StateName: "Triage", StateType: model.StateTriage}
	h.client.teams = []model.Team{{ID: "pms", Key: "PMS", Name: "PMS"}, {ID: "int", Key: "INT", Name: "Integrations"}}
	h.client.choices["int"] = model.TeamChoices{
		States: []model.State{{ID: "i-triage", Name: "Triage", Type: model.StateTriage}},
		Labels: []model.Label{{ID: "i-mis", Name: "Misrouted"}},
	}
	h.keys("space")
	h.typeText("misrouted")
	h.keys("enter")
	// The team question opened when the teams arrived: data, not a key.
	if h.m.mode != modePick || h.m.pick == nil || !h.m.pick.forRun {
		t.Fatalf("mode %v, status %q", h.m.mode, h.m.status.Text)
	}
	h.typeText("integ")
	h.keys("enter")
	if h.m.mode != modePick {
		t.Fatal("a quick enter answered the picker")
	}
	h.clock = h.clock.Add(time.Second)
	h.keys("enter")
	if h.m.mode != modeSummary {
		t.Fatalf("mode %v, status %q", h.m.mode, h.m.status.Text)
	}
	h.wantScreen(" Apply? ")
	h.wantScreen("PMS-1: ")
	// The summary always ignores a quick enter.
	h.keys("enter")
	if len(h.client.applied) != 0 {
		t.Fatal("a quick enter applied the summary")
	}
	h.clock = h.clock.Add(time.Second)
	h.keys("enter")
	if len(h.client.applied) != 1 || *h.client.applied[0].TeamID != "int" {
		t.Fatalf("applied = %+v", h.client.applied)
	}
}

func TestTMovesTheIssueToAPickedTeam(t *testing.T) {
	h := loaded(t, testConfig(t, ""), issue(1, "A"))
	h.client.now = model.IssueNow{TeamID: "pms", TeamKey: "PMS", StateID: "s-triage", StateName: "Triage", StateType: model.StateTriage}
	h.client.teams = []model.Team{{ID: "pms", Key: "PMS", Name: "PMS"}, {ID: "int", Key: "INT", Name: "Integrations"}}
	h.client.choices["int"] = model.TeamChoices{
		States: []model.State{{ID: "i-triage", Name: "Triage", Type: model.StateTriage}},
	}
	h.keys("T")
	if h.m.mode != modePick || h.m.pick == nil || !h.m.pick.forRun {
		t.Fatalf("mode %v, status %q", h.m.mode, h.m.status.Text)
	}
	h.clock = h.clock.Add(time.Second)
	h.typeText("integ")
	h.keys("enter")
	h.clock = h.clock.Add(time.Second)
	if h.m.mode != modeSummary {
		t.Fatalf("mode %v, status %q", h.m.mode, h.m.status.Text)
	}
	h.wantScreen("team → INT")
	h.keys("enter")
	if len(h.client.applied) != 1 || *h.client.applied[0].TeamID != "int" || len(h.client.applied[0].AddLabelIDs) != 0 {
		t.Fatalf("applied = %+v", h.client.applied)
	}
	if !strings.HasPrefix(h.m.status.Text, "✓ team: PMS-1") {
		t.Fatalf("status = %q", h.m.status.Text)
	}
}

func TestTeamIsInTheMenu(t *testing.T) {
	h := loaded(t, testConfig(t, ""), issue(1, "A"))
	h.keys("space")
	h.wantScreen("team…")
}

// findLabels is the search box's list, by identifier.
func (h *harness) findLabels() []string {
	list, _ := h.m.findView()
	var out []string
	for _, is := range list {
		out = append(out, is.Identifier)
	}
	return out
}

func TestFSearchesLocallyThenTheWorkspace(t *testing.T) {
	h := loaded(t, testConfig(t, ""), issue(1, "Arrivals report broke"), issue(2, "Other thing"))
	far := issue(900, "Arrival reports for Agilysys")
	far.Identifier = "INT-900"
	h.client.issues[model.Source{Kind: model.SourceSearch, ID: "arvrep"}] = linear.IssuesResult{Issues: []model.Issue{far}}
	h.keys("F")
	h.wantScreen(" Search Linear ")
	h.typeText("arvrep")
	// What mash has, fuzzily, straight away; Linear once typing pauses.
	if got := h.findLabels(); !slices.Equal(got, []string{"PMS-1"}) {
		t.Fatalf("before = %v", got)
	}
	h.wantScreen("Searching Linear…")
	if h.client.called("Issues arvrep") != 0 {
		t.Fatal("asked Linear before typing paused")
	}
	fire[findDueMsg](h)
	if got := h.findLabels(); !slices.Equal(got, []string{"PMS-1", "INT-900"}) {
		t.Fatalf("after = %v", got)
	}
	h.wantScreen("INT-900  Arrival reports for Agilysys")
	// Enter reads it full screen, in no tab; esc goes back to the list.
	tabs := len(h.m.tabs)
	h.keys("down", "enter")
	if !h.m.fullscreen || h.m.peek == nil || h.m.peek.Identifier != "INT-900" || len(h.m.tabs) != tabs {
		t.Fatalf("peek = %+v, fullscreen %v", h.m.peek, h.m.fullscreen)
	}
	h.wantScreen("Arrival reports for Agilysys")
	if is, _ := h.m.selected(); is.Identifier != "INT-900" {
		t.Fatalf("keys act on %s", is.Identifier)
	}
	h.keys("esc")
	if h.m.fullscreen || h.m.peek != nil {
		t.Fatal("esc didn't go back to the list")
	}
	if is, _ := h.m.selected(); is.Identifier != "PMS-1" {
		t.Fatalf("selected %s", is.Identifier)
	}
}

func TestFFindsIssuesByID(t *testing.T) {
	h := loaded(t, testConfig(t, ""), issue(1, "A"), issue(11701, "Here already"))
	far := issue(117, "Far away")
	h.client.issues[model.Source{Kind: model.SourceIssue, ID: "PMS-117"}] = linear.IssuesResult{Issues: []model.Issue{far}}
	h.keys("F")
	// A bare number means one on your team; it goes first.
	h.typeText("117")
	fire[findDueMsg](h)
	if got := h.findLabels(); len(got) == 0 || got[0] != "PMS-117" {
		t.Fatalf("117 = %v", got)
	}
	// A typed identifier, any case, is that issue; one mash has needs no wait.
	h.keys("ctrl+u")
	h.typeText("pms-11701")
	if got := h.findLabels(); len(got) == 0 || got[0] != "PMS-11701" {
		t.Fatalf("pms-11701 = %v", got)
	}
	// One that doesn't exist finds nothing, quietly.
	h.keys("ctrl+u")
	h.typeText("XYZ-404")
	fire[findDueMsg](h)
	h.wantScreen("Nothing matches.")
	h.keys("esc")
	if h.m.mode != modeNormal || h.m.find != nil {
		t.Fatal("esc didn't close the box")
	}
}

func TestAChangeToAPeekedIssueShowsInIt(t *testing.T) {
	h := loaded(t, testConfig(t, ""), issue(1, "A"))
	far := issue(117, "Far away")
	h.client.issues[model.Source{Kind: model.SourceIssue, ID: "PMS-117"}] = linear.IssuesResult{Issues: []model.Issue{far}}
	moved := far
	moved.Status = "Todo"
	h.client.issues[model.Source{Kind: model.SourceIssue, ID: "u117"}] = linear.IssuesResult{Issues: []model.Issue{moved}}
	h.keys("F")
	h.typeText("PMS-117")
	fire[findDueMsg](h)
	h.keys("enter")
	h.keys("r")
	if h.m.peek == nil || h.m.peek.Status != "Todo" {
		t.Fatalf("peek = %+v", h.m.peek)
	}
	// Switching tabs leaves it.
	h.keys("]")
	if h.m.peek != nil {
		t.Fatal("still peeking after switching tabs")
	}
}

func TestEscOnARunsPickerCancelsTheAction(t *testing.T) {
	h := loaded(t, testConfig(t, ""), issue(1, "A"))
	h.client.now = model.IssueNow{TeamID: "pms", StateID: "s-triage"}
	h.client.teams = []model.Team{{ID: "pms", Key: "PMS", Name: "PMS"}, {ID: "int", Key: "INT", Name: "Integrations"}}
	h.m.startAction("misrouted")
	h.run(h.m.flush())
	h.send(tea.WindowSizeMsg{Width: 120, Height: 30})
	h.keys("esc")
	if h.m.run != nil || h.m.mode != modeNormal {
		t.Fatal("still running")
	}
	h.wantStatus("misrouted: cancelled; nothing changed")
}

// A run still loading mustn't pop its picker over a box you opened since:
// opening the menu cancels it, and its late answer is ignored by run id.
func TestALoadingActionDoesntTakeOverAnotherBox(t *testing.T) {
	h := loaded(t, testConfig(t, ""), issue(1, "A"))
	h.m.startAction("blocked")
	pending := h.m.flush() // the labels fetch, held back
	if h.m.run == nil || h.m.run.waiting != waitLabels {
		t.Fatal("not waiting for labels")
	}
	h.keys("space")
	h.wantStatus("blocked: cancelled")
	if h.m.run != nil {
		t.Fatal("the run survived")
	}
	h.run(pending)
	if h.m.mode != modeMenu {
		t.Fatalf("mode = %v", h.m.mode)
	}
	if len(h.client.applied) != 0 {
		t.Fatal("applied")
	}
}

func TestAnUnknownActionSaysSo(t *testing.T) {
	h := loaded(t, testConfig(t, ""), issue(1, "A"))
	h.m.startAction("nope")
	h.wantStatus(`no action named "nope"`)
}

func TestActionsNeedAnIssue(t *testing.T) {
	h := loaded(t, testConfig(t, ""))
	h.keys("space")
	h.wantStatus("no issue selected")
	h.wantScreen("No issues.")
}

func TestRunShellReportsTheLastLineOrHowItEnded(t *testing.T) {
	env := []string{"PATH=/usr/bin:/bin", "X=y"}
	if why := runShell(t.Context(), `test "$X" = y`, env); why != "" {
		t.Fatalf("ok command: %q", why)
	}
	if why := runShell(t.Context(), "echo out; echo first >&2; echo boom >&2; exit 3", env); why != "boom" {
		t.Fatalf("stderr: %q", why)
	}
	if why := runShell(t.Context(), "echo only-out; exit 1", env); why != "only-out" {
		t.Fatalf("stdout: %q", why)
	}
	if why := runShell(t.Context(), "exit 4", env); why != "exited with code 4" {
		t.Fatalf("code: %q", why)
	}
	if why := runShell(t.Context(), "kill -9 $$", env); why != "killed by a signal" {
		t.Fatalf("signal: %q", why)
	}
}

func TestACommandActionRunsWithTheIssueInItsEnvironment(t *testing.T) {
	out := t.TempDir() + "/out"
	cfg := testConfig(t, `
[[actions]]
slug = "note"
command = "printf %s \"$LINEAR_ISSUE_ID\" > `+out+`"

[[actions]]
slug = "fail"
command = "echo nope >&2; exit 1"
`)
	h := loaded(t, cfg, issue(7, "A"))
	h.m.startAction("note")
	h.run(h.m.flush())
	if b, _ := os.ReadFile(out); string(b) != "PMS-7" {
		t.Fatalf("wrote %q", b)
	}
	h.wantStatus("✓ note")
	h.m.startAction("fail")
	h.run(h.m.flush())
	h.wantStatus("✗ fail: nope")
}

// ------------------------------------------------------------ preview

func withComments() model.Activity {
	return model.Activity{
		ViewerID: "me",
		Entries: []model.Entry{
			{At: "2026-11-08T10:00:00.000Z", Actor: "ada", Comment: &model.Comment{ID: "c1", AuthorID: "ada", Body: "First comment"}},
			{At: "2026-11-08T11:00:00.000Z", Actor: "drew", Comment: &model.Comment{ID: "c2", AuthorID: "me", Body: "A reply", Reply: true,
				Reactions: []model.Reaction{{ID: "r1", Emoji: "+1", UserID: "me"}}}},
		},
	}
}

// reading opens issue 1 full screen with its activity loaded.
func reading(t *testing.T, cfg string) *harness {
	t.Helper()
	is := issue(1, "Readable title")
	is.Description = "Some **bold** description."
	h := loaded(t, testConfig(t, cfg), is)
	h.client.activity = map[string]model.Activity{"u1": withComments()}
	h.keys("enter")
	fire[activityDueMsg](h)
	return h
}

func TestEnterReadsTheIssueFullScreenAndFetchesItsActivityOnceSettled(t *testing.T) {
	h := loaded(t, testConfig(t, ""), issue(1, "Readable title"))
	h.client.activity = map[string]model.Activity{"u1": withComments()}
	h.keys("enter")
	h.wantScreen("Readable title")
	h.wantScreen(" esc back to list ")
	if h.client.called("Activity") != 0 {
		t.Fatal("fetched before the selection settled")
	}
	fire[activityDueMsg](h)
	if h.client.called("Activity") != 1 {
		t.Fatal("didn't fetch the activity")
	}
	h.wantScreen("First comment")
	h.keys("esc")
	h.wantScreen(" / filter ")
}

func TestTheActivityShowsOnlyTheEventsConfigNames(t *testing.T) {
	changes := model.Activity{Entries: append([]model.Entry{
		{At: "2026-11-08T09:00:00.000Z", Actor: "ada", Change: &model.Change{Event: model.EventCreated}},
		{At: "2026-11-08T09:10:00.000Z", Actor: "ada", Change: &model.Change{Event: model.EventLabels, Added: []string{"Bug"}}},
		{At: "2026-11-08T09:20:00.000Z", Actor: "ada", Change: &model.Change{Event: model.EventTitle, To: "Renamed"}},
	}, withComments().Entries...)}
	for _, tc := range []struct {
		cfg       string
		want, not []string
	}{
		// The default leaves title changes out.
		{"", []string{"ada created it", "ada added label Bug"}, []string{"renamed it"}},
		{`activity = ["title"]` + "\n", []string{"ada renamed it to “Renamed”"}, []string{"created it", "added label"}},
		{"activity = []\n", nil, []string{"created it", "added label", "renamed it"}},
	} {
		h := loaded(t, testConfig(t, tc.cfg), issue(1, "Readable title"))
		h.client.activity = map[string]model.Activity{"u1": changes}
		h.keys("enter")
		fire[activityDueMsg](h)
		h.wantScreen("First comment") // comments always show
		for _, s := range tc.want {
			h.wantScreen(s)
		}
		for _, s := range tc.not {
			h.wantNotScreen(s)
		}
	}
}

func TestAnActivityWaitForAnIssueYouMovedPastIsIgnored(t *testing.T) {
	h := loaded(t, testConfig(t, "show_preview = true\n"), issue(1, "A"), issue(2, "B"))
	h.send(tea.WindowSizeMsg{Width: 120, Height: 30})
	h.keys("j")
	fire[activityDueMsg](h) // the wait for issue 1 is stale; issue 2's is current
	if h.client.called("Activity u1") != 0 || h.client.called("Activity u2") != 1 {
		t.Fatalf("calls = %v", h.client.calls)
	}
}

func TestThePreviewScrollIsClampedAndResetForAnotherIssue(t *testing.T) {
	h := reading(t, "")
	h.keys("G")
	top := h.m.preview.doc.MaxScroll(h.m.previewContent(mustPane(t, h)).h)
	if h.m.preview.scroll != top {
		t.Fatalf("scroll %d, want the bottom %d", h.m.preview.scroll, top)
	}
	h.keys("g")
	if h.m.preview.scroll != 0 {
		t.Fatal("g didn't go to the top")
	}
}

func mustPane(t *testing.T, h *harness) rect {
	t.Helper()
	p, ok := h.m.previewPane()
	if !ok {
		t.Fatal("no preview")
	}
	return p
}

func TestReactingAddsOrTakesBack(t *testing.T) {
	h := reading(t, "")
	h.keys("e")
	if h.m.mode != modeReact {
		t.Fatalf("mode %v, status %q", h.m.mode, h.m.status.Text)
	}
	h.wantScreen(" React ")
	h.wantScreen("highlighted = yours")
	// The newest comment on screen is picked: the reply, already +1'd by you.
	if h.m.reactTarget != 1 {
		t.Fatalf("target %d", h.m.reactTarget)
	}
	h.keys("1")
	if len(h.client.reacts) != 1 || h.client.reacts[0] != "-r1" {
		t.Fatalf("reacts = %v", h.client.reacts)
	}
	h.wantStatus("👍 taken back")
	h.keys("e", "k", "l", "enter")
	if len(h.client.reacts) != 2 || h.client.reacts[1] != "c1 heart" {
		t.Fatalf("reacts = %v", h.client.reacts)
	}
}

func TestNoReactionsConfigured(t *testing.T) {
	h := reading(t, "reactions = []\n")
	h.keys("e")
	h.wantStatus("no reactions set up (see reactions in the config)")
}

// writeEditor plays the editor: writes text into the file it was given,
// then quits with err.
func (h *harness) writeEditor(text string, err error) {
	h.t.Helper()
	if len(h.editor) == 0 {
		h.t.Fatal("the editor didn't open")
	}
	e := h.editor[len(h.editor)-1]
	h.editor = h.editor[:len(h.editor)-1]
	path := e.cmd.Args[len(e.cmd.Args)-1]
	if text != "" {
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			h.t.Fatal(err)
		}
	}
	h.send(e.done(err))
	if _, statErr := os.Stat(path); statErr == nil {
		h.t.Fatal("the comment file was left behind")
	}
}

// boxText is what's in the comment box.
func (h *harness) boxText() string {
	h.t.Helper()
	if h.m.compose == nil || h.m.mode != modeCompose {
		h.t.Fatalf("the comment box isn't open (mode %v, status %q)", h.m.mode, h.m.status.Text)
	}
	return h.m.compose.area.Value()
}

func TestACommentIsWrittenInTheBoxAndPosted(t *testing.T) {
	h := loaded(t, testConfig(t, ""), issue(1, "A"))
	h.keys("c")
	h.wantScreen(" Comment · PMS-1 ")
	h.wantScreen(" ctrl+enter post ")
	// Enter is a new line; ctrl+enter posts.
	h.typeText("Looks")
	h.keys("enter")
	h.typeText("good")
	if got := h.boxText(); got != "Looks\ngood" {
		t.Fatalf("box = %q", got)
	}
	h.wantScreen("Looks")
	// Esc asks first; y keeps it as a draft, which c opens again.
	h.keys("esc")
	h.wantScreen("Save this as a draft?")
	h.wantScreen("· save as a draft?")
	h.keys("y")
	h.wantStatus("draft kept; c opens it again")
	h.keys("c")
	if got := h.boxText(); got != "Looks\ngood" {
		t.Fatalf("the draft wasn't kept: %q", got)
	}
	h.keys("ctrl+enter")
	if len(h.client.comments) != 1 || h.client.comments[0] != "u1||Looks\ngood" {
		t.Fatalf("comments = %v", h.client.comments)
	}
	h.wantStatus("Commented on PMS-1")
	if _, ok := h.m.drafts["u1"]; ok {
		t.Fatal("the posted draft is still kept")
	}
	// ctrl+s posts too, for terminals that send ctrl+enter as enter.
	h.keys("c")
	h.typeText("Again")
	h.keys("ctrl+s")
	if len(h.client.comments) != 2 {
		t.Fatalf("comments = %v", h.client.comments)
	}
}

func TestEscAsksBeforeKeepingADraft(t *testing.T) {
	h := loaded(t, testConfig(t, ""), issue(1, "A"))
	h.keys("c")
	h.typeText("Not this")
	// Esc asks; esc again goes back to writing, and other keys do nothing.
	h.keys("esc")
	if !h.m.compose.closing {
		t.Fatal("esc closed the box without asking")
	}
	h.keys("x", "esc")
	if h.m.mode != modeCompose || h.m.compose.closing {
		t.Fatal("esc didn't go back to writing")
	}
	if got := h.boxText(); got != "Not this" {
		t.Fatalf("box = %q", got)
	}
	h.wantScreen(" esc close")
	// Enter keeps it, like y.
	h.keys("esc", "enter")
	h.wantStatus("draft kept; c opens it again")
	// n drops it, and the draft it was opened from.
	h.keys("c")
	if got := h.boxText(); got != "Not this" {
		t.Fatalf("the draft wasn't kept: %q", got)
	}
	h.keys("esc", "n")
	h.wantStatus("draft discarded")
	if _, ok := h.m.drafts["u1"]; ok || h.m.mode != modeNormal {
		t.Fatal("n kept the draft, or left the box open")
	}
	h.keys("c")
	if got := h.boxText(); got != "" {
		t.Fatalf("box = %q after discarding", got)
	}
}

func TestAnEmptyBoxPostsNothing(t *testing.T) {
	h := loaded(t, testConfig(t, ""), issue(1, "A"))
	h.keys("c")
	h.typeText("  ")
	h.keys("ctrl+enter")
	h.wantStatus("nothing written yet")
	h.wantScreen(" nothing written yet")
	if len(h.client.comments) != 0 || h.m.mode != modeCompose {
		t.Fatal("posted, or closed the box")
	}
	// Closing a box with nothing in it keeps no draft.
	h.keys("esc")
	if _, ok := h.m.drafts["u1"]; ok || h.m.mode != modeNormal {
		t.Fatal("kept an empty draft")
	}
}

func TestCtrlEMovesTheTextToTheEditorAndBack(t *testing.T) {
	h := loaded(t, testConfig(t, ""), issue(1, "A"))
	h.keys("c")
	h.typeText("Start")
	h.keys("ctrl+e")
	file, _ := os.ReadFile(h.editor[0].cmd.Args[len(h.editor[0].cmd.Args)-1])
	if !strings.HasPrefix(string(file), "Start") || !strings.Contains(string(file), `Comment on PMS-1 "A"`) {
		t.Fatalf("file = %q", file)
	}
	if got := h.editor[0].cmd.Args[2]; got != `true "$1"` {
		t.Fatalf("script = %q", got)
	}
	h.writeEditor("Start and more\n\n<!-- mash: the note -->\n", nil)
	if got := h.boxText(); got != "Start and more" {
		t.Fatalf("box = %q", got)
	}
	// An editor that fails leaves the box as it was.
	h.keys("ctrl+e")
	h.writeEditor("text", exec.Command("/bin/sh", "-c", "exit 1").Run())
	h.wantStatus("the editor quit with an error, so the text is as it was")
	h.keys("ctrl+e")
	h.writeEditor("", errors.New("no such editor"))
	h.wantStatus("couldn't open your editor: no such editor")
	if got := h.boxText(); got != "Start and more" {
		t.Fatalf("box = %q", got)
	}
}

func TestAReplyShowsTheCommentAndMentionsItsAuthor(t *testing.T) {
	h := reading(t, "")
	h.keys("R")
	if h.m.mode != modeReply {
		t.Fatalf("mode %v, status %q", h.m.mode, h.m.status.Text)
	}
	h.wantScreen(" enter reply to it ")
	// R starts on the last comment, yours; ada's is the one above.
	h.keys("k", "enter")
	h.wantScreen(" Reply · PMS-1 ")
	h.wantScreen("ada · 1d ago")
	if got := h.boxText(); got != "@ada " {
		t.Fatalf("box = %q", got)
	}
	// Closed untouched, it isn't kept as a draft.
	h.keys("esc")
	if _, ok := h.m.drafts["u1/c1"]; ok || strings.Contains(h.m.status.Text, "draft kept") {
		t.Fatalf("kept the mention alone as a draft: %q", h.m.status.Text)
	}
	h.keys("R", "k", "enter")
	h.typeText("me too")
	h.keys("ctrl+enter")
	want := "u1|c1|https://linear.app/x/profiles/ada me too"
	if len(h.client.comments) != 1 || h.client.comments[0] != want {
		t.Fatalf("comments = %v", h.client.comments)
	}
	h.wantStatus("Replied on PMS-1")
}

func TestAReplyToYourOwnCommentMentionsNobody(t *testing.T) {
	h := reading(t, "")
	h.keys("R", "enter")
	if got := h.boxText(); got != "" {
		t.Fatalf("box = %q", got)
	}
	// The reply's thread is c1's.
	h.typeText("x")
	h.keys("ctrl+enter")
	if len(h.client.comments) != 1 || h.client.comments[0] != "u1|c1|x" {
		t.Fatalf("comments = %v", h.client.comments)
	}
}

func TestTheQuoteShowsMentionsAsHandles(t *testing.T) {
	h := reading(t, "")
	act := withComments()
	act.Entries[0].Comment.Body = "ping https://linear.app/x/profiles/drew about it"
	h.client.activity["u1"] = act
	h.keys("r")
	h.keys("R", "k", "enter")
	h.wantScreen("│ ping @drew about it")
	if strings.Contains(h.screen(), "profiles") {
		t.Fatal("a profile link shows as a link")
	}
}

func TestTheQuoteIsRenderedQuietly(t *testing.T) {
	h := reading(t, "")
	act := withComments()
	act.Entries[0].Comment.Body = "**Summary:** fixed, thanks https://linear.app/x/profiles/drew\n\n- one\n- two"
	h.client.activity["u1"] = act
	h.keys("r")
	h.keys("R", "k", "enter")
	_, w := h.m.composeGeometry()
	var plain []string
	for _, l := range h.m.quoteLines(w) {
		plain = append(plain, ansi.Strip(l))
	}
	got := strings.Join(plain, "\n")
	for _, want := range []string{"ada · 1d ago", "Summary: fixed, thanks @drew", "• one"} {
		if !strings.Contains(got, want) {
			t.Errorf("quote lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(got, "**") {
		t.Errorf("raw Markdown in the quote:\n%s", got)
	}
	// Darker text, the mention bright.
	body := h.m.quoteLines(w)[1]
	if !strings.Contains(body, "38;5;242m") || !strings.Contains(body, "1m@drew") {
		t.Errorf("quote line = %q", body)
	}
}

func TestABareNumberPostsAsAnIssueOnThisTeam(t *testing.T) {
	h := loaded(t, testConfig(t, ""), issue(1, "A"))
	h.keys("c")
	h.typeText("dup of #11701 ")
	h.keys("esc") // the list for #11701
	h.typeText("and #1 thing")
	h.keys("ctrl+r")
	h.wantScreen("dup of PMS-11701 and #1 thing")
	h.keys("ctrl+enter")
	if len(h.client.comments) != 1 || h.client.comments[0] != "u1||dup of PMS-11701 and #1 thing" {
		t.Fatalf("comments = %v", h.client.comments)
	}
}

func TestTheBoxsKeysFitAnEightyColumnTerminal(t *testing.T) {
	h := loaded(t, testConfig(t, ""), issue(1, "A"))
	h.send(tea.WindowSizeMsg{Width: 80, Height: 24})
	h.keys("c")
	h.wantScreen(" esc close")
}

func TestCtrlRPreviewsTheComment(t *testing.T) {
	h := loaded(t, testConfig(t, ""), issue(1, "A"))
	h.keys("c")
	h.typeText("**hi** @ada and @zed")
	h.keys("ctrl+r")
	h.wantScreen(" Comment · PMS-1 · preview ")
	h.wantScreen("hi @ada and @zed")
	h.wantScreen(" esc/ctrl+r back to writing ")
	// Only someone it will mention is bold.
	_, w := h.m.composeGeometry()
	line := strings.Join(h.m.previewLines(w), "")
	if !strings.Contains(line, "1m@ada") || strings.Contains(line, "1m@zed") {
		t.Errorf("preview = %q", line)
	}
	// esc goes back to writing, not away.
	h.keys("esc")
	if h.m.mode != modeCompose || h.m.compose.previewing {
		t.Fatal("esc didn't go back to writing")
	}
	// Typing goes back to writing, and types.
	h.keys("ctrl+r")
	h.typeText("!")
	if got := h.boxText(); got != "**hi** @ada and @zed!" || h.m.compose.previewing {
		t.Fatalf("box = %q", got)
	}
	// It posts from the preview.
	h.keys("ctrl+r", "ctrl+enter")
	if len(h.client.comments) != 1 || !strings.HasPrefix(h.client.comments[0], "u1||**hi** https://linear.app/x/profiles/ada") {
		t.Fatalf("comments = %v", h.client.comments)
	}
}

func TestAtListsPeopleAndTabInsertsOne(t *testing.T) {
	h := loaded(t, testConfig(t, ""), issue(1, "A"))
	h.keys("c")
	h.typeText("hi @")
	h.wantScreen("drew  Drew Me")
	h.wantScreen("ada  Ada Lovelace")
	h.typeText("lov")
	if list, _ := h.m.suggestions(); len(list) != 1 || list[0].label != "ada" {
		t.Fatalf("list = %+v", list)
	}
	h.keys("tab")
	if got := h.boxText(); got != "hi @ada " {
		t.Fatalf("box = %q", got)
	}
	if h.m.suggesting() {
		t.Fatal("the list stayed open")
	}
	// Someone typed out in full counts too; an unknown handle stays text.
	h.typeText("and @drew, not @zed")
	h.keys("ctrl+enter")
	want := "u1||hi https://linear.app/x/profiles/ada and https://linear.app/x/profiles/drew, not @zed"
	if len(h.client.comments) != 1 || h.client.comments[0] != want {
		t.Fatalf("comments = %v", h.client.comments)
	}
}

func TestPeopleOnTheTicketComeFirst(t *testing.T) {
	is := issue(1, "A")
	is.Assignee = "bob"
	h := loaded(t, testConfig(t, ""), is)
	ch := pmsChoices()
	ch.People = []model.Person{
		{ID: "me", Name: "Drew Me", DisplayName: "drew"},
		{ID: "adam", Name: "Adam Zed", DisplayName: "adam"},
		{ID: "ada", Name: "Ada Lovelace", DisplayName: "ada"},
		{ID: "bob", Name: "Bob Ross", DisplayName: "bob"},
		{ID: "cy", Name: "Cy Twombly", DisplayName: "cy"},
	}
	ch.Others = []model.Person{{ID: "wk", Name: "workup", DisplayName: "workup", App: true}}
	h.client.choices["pms"] = ch
	act := withComments()
	act.Entries = append(act.Entries,
		model.Entry{At: "2026-11-08T12:00:00.000Z", Actor: "workup", Comment: &model.Comment{ID: "c3", Body: "agent"}},
		model.Entry{At: "2026-11-08T13:00:00.000Z", Actor: "cy", Comment: &model.Comment{ID: "c4", AuthorID: "cy", Body: "late"}},
	)
	h.client.activity = map[string]model.Activity{"u1": act}
	h.keys("enter")
	fire[activityDueMsg](h)
	h.keys("c")
	labels := func() []string {
		list, _ := h.m.suggestions()
		var out []string
		for _, sg := range list {
			out = append(out, sg.label)
		}
		return out
	}
	// A bare @: who's on it, latest first, then the assignee. Not you, not
	// the agent, not the rest of the team.
	h.typeText("@")
	if got := labels(); !slices.Equal(got, []string{"cy", "ada", "bob"}) {
		t.Fatalf("@ = %v", got)
	}
	// Typing: the ticket's matches first, then everyone else's.
	h.typeText("ad")
	if got := labels(); !slices.Equal(got, []string{"ada", "adam"}) {
		t.Fatalf("@ad = %v", got)
	}
	// An agent is still there by name.
	h.keys("backspace", "backspace")
	h.typeText("work")
	if got := labels(); !slices.Equal(got, []string{"workup"}) {
		t.Fatalf("@work = %v", got)
	}
}

func TestEscClosesTheListBeforeTheBox(t *testing.T) {
	h := loaded(t, testConfig(t, ""), issue(1, "A"))
	h.keys("c")
	h.typeText("@a")
	if !h.m.suggesting() {
		t.Fatal("no list")
	}
	h.keys("esc")
	if h.m.suggesting() || h.m.mode != modeCompose {
		t.Fatal("esc didn't just close the list")
	}
	// Enter is a new line again, not a pick.
	h.keys("enter")
	if got := h.boxText(); got != "@a\n" {
		t.Fatalf("box = %q", got)
	}
	h.keys("esc", "y")
	if h.m.mode != modeNormal {
		t.Fatal("the second esc didn't close the box")
	}
}

func TestHashFindsIssuesHereThenOnLinear(t *testing.T) {
	h := loaded(t, testConfig(t, ""), issue(1, "A"), issue(2, "Webhook stopped"), issue(3, "Other"))
	h.client.search = map[string][]model.IssueRef{
		"web": {{Identifier: "PMS-2", Title: "Webhook stopped"}, {Identifier: "INT-9", Title: "Web thing", StateType: model.StateStarted}},
	}
	h.keys("c")
	h.typeText("see #web")
	// What mash has shows straight away; Linear is asked once typing stops.
	h.wantScreen("PMS-2  Webhook stopped")
	h.wantScreen("Searching Linear…")
	if h.client.called("SearchIssues") != 0 {
		t.Fatal("searched before typing paused")
	}
	fire[searchDueMsg](h)
	if h.client.called("SearchIssues") != 1 {
		t.Fatalf("calls = %v", h.client.calls)
	}
	h.wantScreen("INT-9  Web thing")
	h.keys("down", "enter")
	if got := h.boxText(); got != "see INT-9 " {
		t.Fatalf("box = %q", got)
	}
}

func TestOnlyTheLastPauseSearches(t *testing.T) {
	h := loaded(t, testConfig(t, ""), issue(1, "A"))
	h.keys("c")
	h.typeText("#web")
	h.typeText("hook")
	fire[searchDueMsg](h)
	if h.client.called("SearchIssues") != 1 || h.client.called("SearchIssues webhook") != 1 {
		t.Fatalf("calls = %v", h.client.calls)
	}
}

func TestANumberMeansAnIssueOnThisTeam(t *testing.T) {
	h := loaded(t, testConfig(t, ""), issue(1, "A"), issue(12, "Twelve"))
	h.client.search = map[string][]model.IssueRef{"PMS-12": {{Identifier: "PMS-12", Title: "Twelve"}}}
	h.keys("c")
	h.typeText("#12")
	fire[searchDueMsg](h)
	if h.client.called("SearchIssues PMS-12") != 1 {
		t.Fatalf("calls = %v", h.client.calls)
	}
	if list, _ := h.m.suggestions(); len(list) != 1 || list[0].label != "PMS-12" {
		t.Fatalf("list = %+v", list)
	}
	// A typed identifier opens the list too.
	h.keys("esc")
	h.typeText(" PMS-1")
	if list, _ := h.m.suggestions(); len(list) == 0 || list[0].label != "PMS-12" {
		t.Fatalf("list = %+v", list)
	}
}

func TestPicturesDownloadTransmitAndDrawOnceSent(t *testing.T) {
	var png1 bytes.Buffer
	if err := png.Encode(&png1, image.NewRGBA(image.Rect(0, 0, 40, 20))); err != nil {
		t.Fatal(err)
	}
	const url = "https://uploads.linear.app/pic.png"
	is := issue(1, "Pictured")
	is.Description = "Look:\n\n![shot](" + url + ")\n"
	client := &fakeClient{
		issues:    map[model.Source]linear.IssuesResult{myIssues: {Issues: []model.Issue{is}}},
		downloads: map[string][]byte{url: png1.Bytes()},
	}
	h := newHarness(t, testConfig(t, ""), client, Options{Graphics: true})
	h.keys("enter")
	if client.called("Download") != 1 {
		t.Fatal("not downloaded")
	}
	p := h.m.pictures[url]
	if p == nil || p.state != previewReady {
		t.Fatalf("picture = %+v", p)
	}
	var sent bool
	for _, r := range h.raws {
		if strings.Contains(r, "a=T") && strings.Contains(r, "i="+itoa(int(p.id))) {
			sent = true
		}
	}
	if !sent {
		t.Fatalf("no transmit in %d raw writes", len(h.raws))
	}
	// After the editor, the terminal has forgotten it: sent again.
	h.raws = nil
	h.keys("c", "ctrl+e")
	h.writeEditor("", nil)
	if len(h.raws) == 0 || !strings.Contains(h.raws[0], "a=T") {
		t.Fatal("not sent again after the editor")
	}
}

func TestTooSmallDrawsNothing(t *testing.T) {
	h := loaded(t, testConfig(t, ""), issue(1, "A"))
	h.send(tea.WindowSizeMsg{Width: 10, Height: 3})
	if h.screen() != "" || h.m.preview.area != nil {
		t.Fatal("drew on a tiny screen")
	}
}

func TestOpeningOnOneIssueStartsOnItsTabFullScreen(t *testing.T) {
	client := &fakeClient{issues: map[model.Source]linear.IssuesResult{
		{Kind: model.SourceIssue, ID: "PMS-5"}: {Issues: []model.Issue{issue(5, "Just this one")}},
	}}
	h := newHarness(t, testConfig(t, ""), client, Options{OpenIssue: "PMS-5"})
	if !h.m.fullscreen || h.m.activeTab().spec.Source.ID != "PMS-5" {
		t.Fatal("not on the issue's tab, full screen")
	}
	h.wantScreen(" 2 PMS-5 (1) ")
	h.wantScreen("Just this one")
}

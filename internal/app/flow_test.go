package app

// Tests that drive the app through Update, like a user would.

import (
	"bytes"
	"errors"
	"image"
	"image/png"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/delianides/linear-tui/internal/linear"
	"github.com/delianides/linear-tui/internal/model"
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
	h.keys("q")
	if !h.quit {
		t.Fatal("q didn't quit")
	}
	if h.m.ctx.Err() == nil {
		t.Fatal("background work wasn't cancelled")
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
			{At: "2026-11-08T10:00:00.000Z", Actor: "ada", Comment: &model.Comment{ID: "c1", Body: "First comment"}},
			{At: "2026-11-08T11:00:00.000Z", Actor: "drew", Comment: &model.Comment{ID: "c2", Body: "A reply", Reply: true,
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

func TestACommentIsWrittenConfirmedAndPosted(t *testing.T) {
	h := loaded(t, testConfig(t, ""), issue(1, "A"))
	h.keys("c")
	file, _ := os.ReadFile(h.editor[0].cmd.Args[len(h.editor[0].cmd.Args)-1])
	if !strings.Contains(string(file), `Comment on PMS-1 "A"`) {
		t.Fatalf("file = %q", file)
	}
	if got := h.editor[0].cmd.Args[2]; got != `true "$1"` {
		t.Fatalf("script = %q", got)
	}
	h.writeEditor("Looks good\n\n<!-- ltui: the note -->\n", nil)
	if h.m.mode != modeConfirm {
		t.Fatalf("mode %v, status %q", h.m.mode, h.m.status.Text)
	}
	h.wantScreen(" Comment on PMS-1 ")
	h.wantScreen("Looks good")
	h.wantScreen(" enter post ")
	// Put away: kept as a draft, which c opens again.
	h.keys("esc")
	h.wantStatus("draft kept; c opens it again")
	h.keys("c")
	file, _ = os.ReadFile(h.editor[0].cmd.Args[len(h.editor[0].cmd.Args)-1])
	if !strings.HasPrefix(string(file), "Looks good") {
		t.Fatalf("the draft wasn't kept: %q", file)
	}
	h.writeEditor("", nil) // saved as it was
	h.keys("enter")
	if len(h.client.comments) != 1 || h.client.comments[0] != "u1||Looks good" {
		t.Fatalf("comments = %v", h.client.comments)
	}
	h.wantStatus("Commented on PMS-1")
	if _, ok := h.m.drafts["u1"]; ok {
		t.Fatal("the posted draft is still kept")
	}
}

func TestAnEmptyCommentOrAFailedEditorPostsNothing(t *testing.T) {
	h := loaded(t, testConfig(t, ""), issue(1, "A"))
	h.keys("c")
	h.writeEditor("\n\n<!-- ltui: x -->\n", nil)
	h.wantStatus("nothing written, so nothing posted")
	h.keys("c")
	h.writeEditor("text", exec.Command("/bin/sh", "-c", "exit 1").Run())
	h.wantStatus("the editor quit with an error, so nothing changed")
	h.keys("c")
	h.writeEditor("", errors.New("no such editor"))
	h.wantStatus("couldn't open your editor: no such editor")
	if len(h.client.comments) != 0 || h.m.mode != modeNormal {
		t.Fatal("posted")
	}
}

func TestAReplyGoesToTheThreadsFirstComment(t *testing.T) {
	h := reading(t, "")
	h.keys("R")
	if h.m.mode != modeReply {
		t.Fatalf("mode %v, status %q", h.m.mode, h.m.status.Text)
	}
	h.wantScreen(" enter reply to it ")
	h.keys("enter")
	h.writeEditor("Me too", nil)
	h.wantScreen(" Reply on PMS-1 ")
	h.keys("enter")
	if len(h.client.comments) != 1 || h.client.comments[0] != "u1|c1|Me too" {
		t.Fatalf("comments = %v", h.client.comments)
	}
	h.wantStatus("Replied on PMS-1")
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
	h.keys("c")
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

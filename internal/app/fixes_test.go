package app

// Tests for review findings: paste, the editor, pictures, shell commands,
// the mouse wheel, control characters and a few drawing details.

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/png"
	"os"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/delianides/linear-tui/internal/images"
	"github.com/delianides/linear-tui/internal/linear"
	"github.com/delianides/linear-tui/internal/model"
	"github.com/delianides/linear-tui/internal/preview"
)

func TestPasteGoesIntoTheFilterMenuAndPicker(t *testing.T) {
	h := loaded(t, testConfig(t, ""), issue(1, "Alpha"), issue(2, "Beta"))
	tb := h.m.activeTab()

	h.keys("/")
	h.send(tea.PasteMsg{Content: "Bet\n"})
	if tb.filter != "Bet" || tb.matchCount != 1 {
		t.Fatalf("filter %q, %d match", tb.filter, tb.matchCount)
	}
	h.wantNotScreen("PMS-1")
	h.keys("esc")

	h.keys("space", "down", "down")
	if h.m.menuChoice != 2 {
		t.Fatalf("menu choice %d", h.m.menuChoice)
	}
	h.send(tea.PasteMsg{Content: "work\r\ntree"})
	if got := h.m.input.Value(); got != "work tree" || h.m.menuChoice != 0 {
		t.Fatalf("menu search %q, choice %d", got, h.m.menuChoice)
	}
	h.keys("esc")

	h.keys("a")
	if h.m.mode != modePick {
		t.Fatalf("mode %v, status %q", h.m.mode, h.m.status.Text)
	}
	h.keys("down")
	h.m.pick.placed = false
	h.send(tea.PasteMsg{Content: "Ada"})
	if got := h.m.input.Value(); got != "Ada" || h.m.pick.choice != 0 || !h.m.pick.placed {
		t.Fatalf("picker %q, choice %d, placed %v", got, h.m.pick.choice, h.m.pick.placed)
	}
	h.keys("esc")

	// ctrl+v reads the clipboard; that lands like a paste too.
	h.m.readClipboard = func() (string, error) { return "Alp\n", nil }
	h.keys("/", "ctrl+v")
	if tb.filter != "Alp" || tb.matchCount != 1 {
		t.Fatalf("filter %q, %d match", tb.filter, tb.matchCount)
	}
}

func TestAPasteOutsideATextBoxDoesNothing(t *testing.T) {
	h := loaded(t, testConfig(t, ""), issue(1, "Alpha"))
	h.send(tea.PasteMsg{Content: "q"})
	if h.quit || h.m.mode != modeNormal {
		t.Fatal("a paste acted like keys")
	}
}

func TestKeysInTheBoxAreText(t *testing.T) {
	h := loaded(t, testConfig(t, ""), issue(1, "A"), issue(2, "B"))
	h.keys("c", "c", "j", "R", "q")
	if got := h.boxText(); got != "cjRq" {
		t.Fatalf("box = %q", got)
	}
	if h.m.activeTab().cursor != 0 || h.quit {
		t.Fatal("a key reached the list")
	}
}

func TestOneEditorAtATime(t *testing.T) {
	h := loaded(t, testConfig(t, ""), issue(1, "A"), issue(2, "B"))
	h.keys("c")
	// Keys already queued behind the first ctrl+e arrive before the editor
	// opens.
	h.keys("ctrl+e", "ctrl+e", "j", "esc")
	if len(h.editor) != 1 {
		t.Fatalf("%d editors", len(h.editor))
	}
	first := h.editor[0]
	h.writeEditor("Kept", nil)
	if got := h.boxText(); got != "Kept" {
		t.Fatalf("box = %q, status %q", got, h.m.status.Text)
	}
	// A late close from some other editor is ignored.
	h.send(editorClosedMsg{path: first.cmd.Args[len(first.cmd.Args)-1] + "-other"})
	if got := h.boxText(); got != "Kept" {
		t.Fatal("a stray editor close changed the compose")
	}
	// Keys work again once it's closed.
	h.keys("esc", "y", "j")
	if h.m.activeTab().cursor != 1 {
		t.Fatal("keys still ignored after the editor closed")
	}
}

func TestATerminalRestoreErrorKeepsWhatWasWritten(t *testing.T) {
	h := loaded(t, testConfig(t, ""), issue(1, "A"))
	h.keys("c", "ctrl+e")
	e := h.editor[0]
	path := e.cmd.Args[len(e.cmd.Args)-1]
	if err := os.WriteFile(path, []byte("Written"), 0o600); err != nil {
		t.Fatal(err)
	}
	// The editor ran and exited 0 (EDITOR is `true`), then Bubble Tea
	// couldn't restore the terminal and passed that error on.
	if err := e.command.Run(); err != nil {
		t.Fatal(err)
	}
	h.editor = nil
	h.send(e.done(errors.New("restore failed")))
	if got := h.boxText(); got != "Written" {
		t.Fatalf("box = %q, status %q", got, h.m.status.Text)
	}
}

func TestPicturesStillOnTheirWayAreSentAgainAfterTheEditor(t *testing.T) {
	h := loaded(t, testConfig(t, ""), issue(1, "A"))
	h.m.pictures["https://x/p.png"] = &picture{
		state:  preview.ImageLoading,
		id:     77,
		enc:    images.Encoded{Base64: "AAAA", Width: 8, Height: 8},
		placed: map[uint32]size{1: {1, 1}},
	}
	h.keys("c", "ctrl+e")
	h.raws = nil
	h.writeEditor("", nil)
	sent := false
	for _, r := range h.raws {
		if strings.Contains(r, "a=T") && strings.Contains(r, "i=77,") {
			sent = true
		}
	}
	if !sent {
		t.Fatalf("not sent again: %q", h.raws)
	}
}

func TestAShellCommandThatLeavesABackgroundJobStillFinishes(t *testing.T) {
	env := []string{"PATH=/usr/bin:/bin"}
	start := time.Now()
	if why := runShell(t.Context(), "sleep 8 & echo started", env); why != "" {
		t.Fatalf("why = %q", why)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("took %v", d)
	}
}

func TestCancellingAShellCommandKillsItsWholeGroup(t *testing.T) {
	env := []string{"PATH=/usr/bin:/bin"}
	ctx, cancel := context.WithCancel(t.Context())
	time.AfterFunc(200*time.Millisecond, cancel)
	start := time.Now()
	why := runShell(ctx, "sleep 8 & wait", env)
	if d := time.Since(start); d > 1500*time.Millisecond {
		t.Fatalf("took %v (%q)", d, why)
	}
	if why == "" {
		t.Fatal("a cancelled command reported success")
	}
}

func TestTheWheelMovesTheListOnlyWithNoBoxOpen(t *testing.T) {
	h := loaded(t, testConfig(t, ""), issue(1, "A"), issue(2, "B"), issue(3, "C"))
	wheel := tea.MouseWheelMsg{Button: tea.MouseWheelDown, X: 2, Y: 4}
	h.keys("space")
	h.send(wheel)
	if h.m.activeTab().cursor != 0 {
		t.Fatal("the wheel moved the list under the menu")
	}
	h.keys("esc")
	h.send(wheel)
	if h.m.activeTab().cursor != 1 {
		t.Fatal("the wheel doesn't move the list")
	}
}

func TestTheWheelStillScrollsThePreviewUnderTheReactPanel(t *testing.T) {
	is := issue(1, "Long")
	is.Description = strings.Repeat("A line.\n\n", 80)
	h := loaded(t, testConfig(t, ""), is)
	h.client.activity = map[string]model.Activity{"u1": withComments()}
	h.keys("enter")
	fire[activityDueMsg](h)
	h.keys("e") // scrolls down to the comments
	if h.m.mode != modeReact {
		t.Fatalf("mode %v", h.m.mode)
	}
	before := h.m.preview.scroll
	if before < 3 {
		t.Fatalf("scroll %d", before)
	}
	h.send(tea.MouseWheelMsg{Button: tea.MouseWheelUp, X: 10, Y: 10})
	if h.m.preview.scroll != before-3 {
		t.Fatalf("scroll %d, want %d", h.m.preview.scroll, before-3)
	}
}

func TestTabsAndControlCharactersDontCutTextOff(t *testing.T) {
	first := issue(1, "Title\twith a tab then more")
	first.Status = "In\tReview" // a column as wide as its widest cell
	h := loaded(t, testConfig(t, ""), first, issue(2, "Ring\x07the bell"))
	h.wantScreen("In      Review  Title   with a tab then more")
	h.wantScreen("Ringthe bell")
	h.m.setStatus(statusErr, "it\tbroke")
	h.send(tea.WindowSizeMsg{Width: 120, Height: 30})
	h.wantScreen("it      broke")
	// The preview header too.
	h.keys("enter")
	h.wantScreen("Title   with a tab then more")
	if s := h.m.render(); strings.ContainsAny(s, "\t\a") {
		t.Fatal("a control character reached the screen")
	}
}

func TestTheCommentBoxExpandsTabs(t *testing.T) {
	h := loaded(t, testConfig(t, ""), issue(1, "A"))
	h.keys("c")
	h.send(tea.PasteMsg{Content: "Looks\tgood\nnext line"})
	if s := h.m.render(); strings.ContainsAny(s, "\t\a") {
		t.Fatal("a control character reached the screen")
	}
	h.wantScreen("good")
	// A paste keeps its line breaks here.
	if got := h.boxText(); !strings.Contains(got, "\nnext line") {
		t.Fatalf("box = %q", got)
	}
}

func TestThePreviewAndTheListShareAClock(t *testing.T) {
	is := issue(1, "SLA")
	is.SLABreachesAt = "2026-11-09T12:00:40.000Z"
	h := loaded(t, testConfig(t, ""), is)
	var got []time.Time
	build := h.m.buildPreview
	h.m.buildPreview = func(in preview.Input) preview.Doc {
		got = append(got, in.Now)
		return build(in)
	}
	h.clock = h.clock.Add(5 * time.Second) // 12:00:05
	h.keys("enter")
	if len(got) == 0 || !got[len(got)-1].Equal(h.clock) {
		t.Fatalf("preview clock %v, list clock %v", got, h.clock)
	}
	h.wantScreen("0m left")
	// Past the breach, in the same minute: both say so.
	h.clock = h.clock.Add(40 * time.Second) // 12:00:45
	h.send(statusTimeoutMsg{})
	h.wantScreen("breached 0m ago")
	h.wantNotScreen("0m left")
}

func TestTheReactPanelShowsOnAShortTerminal(t *testing.T) {
	h := reading(t, "")
	h.keys("e")
	h.send(tea.WindowSizeMsg{Width: 120, Height: 7})
	h.wantScreen(" React ")
}

func TestALongLoadErrorWrapsOntoTheRowsBelow(t *testing.T) {
	client := &fakeClient{issuesErr: errors.New("the server said no " + strings.Repeat("and more ", 12) + "THE-END")}
	h := newHarness(t, testConfig(t, ""), client, Options{})
	h.send(tea.WindowSizeMsg{Width: 60, Height: 20})
	h.wantScreen("THE-END")
	h.wantScreen("Press r to retry.")
}

func TestANoMatchMessageShowsTheFilterAsTypedAndWraps(t *testing.T) {
	h := loaded(t, testConfig(t, ""), issue(1, "A"))
	h.send(tea.WindowSizeMsg{Width: 40, Height: 20})
	h.keys("/")
	h.typeText(`x"y` + strings.Repeat("z", 40))
	h.keys("enter")
	s := h.screen()
	if !strings.Contains(s, "No issues match") || !strings.Contains(s, `"x"yzzz`) {
		t.Fatalf("screen:\n%s", s)
	}
	if !strings.Contains(s, `zzz".`) {
		t.Fatalf("the end of the message is cut off:\n%s", s)
	}
}

func TestTheActiveTabHasOneHighlightedPaddingSpaceThenAPlainGap(t *testing.T) {
	client := &fakeClient{
		issues:    map[model.Source]linear.IssuesResult{myIssues: {Issues: []model.Issue{issue(1, "A")}}},
		favorites: []model.Favorite{{Kind: model.FavoriteProject, ID: "p1", Name: "Proj"}},
	}
	h := newHarness(t, testConfig(t, ""), client, Options{})
	s := newScreen(h.m.width, h.m.height)
	h.m.drawTabBar(s)
	label := " 1 My Issues (1) "
	n := ansi.StringWidth(label)
	for x := range n {
		if c := s.c.CellAt(x, 0); c == nil || c.Style.Bg == nil {
			t.Fatalf("cell %d of the active label isn't highlighted", x)
		}
	}
	if c := s.c.CellAt(n, 0); c == nil || c.Style.Bg != nil || c.Content != " " && c.Content != "" {
		t.Fatalf("the gap after the active tab is %+v", c)
	}
	if c := s.c.CellAt(n+1, 0); c == nil || c.Content != " " || c.Style.Bg != nil {
		t.Fatalf("the next tab doesn't start after one gap: %+v", c)
	}
	line := strings.SplitN(h.m.render(), "\n", 2)[0]
	if !strings.Contains(line, label+"\x1b[m \x1b[") {
		t.Fatalf("styled tab bar = %q", line)
	}
}

func TestTheSamePictureAtTwoWidthsGetsTwoPlacements(t *testing.T) {
	var buf bytes.Buffer
	if err := png.Encode(&buf, image.NewRGBA(image.Rect(0, 0, 4000, 400))); err != nil {
		t.Fatal(err)
	}
	const url = "https://uploads.linear.app/wide.png"
	is := issue(1, "Pictured")
	is.Description = "![a](" + url + ")\n"
	client := &fakeClient{
		issues:    map[model.Source]linear.IssuesResult{myIssues: {Issues: []model.Issue{is}}},
		downloads: map[string][]byte{url: buf.Bytes()},
		activity: map[string]model.Activity{"u1": {Entries: []model.Entry{
			{At: "2026-11-08T10:00:00.000Z", Actor: "ada", Comment: &model.Comment{ID: "c1", Body: "![b](" + url + ")"}},
		}}},
	}
	h := newHarness(t, testConfig(t, ""), client, Options{Graphics: true})
	h.keys("enter")
	fire[activityDueMsg](h)
	p := h.m.pictures[url]
	if p == nil || p.state != previewReady {
		t.Fatalf("picture %+v", p)
	}
	pl := h.m.preview.doc.Placements
	if len(pl) != 2 || pl[0].Placement == pl[1].Placement || pl[0].Cols == pl[1].Cols {
		t.Fatalf("placements %+v", pl)
	}
	for _, q := range pl {
		if p.placed[q.Placement] != (size{q.Cols, q.Rows}) {
			t.Fatalf("placement %+v not placed: %v", q, p.placed)
		}
	}
	var placedSecond bool
	for _, r := range h.raws {
		if strings.Contains(r, "a=p") && strings.Contains(r, "p=2,") {
			placedSecond = true
		}
	}
	if !placedSecond {
		t.Fatal("the second size was never placed")
	}
	if s := h.m.render(); !strings.Contains(s, "58;5;2") {
		t.Fatal("the second copy's cells don't name their placement")
	}
	// After the editor both placements come back, in one write.
	h.raws = nil
	h.keys("c", "ctrl+e")
	h.writeEditor("", nil)
	var again string
	for _, r := range h.raws {
		if strings.Contains(r, "a=T") {
			again = r
		}
	}
	if !strings.Contains(again, "p=2,") {
		t.Fatalf("second placement not restored: %q", again)
	}
}

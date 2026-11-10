package preview

import (
	"strings"
	"testing"
	"time"

	"charm.land/lipgloss/v2"
	xansi "github.com/charmbracelet/x/ansi"

	"github.com/delianides/linear-tui/internal/images"
	"github.com/delianides/linear-tui/internal/model"
)

var testNow = time.Date(2026, 11, 4, 12, 0, 0, 0, time.UTC)

func testIssue() model.Issue {
	return model.Issue{
		UUID:        "u",
		Identifier:  "PMS-1",
		Title:       "Rooms not syncing",
		Branch:      "drew/pms-1-rooms",
		Team:        "PMS",
		Status:      "Todo",
		StateType:   model.StateUnstarted,
		Assignee:    "Drew",
		Description: "Some text.",
	}
}

func testInput(issue model.Issue, w, h int) Input {
	return Input{Issue: issue, Width: w, Height: h, Now: testNow, ReactTarget: -1}
}

func plain(rows []string) []string {
	out := make([]string, len(rows))
	for i, r := range rows {
		out[i] = xansi.Strip(r)
	}
	return out
}

func viewRows(d Doc, scroll, height int) []string {
	return plain(strings.Split(d.View(scroll, height), "\n"))
}

func indexOf(rows []string, needle string) int {
	for i, r := range rows {
		if strings.Contains(r, needle) {
			return i
		}
	}
	return -1
}

// checkWidths fails unless every row of d is exactly d.Width cells.
func checkWidths(t *testing.T, d Doc) {
	t.Helper()
	for name, rows := range map[string][]string{"pinned": d.Pinned, "body": d.Body} {
		for i, r := range rows {
			if w := xansi.StringWidth(r); w != d.Width {
				t.Errorf("%s row %d is %d wide, want %d: %q", name, i, w, d.Width, xansi.Strip(r))
			}
		}
	}
}

func TestHeaderShowsOnlyFieldsWithAValueAndStaysPinned(t *testing.T) {
	d := Build(testInput(testIssue(), 60, 30))
	checkWidths(t, d)
	// Title, fields and branch, in a box.
	if len(d.Pinned) != 5 {
		t.Fatalf("pinned rows = %d, want 5", len(d.Pinned))
	}
	rows := viewRows(d, 0, 30)
	if !strings.HasPrefix(rows[0], "╭─") || !strings.HasSuffix(rows[0], "─╮") {
		t.Errorf("row 0 = %q", rows[0])
	}
	if !strings.HasPrefix(rows[1], "│ PMS-1  Rooms not syncing") || !strings.HasSuffix(rows[1], " │") {
		t.Errorf("row 1 = %q", rows[1])
	}
	fields := rows[2]
	for _, want := range []string{"○ Todo", Icons.Assignee + " Drew", Icons.Team + " PMS"} {
		if !strings.Contains(fields, want) {
			t.Errorf("fields row %q lacks %q", fields, want)
		}
	}
	// No project, cycle, priority, milestone or SLA on this issue.
	for _, icon := range []string{Icons.Project, Icons.Cycle, Icons.Milestone, Icons.SLA, Icons.Low, Icons.Urgent} {
		if strings.Contains(fields, icon) {
			t.Errorf("fields row %q has icon %q", fields, icon)
		}
	}
	if !strings.Contains(rows[3], Icons.Branch+" drew/pms-1-rooms") {
		t.Errorf("row 3 = %q", rows[3])
	}
	if !strings.HasPrefix(rows[4], "╰─") {
		t.Errorf("row 4 = %q", rows[4])
	}
	// The body starts with the description, right under the box.
	if !strings.HasPrefix(rows[5], "── Description ──") {
		t.Errorf("row 5 = %q", rows[5])
	}
}

func TestOnAShortPaneOnlyTheIDAndTitleStayPinned(t *testing.T) {
	d := Build(testInput(testIssue(), 60, 9))
	checkWidths(t, d)
	if len(d.Pinned) != 3 {
		t.Fatalf("pinned rows = %d, want 3", len(d.Pinned))
	}
	// The fields scroll, at the top of the part under the box.
	rows := viewRows(d, 0, 9)
	if !strings.Contains(rows[3], "○ Todo") {
		t.Errorf("row 3 = %q", rows[3])
	}
	if !strings.HasPrefix(rows[2], "╰─") {
		t.Errorf("row 2 = %q", rows[2])
	}
}

func TestFieldsWrapAndShowPrioritySLAAndMore(t *testing.T) {
	issue := testIssue()
	issue.Priority = 1
	issue.Project = "Gateway"
	issue.Milestone = &model.Milestone{Name: "Beta"}
	issue.Cycle = "Cycle 12"
	issue.SLABreachesAt = "2026-11-04T15:30:00.000Z"
	d := Build(testInput(issue, 40, 60))
	checkWidths(t, d)
	all := strings.Join(plain(d.Pinned), "\n")
	for _, want := range []string{Icons.Urgent + " Urgent", Icons.Project + " Gateway", Icons.Milestone + " Beta", Icons.Cycle + " Cycle 12", Icons.SLA + " 3h 30m left"} {
		if !strings.Contains(all, want) {
			t.Errorf("header lacks %q:\n%s", want, all)
		}
	}
	// Too many to fit on one row of 36.
	if len(d.Pinned) < 6 {
		t.Errorf("fields didn't wrap:\n%s", all)
	}
	// An SLA under a day is red, and so is an urgent priority.
	joined := strings.Join(d.Pinned, "")
	if !strings.Contains(joined, Red.Render("3h 30m left")) {
		t.Errorf("SLA isn't red")
	}
	if !strings.Contains(joined, Red.Render("Urgent")) {
		t.Errorf("urgent priority isn't red")
	}
}

func TestPriorityColors(t *testing.T) {
	for _, tc := range []struct {
		p    uint8
		want lipgloss.Style
	}{
		{1, Red}, {2, Yellow}, {3, Green}, {4, Dim},
	} {
		if got := PriorityStyle(tc.p).Render("x"); got != tc.want.Render("x") {
			t.Errorf("PriorityStyle(%d) = %q, want %q", tc.p, got, tc.want.Render("x"))
		}
	}
	if got := PriorityStyle(0).Render("x"); got != "x" {
		t.Errorf("no priority should be plain, got %q", got)
	}
}

func TestTitleWrapsUnderItselfOrUnderTheID(t *testing.T) {
	issue := testIssue()
	issue.Title = "Rooms are not syncing from the PMS overnight"
	d := Build(testInput(issue, 34, 60))
	rows := plain(d.Pinned)
	if !strings.HasPrefix(rows[1], "│ PMS-1  Rooms are not syncing") {
		t.Errorf("row 1 = %q", rows[1])
	}
	if !strings.HasPrefix(rows[2], "│        from the PMS overnight") {
		t.Errorf("row 2 = %q", rows[2])
	}
	// Too narrow to sit beside the ID.
	d = Build(testInput(issue, 20, 60))
	checkWidths(t, d)
	rows = plain(d.Pinned)
	if strings.TrimSpace(strings.Trim(rows[1], "│")) != "PMS-1" || !strings.HasPrefix(rows[2], "│ Rooms are") {
		t.Errorf("rows = %q", rows[:3])
	}
}

func TestLongBranchIsCutShort(t *testing.T) {
	issue := testIssue()
	issue.Branch = strings.Repeat("b", 100)
	d := Build(testInput(issue, 30, 60))
	checkWidths(t, d)
	rows := plain(d.Pinned)
	want := "│ " + Icons.Branch + " " + strings.Repeat("b", 23) + "… │"
	if rows[3] != want {
		t.Errorf("branch row = %q, want %q", rows[3], want)
	}
}

func TestEmptyDescriptionHasNoSection(t *testing.T) {
	issue := testIssue()
	issue.Description = "  \n "
	d := Build(testInput(issue, 60, 30))
	body := plain(d.Body)
	if indexOf(body, "Description") >= 0 {
		t.Errorf("body has a description: %q", body)
	}
	if !strings.HasPrefix(body[0], "── Activity ──") {
		t.Errorf("body[0] = %q", body[0])
	}
}

func TestActivityStates(t *testing.T) {
	for _, tc := range []struct {
		name string
		a    ActivityView
		want string
	}{
		{"loading", ActivityView{State: ActivityLoading}, "Loading…"},
		{"failed", ActivityView{State: ActivityFailed, Err: "timed out"}, "Couldn't load it: timed out"},
		{"empty", ActivityView{State: ActivityReady, Activity: &model.Activity{}}, "Nothing yet."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := testInput(testIssue(), 60, 30)
			in.Activity = tc.a
			d := Build(in)
			body := plain(d.Body)
			h := indexOf(body, "── Activity ")
			if h < 0 || h+1 >= len(body) || strings.TrimRight(body[h+1], " ") != tc.want {
				t.Errorf("body = %q", body)
			}
			// A blank row between the description and the activity.
			if strings.TrimSpace(body[h-1]) != "" {
				t.Errorf("no gap above Activity: %q", body)
			}
		})
	}
}

func testActivity() *model.Activity {
	todo, started := model.StateUnstarted, model.StateStarted
	return &model.Activity{
		ViewerID: "me",
		Entries: []model.Entry{
			{At: "2026-11-01T12:00:00.000Z", Actor: "Ada", Status: &model.StatusChange{From: "Todo", FromType: todo, To: "In Progress", ToType: started}},
			{At: "2026-11-01T13:00:00.000Z", Actor: "Ada", Status: &model.StatusChange{From: "In Progress", FromType: started, To: "Todo", ToType: todo}},
			{At: "2026-11-04T09:00:00.000Z", Actor: "Bob", Comment: &model.Comment{
				ID: "c1", Body: "First **comment**.\n\nSecond paragraph.",
				Reactions: []model.Reaction{
					{ID: "r1", Emoji: "+1", UserID: "x"},
					{ID: "r2", Emoji: "not_a_real_emoji", UserID: "x"},
					{ID: "r3", Emoji: "+1", UserID: "me"},
				},
			}},
			{At: "2026-11-04T11:00:00.000Z", Actor: "Cy", Comment: &model.Comment{ID: "c2", Body: "A reply.", Reply: true}},
		},
	}
}

func TestActivityStatusChangesAndComments(t *testing.T) {
	in := testInput(testIssue(), 60, 30)
	in.Activity = ActivityView{State: ActivityReady, Activity: testActivity()}
	d := Build(in)
	checkWidths(t, d)
	body := plain(d.Body)

	s := indexOf(body, "• Ada moved it from Todo to In Progress  3d ago")
	if s < 0 {
		t.Fatalf("no status change: %q", body)
	}
	// A run of status changes stays together.
	if !strings.HasPrefix(body[s+1], "• Ada moved it from In Progress to Todo") {
		t.Errorf("body[%d] = %q", s+1, body[s+1])
	}
	if strings.TrimSpace(body[s-1]) != "" {
		t.Errorf("no gap above the status changes: %q", body[s-1])
	}

	if len(d.Comments) != 2 {
		t.Fatalf("comments = %+v", d.Comments)
	}
	c1, c2 := d.Comments[0], d.Comments[1]
	if !strings.HasPrefix(body[c1.Top], "Bob  3h ago") {
		t.Errorf("comment 1 top = %q", body[c1.Top])
	}
	want := []string{
		"Bob  3h ago",
		"│ First comment.",
		"│",
		"│ Second paragraph.",
		"│",
		"│  👍 2   :not_a_real_emoji: 1",
	}
	got := body[c1.Top : c1.Top+c1.Height]
	if len(got) != len(want) {
		t.Fatalf("comment 1 = %q", got)
	}
	for i := range want {
		if strings.TrimRight(got[i], " ") != want[i] {
			t.Errorf("comment 1 row %d = %q, want %q", i, got[i], want[i])
		}
	}
	// Yours are highlighted.
	chips := d.Body[c1.Top+5]
	if !strings.Contains(chips, myReaction.Render(" 👍 2 ")) || !strings.Contains(chips, theirs.Render(" :not_a_real_emoji: 1 ")) {
		t.Errorf("reaction styles: %q", chips)
	}

	// Replies are indented, with a gap above.
	if c2.Top != c1.Top+c1.Height+1 || c2.Height != 2 {
		t.Errorf("comment 2 at %+v after %+v", c2, c1)
	}
	if strings.TrimRight(body[c2.Top], " ") != "    ↳ Cy  1h ago" || strings.TrimRight(body[c2.Top+1], " ") != "    │ A reply." {
		t.Errorf("reply = %q", body[c2.Top:c2.Top+2])
	}
	if c2.Top+c2.Height != len(body) {
		t.Errorf("reply isn't last: %d rows, reply ends at %d", len(body), c2.Top+c2.Height)
	}
}

func TestActivityChangesRead(t *testing.T) {
	ch := func(c model.Change) model.Entry {
		return model.Entry{At: "2026-11-04T11:00:00.000Z", Actor: "Ada", Change: &c}
	}
	for _, tc := range []struct {
		change model.Change
		want   string
	}{
		{model.Change{Event: model.EventCreated}, "Ada created it"},
		{model.Change{Event: model.EventLabels, Added: []string{"Bug", "NA"}, Removed: []string{"Triage"}},
			"Ada added labels Bug, NA and removed label Triage"},
		{model.Change{Event: model.EventRelations, Added: []string{"related to PMS-1, PMS-2", "blocked by PMS-3"}},
			"Ada linked it as related to PMS-1, PMS-2; blocked by PMS-3"},
		{model.Change{Event: model.EventAssignee, To: "Bob"}, "Ada assigned it to Bob"},
		{model.Change{Event: model.EventAssignee, From: "Bob", To: "Cy"}, "Ada reassigned it from Bob to Cy"},
		{model.Change{Event: model.EventAssignee, From: "Bob"}, "Ada unassigned Bob"},
		{model.Change{Event: model.EventPriority, ToPriority: 2}, "Ada set the priority to High"},
		{model.Change{Event: model.EventPriority, FromPriority: 4, ToPriority: 1}, "Ada changed the priority from Low to Urgent"},
		{model.Change{Event: model.EventPriority, FromPriority: 3}, "Ada removed the priority"},
		{model.Change{Event: model.EventTeam, From: "ONC", To: "PMS"}, "Ada moved it from team ONC to PMS"},
		{model.Change{Event: model.EventDueDate, To: "2026-11-12"}, "Ada set the due date to Nov 12"},
		{model.Change{Event: model.EventDueDate, From: "2027-01-02"}, "Ada removed the due date"},
		{model.Change{Event: model.EventSLA, To: "2026-11-12T18:44:48Z"}, "Ada set the SLA to breach Nov 12, 6:44 PM"},
		{model.Change{Event: model.EventProject, From: "A"}, "Ada removed it from project A"},
		{model.Change{Event: model.EventTitle, From: "old", To: "new"}, "Ada renamed it to “new”"},
		{model.Change{Event: model.EventAttachments, To: "PR #12"}, "Ada attached “PR #12”"},
		{model.Change{Event: model.EventArchived, To: "auto-closed"}, "Ada closed it automatically"},
	} {
		in := testInput(testIssue(), 100, 30)
		in.Activity = ActivityView{State: ActivityReady, Activity: &model.Activity{Entries: []model.Entry{ch(tc.change)}}}
		body := plain(Build(in).Body)
		if indexOf(body, "• "+tc.want+"  1h ago") < 0 {
			t.Errorf("%s: no %q in %q", tc.change.Event, tc.want, body)
		}
	}

	// Priorities wear their colors.
	in := testInput(testIssue(), 100, 30)
	in.Activity = ActivityView{State: ActivityReady, Activity: &model.Activity{Entries: []model.Entry{
		ch(model.Change{Event: model.EventPriority, ToPriority: 1}),
	}}}
	if d := Build(in); !strings.Contains(strings.Join(d.Body, "\n"), Red.Render("Urgent")) {
		t.Error("urgent isn't red")
	}
}

func TestReactTargetIsHighlighted(t *testing.T) {
	in := testInput(testIssue(), 60, 30)
	in.Activity = ActivityView{State: ActivityReady, Activity: testActivity()}
	in.ReactTarget = 1
	d := Build(in)
	body := plain(d.Body)
	c1, c2 := d.Comments[0], d.Comments[1]
	if strings.Contains(body[c1.Top], "reacting") || !strings.HasPrefix(body[c1.Top+1], "│") {
		t.Errorf("comment 1 is highlighted: %q", body[c1.Top:c1.Top+2])
	}
	if strings.TrimRight(body[c2.Top], " ") != "    ↳ Cy  1h ago  ◀ reacting to this" {
		t.Errorf("comment 2 header = %q", body[c2.Top])
	}
	if !strings.HasPrefix(body[c2.Top+1], "    ┃ A reply.") {
		t.Errorf("comment 2 bar = %q", body[c2.Top+1])
	}
}

func imageIssue() model.Issue {
	issue := testIssue()
	issue.Description = "Before.\n\n![shot](https://uploads.linear.app/a.png)\n\nAfter."
	return issue
}

func TestImageReadyIsDrawnAsPlaceholderCells(t *testing.T) {
	in := testInput(imageIssue(), 60, 30)
	in.Graphics = true
	in.Cell = images.CellSize{Width: 10, Height: 20}
	in.Images = map[string]Image{"https://uploads.linear.app/a.png": {State: ImageReady, ID: 42, PixelW: 200, PixelH: 100}}
	d := Build(in)
	checkWidths(t, d)
	if len(d.Wanted) != 0 {
		t.Errorf("wanted = %q", d.Wanted)
	}
	// 200x100 at 10x20 cells: 20 columns by 5 rows.
	if len(d.Placements) != 1 || d.Placements[0] != (Placement{ID: 42, Placement: 1, Cols: 20, Rows: 5}) {
		t.Errorf("placements = %+v", d.Placements)
	}
	body := plain(d.Body)
	before, after := indexOf(body, "Before."), indexOf(body, "After.")
	if before < 0 || after != before+8 {
		t.Fatalf("body = %q", body)
	}
	cells := images.PlacementRows(42, 1, 20, 5)
	for i := range 5 {
		row := d.Body[before+2+i]
		if !strings.HasPrefix(row, cells[i]) || strings.TrimRight(xansi.Strip(row[len(cells[i]):]), " ") != "" {
			t.Errorf("image row %d = %q", i, row)
		}
	}
	// Gaps around the picture.
	if strings.TrimSpace(body[before+1]) != "" || strings.TrimSpace(body[before+7]) != "" {
		t.Errorf("no gaps around the picture: %q", body[before:after+1])
	}
}

func TestImageStatesShowLinkLines(t *testing.T) {
	const url = "https://uploads.linear.app/a.png"
	for _, tc := range []struct {
		name     string
		graphics bool
		images   map[string]Image
		want     string
		wanted   bool
	}{
		{"graphics off", false, nil, "[image: shot]", false},
		{"not asked for", true, nil, "[loading image: shot]", true},
		{"loading", true, map[string]Image{url: {State: ImageLoading}}, "[loading image: shot]", false},
		{"failed", true, map[string]Image{url: {State: ImageFailed}}, "[image failed: shot]", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := testInput(imageIssue(), 60, 30)
			in.Graphics = tc.graphics
			in.Images = tc.images
			d := Build(in)
			checkWidths(t, d)
			body := plain(d.Body)
			i := indexOf(body, tc.want)
			if i < 0 {
				t.Fatalf("no %q in %q", tc.want, body)
			}
			if !strings.Contains(d.Body[i], xansi.SetHyperlink(url)) {
				t.Errorf("not linked: %q", d.Body[i])
			}
			if (len(d.Wanted) == 1 && d.Wanted[0] == url) != tc.wanted || len(d.Wanted) > 1 {
				t.Errorf("wanted = %q", d.Wanted)
			}
			if len(d.Placements) != 0 {
				t.Errorf("placements = %+v", d.Placements)
			}
		})
	}
}

func TestImageStyles(t *testing.T) {
	in := testInput(imageIssue(), 60, 30)
	in.Graphics = true
	in.Images = map[string]Image{"https://uploads.linear.app/a.png": {State: ImageFailed}}
	if d := Build(in); !strings.Contains(strings.Join(d.Body, ""), ErrText.Render("[image failed: shot]")) {
		t.Error("a failed image isn't in the error color")
	}
	in.Images = nil
	if d := Build(in); !strings.Contains(strings.Join(d.Body, ""), Dim.Render("[loading image: shot]")) {
		t.Error("a loading image isn't dim")
	}
}

func TestWantedListsEachMissingURLOnce(t *testing.T) {
	issue := testIssue()
	issue.Description = "![a](https://u/1)\n\n![](https://u/2)\n\n![a again](https://u/1)\n\n![c](https://u/3)"
	in := testInput(issue, 60, 30)
	in.Graphics = true
	in.Images = map[string]Image{"https://u/3": {State: ImageLoading}}
	in.Activity = ActivityView{State: ActivityReady, Activity: &model.Activity{Entries: []model.Entry{
		{Actor: "Ada", Comment: &model.Comment{Body: "![in a comment](https://u/4)"}},
	}}}
	d := Build(in)
	want := []string{"https://u/1", "https://u/2", "https://u/4"}
	if strings.Join(d.Wanted, " ") != strings.Join(want, " ") {
		t.Errorf("wanted = %q, want %q", d.Wanted, want)
	}
	// No alt text: "image".
	if indexOf(plain(d.Body), "[loading image: image]") < 0 {
		t.Errorf("body = %q", plain(d.Body))
	}
}

func TestPlacementsAreSizedToTheirColumn(t *testing.T) {
	issue := testIssue()
	issue.Description = "![wide](https://u/w)\n\n![wide again](https://u/w)\n\n![small](https://u/s)"
	in := testInput(issue, 50, 30)
	in.Graphics = true
	in.Cell = images.CellSize{Width: 10, Height: 20}
	in.Images = map[string]Image{
		"https://u/w": {State: ImageReady, ID: 1, PixelW: 1000, PixelH: 400},
		"https://u/s": {State: ImageReady, ID: 2, PixelW: 50, PixelH: 40},
		"https://u/c": {State: ImageReady, ID: 3, PixelW: 1000, PixelH: 200},
	}
	in.Activity = ActivityView{State: ActivityReady, Activity: &model.Activity{Entries: []model.Entry{
		{Actor: "Ada", Comment: &model.Comment{Body: "![c](https://u/c)", Reply: true}},
	}}}
	d := Build(in)
	checkWidths(t, d)
	want := []Placement{
		{ID: 1, Placement: 1, Cols: 50, Rows: 10}, // shrunk to the pane; drawn twice, recorded once
		{ID: 2, Placement: 1, Cols: 5, Rows: 2},   // natural size
		{ID: 3, Placement: 1, Cols: 44, Rows: 5},  // a reply's body: 50 - 4 - 2
	}
	if len(d.Placements) != len(want) {
		t.Fatalf("placements = %+v", d.Placements)
	}
	for i := range want {
		if d.Placements[i] != want[i] {
			t.Errorf("placement %d = %+v, want %+v", i, d.Placements[i], want[i])
		}
	}
}

// One picture at two widths: each size is a placement of its own, and its
// cells name it, so neither copy shows cropped to the other's size.
func TestOnePictureAtTwoSizesGetsAPlacementEach(t *testing.T) {
	issue := testIssue()
	issue.Description = "![wide](https://u/w)"
	in := testInput(issue, 50, 40)
	in.Graphics = true
	in.Cell = images.CellSize{Width: 10, Height: 20}
	in.Images = map[string]Image{"https://u/w": {State: ImageReady, ID: 1, PixelW: 1000, PixelH: 400}}
	in.Activity = ActivityView{State: ActivityReady, Activity: &model.Activity{Entries: []model.Entry{
		{Actor: "Ada", Comment: &model.Comment{Body: "![again](https://u/w)"}},
	}}}
	d := Build(in)
	checkWidths(t, d)
	want := []Placement{
		{ID: 1, Placement: 1, Cols: 50, Rows: 10},
		{ID: 1, Placement: 2, Cols: 48, Rows: 10}, // a comment's body: 50 - 2
	}
	if len(d.Placements) != 2 || d.Placements[0] != want[0] || d.Placements[1] != want[1] {
		t.Fatalf("placements = %+v, want %+v", d.Placements, want)
	}
	var first, second int
	for _, row := range d.Body {
		if strings.Contains(row, "\x1b[58;5;1m") {
			first++
		}
		if strings.Contains(row, "\x1b[58;5;2m") {
			second++
		}
	}
	if first != 10 || second != 10 {
		t.Errorf("rows naming placement 1: %d, 2: %d", first, second)
	}
}

func TestHeaderFieldsLoseTabsAndControlCharacters(t *testing.T) {
	issue := testIssue()
	issue.Title = "Title\twith a tab then more"
	issue.Team = "Te\x07am"
	d := Build(testInput(issue, 60, 30))
	checkWidths(t, d)
	text := strings.Join(plain(d.Pinned), "\n")
	if !strings.Contains(text, "Title   with a tab then more") || !strings.Contains(text, "Team") {
		t.Fatalf("header:\n%s", text)
	}
	if strings.ContainsAny(strings.Join(d.Pinned, ""), "\t\a") {
		t.Fatal("a control character is left in the header")
	}
}

func TestCleanLine(t *testing.T) {
	for _, c := range []struct{ in, want string }{
		{"plain", "plain"},
		{"Title\twith", "Title   with"},
		{"\tx", "        x"},
		{"12345678\tx", "12345678        x"},
		{"bell\x07 and\r cr\nnl", "bell and crnl"},
		{"del\x7f", "del"},
		{"\x1b[31mred\x1b[m\tx", "\x1b[31mred\x1b[m     x"},
		{"日本\tx", "日本    x"},
	} {
		if got := CleanLine(c.in); got != c.want {
			t.Errorf("CleanLine(%q) = %q, want %q", c.in, got, c.want)
		}
	}
	if got := CleanLines("a\tb\nc\x07d"); got != "a       b\ncd" {
		t.Errorf("CleanLines = %q", got)
	}
}

func TestViewSlicesAndMarksMore(t *testing.T) {
	issue := testIssue()
	var sb strings.Builder
	for i := range 30 {
		sb.WriteString("Line " + string(rune('A'+i)) + "\n\n")
	}
	issue.Description = sb.String()
	d := Build(testInput(issue, 40, 20))
	checkWidths(t, d)
	pinned := len(d.Pinned)
	if pinned != 5 {
		t.Fatalf("pinned = %d", pinned)
	}
	viewH := d.ViewHeight(20)
	if viewH != 15 || d.MaxScroll(20) != len(d.Body)-15 {
		t.Errorf("view height %d, max scroll %d, body %d", viewH, d.MaxScroll(20), len(d.Body))
	}

	// At the top: no ↑, a ↓ more at the bottom right.
	rows := viewRows(d, 0, 20)
	if len(rows) != 20 {
		t.Fatalf("view has %d rows", len(rows))
	}
	for i, r := range rows {
		if xansi.StringWidth(r) != 40 {
			t.Errorf("view row %d is %d wide", i, xansi.StringWidth(r))
		}
	}
	if strings.Contains(rows[pinned], "↑") {
		t.Errorf("↑ at the top: %q", rows[pinned])
	}
	if !strings.HasSuffix(rows[19], " ↓ more ") {
		t.Errorf("last row = %q", rows[19])
	}
	if rows[pinned] != xansi.Strip(d.Body[0]) {
		t.Errorf("first body row = %q", rows[pinned])
	}

	// Scrolled: ↑ on the first body row; the rows are Body's from scroll.
	rows = viewRows(d, 4, 20)
	if !strings.HasSuffix(rows[pinned], " ↑ ") {
		t.Errorf("row %d = %q", pinned, rows[pinned])
	}
	if rows[pinned+1] != xansi.Strip(d.Body[5]) {
		t.Errorf("row %d = %q, want %q", pinned+1, rows[pinned+1], xansi.Strip(d.Body[5]))
	}
	// The marker style: black on 244.
	raw := strings.Split(d.View(4, 20), "\n")
	if !strings.Contains(raw[pinned], moreMarker.Render(" ↑ ")) || !strings.Contains(raw[19], moreMarker.Render(" ↓ more ")) {
		t.Errorf("marker styles: %q / %q", raw[pinned], raw[19])
	}

	// Past the end clamps to the end: no ↓.
	rows = viewRows(d, 10000, 20)
	if strings.Contains(rows[19], "↓") {
		t.Errorf("↓ at the end: %q", rows[19])
	}
	if rows[19] != xansi.Strip(d.Body[len(d.Body)-1]) {
		t.Errorf("last row = %q, want the last body row", rows[19])
	}
	if got := viewRows(d, -5, 20); strings.Join(got, "\n") != strings.Join(viewRows(d, 0, 20), "\n") {
		t.Error("negative scroll isn't clamped to 0")
	}
}

func TestViewPadsAShortDocument(t *testing.T) {
	d := Build(testInput(testIssue(), 30, 30))
	v := d.View(3, 30)
	rows := strings.Split(v, "\n")
	if len(rows) != 30 {
		t.Fatalf("rows = %d", len(rows))
	}
	for i, r := range rows {
		if xansi.StringWidth(r) != 30 {
			t.Errorf("row %d is %d wide", i, xansi.StringWidth(r))
		}
		if strings.ContainsAny(xansi.Strip(r), "↑↓") {
			t.Errorf("row %d has a marker: %q", i, r)
		}
	}
	if d.MaxScroll(30) != 0 {
		t.Errorf("max scroll = %d", d.MaxScroll(30))
	}
	if d.View(0, 0) != "" {
		t.Error("a zero-height view isn't empty")
	}
}

func TestRowsFitNarrowPanes(t *testing.T) {
	in := testInput(imageIssue(), 0, 30)
	in.Activity = ActivityView{State: ActivityReady, Activity: testActivity()}
	in.ReactTarget = 0
	for _, w := range []int{0, 1, 3, 5, 8, 13, 21} {
		in.Width = w
		d := Build(in)
		checkWidths(t, d)
		for i, r := range strings.Split(d.View(2, 12), "\n") {
			if xansi.StringWidth(r) != w {
				t.Errorf("width %d: view row %d is %d wide", w, i, xansi.StringWidth(r))
			}
		}
	}
}

package columns

import (
	"slices"
	"testing"
	"time"

	"github.com/delianides/linear-tui/internal/model"
)

// 2026-11-04T12:00:00Z
var testNow = time.Unix(1793793600, 0)

func TestAgoPicksOneCoarseUnit(t *testing.T) {
	for _, tc := range []struct{ iso, want string }{
		{"2026-11-04T11:15:00.000Z", "45m"},
		{"2026-11-04T07:00:00.000Z", "5h"},
		{"2026-11-01T10:00:00.000Z", "3d"},
		{"2026-10-12T12:00:00.000Z", "3w"},
		{"2026-07-01T12:00:00.000Z", "4mo"},
		{"2024-10-01T12:00:00.000Z", "2y"},
		{"", ""},
		// A clock slightly behind Linear's shouldn't go negative.
		{"2026-11-04T12:00:30.000Z", "0m"},
	} {
		if got := Ago(tc.iso, testNow); got != tc.want {
			t.Errorf("Ago(%q) = %q, want %q", tc.iso, got, tc.want)
		}
	}
}

func TestSLATimeLeftSoonBreachedNone(t *testing.T) {
	for _, tc := range []struct {
		at    string
		text  string
		state SLAState
	}{
		{"2026-11-06T16:00:00.000Z", "2d 4h", SLAOK},
		{"2026-11-06T12:01:00.000Z", "2d 0h", SLAOK},   // just over 2 days
		{"2026-11-06T12:00:00.000Z", "2d 0h", SLAWarn}, // exactly 2 days
		{"2026-11-05T18:00:00.000Z", "1d 6h", SLAWarn},
		{"2026-11-05T12:00:00.000Z", "1d 0h", SLAWarn}, // exactly 24h
		{"2026-11-05T11:59:00.000Z", "23h 59m", SLASoon},
		{"2026-11-04T15:12:00.000Z", "3h 12m", SLASoon},
		{"2026-11-04T07:00:00.000Z", "breached 5h", SLABreached},
	} {
		got, ok := SLAText(tc.at, testNow)
		if !ok || got.Text != tc.text || got.State != tc.state {
			t.Errorf("SLAText(%q) = %+v, %v; want %q state %d", tc.at, got, ok, tc.text, tc.state)
		}
	}
	if _, ok := SLAText("", testNow); ok {
		t.Error("no SLA should give ok = false")
	}
}

func TestLayoutTitleTakesTheLeftoverWidth(t *testing.T) {
	placed := Layout([]model.Column{model.ColID, model.ColTitle, model.ColStatus, model.ColPriority}, []int{8, 0, 13, 3}, 80)
	want := []Placed{
		{Column: model.ColID, Col: 2, Width: 8},
		{Column: model.ColTitle, Col: 12, Width: 48},
		{Column: model.ColStatus, Col: 62, Width: 13},
		{Column: model.ColPriority, Col: 77, Width: 3},
	}
	if !slices.Equal(placed, want) {
		t.Errorf("got %+v, want %+v", placed, want)
	}
}

func TestLayoutTooNarrowDropsFromTheRightNeverIDOrTitle(t *testing.T) {
	// margin 2 + id 8 + title 24 + sla 11 + status 13 + gaps 6 = 64 > 55;
	// without status it's 49, which fits.
	placed := Layout([]model.Column{model.ColID, model.ColTitle, model.ColSLA, model.ColStatus}, []int{8, 0, 11, 13}, 55)
	if len(placed) != 3 || placed[2].Column != model.ColSLA {
		t.Errorf("got %+v, want id, title, sla", placed)
	}

	tiny := Layout([]model.Column{model.ColTitle, model.ColID, model.ColAge}, []int{0, 8, 3}, 10)
	if len(tiny) != 2 || tiny[0].Column != model.ColTitle || tiny[1].Column != model.ColID {
		t.Errorf("got %+v, want title, id", tiny)
	}
}

func TestLayoutWithoutATitleColumnsKeepNaturalWidths(t *testing.T) {
	placed := Layout([]model.Column{model.ColID, model.ColAge}, []int{8, 3}, 80)
	if want := (Placed{Column: model.ColAge, Col: 12, Width: 3}); placed[1] != want {
		t.Errorf("got %+v, want %+v", placed[1], want)
	}
}

func TestNaturalWidthsMeasureCellsUpToTheCap(t *testing.T) {
	issues := []model.Issue{
		{Identifier: "PMS-1", Title: "a very long title indeed", Team: "PMS", Assignee: "日本語"},
		{Identifier: "PMS-10042", Team: "Integrations Team"},
	}
	cols := []model.Column{model.ColID, model.ColTitle, model.ColTeam, model.ColAssignee, model.ColAge}
	text := func(c model.Column, i *model.Issue) string {
		switch c {
		case model.ColID:
			return i.Identifier
		case model.ColTitle:
			return i.Title
		case model.ColTeam:
			return i.Team
		case model.ColAssignee:
			return i.Assignee
		}
		return ""
	}
	// ID: widest cell. Title: just its header. Team: capped at 8.
	// Assignee: header beats three double-width cells (6). Age: header.
	want := []int{9, 5, 8, 8, 3}
	if got := NaturalWidths(cols, issues, text); !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	wide := []model.Issue{{Assignee: "日本語の名前です"}}
	if got := NaturalWidths([]model.Column{model.ColAssignee}, wide, text); got[0] != 16 {
		t.Errorf("double-width cells should count two each, got %d", got[0])
	}
}

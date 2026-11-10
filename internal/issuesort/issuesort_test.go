package issuesort

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/delianides/linear-tui/internal/model"
)

type opts struct {
	priority  uint8
	sla       string
	updated   string
	project   string
	milestone *model.Milestone
}

func issue(id string, o opts) model.Issue {
	return model.Issue{
		UUID:          id,
		Identifier:    id,
		StateType:     model.StateUnstarted,
		Priority:      o.priority,
		SLABreachesAt: o.sla,
		UpdatedAt:     o.updated,
		Project:       o.project,
		Milestone:     o.milestone,
	}
}

func describe(rows []Row, issues []model.Issue) string {
	parts := make([]string, len(rows))
	for n, r := range rows {
		if r.Header != nil {
			m := r.Header.Milestone
			if m == "" {
				m = "none"
			}
			parts[n] = fmt.Sprintf("[%s:%d]", m, r.Header.Count)
		} else {
			parts[n] = issues[r.Issue].Identifier
		}
	}
	return strings.Join(parts, " ")
}

func expectOrder(t *testing.T, want string, issues []model.Issue, by model.SortBy) {
	t.Helper()
	all := make([]int, len(issues))
	for i := range all {
		all[i] = i
	}
	if got := describe(Arrange(issues, all, by), issues); got != want {
		t.Errorf("%s: got %q, want %q", by.Label(), got, want)
	}
}

func TestSLASoonestFirstBreachedAtTopNoneLastTiesStable(t *testing.T) {
	list := []model.Issue{
		issue("A", opts{}),
		issue("B", opts{sla: "2026-11-06T13:00:00.000Z"}),
		issue("C", opts{sla: "2026-11-01T09:00:00.000Z"}), // already past
		issue("D", opts{sla: "2026-11-04T08:00:00.000Z"}),
		issue("E", opts{}),
	}
	expectOrder(t, "C D B A E", list, model.SortSLA)
}

func TestPriorityUrgentFirstNoneLast(t *testing.T) {
	list := []model.Issue{
		issue("A", opts{priority: 0}),
		issue("B", opts{priority: 3}),
		issue("C", opts{priority: 1}),
		issue("D", opts{priority: 4}),
		issue("E", opts{priority: 3}),
	}
	expectOrder(t, "C B E D A", list, model.SortPriority)
}

func TestUpdatedNewestFirstLinearKeepsInputOrder(t *testing.T) {
	list := []model.Issue{
		issue("A", opts{updated: "2026-10-01T00:00:00Z"}),
		issue("B", opts{updated: "2026-11-02T00:00:00Z"}),
		issue("C", opts{updated: "2026-10-15T00:00:00Z"}),
	}
	expectOrder(t, "B C A", list, model.SortUpdated)
	expectOrder(t, "A B C", list, model.SortLinear)
}

func TestMilestoneGroupedInOrderWithHeadersNoneLastPriorityInside(t *testing.T) {
	impl := &model.Milestone{Name: "Implementation", Order: 1015}
	design := &model.Milestone{Name: "Design", Order: -65}
	list := []model.Issue{
		issue("A", opts{project: "P", milestone: impl, priority: 4}),
		issue("B", opts{project: "P"}),
		issue("C", opts{project: "P", milestone: design}),
		issue("D", opts{project: "P", milestone: impl, priority: 1}),
		issue("E", opts{project: "P", priority: 2}),
	}
	expectOrder(t, "[Design:1] C [Implementation:2] D A [none:2] E B", list, model.SortMilestone)
}

func TestMilestoneSameNamedInDifferentProjectsStaySeparate(t *testing.T) {
	m := &model.Milestone{Name: "QA", Order: 1}
	list := []model.Issue{
		issue("A", opts{project: "Zeta", milestone: m}),
		issue("B", opts{project: "Alpha", milestone: m}),
	}
	expectOrder(t, "[QA:1] B [QA:1] A", list, model.SortMilestone)
}

func TestArrangeRespectsTheFilteredSubset(t *testing.T) {
	list := []model.Issue{issue("A", opts{priority: 2}), issue("B", opts{priority: 1}), issue("C", opts{priority: 1})}
	matching := []int{0, 2}
	rows := Arrange(list, matching, model.SortPriority)
	if len(rows) != 2 {
		t.Fatalf("got %d rows, want 2", len(rows))
	}
	if rows[0].Issue != 2 {
		t.Errorf("rows[0].Issue = %d, want 2", rows[0].Issue)
	}
	if matching[0] != 0 || matching[1] != 2 {
		t.Errorf("Arrange reordered the caller's slice: %v", matching)
	}
}

func TestParseISO(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want int64
		ok   bool
	}{
		{"1970-01-01T00:00:00Z", 0, true},
		{"2026-11-06T13:02:09.878Z", 1793970129, true},
		{"soon", 0, false},
	} {
		got, ok := ParseISO(tc.in)
		if ok != tc.ok || (ok && got.Unix() != tc.want) {
			t.Errorf("ParseISO(%q) = %d, %v; want %d, %v", tc.in, got.Unix(), ok, tc.want, tc.ok)
		}
	}
}

func TestSLAText(t *testing.T) {
	const at = "2026-11-06T13:00:00.000Z"
	ts, _ := ParseISO(at)
	before := func(secs int64) time.Time { return ts.Add(-time.Duration(secs) * time.Second) }

	far, _ := SLAText(at, before(2*86400+4*3600+59))
	if far.Text != "2d 4h left" || far.Band != SLAGreen {
		t.Errorf("far = %+v", far)
	}
	mid, _ := SLAText(at, before(30*3600))
	if mid.Text != "1d 6h left" || mid.Band != SLAYellow {
		t.Errorf("mid = %+v", mid)
	}
	near, _ := SLAText(at, before(5*3600+12*60))
	if near.Text != "5h 12m left" || near.Band != SLARed {
		t.Errorf("near = %+v", near)
	}
	past, _ := SLAText(at, ts.Add(3*time.Hour))
	if past.Text != "breached 3h 0m ago" || past.Band != SLARed {
		t.Errorf("past = %+v", past)
	}
	if _, ok := SLAText("", ts); ok {
		t.Error("no SLA should give ok = false")
	}
}

func TestBandFor(t *testing.T) {
	for _, tc := range []struct {
		left int64
		want SLABand
	}{
		{-60, SLARed},
		{0, SLARed},
		{86400 - 1, SLARed},
		{86400, SLAYellow},     // exactly 24h
		{2 * 86400, SLAYellow}, // exactly 2 days
		{2*86400 + 1, SLAGreen},
		{10 * 86400, SLAGreen},
	} {
		if got := BandFor(tc.left); got != tc.want {
			t.Errorf("BandFor(%d) = %d, want %d", tc.left, got, tc.want)
		}
	}
}

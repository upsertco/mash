// Package issuesort orders a tab's issues and groups them under milestone
// headers. Pure: takes issues in, gives display rows out. (Named so it
// doesn't shadow the standard library's sort.)
package issuesort

import (
	"cmp"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/delianides/linear-tui/internal/model"
)

// Row is one line of the list: an issue, or a group header above some
// issues.
type Row struct {
	// Index into the tab's issues. Unused when Header is set.
	Issue int
	// Set for a header row.
	Header *Header
}

type Header struct {
	// Project of the issues under this header ("" if none).
	Project string
	// "" means the "No milestone" group.
	Milestone string
	Count     int
}

// Arrange returns matching (indices into issues) ordered by by, as rows.
// SortMilestone also puts a header row before each group.
func Arrange(issues []model.Issue, matching []int, by model.SortBy) []Row {
	order := slices.Clone(matching)

	// A stable sort, so equal items keep Linear's order.
	var compare func(a, b *model.Issue) int
	switch by {
	case model.SortSLA:
		compare = bySLA
	case model.SortMilestone:
		compare = byMilestone
	case model.SortPriority:
		compare = byPriority
	case model.SortUpdated:
		compare = byUpdated
	}
	if compare != nil {
		slices.SortStableFunc(order, func(a, b int) int { return compare(&issues[a], &issues[b]) })
	}

	if by != model.SortMilestone {
		rows := make([]Row, len(order))
		for k, i := range order {
			rows[k] = Row{Issue: i}
		}
		return rows
	}

	var rows []Row
	for start := 0; start < len(order); {
		// Find where this group ends, so the header can show its size.
		end := start + 1
		for end < len(order) && sameGroup(&issues[order[start]], &issues[order[end]]) {
			end++
		}
		first := &issues[order[start]]
		h := &Header{Project: first.Project, Count: end - start}
		if first.Milestone != nil {
			h.Milestone = first.Milestone.Name
		}
		rows = append(rows, Row{Header: h})
		for _, i := range order[start:end] {
			rows = append(rows, Row{Issue: i})
		}
		start = end
	}
	return rows
}

// priorityRank puts urgent (1) first and none (0) last.
func priorityRank(p uint8) uint8 {
	if p == 0 {
		return 5
	}
	return p
}

func byPriority(a, b *model.Issue) int {
	return cmp.Compare(priorityRank(a.Priority), priorityRank(b.Priority))
}

// bySLA puts the soonest breach first (already-breached times are
// earliest, so they lead) and no SLA last.
func bySLA(a, b *model.Issue) int {
	x, y := a.SLABreachesAt, b.SLABreachesAt
	switch {
	case x == "" && y == "":
		return 0
	case x == "":
		return 1
	case y == "":
		return -1
	}
	return strings.Compare(x, y)
}

// byUpdated puts the most recently updated first.
func byUpdated(a, b *model.Issue) int {
	return strings.Compare(b.UpdatedAt, a.UpdatedAt)
}

// byMilestone orders groups by project then milestone order, with "No
// milestone" last. Inside a group: priority.
func byMilestone(a, b *model.Issue) int {
	if sameGroup(a, b) {
		return byPriority(a, b)
	}
	mx, my := a.Milestone, b.Milestone
	if mx == nil {
		return 1
	}
	if my == nil {
		return -1
	}
	if c := strings.Compare(a.Project, b.Project); c != 0 {
		return c
	}
	if mx.Order != my.Order {
		return cmp.Compare(mx.Order, my.Order)
	}
	return strings.Compare(mx.Name, my.Name)
}

func sameGroup(a, b *model.Issue) bool {
	ma, mb := a.Milestone, b.Milestone
	if ma == nil || mb == nil {
		return ma == nil && mb == nil
	}
	return a.Project == b.Project && ma.Name == mb.Name && ma.Order == mb.Order
}

// ---------------------------------------------------------------- SLA display

// ParseISO reads "YYYY-MM-DDTHH:MM:SS..." as UTC, ignoring anything after
// the seconds. ok is false if it doesn't look like that.
func ParseISO(s string) (t time.Time, ok bool) {
	if len(s) < 19 || s[4] != '-' || s[7] != '-' || s[10] != 'T' {
		return time.Time{}, false
	}
	var n [6]int
	for k, span := range [6][2]int{{0, 4}, {5, 7}, {8, 10}, {11, 13}, {14, 16}, {17, 19}} {
		v, err := strconv.Atoi(s[span[0]:span[1]])
		if err != nil {
			return time.Time{}, false
		}
		n[k] = v
	}
	return time.Date(n[0], time.Month(n[1]), n[2], n[3], n[4], n[5], 0, time.UTC), true
}

// SLABand is how close an SLA is to running out; it picks the SLA's color.
type SLABand int

const (
	// More than 2 days left: green.
	SLAGreen SLABand = iota
	// 1 to 2 days left: yellow.
	SLAYellow
	// Under a day left, or breached: red.
	SLARed
)

// BandFor is the band for an SLA with `left` seconds to go (negative once
// it's breached).
func BandFor(left int64) SLABand {
	switch {
	case left < 86400:
		return SLARed
	case left <= 2*86400:
		return SLAYellow
	}
	return SLAGreen
}

// SLA is an SLA as the preview shows it.
type SLA struct {
	// "2d 4h left", "5h 12m left", "breached 3h 0m ago".
	Text string
	Band SLABand
}

// SLAText describes an SLA that runs out at breachesAt, as of now. ok is
// false when breachesAt doesn't parse (no SLA).
func SLAText(breachesAt string, now time.Time) (sla SLA, ok bool) {
	at, ok := ParseISO(breachesAt)
	if !ok {
		return SLA{}, false
	}
	left := at.Unix() - now.Unix()
	abs := left
	if abs < 0 {
		abs = -abs
	}
	days := abs / 86400
	hours := (abs % 86400) / 3600
	mins := (abs % 3600) / 60
	var span string
	switch {
	case days > 0:
		span = fmt.Sprintf("%dd %dh", days, hours)
	case hours > 0:
		span = fmt.Sprintf("%dh %dm", hours, mins)
	default:
		span = fmt.Sprintf("%dm", mins)
	}
	if left < 0 {
		return SLA{Text: "breached " + span + " ago", Band: SLARed}, true
	}
	return SLA{Text: span + " left", Band: BandFor(left)}, true
}

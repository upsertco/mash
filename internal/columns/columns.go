// Package columns is the issue list's columns: their headers, compact time
// text, and how they share the width of the list. No drawing here. Widths
// are terminal cells.
package columns

import (
	"fmt"
	"math"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/delianides/linear-tui/internal/issuesort"
	"github.com/delianides/linear-tui/internal/model"
)

const (
	// Columns start after the selection marker and sit Gap apart.
	Margin = 2
	Gap    = 2
	// The title never shrinks below this; other columns are dropped first.
	MinTitle = 24
)

func Header(c model.Column) string {
	switch c {
	case model.ColID:
		return "ID"
	case model.ColTitle:
		return "Title"
	case model.ColStatus:
		return "Status"
	case model.ColPriority:
		return "Pri"
	case model.ColSLA:
		return "SLA"
	case model.ColAge:
		return "Age"
	case model.ColUpdated:
		return "Updated"
	case model.ColProject:
		return "Project"
	case model.ColMilestone:
		return "Milestone"
	case model.ColTeam:
		return "Team"
	case model.ColCycle:
		return "Cycle"
	case model.ColAssignee:
		return "Assignee"
	}
	return string(c)
}

// MaxWidth is the widest a column gets, however long its contents. Text
// past this is cut off. (Title has no cap: it takes the leftover width.)
func MaxWidth(c model.Column) int {
	switch c {
	case model.ColID:
		return 14
	case model.ColStatus, model.ColAssignee:
		return 16
	case model.ColProject:
		return 24
	case model.ColMilestone:
		return 20
	case model.ColCycle:
		return 14
	case model.ColTeam:
		return 8
	case model.ColPriority:
		return 3
	case model.ColSLA:
		return 13 // "breached 11mo"
	case model.ColAge, model.ColUpdated:
		return 4
	}
	return math.MaxInt
}

// NaturalWidths is how wide each column wants to be: as wide as its header
// or its widest cell, up to MaxWidth. Measured over all the tab's issues so
// widths don't jump while scrolling. The title's is just its header, since
// it takes whatever is left. text gives what a column shows for an issue.
func NaturalWidths(cols []model.Column, issues []model.Issue, text func(model.Column, *model.Issue) string) []int {
	out := make([]int, len(cols))
	for k, c := range cols {
		w := ansi.StringWidth(Header(c))
		if c != model.ColTitle {
			for i := range issues {
				w = max(w, ansi.StringWidth(text(c, &issues[i])))
			}
			w = min(w, MaxWidth(c))
		}
		out[k] = w
	}
	return out
}

// ---------------------------------------------------------------- time text

// coarse is a span in one coarse unit: "45m", "5h", "3d", "2w", "4mo", "1y".
func coarse(secs int64) string {
	days := secs / 86400
	switch {
	case secs < 3600:
		return fmt.Sprintf("%dm", secs/60)
	case secs < 86400:
		return fmt.Sprintf("%dh", secs/3600)
	case days < 14:
		return fmt.Sprintf("%dd", days)
	case days < 60:
		return fmt.Sprintf("%dw", days/7)
	case days < 365:
		return fmt.Sprintf("%dmo", days/30)
	}
	return fmt.Sprintf("%dy", days/365)
}

// Ago is how long ago iso was, in one unit ("3d"). "" if it doesn't parse.
func Ago(iso string, now time.Time) string {
	t, ok := issuesort.ParseISO(iso)
	if !ok {
		return ""
	}
	// A clock slightly behind Linear's shouldn't go negative.
	return coarse(max(0, now.Unix()-t.Unix()))
}

type SLAState int

const (
	// More than 2 days left.
	SLAOK SLAState = iota
	// 1 to 2 days left.
	SLAWarn
	// Under 24h left.
	SLASoon
	SLABreached
)

type SLA struct {
	Text  string
	State SLAState
}

// SLAText is short SLA text for a list cell: "2d 4h", "3h 12m", "45m", or
// "breached 5h" once it's past. ok is false when there's no SLA.
func SLAText(breachesAt string, now time.Time) (sla SLA, ok bool) {
	at, ok := issuesort.ParseISO(breachesAt)
	if !ok {
		return SLA{}, false
	}
	left := at.Unix() - now.Unix()
	if left < 0 {
		return SLA{Text: "breached " + coarse(-left), State: SLABreached}, true
	}
	days := left / 86400
	hours := (left % 86400) / 3600
	mins := (left % 3600) / 60
	var text string
	switch {
	case days > 0:
		text = fmt.Sprintf("%dd %dh", days, hours)
	case hours > 0:
		text = fmt.Sprintf("%dh %dm", hours, mins)
	default:
		text = fmt.Sprintf("%dm", mins)
	}
	state := SLAOK
	switch issuesort.BandFor(left) {
	case issuesort.SLARed:
		state = SLASoon
	case issuesort.SLAYellow:
		state = SLAWarn
	}
	return SLA{Text: text, State: state}, true
}

// ---------------------------------------------------------------- layout

type Placed struct {
	Column model.Column
	// Offset from the left edge of the list.
	Col   int
	Width int
}

// Layout positions columns across total cells. natural[i] is how wide
// column i wants to be (ignored for the title, which takes what's left).
// If they don't fit, columns are dropped from the right, but never the ID
// or the title.
func Layout(columns []model.Column, natural []int, total int) []Placed {
	n := min(len(columns), len(natural))
	keep := make([]bool, n)
	for i := range keep {
		keep[i] = true
	}

	// Width everything but the title needs, with the title at its minimum.
	needed := func() int {
		sum, count := Margin, 0
		for i, c := range columns[:n] {
			if !keep[i] {
				continue
			}
			if c == model.ColTitle {
				sum += MinTitle
			} else {
				sum += natural[i]
			}
			count++
		}
		return sum + Gap*max(count-1, 0)
	}

	for needed() > total {
		// Drop the rightmost column we're allowed to.
		dropped := false
		for i := n - 1; i >= 0; i-- {
			if keep[i] && columns[i] != model.ColID && columns[i] != model.ColTitle {
				keep[i] = false
				dropped = true
				break
			}
		}
		if !dropped {
			break // only ID and title left; they get clipped
		}
	}

	spare := max(total-needed(), 0)
	var out []Placed
	col := Margin
	for i, c := range columns[:n] {
		if !keep[i] {
			continue
		}
		width := natural[i]
		if c == model.ColTitle {
			width = MinTitle + spare
		}
		out = append(out, Placed{Column: c, Col: col, Width: width})
		col += width + Gap
	}
	return out
}

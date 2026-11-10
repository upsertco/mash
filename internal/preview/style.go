package preview

import (
	"image/color"

	"charm.land/lipgloss/v2"

	"github.com/delianides/linear-tui/internal/colors"
	"github.com/delianides/linear-tui/internal/issuesort"
	"github.com/delianides/linear-tui/internal/model"
)

// Colors shared with the list (package app draws with these too).
var (
	Accent  = lipgloss.ANSIColor(141)
	Dim     = lipgloss.NewStyle().Foreground(lipgloss.ANSIColor(244))
	ErrText = lipgloss.NewStyle().Foreground(lipgloss.ANSIColor(203))
	CodeBg  = lipgloss.ANSIColor(236)
)

// Icons are Nerd Font icons for the header fields (and the help screen's
// key).
var Icons = struct {
	Assignee, Team, Project, Milestone, Cycle, SLA, Branch,
	Urgent, High, Medium, Low string
}{
	Assignee:  "",
	Team:      "",
	Project:   "\U000F01A7",
	Milestone: "",
	Cycle:     "",
	SLA:       "",
	Branch:    "",
	Urgent:    "\U000F0029",
	High:      "\U000F08BE",
	Medium:    "\U000F08BD",
	Low:       "\U000F08BC",
}

// The traffic-light colors SLAs and priorities share. Saturated, so they
// stand out from the rest of the text; the same as the cmux SLA pills.
var (
	Red    = lipgloss.NewStyle().Foreground(lipgloss.Color("#FF3B30"))
	Yellow = lipgloss.NewStyle().Foreground(lipgloss.Color("#FFCC00"))
	Green  = lipgloss.NewStyle().Foreground(lipgloss.Color("#34C759"))
)

// SLAStyle colors an SLA by how close it is: green over 2 days left,
// yellow 1 to 2 days, red under a day or breached.
func SLAStyle(b issuesort.SLABand) lipgloss.Style {
	switch b {
	case issuesort.SLARed:
		return Red
	case issuesort.SLAYellow:
		return Yellow
	}
	return Green
}

// PriorityStyle colors Linear's priority: urgent red, high yellow, medium
// green, low gray. No priority is plain.
func PriorityStyle(p uint8) lipgloss.Style {
	switch p {
	case 1:
		return Red
	case 2:
		return Yellow
	case 3:
		return Green
	case 4:
		return Dim
	}
	return lipgloss.NewStyle()
}

// StateShape is a shape for each kind of status, like Linear's.
func StateShape(t model.StateType) string {
	switch t {
	case model.StateTriage:
		return "◇"
	case model.StateBacklog:
		return "◌"
	case model.StateStarted:
		return "◐"
	case model.StateCompleted:
		return "●"
	case model.StateCanceled, model.StateDuplicate:
		return "⊘"
	}
	return "○"
}

// StateStyle is a status in Linear's color for it, or, when there's none, a
// color for the kind of state it is.
func StateStyle(t model.StateType, c *model.RGB) lipgloss.Style {
	if c != nil {
		r := colors.Readable(*c)
		return lipgloss.NewStyle().Foreground(color.RGBA{R: r[0], G: r[1], B: r[2], A: 255})
	}
	var fg color.Color
	switch t {
	case model.StateStarted:
		fg = lipgloss.ANSIColor(179)
	case model.StateCompleted:
		fg = lipgloss.ANSIColor(114)
	case model.StateTriage:
		fg = lipgloss.ANSIColor(209)
	case model.StateUnstarted:
		fg = lipgloss.ANSIColor(250)
	default:
		return Dim
	}
	return lipgloss.NewStyle().Foreground(fg)
}

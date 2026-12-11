// Package action turns an action's steps and an issue into something to
// run. Running it lives in package app; this package is pure so it can be
// tested.
package action

import (
	"strconv"
	"strings"
	"time"
)

// Ask is a field the user is asked to pick when the action runs.
type Ask string

const (
	AskStatus   Ask = "status"
	AskTeam     Ask = "team"
	AskLabels   Ask = "labels"
	AskAssignee Ask = "assignee"
	AskPriority Ask = "priority"
	AskSLA      Ask = "sla"
	// One of the milestones of the issue's project, or none.
	AskMilestone Ask = "milestone"
)

type Priority string

const (
	PriorityNone   Priority = "none"
	PriorityUrgent Priority = "urgent"
	PriorityHigh   Priority = "high"
	PriorityMedium Priority = "medium"
	PriorityLow    Priority = "low"
)

// LinearValue is Linear's numeric priority for p.
func (p Priority) LinearValue() uint8 {
	switch p {
	case PriorityUrgent:
		return 1
	case PriorityHigh:
		return 2
	case PriorityMedium:
		return 3
	case PriorityLow:
		return 4
	}
	return 0
}

// Priorities is every priority, in the order Linear lists them.
var Priorities = []Priority{PriorityNone, PriorityUrgent, PriorityHigh, PriorityMedium, PriorityLow}

// PriorityOf is the priority for Linear's number.
func PriorityOf(linear uint8) Priority {
	for _, p := range Priorities {
		if p.LinearValue() == linear {
			return p
		}
	}
	return PriorityNone
}

// Title is p as Linear shows it.
func (p Priority) Title() string {
	switch p {
	case PriorityUrgent:
		return "Urgent"
	case PriorityHigh:
		return "High"
	case PriorityMedium:
		return "Medium"
	case PriorityLow:
		return "Low"
	}
	return "No priority"
}

// NoSLA is how an SLA step or answer says to remove the SLA.
const NoSLA = "none"

// MaxSLA is the longest SLA mash will set. An SLA is counted in hours or
// days; much more than this is a typo.
const MaxSLA = 365 * 24 * time.Hour

// SLAChoices is how long an SLA can be set to run when mash asks, besides
// a length you type.
var SLAChoices = []time.Duration{2 * time.Hour, 24 * time.Hour, 3 * 24 * time.Hour, 7 * 24 * time.Hour}

// slaUnits is the units an SLA's length is written in, longest first.
var slaUnits = []struct {
	short, one, many string
	length           time.Duration
}{
	{"w", "week", "weeks", 7 * 24 * time.Hour},
	{"d", "day", "days", 24 * time.Hour},
	{"h", "hour", "hours", time.Hour},
	{"m", "minute", "minutes", time.Minute},
}

// ParseSLA reads how long an SLA runs, counted from when it is set: a
// whole number and m, h, d or w ("90m", "24h", "3d", "1w"), or "none" to
// remove the SLA, which is 0. ok is false for anything else, and for a
// length over MaxSLA.
func ParseSLA(s string) (d time.Duration, ok bool) {
	s = strings.ToLower(strings.TrimSpace(s))
	if s == NoSLA {
		return 0, true
	}
	if len(s) < 2 {
		return 0, false
	}
	n, err := strconv.Atoi(strings.TrimSpace(s[:len(s)-1]))
	if err != nil || n <= 0 {
		return 0, false
	}
	for _, u := range slaUnits {
		if s[len(s)-1:] != u.short {
			continue
		}
		if time.Duration(n) > MaxSLA/u.length {
			return 0, false
		}
		return time.Duration(n) * u.length, true
	}
	return 0, false
}

// slaIn is d in the longest unit that divides it: its count and the unit.
func slaIn(d time.Duration) (n int, short, name string) {
	for _, u := range slaUnits {
		if d >= u.length && d%u.length == 0 {
			n = int(d / u.length)
			if n == 1 {
				return n, u.short, u.one
			}
			return n, u.short, u.many
		}
	}
	return int(d / time.Minute), "m", "minutes"
}

// SLAShort is d as ParseSLA reads it: "2h", "3d", "none" for 0.
func SLAShort(d time.Duration) string {
	if d <= 0 {
		return NoSLA
	}
	n, short, _ := slaIn(d)
	return strconv.Itoa(n) + short
}

// SLAName is d in words: "2 hours", "1 day".
func SLAName(d time.Duration) string {
	n, _, name := slaIn(d)
	return strconv.Itoa(n) + " " + name
}

type StepKind int

const (
	StepStatus       StepKind = iota // Value: state name
	StepTeam                         // Value: team name or key
	StepAddLabels                    // Labels
	StepRemoveLabels                 // Labels
	StepAssign                       // Value: "me" or a person's name
	StepUnassign
	StepPriority // Priority
	StepSLA      // SLA: how long it runs from now; 0 removes it
	StepRun      // Value: a command template, rendered like Action.Command
	StepAsk      // Ask
	// Value: another action's slug. Only in config, before loading puts
	// that action's steps in its place; an Action never has one.
	StepAction
)

// Step is one thing an action does: change the issue in Linear, or run a
// command. Only the field its Kind names is used.
type Step struct {
	Kind     StepKind
	Value    string
	Labels   []string
	Priority Priority
	SLA      time.Duration
	Ask      Ask
}

// IsLinear reports whether this step changes the issue in Linear
// (everything but StepRun).
func (s Step) IsLinear() bool { return s.Kind != StepRun && s.Kind != StepAction }

type Action struct {
	// What the action is called, in the menu and in keybindings: lowercase
	// words joined by dashes ("copy-branch").
	Slug  string
	Steps []Step
	// Legacy form: the same as a single run step.
	Command string
	// nil means ask for confirmation exactly when a step changes Linear.
	Confirm *bool
}

// AllSteps is Steps, or the legacy command as one run step.
func (a Action) AllSteps() []Step {
	if len(a.Steps) > 0 {
		return a.Steps
	}
	if a.Command == "" {
		return nil
	}
	return []Step{{Kind: StepRun, Value: a.Command}}
}

func (a Action) HasLinearStep() bool {
	for _, s := range a.Steps {
		if s.IsLinear() {
			return true
		}
	}
	return false
}

func (a Action) Confirms() bool {
	if a.Confirm != nil {
		return *a.Confirm
	}
	return a.HasLinearStep()
}

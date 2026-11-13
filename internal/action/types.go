// Package action turns an action's steps and an issue into something to
// run. Running it lives in package app; this package is pure so it can be
// tested.
package action

// Ask is a field the user is asked to pick when the action runs.
type Ask string

const (
	AskStatus   Ask = "status"
	AskTeam     Ask = "team"
	AskLabels   Ask = "labels"
	AskAssignee Ask = "assignee"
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

type StepKind int

const (
	StepStatus       StepKind = iota // Value: state name
	StepTeam                         // Value: team name or key
	StepAddLabels                    // Labels
	StepRemoveLabels                 // Labels
	StepAssign                       // Value: "me" or a person's name
	StepUnassign
	StepPriority // Priority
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

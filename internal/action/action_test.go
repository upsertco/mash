package action

import (
	"errors"
	"slices"
	"testing"

	"github.com/delianides/linear-tui/internal/model"
)

var sample = model.Issue{
	UUID:       "u-1",
	Identifier: "PMS-1",
	Title:      "Don't break $HOME `now`",
	URL:        "https://linear.app/x/issue/PMS-1",
	Branch:     "drew/pms-1-fix",
	Team:       "PMS",
	Status:     "In Progress",
	StateType:  model.StateStarted,
}

func TestRenderSubstitutesAndShellQuotes(t *testing.T) {
	got, err := Render("git switch {{branch}} && echo {{ title }}", sample, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := `git switch 'drew/pms-1-fix' && echo 'Don'\''t break $HOME ` + "`now`'"
	if got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestRenderPassesThroughPlainText(t *testing.T) {
	got, err := Render("echo hi", sample, nil)
	if err != nil || got != "echo hi" {
		t.Errorf("got %q, %v", got, err)
	}
}

func TestRenderRejectsBadPlaceholders(t *testing.T) {
	if _, err := Render("{{nope}}", sample, nil); !errors.Is(err, ErrUnknownPlaceholder) {
		t.Errorf("unknown: got %v", err)
	}
	if _, err := Render("echo {{id", sample, nil); !errors.Is(err, ErrUnclosedPlaceholder) {
		t.Errorf("unclosed: got %v", err)
	}
}

func TestFindBadPlaceholder(t *testing.T) {
	tests := []struct {
		in      string
		want    string
		wantBad bool
	}{
		{"open {{url}} {{id}}", "", false},
		{"{{id}} {{nope}}", "nope", true},
		{"echo {{id", "{{", true},
		{"echo {{}}", "", true},
	}
	for _, tt := range tests {
		got, bad := FindBadPlaceholder(tt.in)
		if got != tt.want || bad != tt.wantBad {
			t.Errorf("FindBadPlaceholder(%q) = %q, %v; want %q, %v", tt.in, got, bad, tt.want, tt.wantBad)
		}
	}
}

func TestIssueEnvExportsEveryField(t *testing.T) {
	env := IssueEnv(sample)
	if len(env) != len(Fields) {
		t.Fatalf("got %d vars, want %d", len(env), len(Fields))
	}
	for _, want := range []string{"LINEAR_ISSUE_ID=PMS-1", "LINEAR_ISSUE_BRANCH=drew/pms-1-fix", "LINEAR_ISSUE_PROJECT="} {
		if !slices.Contains(env, want) {
			t.Errorf("missing %q in %v", want, env)
		}
	}
}

func TestLegacyCommandIsOneRunStep(t *testing.T) {
	a := Action{Slug: "t", Command: "echo {{id}}"}
	steps := a.AllSteps()
	if len(steps) != 1 || steps[0].Kind != StepRun || steps[0].Value != "echo {{id}}" {
		t.Fatalf("got %+v", steps)
	}
	if a.HasLinearStep() || a.Confirms() {
		t.Error("a run-only action shouldn't confirm")
	}
}

func TestConfirmFollowsLinearStepsUnlessSet(t *testing.T) {
	steps := []Step{{Kind: StepStatus, Value: "Blocked"}}
	if !(Action{Slug: "t", Steps: steps}).Confirms() {
		t.Error("a Linear step should confirm")
	}
	no := false
	if (Action{Slug: "t", Steps: steps, Confirm: &no}).Confirms() {
		t.Error("confirm = false should win")
	}
}

func TestDescribeNamesEachStep(t *testing.T) {
	tests := []struct {
		steps []Step
		want  string
	}{
		{[]Step{{Kind: StepAsk, Ask: AskTeam}, {Kind: StepAddLabels, Labels: []string{"Misrouted"}}}, "team…, + Misrouted"},
		{[]Step{{Kind: StepStatus, Value: "Blocked"}, {Kind: StepAddLabels, Labels: []string{"Blocked: Other"}}}, "→ Blocked, + Blocked: Other"},
		// A team move and a status read differently.
		{[]Step{{Kind: StepTeam, Value: "INT"}, {Kind: StepStatus, Value: "Triage"}}, "team → INT, → Triage"},
		{[]Step{{Kind: StepAssign, Value: "me"}}, "assign → me"},
		{[]Step{{Kind: StepAssign, Value: "Ada Lovelace"}}, "assign → Ada Lovelace"},
		{[]Step{{Kind: StepRun, Value: "rex do start_triage"}}, "rex do start_triage"},
		{[]Step{{Kind: StepUnassign}}, "unassign"},
		{[]Step{{Kind: StepPriority, Priority: PriorityHigh}}, "priority high"},
		{[]Step{{Kind: StepRemoveLabels, Labels: []string{"Bug"}}}, "− Bug"},
	}
	for _, tt := range tests {
		if got := Describe(tt.steps); got != tt.want {
			t.Errorf("got %q, want %q", got, tt.want)
		}
	}
}

func TestPriorityMapsToLinearNumbers(t *testing.T) {
	if PriorityNone.LinearValue() != 0 || PriorityLow.LinearValue() != 4 {
		t.Error("wrong mapping")
	}
}

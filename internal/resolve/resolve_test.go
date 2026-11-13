package resolve

import (
	"slices"
	"testing"

	"github.com/delianides/linear-tui/internal/action"
	"github.com/delianides/linear-tui/internal/model"
	"github.com/delianides/linear-tui/internal/picker"
)

var teams = []model.Team{
	{ID: "pms", Key: "PMS", Name: "PMS Gateway"},
	{ID: "int", Key: "INT", Name: "Integrations"},
}

var (
	misrouted    = model.Label{ID: "l-mis", Name: "Misrouted"}
	blocked      = model.Label{ID: "l-blocked", Name: "Blocked", IsGroup: true}
	needsProduct = model.Label{ID: "l-np", Name: "Blocked: Needs Product", ParentID: "l-blocked"}
	blockedOther = model.Label{ID: "l-other", Name: "Blocked: Other", ParentID: "l-blocked"}
	bugPMS       = model.Label{ID: "l-bug", Name: "Bug: PMS", TeamID: "pms"}
	bugINT       = model.Label{ID: "l-bug-int", Name: "Bug: INT", TeamID: "int"}
	people       = []model.Person{{ID: "u-me", Name: "Drew Example", DisplayName: "drew"}, {ID: "u-ada", Name: "Ada Lovelace", DisplayName: "ada"}}
	others       = []model.Person{{ID: "u-adam", Name: "Adam Smith", DisplayName: "adam"}}
	pmsData      = TeamData{TeamID: "pms", Choices: model.TeamChoices{
		ViewerID: "u-me",
		States: []model.State{
			{ID: "pms-triage", Name: "Triage", Type: model.StateTriage},
			{ID: "pms-todo", Name: "Todo", Type: model.StateUnstarted},
			{ID: "pms-prog", Name: "In Progress", Type: model.StateStarted},
			{ID: "pms-blocked", Name: "Blocked In Progress", Type: model.StateStarted},
			{ID: "pms-done", Name: "Done", Type: model.StateCompleted},
		},
		People: people,
		Others: others,
		// A stray label from another team, which must never be offered here.
		Labels: []model.Label{bugPMS, misrouted, blocked, needsProduct, blockedOther, bugINT},
	}}
	intData = TeamData{TeamID: "int", Choices: model.TeamChoices{
		ViewerID: "u-me",
		States: []model.State{
			{ID: "int-triage", Name: "Triage", Type: model.StateTriage},
			{ID: "int-backlog", Name: "Backlog", Type: model.StateBacklog},
			{ID: "int-blocked", Name: "Blocked INT", Type: model.StateStarted},
		},
		People: people,
		Others: others,
		Labels: []model.Label{misrouted, blocked, needsProduct, blockedOther, bugINT},
	}}
)

// pms1 is in Triage, with `Bug: PMS` and `Blocked: Needs Product`, in cycle cy1.
var pms1 = Ticket{
	Identifier: "PMS-1",
	TeamID:     "pms",
	TeamKey:    "PMS",
	StateID:    "pms-triage",
	StateName:  "Triage",
	StateType:  model.StateTriage,
	Priority:   2,
	Current:    model.IssueLabels{Labels: []model.Label{bugPMS, needsProduct}, CycleID: "cy1"},
}

// loaded is everything loaded, nothing answered.
func loaded(steps []action.Step, ticket Ticket) Input {
	return Input{Steps: steps, Ticket: ticket, Teams: teams, TeamData: []TeamData{pmsData, intData}}
}

func team(v string) action.Step   { return action.Step{Kind: action.StepTeam, Value: v} }
func status(v string) action.Step { return action.Step{Kind: action.StepStatus, Value: v} }
func assign(v string) action.Step { return action.Step{Kind: action.StepAssign, Value: v} }
func run(v string) action.Step    { return action.Step{Kind: action.StepRun, Value: v} }
func ask(a action.Ask) action.Step {
	return action.Step{Kind: action.StepAsk, Ask: a}
}
func addLabels(names ...string) action.Step {
	return action.Step{Kind: action.StepAddLabels, Labels: names}
}
func removeLabels(names ...string) action.Step {
	return action.Step{Kind: action.StepRemoveLabels, Labels: names}
}
func priority(p action.Priority) action.Step {
	return action.Step{Kind: action.StepPriority, Priority: p}
}

var unassign = action.Step{Kind: action.StepUnassign}

func steps(s ...action.Step) []action.Step { return s }

// expect calls Resolve and fails unless it gives a result of kind want.
func expect(t *testing.T, in Input, want Kind) Result {
	t.Helper()
	res := Resolve(in)
	if res.Kind != want {
		t.Fatalf("got kind %d (%+v), want %d", res.Kind, res, want)
	}
	return res
}

func ready(t *testing.T, in Input) Plan {
	t.Helper()
	return expect(t, in, Ready).Plan
}

func expectStrings(t *testing.T, want, got []string) {
	t.Helper()
	if len(want) == 0 && len(got) == 0 {
		return
	}
	if !slices.Equal(want, got) {
		t.Errorf("got %q, want %q", got, want)
	}
}

func expectIDs(t *testing.T, want []string, got []picker.Option) {
	t.Helper()
	ids := make([]string, len(got))
	for i, o := range got {
		ids[i] = o.ID
	}
	expectStrings(t, want, ids)
}

func deref[T any](t *testing.T, p *T) T {
	t.Helper()
	if p == nil {
		t.Fatal("unexpected nil")
	}
	return *p
}

func TestMatchExactElseStartsWithThenContains(t *testing.T) {
	names := []string{"Blocked In Progress", "In Progress", " todo ", "Done", "In Review"}
	for _, tc := range []struct {
		want  string
		found []int
	}{
		{"TODO", []int{2}},
		{" in progress ", []int{1}},
		{"in", []int{1, 4, 0}},
		{"block", []int{0}},
		{"shipped", nil},
	} {
		if got := Match(names, tc.want); !slices.Equal(got, tc.found) {
			t.Errorf("Match(%q) = %v, want %v", tc.want, got, tc.found)
		}
	}
	// Two exact matches: both, so the caller asks.
	if got := Match([]string{"Bug", "Bugs", "bug"}, "bug"); !slices.Equal(got, []int{0, 2}) {
		t.Errorf("Match(bug) = %v, want [0 2]", got)
	}
}

func TestMisroutedAsksForTheTeamThenMovesWithEverythingExplicit(t *testing.T) {
	in := Input{Steps: steps(ask(action.AskTeam), addLabels("Misrouted")), Ticket: pms1}
	expect(t, in, NeedTeams)

	in.Teams = teams
	asked := expect(t, in, Question).Ask
	if asked.Step != 0 {
		t.Errorf("asked about step %d, want 0", asked.Step)
	}
	expectIDs(t, []string{"int"}, asked.Options)

	in.Answers = map[int]string{0: "int"}
	if got := expect(t, in, NeedTeam).TeamID; got != "int" {
		t.Errorf("need team %q, want int", got)
	}

	in.TeamData = []TeamData{intData}
	plan := ready(t, in)
	c := plan.Changes
	if deref(t, c.TeamID) != "int" {
		t.Errorf("team = %q", *c.TeamID)
	}
	if deref(t, c.StateID) != "int-triage" {
		t.Errorf("state = %q", *c.StateID)
	}
	expectStrings(t, []string{"l-mis"}, c.AddLabelIDs)
	expectStrings(t, []string{"l-bug"}, c.RemoveLabelIDs)
	if !c.ClearCycle {
		t.Error("should leave the cycle")
	}
	if c.Assignee != nil || c.Priority != nil {
		t.Error("assignee and priority should be left alone")
	}
	expectStrings(t, []string{"team → INT", "status → Triage", "− label Bug: PMS (PMS only)", "cycle removed", "+ label Misrouted"}, plan.Summary)
	if plan.NothingToDo {
		t.Error("there's something to do")
	}
}

func TestBlockedLooseStatusMatchAndAGroupLabelReplacement(t *testing.T) {
	plan := ready(t, loaded(steps(status("Blocked"), addLabels("Blocked: Other")), pms1))
	c := plan.Changes
	if deref(t, c.StateID) != "pms-blocked" {
		t.Errorf("state = %q", *c.StateID)
	}
	if c.TeamID != nil || c.ClearCycle {
		t.Error("the team and cycle should be left alone")
	}
	expectStrings(t, []string{"l-other"}, c.AddLabelIDs)
	expectStrings(t, []string{"l-np"}, c.RemoveLabelIDs)
	expectStrings(t, []string{"status → Blocked In Progress", "Blocked: Needs Product → Blocked: Other"}, plan.Summary)
	// "Blocked" only starts "Blocked In Progress": loose, so the summary
	// shows whatever the action says.
	if !plan.Loose {
		t.Error("should be loose")
	}
}

func TestAPlanIsLooseOnlyWhenANameMatchedByLessThanItsWhole(t *testing.T) {
	for _, tc := range []struct {
		name  string
		steps []action.Step
		loose bool
	}{
		{"exact", steps(status("blocked in progress"), addLabels("Blocked: Other"), assign("ada")), false},
		// A team by its key or its whole name is exact too.
		{"team key", steps(team("INT")), false},
		{"team name", steps(team("integrations")), false},
		{"partial team", steps(team("integ")), true},
		{"partial label", steps(addLabels("misrout")), true},
		{"partial person", steps(assign("lovelace")), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := ready(t, loaded(tc.steps, pms1)).Loose; got != tc.loose {
				t.Errorf("loose = %v, want %v", got, tc.loose)
			}
		})
	}
	// Picked from several loose matches: still loose.
	in := loaded(steps(status("In")), pms1)
	in.Answers = map[int]string{0: "pms-prog"}
	if !ready(t, in).Loose {
		t.Error("picked from loose matches should be loose")
	}
}

func TestAGroupNameAsksAmongItsChildren(t *testing.T) {
	in := loaded(steps(addLabels("Blocked")), pms1)
	asked := expect(t, in, Question).Ask
	if asked.Step != 0 {
		t.Errorf("asked about step %d, want 0", asked.Step)
	}
	expectIDs(t, []string{"l-np", "l-other"}, asked.Options)

	in.Answers = map[int]string{0: "l-other"}
	expectStrings(t, []string{"Blocked: Needs Product → Blocked: Other"}, ready(t, in).Summary)
}

func TestSeveralMatchesAskNoneFailsBeforeAnythingIsSent(t *testing.T) {
	in := loaded(steps(status("In")), pms1)
	expectIDs(t, []string{"pms-prog", "pms-blocked"}, expect(t, in, Question).Ask.Options)
	in.Answers = map[int]string{0: "pms-prog"}
	if got := deref(t, ready(t, in).Changes.StateID); got != "pms-prog" {
		t.Errorf("state = %q", got)
	}
	// An answer that wasn't offered is refused, not sent.
	in.Answers = map[int]string{0: "pms-done"}
	expect(t, in, Failed)

	got := expect(t, loaded(steps(status("Shipped")), pms1), Failed).Reason
	if want := `no status like "Shipped" in PMS`; got != want {
		t.Errorf("reason = %q, want %q", got, want)
	}
}

func TestNoSameNamedStatusAfterAMoveFallsBackToTheSameType(t *testing.T) {
	move := steps(team("INT"))

	todo := pms1
	todo.StateID = "pms-todo"
	todo.StateName = "Todo"
	todo.StateType = model.StateUnstarted
	if got := expect(t, loaded(move, todo), Failed).Reason; got != "INT has no status like Todo" {
		t.Errorf("reason = %q", got)
	}

	if got := deref(t, ready(t, loaded(move, pms1)).Changes.StateID); got != "int-triage" {
		t.Errorf("state = %q, want int-triage", got)
	}

	// No "Blocked In Progress" in INT: its first started status instead.
	started := pms1
	started.StateID = "pms-blocked"
	started.StateName = "Blocked In Progress"
	started.StateType = model.StateStarted
	plan := ready(t, loaded(move, started))
	if got := deref(t, plan.Changes.StateID); got != "int-blocked" {
		t.Errorf("state = %q, want int-blocked", got)
	}
	expectStrings(t, []string{"team → INT", "status → Blocked INT", "− label Bug: PMS (PMS only)", "cycle removed"}, plan.Summary)
}

func TestATeamMoveNeedsTheNewTeamsStatusesEvenWithNothingElseToResolve(t *testing.T) {
	in := loaded(steps(team("integ")), pms1)
	in.TeamData = []TeamData{pmsData}
	if got := expect(t, in, NeedTeam).TeamID; got != "int" {
		t.Errorf("need team %q, want int", got)
	}
}

// withDuplicate is everything loaded, with a Duplicate status on PMS.
func withDuplicate(s []action.Step, ticket Ticket) Input {
	data := pmsData
	data.Choices.States = append(slices.Clone(pmsData.Choices.States),
		model.State{ID: "pms-dup", Name: "Duplicate", Type: model.StateDuplicate})
	return Input{Steps: s, Ticket: ticket, Teams: teams, TeamData: []TeamData{data, intData}}
}

func TestADuplicateStatusNeedsTheIssueItDuplicates(t *testing.T) {
	in := withDuplicate(steps(status("Duplicate")), pms1)
	expect(t, in, NeedOriginal)

	in.DuplicateOf = &Original{UUID: "u-2", Identifier: "PMS-2"}
	plan := ready(t, in)
	if deref(t, plan.Changes.StateID) != "pms-dup" {
		t.Errorf("state = %v, want pms-dup", plan.Changes.StateID)
	}
	if deref(t, plan.DuplicateOf).UUID != "u-2" {
		t.Errorf("duplicate of = %+v, want u-2", plan.DuplicateOf)
	}
	expectStrings(t, []string{"status → Duplicate of PMS-2"}, plan.Summary)

	// Picked from the list too.
	asked := withDuplicate(steps(ask(action.AskStatus)), pms1)
	asked.Answers = map[int]string{0: "pms-dup"}
	expect(t, asked, NeedOriginal)
}

func TestAnIssueAlreadyADuplicateIsntAskedAgain(t *testing.T) {
	dup := pms1
	dup.StateID, dup.StateName, dup.StateType = "pms-dup", "Duplicate", model.StateDuplicate
	plan := ready(t, withDuplicate(steps(status("Duplicate")), dup))
	if !plan.NothingToDo || plan.DuplicateOf != nil {
		t.Errorf("plan = %+v, want nothing to do", plan)
	}

	// Any other status asks nothing either.
	if p := ready(t, withDuplicate(steps(status("Done")), pms1)); p.DuplicateOf != nil {
		t.Errorf("duplicate of = %+v, want none", p.DuplicateOf)
	}
}

func TestChangesTheTicketAlreadyHasAreLeftOut(t *testing.T) {
	plan := ready(t, loaded(steps(status("Triage")), pms1))
	if !plan.NothingToDo || len(plan.Summary) != 0 || plan.Changes.StateID != nil {
		t.Errorf("plan = %+v, want nothing to do", plan)
	}

	same := steps(team("pms"), priority(action.PriorityHigh), addLabels("Bug: PMS"), unassign)
	p2 := ready(t, loaded(same, pms1))
	if !p2.NothingToDo || len(p2.Summary) != 0 {
		t.Errorf("plan = %+v, want nothing to do", p2)
	}
}

func TestRemoveLabelsSkipsWhatIsntThereAGroupNameRemovesItsChild(t *testing.T) {
	// A name no label has is a typo, not something to skip.
	if got := expect(t, loaded(steps(removeLabels("Nope")), pms1), Failed).Reason; got != `no label like "Nope" in PMS` {
		t.Errorf("reason = %q", got)
	}
	// A real label the ticket just doesn't have is skipped.
	if !ready(t, loaded(steps(removeLabels(" misrouted ")), pms1)).NothingToDo {
		t.Error("removing a label the ticket lacks should do nothing")
	}

	plan := ready(t, loaded(steps(removeLabels("Blocked")), pms1))
	expectStrings(t, []string{"l-np"}, plan.Changes.RemoveLabelIDs)
	expectStrings(t, []string{"− label Blocked: Needs Product"}, plan.Summary)
}

func TestAssignMeAndPriority(t *testing.T) {
	p1 := ready(t, loaded(steps(assign("me")), pms1))
	if a := deref(t, p1.Changes.Assignee); a.Clear || a.ID != "u-me" {
		t.Errorf("assignee = %+v, want u-me", a)
	}
	expectStrings(t, []string{"assign → you"}, p1.Summary)

	assigned := pms1
	assigned.AssigneeID = "u-ada"
	p2 := ready(t, loaded(steps(unassign), assigned))
	if !deref(t, p2.Changes.Assignee).Clear {
		t.Error("should clear the assignee")
	}
	expectStrings(t, []string{"unassign"}, p2.Summary)

	p3 := ready(t, loaded(steps(priority(action.PriorityNone)), pms1))
	if got := deref(t, p3.Changes.Priority); got != 0 {
		t.Errorf("priority = %d, want 0", got)
	}
	expectStrings(t, []string{"priority → none"}, p3.Summary)

	// Team members before the rest of the workspace; several ask.
	in := loaded(steps(assign("ad")), pms1)
	expectIDs(t, []string{"u-ada", "u-adam"}, expect(t, in, Question).Ask.Options)
	in.Answers = map[int]string{0: "u-adam"}
	expectStrings(t, []string{"assign → Adam Smith"}, ready(t, in).Summary)

	// Asking offers nobody as "".
	in = loaded(steps(ask(action.AskAssignee)), assigned)
	opts := expect(t, in, Question).Ask.Options
	if opts[0].ID != "u-me" || opts[1].ID != "" {
		t.Errorf("options start %q, %q; want u-me, \"\"", opts[0].ID, opts[1].ID)
	}
	in.Answers = map[int]string{0: ""}
	if !deref(t, ready(t, in).Changes.Assignee).Clear {
		t.Error("answering nobody should clear the assignee")
	}
}

func TestRunStepsComeBackAsTemplatesAfterLinearChanges(t *testing.T) {
	plan := ready(t, loaded(steps(run("open {{url}}"), status("Done")), pms1))
	expectStrings(t, []string{"open {{url}}"}, plan.Runs)
	expectStrings(t, []string{"status → Done", "then run open {{url}}"}, plan.Summary)

	// Only commands: no Linear changes, but still something to do, and no
	// team data needed.
	in := loaded(steps(run("rex do start_triage issue={{id}} title={{title}} and more")), pms1)
	in.TeamData = nil
	p2 := ready(t, in)
	if p2.NothingToDo {
		t.Error("a command is something to do")
	}
	expectStrings(t, []string{"then run rex do start_triage issue={{id}} title={"}, p2.Summary)
}

func TestStatusesAndLabelsAfterAMoveComeFromTheNewTeam(t *testing.T) {
	plan := ready(t, loaded(steps(team("INT"), status("blocked"), addLabels("Bug")), pms1))
	if got := deref(t, plan.Changes.StateID); got != "int-blocked" {
		t.Errorf("state = %q, want int-blocked", got)
	}
	expectStrings(t, []string{"l-bug-int"}, plan.Changes.AddLabelIDs)
	expectStrings(t, []string{"team → INT", "− label Bug: PMS (PMS only)", "cycle removed", "status → Blocked INT", "+ label Bug: INT"}, plan.Summary)

	// Before the move, PMS's labels only: INT's stray label isn't offered.
	other := pms1
	other.Current = model.IssueLabels{}
	expectStrings(t, []string{"l-bug"}, ready(t, loaded(steps(addLabels("Bug")), other)).Changes.AddLabelIDs)

	// A status picked before the move would belong to the old team.
	expect(t, loaded(steps(status("Done"), team("INT")), pms1), Failed)
}

func TestATeamLabelAddedBeforeTheMoveFailsAWorkspaceLabelDoesnt(t *testing.T) {
	bare := pms1
	bare.Current = model.IssueLabels{}
	expect(t, loaded(steps(addLabels("Bug: PMS"), team("INT")), bare), Failed)

	plan := ready(t, loaded(steps(addLabels("Misrouted"), team("INT")), bare))
	expectStrings(t, []string{"l-mis"}, plan.Changes.AddLabelIDs)
	expectStrings(t, []string{"+ label Misrouted", "team → INT", "status → Triage"}, plan.Summary)
}

func TestAStepAsksAboutOneUnclearLabelAtMost(t *testing.T) {
	expect(t, loaded(steps(addLabels("Blocked", "Bl")), pms1), Failed)
}

func TestAskingForALabelOffersTheTeamsAndTheWorkspacesNeverAGroup(t *testing.T) {
	in := loaded(steps(ask(action.AskLabels)), pms1)
	opts := expect(t, in, Question).Ask.Options
	expectIDs(t, []string{"l-bug", "l-mis", "l-np", "l-other"}, opts)
	if !opts[0].Current {
		t.Error("the ticket's own label should be current")
	}
	in.Answers = map[int]string{0: "l-mis"}
	expectStrings(t, []string{"+ label Misrouted"}, ready(t, in).Summary)
}

func TestFirstCharsNeverSplitsACharacter(t *testing.T) {
	if got := firstChars("héllo", 2); got != "hé" {
		t.Errorf("got %q, want hé", got)
	}
	if got := firstChars("hi", 40); got != "hi" {
		t.Errorf("got %q, want hi", got)
	}
}

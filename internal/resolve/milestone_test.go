package resolve

import (
	"strings"
	"testing"

	"github.com/upsertco/mash/internal/action"
	"github.com/upsertco/mash/internal/model"
)

// inApollo is pms1 in the Apollo project, in milestone id ("" for none).
func inApollo(id string) Ticket {
	t := pms1
	t.Project = "Apollo"
	t.Milestones = []model.MilestoneChoice{{ID: "m-alpha", Name: "Alpha"}, {ID: "m-beta", Name: "Beta"}}
	t.MilestoneID = id
	return t
}

func TestAskingForTheMilestoneOffersTheProjectsWithTheCurrentOneMarked(t *testing.T) {
	in := loaded(steps(ask(action.AskMilestone)), inApollo("m-alpha"))
	q := expect(t, in, Question).Ask
	if q.Title != "Set milestone" {
		t.Errorf("title = %q", q.Title)
	}
	expectIDs(t, []string{"", "m-alpha", "m-beta"}, q.Options)
	for _, o := range q.Options {
		if o.Current != (o.ID == "m-alpha") {
			t.Errorf("%q: current = %v", o.ID, o.Current)
		}
	}
	if q.Options[0].Label != "No milestone" || q.Options[2].Label != "Beta" {
		t.Errorf("labels: %q, %q", q.Options[0].Label, q.Options[2].Label)
	}

	in.Answers = map[int]string{0: "m-beta"}
	plan := ready(t, in)
	if got := deref(t, plan.Changes.MilestoneID); got != "m-beta" {
		t.Errorf("milestone = %q, want m-beta", got)
	}
	expectStrings(t, []string{"milestone → Beta"}, plan.Summary)

	// Taking it out of its milestone is a pick like any other.
	in.Answers = map[int]string{0: ""}
	plan = ready(t, in)
	if got := deref(t, plan.Changes.MilestoneID); got != "" {
		t.Errorf("milestone = %q, want none", got)
	}
	expectStrings(t, []string{"milestone removed"}, plan.Summary)

	// The one it has changes nothing.
	in.Answers = map[int]string{0: "m-alpha"}
	if plan := ready(t, in); !plan.NothingToDo || plan.Changes.MilestoneID != nil {
		t.Errorf("picking the current milestone: %+v", plan)
	}

	// One that has gone since the picker opened isn't sent.
	in.Answers = map[int]string{0: "m-gone"}
	expect(t, in, Failed)
}

func TestAnIssueInNoMilestoneHasNoMilestoneMarked(t *testing.T) {
	in := loaded(steps(ask(action.AskMilestone)), inApollo(""))
	if o := expect(t, in, Question).Ask.Options[0]; o.Label != "No milestone" || !o.Current {
		t.Errorf("first option = %+v, want No milestone, current", o)
	}
	in.Answers = map[int]string{0: ""}
	if plan := ready(t, in); !plan.NothingToDo || plan.Changes.MilestoneID != nil {
		t.Errorf("removing a milestone it doesn't have: %+v", plan)
	}
}

func TestAskingForTheMilestoneNeedsNoTeamData(t *testing.T) {
	in := Input{Steps: steps(ask(action.AskMilestone)), Ticket: inApollo("")}
	expect(t, in, Question)
}

func TestAskingForTheMilestoneOfAnIssueWithNoProjectStops(t *testing.T) {
	res := expect(t, loaded(steps(ask(action.AskMilestone)), pms1), Failed)
	if want := "PMS-1 isn't in a project, so it has no milestones to pick from"; res.Reason != want {
		t.Errorf("reason = %q, want %q", res.Reason, want)
	}
}

func TestAskingForTheMilestoneInAProjectWithNoneStops(t *testing.T) {
	ticket := inApollo("")
	ticket.Milestones = nil
	res := expect(t, loaded(steps(ask(action.AskMilestone)), ticket), Failed)
	if !strings.Contains(res.Reason, "Apollo has no milestones") {
		t.Errorf("reason = %q", res.Reason)
	}
}

func TestTheMilestoneGoesInTheSameUpdateAsTheOtherSteps(t *testing.T) {
	in := loaded(steps(priority(action.PriorityUrgent), ask(action.AskMilestone)), inApollo(""))
	in.Answers = map[int]string{1: "m-beta"}
	plan := ready(t, in)
	if got := deref(t, plan.Changes.Priority); got != 1 {
		t.Errorf("priority = %d", got)
	}
	if got := deref(t, plan.Changes.MilestoneID); got != "m-beta" {
		t.Errorf("milestone = %q", got)
	}
	expectStrings(t, []string{"priority → Urgent", "milestone → Beta"}, plan.Summary)
}

func TestTheTicketAsItIsNowCarriesItsProjectsMilestones(t *testing.T) {
	now := model.IssueNow{
		Project:     "Apollo",
		Milestones:  []model.MilestoneChoice{{ID: "m-alpha", Name: "Alpha"}},
		MilestoneID: "m-alpha",
	}
	got := TicketNow("PMS-1", now)
	if got.Project != "Apollo" || len(got.Milestones) != 1 || got.MilestoneID != "m-alpha" {
		t.Errorf("ticket = %+v", got)
	}
}

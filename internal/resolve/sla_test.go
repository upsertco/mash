package resolve

import (
	"testing"
	"time"

	"github.com/upsertco/mash/internal/action"
)

func sla(d time.Duration) action.Step { return action.Step{Kind: action.StepSLA, SLA: d} }

// withSLA is pms1 with an SLA running.
func withSLA() Ticket {
	t := pms1
	t.SLABreachesAt = "2026-11-06T13:02:09.878Z"
	return t
}

func TestAskingForThePriorityOffersEachWithTheCurrentOneMarked(t *testing.T) {
	in := loaded(steps(ask(action.AskPriority)), pms1) // pms1 is High
	q := expect(t, in, Question).Ask
	expectIDs(t, []string{"none", "urgent", "high", "medium", "low"}, q.Options)
	for _, o := range q.Options {
		if o.Current != (o.ID == "high") {
			t.Errorf("%s: current = %v", o.ID, o.Current)
		}
	}
	if q.Options[0].Label != "No priority" || q.Options[1].Label != "Urgent" {
		t.Errorf("labels: %q, %q", q.Options[0].Label, q.Options[1].Label)
	}

	in.Answers = map[int]string{0: "urgent"}
	plan := ready(t, in)
	if got := deref(t, plan.Changes.Priority); got != 1 {
		t.Errorf("priority = %d, want 1", got)
	}
	expectStrings(t, []string{"priority → Urgent"}, plan.Summary)

	// Removing it is a pick like any other.
	in.Answers = map[int]string{0: "none"}
	if got := deref(t, ready(t, in).Changes.Priority); got != 0 {
		t.Errorf("priority = %d, want 0", got)
	}

	// The one it has changes nothing.
	in.Answers = map[int]string{0: "high"}
	if plan := ready(t, in); !plan.NothingToDo || plan.Changes.Priority != nil {
		t.Errorf("picking the current priority: %+v", plan)
	}

	in.Answers = map[int]string{0: "soonish"}
	expect(t, in, Failed)
}

func TestAskingForThePriorityNeedsNoTeamData(t *testing.T) {
	in := Input{Steps: steps(ask(action.AskPriority)), Ticket: pms1}
	expect(t, in, Question)
	in.Answers = map[int]string{0: "low"}
	if got := deref(t, ready(t, in).Changes.Priority); got != 4 {
		t.Errorf("priority = %d, want 4", got)
	}
}

func TestAnSLAStepSetsItFromNowOrRemovesIt(t *testing.T) {
	plan := ready(t, loaded(steps(sla(24*time.Hour)), pms1))
	if c := deref(t, plan.Changes.SLA); c.Clear || c.For != 24*time.Hour {
		t.Errorf("SLA = %+v", c)
	}
	expectStrings(t, []string{"SLA → 1 day from now"}, plan.Summary)

	// One that's already running starts over: it counts from now.
	plan = ready(t, loaded(steps(sla(2*time.Hour)), withSLA()))
	if c := deref(t, plan.Changes.SLA); c.Clear || c.For != 2*time.Hour {
		t.Errorf("SLA = %+v", c)
	}
	expectStrings(t, []string{"SLA → 2 hours from now"}, plan.Summary)

	plan = ready(t, loaded(steps(sla(0)), withSLA()))
	if !deref(t, plan.Changes.SLA).Clear {
		t.Error("should remove the SLA")
	}
	expectStrings(t, []string{"SLA removed"}, plan.Summary)

	// Nothing to remove.
	if plan := ready(t, loaded(steps(sla(0)), pms1)); !plan.NothingToDo || plan.Changes.SLA != nil {
		t.Errorf("removing an SLA it doesn't have: %+v", plan)
	}

	// The last step wins, with one line.
	plan = ready(t, loaded(steps(sla(0), sla(3*24*time.Hour)), withSLA()))
	if c := deref(t, plan.Changes.SLA); c.Clear || c.For != 3*24*time.Hour {
		t.Errorf("SLA = %+v", c)
	}
	expectStrings(t, []string{"SLA → 3 days from now"}, plan.Summary)
}

func TestAskingForTheSLAOffersNoneAndLengthsAndTakesATypedOne(t *testing.T) {
	in := loaded(steps(ask(action.AskSLA)), pms1)
	q := expect(t, in, Question).Ask
	expectIDs(t, []string{"none", "2h", "1d", "3d", "1w"}, q.Options)
	if o := q.Options[0]; o.Label != "No SLA" || !o.Current {
		t.Errorf("first option = %+v, want No SLA, current", o)
	}
	if o := q.Options[2]; o.Label != "1 day" || o.Detail != "1d" || o.Current {
		t.Errorf("third option = %+v", o)
	}

	// With an SLA running, none isn't what it has.
	in.Ticket = withSLA()
	if o := expect(t, in, Question).Ask.Options[0]; o.Current {
		t.Errorf("No SLA is marked current on an issue with one: %+v", o)
	}

	in.Answers = map[int]string{0: "3d"}
	plan := ready(t, in)
	if c := deref(t, plan.Changes.SLA); c.Clear || c.For != 3*24*time.Hour {
		t.Errorf("SLA = %+v", c)
	}
	expectStrings(t, []string{"SLA → 3 days from now"}, plan.Summary)

	in.Answers = map[int]string{0: "none"}
	if !deref(t, ready(t, in).Changes.SLA).Clear {
		t.Error("should remove the SLA")
	}

	// A length that wasn't listed, as the picker passes one you typed.
	in.Answers = map[int]string{0: "36h"}
	if c := deref(t, ready(t, in).Changes.SLA); c.For != 36*time.Hour {
		t.Errorf("SLA = %+v", c)
	}

	in.Answers = map[int]string{0: "tomorrow"}
	expect(t, in, Failed)
}

func TestPriorityAndSLAGoInOneUpdate(t *testing.T) {
	plan := ready(t, loaded(steps(priority(action.PriorityUrgent), sla(2*time.Hour)), pms1))
	if got := deref(t, plan.Changes.Priority); got != 1 {
		t.Errorf("priority = %d", got)
	}
	if c := deref(t, plan.Changes.SLA); c.For != 2*time.Hour {
		t.Errorf("SLA = %+v", c)
	}
	expectStrings(t, []string{"priority → Urgent", "SLA → 2 hours from now"}, plan.Summary)
}

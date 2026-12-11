package app

import (
	"testing"
	"time"

	"github.com/upsertco/mash/internal/model"
)

// inApolloNow is PMS-1 as Linear has it: in the Apollo project, in the
// milestone with this id ("" for none).
func inApolloNow(milestoneID string) model.IssueNow {
	now := triageNow(2, "")
	now.Project = "Apollo"
	now.Milestones = []model.MilestoneChoice{{ID: "m-alpha", Name: "Alpha"}, {ID: "m-beta", Name: "Beta"}}
	now.MilestoneID = milestoneID
	return now
}

func TestMSetsTheMilestoneYouPickWithNothingToConfirm(t *testing.T) {
	h := asked(t, inApolloNow("m-alpha"), "M")
	for _, want := range []string{"PMS-1: Set milestone", "No milestone", "Alpha", "Beta"} {
		h.wantScreen(want)
	}
	// The cursor starts on what it has (Alpha), so Beta is one down.
	h.keys("down", "enter")
	if h.m.mode != modeNormal {
		t.Fatalf("mode %v: a summary shouldn't follow a pick", h.m.mode)
	}
	if len(h.client.applied) != 1 || h.client.applied[0].MilestoneID == nil || *h.client.applied[0].MilestoneID != "m-beta" {
		t.Fatalf("applied = %+v", h.client.applied)
	}
	if ch := h.client.applied[0]; ch.Priority != nil || ch.SLA != nil || ch.StateID != nil || ch.Assignee != nil {
		t.Fatalf("more than the milestone changed: %+v", ch)
	}
	h.wantStatus("✓ milestone: PMS-1: milestone → Beta")
}

func TestMTakesTheIssueOutOfItsMilestone(t *testing.T) {
	h := asked(t, inApolloNow("m-alpha"), "M")
	h.keys("up", "enter")
	if len(h.client.applied) != 1 || h.client.applied[0].MilestoneID == nil || *h.client.applied[0].MilestoneID != "" {
		t.Fatalf("applied = %+v", h.client.applied)
	}
	h.wantStatus("✓ milestone: PMS-1: milestone removed")
}

func TestPickingTheMilestoneItHasChangesNothing(t *testing.T) {
	h := asked(t, inApolloNow("m-beta"), "M")
	h.keys("enter")
	if len(h.client.applied) != 0 {
		t.Fatalf("applied = %+v", h.client.applied)
	}
	h.wantStatus("PMS-1: nothing to change")
}

func TestEscOnTheMilestonePickerSendsNothing(t *testing.T) {
	h := asked(t, inApolloNow("m-alpha"), "M")
	h.keys("esc")
	if len(h.client.applied) != 0 || h.m.mode != modeNormal {
		t.Fatalf("mode %v, applied = %+v", h.m.mode, h.client.applied)
	}
	h.wantStatus("milestone: cancelled; nothing changed")
}

func TestMOnAnIssueInNoProjectSaysSoAndOpensNothing(t *testing.T) {
	h := loaded(t, testConfig(t, ""), issue(1, "A"))
	h.client.now = triageNow(2, "")
	h.keys("M")
	if h.m.mode != modeNormal || h.m.pick != nil {
		t.Fatalf("mode %v: nothing should open", h.m.mode)
	}
	h.wantStatus("milestone: PMS-1 isn't in a project, so it has no milestones to pick from")
}

func TestMilestoneIsInTheMenu(t *testing.T) {
	h := loaded(t, testConfig(t, ""), issue(1, "A"))
	h.keys("space")
	h.wantScreen("milestone…")
}

func TestAnActionCanAskForTheMilestoneAmongItsSteps(t *testing.T) {
	cfg := testConfig(t, `
[[actions]]
slug = "schedule"
steps = [{ priority = "high" }, { ask = "milestone" }]

[[keybindings]]
key = "x"
action = "schedule"
`)
	h := loaded(t, cfg, issue(1, "A"))
	h.client.now = inApolloNow("")
	h.client.now.Priority = 3
	h.keys("x")
	if h.m.mode != modePick {
		t.Fatalf("mode %v, status %q", h.m.mode, h.m.status.Text)
	}
	h.clock = h.clock.Add(time.Second)
	// It's in none, so the cursor starts on No milestone: Beta is two down.
	h.keys("down", "down", "enter")
	// An action you wrote shows what it will change before sending it.
	if h.m.mode != modeSummary {
		t.Fatalf("mode %v, status %q", h.m.mode, h.m.status.Text)
	}
	h.wantScreen("priority → High")
	h.wantScreen("milestone → Beta")
	h.clock = h.clock.Add(time.Second)
	h.keys("enter")
	if len(h.client.applied) != 1 {
		t.Fatalf("applied = %+v", h.client.applied)
	}
	if ch := h.client.applied[0]; ch.Priority == nil || *ch.Priority != 2 || ch.MilestoneID == nil || *ch.MilestoneID != "m-beta" {
		t.Fatalf("applied = %+v", ch)
	}
}

package app

import (
	"strings"
	"testing"
	"time"

	"github.com/upsertco/mash/internal/model"
)

// triageNow is PMS-1 as Linear has it: in Triage, with this priority and
// this SLA ("" for none).
func triageNow(priority uint8, slaBreachesAt string) model.IssueNow {
	return model.IssueNow{
		TeamID: "pms", TeamKey: "PMS", StateID: "s-triage", StateName: "Triage", StateType: model.StateTriage,
		Priority: priority, SLABreachesAt: slaBreachesAt,
	}
}

// asked presses key on PMS-1 and waits out the moment a picker that
// opened on its own ignores Enter.
func asked(t *testing.T, now model.IssueNow, key string) *harness {
	t.Helper()
	h := loaded(t, testConfig(t, ""), issue(1, "A"))
	h.client.now = now
	h.keys(key)
	if h.m.mode != modePick || h.m.pick == nil || !h.m.pick.forRun {
		t.Fatalf("mode %v, status %q", h.m.mode, h.m.status.Text)
	}
	h.clock = h.clock.Add(time.Second)
	return h
}

func TestPSetsThePriorityYouPickWithNothingToConfirm(t *testing.T) {
	h := asked(t, triageNow(2, ""), "P")
	for _, want := range []string{"PMS-1: Set priority", "No priority", "Urgent", "High", "Medium", "Low"} {
		h.wantScreen(want)
	}
	// The cursor starts on what it has (High), so Urgent is one up.
	h.keys("up", "enter")
	if h.m.mode != modeNormal {
		t.Fatalf("mode %v: a summary shouldn't follow a pick", h.m.mode)
	}
	if len(h.client.applied) != 1 || h.client.applied[0].Priority == nil || *h.client.applied[0].Priority != 1 {
		t.Fatalf("applied = %+v", h.client.applied)
	}
	if ch := h.client.applied[0]; ch.SLA != nil || ch.StateID != nil || ch.Assignee != nil {
		t.Fatalf("more than the priority changed: %+v", ch)
	}
	h.wantStatus("✓ priority: PMS-1: priority → Urgent")
}

func TestPRemovesThePriority(t *testing.T) {
	h := asked(t, triageNow(2, ""), "P")
	h.typeText("no pri")
	h.keys("enter")
	if len(h.client.applied) != 1 || h.client.applied[0].Priority == nil || *h.client.applied[0].Priority != 0 {
		t.Fatalf("applied = %+v", h.client.applied)
	}
}

func TestPickingThePriorityItHasChangesNothing(t *testing.T) {
	h := asked(t, triageNow(2, ""), "P")
	h.keys("enter")
	if len(h.client.applied) != 0 {
		t.Fatalf("applied = %+v", h.client.applied)
	}
	h.wantStatus("PMS-1: nothing to change")
}

func TestEscOnThePriorityPickerSendsNothing(t *testing.T) {
	h := asked(t, triageNow(2, ""), "P")
	h.keys("esc")
	if len(h.client.applied) != 0 || h.m.mode != modeNormal {
		t.Fatalf("mode %v, applied = %+v", h.m.mode, h.client.applied)
	}
	h.wantStatus("priority: cancelled; nothing changed")
}

func TestDSetsTheSLAToTheLengthYouPick(t *testing.T) {
	h := asked(t, triageNow(2, ""), "D")
	for _, want := range []string{"PMS-1: Set the SLA, counted from now", "No SLA", "2 hours", "1 day", "3 days", "1 week"} {
		h.wantScreen(want)
	}
	// It has none, so the cursor starts on No SLA: 1 day is two down.
	h.keys("down", "down", "enter")
	if h.m.mode != modeNormal {
		t.Fatalf("mode %v: a summary shouldn't follow a pick", h.m.mode)
	}
	if len(h.client.applied) != 1 || h.client.applied[0].SLA == nil {
		t.Fatalf("applied = %+v", h.client.applied)
	}
	if s := *h.client.applied[0].SLA; s.Clear || s.For != 24*time.Hour {
		t.Fatalf("SLA = %+v", s)
	}
	if h.client.applied[0].Priority != nil {
		t.Fatalf("the priority changed too: %+v", h.client.applied[0])
	}
	h.wantStatus("✓ sla: PMS-1: SLA → 1 day from now")
}

func TestDRemovesTheSLA(t *testing.T) {
	h := asked(t, triageNow(2, "2026-11-10T12:00:00.000Z"), "D")
	// With one running, nothing is marked as what it has, so the cursor is
	// on the first line: No SLA.
	h.keys("enter")
	if len(h.client.applied) != 1 || h.client.applied[0].SLA == nil || !h.client.applied[0].SLA.Clear {
		t.Fatalf("applied = %+v", h.client.applied)
	}
	h.wantStatus("✓ sla: PMS-1: SLA removed")
}

func TestRemovingAnSLAItDoesntHaveChangesNothing(t *testing.T) {
	h := asked(t, triageNow(2, ""), "D")
	h.keys("enter")
	if len(h.client.applied) != 0 {
		t.Fatalf("applied = %+v", h.client.applied)
	}
	h.wantStatus("PMS-1: nothing to change")
}

func TestTheSLAPickerTakesALengthYouType(t *testing.T) {
	h := asked(t, triageNow(2, ""), "D")
	h.typeText("36h")
	h.wantScreen("36 hours")
	h.wantNotScreen("No match")
	h.keys("enter")
	if len(h.client.applied) != 1 || h.client.applied[0].SLA == nil || h.client.applied[0].SLA.For != 36*time.Hour {
		t.Fatalf("applied = %+v", h.client.applied)
	}
	h.wantStatus("✓ sla: PMS-1: SLA → 36 hours from now")
}

func TestATypedLengthThatIsListedIsThatLine(t *testing.T) {
	h := asked(t, triageNow(2, ""), "D")
	// 24h is the listed "1 day", which typing doesn't match by its text.
	h.typeText("24h")
	if v := h.m.pickView(); len(v.options) != 1 || v.options[0].Label != "1 day" {
		t.Fatalf("options = %+v", v.options)
	}
	h.keys("enter")
	if len(h.client.applied) != 1 || h.client.applied[0].SLA.For != 24*time.Hour {
		t.Fatalf("applied = %+v", h.client.applied)
	}
}

func TestTypingNarrowsTheSLAPickerAsUsual(t *testing.T) {
	h := asked(t, triageNow(2, ""), "D")
	h.typeText("day")
	v := h.m.pickView()
	var labels []string
	for _, o := range v.options {
		labels = append(labels, o.Label)
	}
	if got := strings.Join(labels, ", "); got != "1 day, 3 days" {
		t.Fatalf("got %q", got)
	}
	// Not a length, and nothing like it listed.
	h.typeText("zz")
	h.wantScreen("No match")
	h.keys("enter")
	if len(h.client.applied) != 0 {
		t.Fatalf("applied = %+v", h.client.applied)
	}
}

func TestPriorityAndSLAAreInTheMenu(t *testing.T) {
	h := loaded(t, testConfig(t, ""), issue(1, "A"))
	h.keys("space")
	h.wantScreen("priority…")
	h.wantScreen("sla…")
}

func TestAnActionsSLAStepIsConfirmedLikeAnyChange(t *testing.T) {
	cfg := testConfig(t, `
[[actions]]
slug = "escalate"
steps = [{ priority = "urgent" }, { sla = "2h" }]

[[keybindings]]
key = "x"
action = "escalate"
`)
	h := loaded(t, cfg, issue(1, "A"))
	h.client.now = triageNow(3, "")
	h.keys("x")
	if h.m.mode != modeSummary {
		t.Fatalf("mode %v, status %q", h.m.mode, h.m.status.Text)
	}
	h.wantScreen("priority → Urgent")
	h.wantScreen("SLA → 2 hours from now")
	h.clock = h.clock.Add(time.Second)
	h.keys("enter")
	if len(h.client.applied) != 1 {
		t.Fatalf("applied = %+v", h.client.applied)
	}
	ch := h.client.applied[0]
	if ch.Priority == nil || *ch.Priority != 1 || ch.SLA == nil || ch.SLA.For != 2*time.Hour {
		t.Fatalf("applied = %+v", ch)
	}
}

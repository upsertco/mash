package app

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/delianides/linear-tui/internal/model"
)

// withDuplicateStatus gives PMS a Duplicate status.
func withDuplicateStatus(h *harness) {
	c := pmsChoices()
	c.States = append(c.States, model.State{ID: "s-dup", Name: "Duplicate", Type: model.StateDuplicate})
	h.client.choices["pms"] = c
}

func TestADuplicateStatusAsksWhichIssueThenLinksBeforeMoving(t *testing.T) {
	h := loaded(t, testConfig(t, ""), issue(1, "A"), issue(2, "B"))
	withDuplicateStatus(h)
	h.keys("S")
	h.typeText("dup")
	h.keys("enter")
	if h.m.mode != modeFind || len(h.client.moved) != 0 {
		t.Fatalf("mode %v, moved %v", h.m.mode, h.client.moved)
	}
	h.wantScreen(" PMS-1 is a duplicate of… ")
	h.wantScreen("enter mark duplicate")
	// It can't duplicate itself.
	h.typeText("PMS-")
	if got := h.findLabels(); slices.Contains(got, "PMS-1") || !slices.Contains(got, "PMS-2") {
		t.Fatalf("list = %v", got)
	}
	h.keys("ctrl+u")
	h.typeText("PMS-2")
	h.keys("enter")
	if h.m.mode != modeNormal || h.m.peek != nil {
		t.Fatalf("mode %v, peek %+v", h.m.mode, h.m.peek)
	}
	if !slices.Equal(h.client.duplicates, []string{"u1 u2"}) || !slices.Equal(h.client.moved, []string{"u1 s-dup"}) {
		t.Fatalf("duplicates %v, moved %v", h.client.duplicates, h.client.moved)
	}
	// Linked first, so a failure can't leave a duplicate of nothing.
	if i, j := slices.Index(h.client.calls, "MarkDuplicate"), slices.Index(h.client.calls, "Move"); i > j {
		t.Fatalf("calls = %v", h.client.calls)
	}
	h.wantStatus("PMS-1 → Duplicate of PMS-2")
}

func TestEscOnTheDuplicateBoxChangesNothing(t *testing.T) {
	h := loaded(t, testConfig(t, ""), issue(1, "A"), issue(2, "B"))
	withDuplicateStatus(h)
	h.keys("S")
	h.typeText("dup")
	h.keys("enter", "esc")
	if h.m.mode != modeNormal || h.m.find != nil {
		t.Fatalf("mode %v", h.m.mode)
	}
	if h.client.called("MarkDuplicate") != 0 || h.client.called("Move") != 0 {
		t.Fatalf("calls = %v", h.client.calls)
	}
	h.wantStatus("PMS-1: not marked a duplicate; nothing changed")
}

func TestAFailedLinkDoesntMove(t *testing.T) {
	h := loaded(t, testConfig(t, ""), issue(1, "A"), issue(2, "B"))
	withDuplicateStatus(h)
	h.client.duplicateErr = errors.New("nope")
	h.keys("S")
	h.typeText("dup")
	h.keys("enter")
	h.typeText("PMS-2")
	h.keys("enter")
	if len(h.client.moved) != 0 {
		t.Fatalf("moved = %v", h.client.moved)
	}
	if !strings.Contains(h.m.status.Text, "couldn't mark PMS-1 a duplicate of PMS-2: nope") {
		t.Fatalf("status = %q", h.m.status.Text)
	}
}

func TestAnActionSettingDuplicateAsksThenLinksBeforeTheUpdate(t *testing.T) {
	h := loaded(t, testConfig(t, `
[[actions]]
slug = "dupe"
steps = [{ status = "Duplicate" }]
`), issue(1, "A"), issue(2, "B"))
	withDuplicateStatus(h)
	h.client.now = model.IssueNow{TeamID: "pms", TeamKey: "PMS", StateID: "s-triage", StateName: "Triage", StateType: model.StateTriage}
	h.keys("space")
	h.typeText("dupe")
	h.keys("enter")
	if h.m.mode != modeFind || h.m.find == nil || h.m.find.dupOf == nil {
		t.Fatalf("mode %v, status %q", h.m.mode, h.m.status.Text)
	}
	h.typeText("PMS-2")
	h.keys("enter")
	h.clock = h.clock.Add(time.Second)
	if h.m.mode != modeSummary {
		t.Fatalf("mode %v, status %q", h.m.mode, h.m.status.Text)
	}
	h.wantScreen("status → Duplicate of PMS-2")
	h.keys("enter")
	if !slices.Equal(h.client.duplicates, []string{"u1 u2"}) || len(h.client.applied) != 1 || *h.client.applied[0].StateID != "s-dup" {
		t.Fatalf("duplicates %v, applied %+v", h.client.duplicates, h.client.applied)
	}
	if i, j := slices.Index(h.client.calls, "MarkDuplicate"), slices.Index(h.client.calls, "Apply"); i > j {
		t.Fatalf("calls = %v", h.client.calls)
	}

	// Esc in the box cancels the whole action.
	h.keys("space")
	h.typeText("dupe")
	h.keys("enter", "esc")
	h.wantStatus("dupe: cancelled; nothing changed")
	if len(h.client.applied) != 1 {
		t.Fatalf("applied = %+v", h.client.applied)
	}
}

package picker

import (
	"testing"

	"github.com/delianides/linear-tui/internal/model"
)

var sample = model.TeamChoices{
	ViewerID: "u-me",
	States: []model.State{
		{ID: "s-triage", Name: "Triage", Type: model.StateTriage},
		{ID: "s-todo", Name: "Todo", Type: model.StateUnstarted},
		{ID: "s-prog", Name: "In Progress", Type: model.StateStarted},
		{ID: "s-review", Name: "In Review", Type: model.StateStarted},
	},
	People: []model.Person{
		{ID: "u-ada", Name: "Ada Lovelace", DisplayName: "ada"},
		{ID: "u-me", Name: "Drew Example", DisplayName: "drew"},
		{ID: "u-gh", Name: "Grace Hopper", DisplayName: "Grace Hopper"},
	},
	Others: []model.Person{
		{ID: "u-ab", Name: "Adlai Brown", DisplayName: "adlai"},
	},
}

func TestAssigningListsMeThenNobodyThenEveryoneElse(t *testing.T) {
	opts := Options(Assignee, sample, "u-ada", "")
	if len(opts) != 4 {
		t.Fatalf("got %d options, want 4", len(opts))
	}
	if opts[0].Label != "Me" || opts[0].Detail != "Drew Example" || opts[0].ID != "u-me" {
		t.Errorf("opts[0] = %+v", opts[0])
	}
	if opts[1].Label != "Unassigned" || opts[1].ID != "" {
		t.Errorf("opts[1] = %+v", opts[1])
	}
	if opts[2].Label != "Ada Lovelace" || opts[2].Detail != "ada" || !opts[2].Current {
		t.Errorf("opts[2] = %+v", opts[2])
	}
	// A display name that's just the name again isn't repeated.
	if opts[3].Detail != "" {
		t.Errorf("opts[3].Detail = %q, want empty", opts[3].Detail)
	}
	if got := Start(Assignee, opts); got != 0 {
		t.Errorf("Start = %d, want 0", got)
	}
}

func ids(opts []Option) []string {
	out := make([]string, len(opts))
	for i, o := range opts {
		out[i] = o.ID
	}
	return out
}

func TestTypingNarrowsByNameOrShortName(t *testing.T) {
	byShort := Options(Assignee, sample, "", "ADA")
	if len(byShort) != 1 || byShort[0].ID != "u-ada" {
		t.Errorf("ADA = %v, want [u-ada]", ids(byShort))
	}
	// Searching reaches past the team, with the team's matches first.
	ad := Options(Assignee, sample, "", "ad")
	if len(ad) != 2 || ad[0].ID != "u-ada" || ad[1].ID != "u-ab" {
		t.Errorf("ad = %v, want [u-ada u-ab]", ids(ad))
	}
	// You can find yourself by your own name, not just "me".
	me := Options(Assignee, sample, "", "drew")
	if len(me) != 1 || me[0].Label != "Me" {
		t.Errorf("drew = %+v, want just Me", me)
	}
	if got := Options(Assignee, sample, "", "zzz"); len(got) != 0 {
		t.Errorf("zzz = %v, want none", ids(got))
	}
}

func TestUnassignedIsCurrentWhenNobodyHasIt(t *testing.T) {
	opts := Options(Assignee, sample, "", "")
	if opts[0].Current {
		t.Error("Me shouldn't be current")
	}
	if !opts[1].Current {
		t.Error("Unassigned should be current")
	}
}

func TestStatusStartsOnTheCurrentState(t *testing.T) {
	opts := Options(Status, sample, "s-prog", "")
	if len(opts) != 4 {
		t.Fatalf("got %d options, want 4", len(opts))
	}
	if got := Start(Status, opts); got != 2 {
		t.Errorf("Start = %d, want 2", got)
	}
	if opts[2].StateType != model.StateStarted {
		t.Errorf("StateType = %q", opts[2].StateType)
	}
	narrowed := Options(Status, sample, "s-prog", "in ")
	if len(narrowed) != 2 || narrowed[0].Label != "In Progress" {
		t.Errorf("narrowed = %+v", narrowed)
	}
}

func TestNarrowKeepsLabelOrDetailMatches(t *testing.T) {
	opts := Options(Assignee, sample, "", "")
	if got := Narrow(opts, "  "); len(got) != len(opts) {
		t.Errorf("a blank query should keep all %d, got %d", len(opts), len(got))
	}
	if got := Narrow(opts, "DREW"); len(got) != 1 || got[0].Label != "Me" {
		t.Errorf("DREW = %+v, want just Me", got)
	}
}

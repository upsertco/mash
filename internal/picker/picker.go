// Package picker is the assign (`a`) and status (`S`) pickers: what they
// list, narrowed by what you've typed. No drawing or keys here.
package picker

import (
	"slices"
	"strings"

	"github.com/delianides/linear-tui/internal/filter"
	"github.com/delianides/linear-tui/internal/model"
)

type Kind int

const (
	Assignee Kind = iota
	Status
)

// Option is one line of a picker.
type Option struct {
	// What picking it sets: a user or state id. "" means unassign.
	ID    string
	Label string
	// Shown dimmed after the label, and matched too ("drew" after "Me").
	Detail string
	// What the issue has now.
	Current bool
	// For a status: drawn in its color.
	StateType model.StateType
	Color     *model.RGB
}

// Options is what the picker lists for an issue whose assignee or state is
// currentID ("" for unassigned), keeping those that match query.
// Assigning lists you first, then nobody, then your team; a search adds
// the rest of the workspace after them.
func Options(kind Kind, choices model.TeamChoices, currentID, query string) []Option {
	var all []Option
	switch kind {
	case Status:
		for _, s := range choices.States {
			all = append(all, Option{
				ID:        s.ID,
				Label:     s.Name,
				Current:   s.ID == currentID,
				StateType: s.Type,
				Color:     s.Color,
			})
		}
	case Assignee:
		me := ""
		for _, p := range slices.Concat(choices.People, choices.Others) {
			if p.ID == choices.ViewerID {
				me = p.Name
				break
			}
		}
		all = append(all,
			Option{ID: choices.ViewerID, Label: "Me", Detail: me, Current: choices.ViewerID == currentID},
			Option{ID: "", Label: "Unassigned", Current: currentID == ""},
		)
		all = appendPeople(all, choices.People, choices.ViewerID, currentID)
	}

	q := strings.Trim(query, " ")
	if q == "" {
		return all
	}
	// Searching: everyone else in the workspace too, after your team.
	if kind == Assignee {
		all = appendPeople(all, choices.Others, choices.ViewerID, currentID)
	}
	return Narrow(all, q)
}

// Narrow keeps the options whose label or detail contains query, ignoring
// case and surrounding spaces. A blank query keeps them all.
func Narrow(opts []Option, query string) []Option {
	q := strings.Trim(query, " ")
	if q == "" {
		return opts
	}
	var kept []Option
	for _, o := range opts {
		if filter.ContainsIgnoreCase(o.Label, q) || filter.ContainsIgnoreCase(o.Detail, q) {
			kept = append(kept, o)
		}
	}
	return kept
}

func appendPeople(all []Option, people []model.Person, viewerID, currentID string) []Option {
	for _, p := range people {
		if p.ID == viewerID {
			continue // already there as "Me"
		}
		all = append(all, PersonOption(p, currentID))
	}
	return all
}

// PersonOption is p as a picker line, current when p is currentID.
func PersonOption(p model.Person, currentID string) Option {
	o := Option{ID: p.ID, Label: p.Name, Current: p.ID == currentID}
	// Only worth showing when it isn't just the name again.
	if !strings.EqualFold(p.DisplayName, p.Name) {
		o.Detail = p.DisplayName
	}
	return o
}

// Start is where the cursor starts: on "Me" when assigning (the usual
// case), on the current state when changing status (so the next one is a
// key away).
func Start(kind Kind, opts []Option) int {
	if kind == Assignee {
		return 0
	}
	for i, o := range opts {
		if o.Current {
			return i
		}
	}
	return 0
}

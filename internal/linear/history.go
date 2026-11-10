package linear

import (
	"strconv"
	"strings"

	"github.com/delianides/linear-tui/internal/colors"
	"github.com/delianides/linear-tui/internal/model"
)

// historyNode is one entry of an issue's history. Linear fills in only the
// fields that changed, so most are null.
type historyNode struct {
	CreatedAt string     `json:"createdAt"`
	Actor     *person    `json:"actor"`
	BotActor  *named     `json:"botActor"`
	FromState *stateNode `json:"fromState"`
	ToState   *stateNode `json:"toState"`

	AddedLabels   []named `json:"addedLabels"`
	RemovedLabels []named `json:"removedLabels"`

	FromAssignee *person `json:"fromAssignee"`
	ToAssignee   *person `json:"toAssignee"`

	FromPriority *float64 `json:"fromPriority"`
	ToPriority   *float64 `json:"toPriority"`
	FromEstimate *float64 `json:"fromEstimate"`
	ToEstimate   *float64 `json:"toEstimate"`
	FromDueDate  *string  `json:"fromDueDate"`
	ToDueDate    *string  `json:"toDueDate"`

	FromTeam      *struct{ Key string } `json:"fromTeam"`
	ToTeam        *struct{ Key string } `json:"toTeam"`
	FromProject   *named                `json:"fromProject"`
	ToProject     *named                `json:"toProject"`
	FromMilestone *named                `json:"fromProjectMilestone"`
	ToMilestone   *named                `json:"toProjectMilestone"`
	FromCycle     *cycleRef             `json:"fromCycle"`
	ToCycle       *cycleRef             `json:"toCycle"`
	FromParent    *struct {
		Identifier string `json:"identifier"`
	} `json:"fromParent"`
	ToParent *struct {
		Identifier string `json:"identifier"`
	} `json:"toParent"`

	FromTitle          *string `json:"fromTitle"`
	ToTitle            *string `json:"toTitle"`
	UpdatedDescription bool    `json:"updatedDescription"`

	RelationChanges []struct {
		Identifier string `json:"identifier"`
		Type       string `json:"type"`
	} `json:"relationChanges"`
	Attachment *struct {
		Title string `json:"title"`
	} `json:"attachment"`

	FromSLABreachesAt *string `json:"fromSlaBreachesAt"`
	ToSLABreachesAt   *string `json:"toSlaBreachesAt"`

	Archived     bool `json:"archived"`
	Trashed      bool `json:"trashed"`
	AutoClosed   bool `json:"autoClosed"`
	AutoArchived bool `json:"autoArchived"`
}

type cycleRef struct {
	Number float64 `json:"number"`
	Name   *string `json:"name"`
}

// label is the cycle's name, or "Cycle 42" when it has none.
func (c *cycleRef) label() string {
	if c == nil {
		return ""
	}
	if c.Name != nil && *c.Name != "" {
		return *c.Name
	}
	return "Cycle " + strconv.FormatFloat(c.Number, 'f', -1, 64)
}

func (h historyNode) actor() string {
	if h.Actor != nil {
		return h.Actor.DisplayName
	}
	if h.BotActor != nil {
		return h.BotActor.nameOr("Linear")
	}
	return "Linear"
}

// entries splits a history node into one entry per kind of change. A node
// that changes nothing we know how to show gives none.
func (h historyNode) entries() []model.Entry {
	var out []model.Entry
	add := func(c model.Change) {
		out = append(out, model.Entry{At: h.CreatedAt, Actor: h.actor(), Change: &c})
	}
	fromTo := func(ev model.Event, from, to string) {
		if from != to {
			add(model.Change{Event: ev, From: from, To: to})
		}
	}

	// A team move changes the state to the new team's one of the same
	// name; that isn't news.
	if from, to := h.FromState, h.ToState; from != nil && to != nil &&
		(from.Name != to.Name || from.Type != to.Type) {
		out = append(out, model.Entry{At: h.CreatedAt, Actor: h.actor(), Status: &model.StatusChange{
			From:      from.Name,
			FromType:  model.ParseStateType(from.Type),
			FromColor: colors.ParseHex(from.Color),
			To:        to.Name,
			ToType:    model.ParseStateType(to.Type),
			ToColor:   colors.ParseHex(to.Color),
		}})
	}
	if len(h.AddedLabels) > 0 || len(h.RemovedLabels) > 0 {
		add(model.Change{Event: model.EventLabels, Added: names(h.AddedLabels), Removed: names(h.RemovedLabels)})
	}
	fromTo(model.EventAssignee, displayName(h.FromAssignee), displayName(h.ToAssignee))
	if h.FromPriority != nil || h.ToPriority != nil {
		from, to := priorityOrNone(h.FromPriority), priorityOrNone(h.ToPriority)
		if from != to {
			add(model.Change{Event: model.EventPriority, FromPriority: from, ToPriority: to})
		}
	}
	fromTo(model.EventEstimate, number(h.FromEstimate), number(h.ToEstimate))
	fromTo(model.EventDueDate, deref(h.FromDueDate), deref(h.ToDueDate))
	if h.FromTeam != nil || h.ToTeam != nil {
		var from, to string
		if h.FromTeam != nil {
			from = h.FromTeam.Key
		}
		if h.ToTeam != nil {
			to = h.ToTeam.Key
		}
		fromTo(model.EventTeam, from, to)
	}
	fromTo(model.EventProject, nameOf(h.FromProject), nameOf(h.ToProject))
	fromTo(model.EventMilestone, nameOf(h.FromMilestone), nameOf(h.ToMilestone))
	fromTo(model.EventCycle, h.FromCycle.label(), h.ToCycle.label())
	if h.FromParent != nil || h.ToParent != nil {
		var from, to string
		if h.FromParent != nil {
			from = h.FromParent.Identifier
		}
		if h.ToParent != nil {
			to = h.ToParent.Identifier
		}
		fromTo(model.EventParent, from, to)
	}
	if h.ToTitle != nil {
		fromTo(model.EventTitle, deref(h.FromTitle), *h.ToTitle)
	}
	if h.UpdatedDescription {
		add(model.Change{Event: model.EventDescription})
	}
	if added, removed := h.relations(); len(added) > 0 || len(removed) > 0 {
		add(model.Change{Event: model.EventRelations, Added: added, Removed: removed})
	}
	if h.Attachment != nil {
		add(model.Change{Event: model.EventAttachments, To: h.Attachment.Title})
	}
	fromTo(model.EventSLA, deref(h.FromSLABreachesAt), deref(h.ToSLABreachesAt))
	switch {
	case h.Trashed:
		add(model.Change{Event: model.EventArchived, To: "deleted"})
	case h.AutoClosed:
		add(model.Change{Event: model.EventArchived, To: "auto-closed"})
	case h.AutoArchived:
		add(model.Change{Event: model.EventArchived, To: "auto-archived"})
	case h.Archived:
		add(model.Change{Event: model.EventArchived, To: "archived"})
	}
	return out
}

// relationKinds turns Linear's relation change codes into how the link
// reads from this issue. The first letter is a for added, r for removed.
// Linear also reports blockers being resolved (br, bo, xr, xo); those
// aren't links changing, so they're left out.
var relationKinds = map[byte]string{
	'r': "related to",
	'b': "blocked by",
	'x': "blocking",
	'd': "a duplicate of",
	'm': "duplicated by",
}

// relations is the links added and removed, grouped by kind in the order
// Linear gave them: "related to PMS-1, PMS-2".
func (h historyNode) relations() (added, removed []string) {
	type group struct {
		kind string
		ids  []string
	}
	var adds, removes []group
	put := func(groups []group, kind, id string) []group {
		for i := range groups {
			if groups[i].kind == kind {
				groups[i].ids = append(groups[i].ids, id)
				return groups
			}
		}
		return append(groups, group{kind, []string{id}})
	}
	for _, r := range h.RelationChanges {
		if len(r.Type) != 2 {
			continue
		}
		kind, ok := relationKinds[r.Type[1]]
		if !ok {
			continue
		}
		switch r.Type[0] {
		case 'a':
			adds = put(adds, kind, r.Identifier)
		case 'r':
			removes = put(removes, kind, r.Identifier)
		}
	}
	flat := func(groups []group) []string {
		var out []string
		for _, g := range groups {
			out = append(out, g.kind+" "+strings.Join(g.ids, ", "))
		}
		return out
	}
	return flat(adds), flat(removes)
}

// createdEntry is the issue being made, from the issue's own fields; the
// history doesn't list it.
func createdEntry(at string, creator *person, bot *named) model.Entry {
	actor := "Linear"
	switch {
	case creator != nil:
		actor = creator.DisplayName
	case bot != nil:
		actor = bot.nameOr("Linear")
	}
	return model.Entry{At: at, Actor: actor, Change: &model.Change{Event: model.EventCreated}}
}

func names(list []named) []string {
	out := make([]string, 0, len(list))
	for _, n := range list {
		if n.Name != nil {
			out = append(out, *n.Name)
		}
	}
	return out
}

func nameOf(n *named) string {
	if n == nil || n.Name == nil {
		return ""
	}
	return *n.Name
}

func displayName(p *person) string {
	if p == nil {
		return ""
	}
	return p.DisplayName
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// number is an estimate as people write it: "3", "0.5"; "" for none.
func number(f *float64) string {
	if f == nil {
		return ""
	}
	return strconv.FormatFloat(*f, 'f', -1, 64)
}

// priorityOrNone is priority, with null as none.
func priorityOrNone(f *float64) uint8 {
	if f == nil {
		return 0
	}
	return priority(*f)
}

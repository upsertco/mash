// Package resolve works out what an action does to one ticket: its names
// matched to the ticket's (or the new) team, a question when a name is
// unclear, and the summary shown before anything is sent. Pure: the caller
// loads data, asks the user and calls again.
package resolve

import (
	"cmp"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/upsertco/mash/internal/action"
	"github.com/upsertco/mash/internal/model"
	"github.com/upsertco/mash/internal/picker"
)

// Ticket is what the ticket is now.
type Ticket struct {
	Identifier string
	TeamID     string
	TeamKey    string
	StateID    string
	StateName  string
	StateType  model.StateType
	// "" when unassigned.
	AssigneeID string
	Priority   uint8
	// When the SLA runs out; "" when there's none.
	SLABreachesAt string
	Current       model.IssueLabels
	// Its project's name ("" when it has none), that project's milestones
	// in order, and the one it's in ("" for none). Only TicketNow knows
	// these: the list doesn't.
	Project     string
	Milestones  []model.MilestoneChoice
	MilestoneID string
}

// TicketOf is the ticket as the list shows it. Its labels and cycle aren't
// in the list; TicketNow has them, fresh from Linear.
func TicketOf(issue model.Issue) Ticket {
	return Ticket{
		Identifier: issue.Identifier,
		TeamID:     issue.TeamID,
		TeamKey:    issue.Team,
		StateID:    issue.StateID,
		StateName:  issue.Status,
		StateType:  issue.StateType,
		AssigneeID: issue.AssigneeID,
		Priority:   issue.Priority,

		SLABreachesAt: issue.SLABreachesAt,
	}
}

// TicketNow is the ticket as Linear has it right now.
func TicketNow(identifier string, now model.IssueNow) Ticket {
	return Ticket{
		Identifier: identifier,
		TeamID:     now.TeamID,
		TeamKey:    now.TeamKey,
		StateID:    now.StateID,
		StateName:  now.StateName,
		StateType:  now.StateType,
		AssigneeID: now.AssigneeID,
		Priority:   now.Priority,
		Current:    now.Current,

		SLABreachesAt: now.SLABreachesAt,

		Project:     now.Project,
		Milestones:  now.Milestones,
		MilestoneID: now.MilestoneID,
	}
}

// TeamData is a team's statuses, people and labels, once loaded.
type TeamData struct {
	TeamID  string
	Choices model.TeamChoices
}

type Input struct {
	Steps  []action.Step
	Ticket Ticket
	// nil: not loaded yet.
	Teams    []model.Team
	TeamData []TeamData
	// By step index: the id picked for that step. A step not asked yet has
	// no entry; "" is a real answer (nobody, when asking who to assign).
	Answers map[int]string
	// The issue it duplicates, once picked: a status of type duplicate
	// needs one (NeedOriginal).
	DuplicateOf *Original
}

// Original is the issue a duplicate is marked a duplicate of.
type Original struct {
	UUID       string
	Identifier string
}

// Ask is a question for the user, about step Step.
type Ask struct {
	Step    int
	Title   string
	Options []picker.Option
}

type Kind int

const (
	// Load the list of teams and call again.
	NeedTeams Kind = iota
	// Load team TeamID's data and call again.
	NeedTeam
	// Ask the user Ask, record the answer and call again.
	Question
	// Plan is what to do.
	Ready
	// Stop before sending anything, saying Reason.
	Failed
	// The status is a duplicate one: ask which issue it duplicates, set
	// DuplicateOf and call again.
	NeedOriginal
)

// Result is what Resolve found: Kind says which other field is set.
type Result struct {
	Kind   Kind
	TeamID string
	Ask    Ask
	Plan   Plan
	Reason string
}

type Plan struct {
	Changes model.Changes
	Summary []string
	// Command templates to run after the update, in order.
	Runs []string
	// No Linear change and nothing to run.
	NothingToDo bool
	// A name matched by only part of it (starts with, or contains), so it
	// may not be what the config meant: the summary is always shown.
	Loose bool
	// Link the issue to this one as its duplicate, before the update.
	DuplicateOf *Original
}

// Resolve works out what in.Steps do to the ticket, or what's needed
// first. Steps are taken in order, so a status or label after a team step
// comes from the new team.
func Resolve(in Input) Result {
	r := &resolver{in: in, target: target{in.Ticket.TeamID, in.Ticket.TeamKey}}
	r.labels = slices.Clone(in.Ticket.Current.Labels)
	for i, s := range in.Steps {
		if res := r.step(i, s); res != nil {
			return *res
		}
	}
	return r.finish()
}

// Match returns the indexes of the names matching want, ignoring case and
// surrounding spaces: every exact match if there is one, else names
// starting with it followed by names containing it.
func Match(names []string, want string) []int {
	w := strings.ToLower(trim(want))
	if w == "" {
		return nil
	}
	var out []int
	for i, n := range names {
		if strings.ToLower(trim(n)) == w {
			out = append(out, i)
		}
	}
	if len(out) > 0 {
		return out
	}
	for i, n := range names {
		if strings.HasPrefix(strings.ToLower(trim(n)), w) {
			out = append(out, i)
		}
	}
	for i, n := range names {
		t := strings.ToLower(trim(n))
		if !strings.HasPrefix(t, w) && strings.Contains(t, w) {
			out = append(out, i)
		}
	}
	return out
}

func trim(s string) string { return strings.Trim(s, " ") }

func sameName(a, b string) bool { return strings.EqualFold(trim(a), trim(b)) }

// itemKind is a summary line's place, filled in once every step is
// resolved, so a later step can undo an earlier one without leaving a
// stale line.
type itemKind int

const (
	itemTeam itemKind = iota
	itemStatus
	itemAssign
	itemPriority
	itemSLA
	itemMilestone
	itemAdd
	itemRemove
)

type item struct {
	kind itemKind
	// For itemAdd and itemRemove.
	label model.Label
}

// assignee is who the steps assign: a person, or nobody when clear.
type assignee struct {
	person model.Person
	me     bool
	clear  bool
}

// replaced is a label of the ticket's that an added label pushes out of
// its group.
type replaced struct {
	by  string
	old model.Label
}

type target struct{ id, key string }

type resolver struct {
	in Input
	// The team the ticket ends up in.
	target   target
	state    *model.State
	assignee *assignee
	priority *action.Priority
	// How long the SLA is set to run from now; 0 removes it.
	sla *time.Duration
	// The id of the milestone it's put in; "" takes it out of its milestone.
	milestone *string
	// The ticket's labels as the steps so far leave them.
	labels   []model.Label
	replaced []replaced
	items    []item
	runs     []string
	// A name so far matched by only part of it.
	loose bool
}

func (r *resolver) step(i int, s action.Step) *Result {
	switch s.Kind {
	case action.StepTeam:
		return r.team(i, &s.Value)
	case action.StepStatus:
		return r.status(i, &s.Value)
	case action.StepAddLabels:
		return r.addLabels(i, s.Labels)
	case action.StepRemoveLabels:
		return r.removeLabels(s.Labels)
	case action.StepAssign:
		return r.assign(i, s.Value)
	case action.StepUnassign:
		r.assignee = &assignee{clear: true}
		r.note(itemAssign)
	case action.StepPriority:
		p := s.Priority
		r.priority = &p
		r.note(itemPriority)
	case action.StepSLA:
		r.setSLA(s.SLA)
	case action.StepRun:
		r.runs = append(r.runs, s.Value)
	case action.StepAsk:
		switch s.Ask {
		case action.AskTeam:
			return r.team(i, nil)
		case action.AskStatus:
			return r.status(i, nil)
		case action.AskLabels:
			return r.askLabel(i)
		case action.AskAssignee:
			return r.askAssignee(i)
		case action.AskPriority:
			return r.askPriority(i)
		case action.AskSLA:
			return r.askSLA(i)
		case action.AskMilestone:
			return r.askMilestone(i)
		}
		return r.fail("can't ask for %q", string(s.Ask))
	}
	return nil
}

// askPriority asks which priority. An answer is the priority's name, as
// config writes it.
func (r *resolver) askPriority(i int) *Result {
	id, ok := r.answer(i)
	if !ok {
		opts := make([]picker.Option, len(action.Priorities))
		for k, p := range action.Priorities {
			opts[k] = picker.Option{ID: string(p), Label: p.Title(), Current: p.LinearValue() == r.in.Ticket.Priority}
		}
		return r.ask(i, "Set priority", opts)
	}
	p := action.Priority(id)
	if !slices.Contains(action.Priorities, p) {
		return r.notOffered()
	}
	r.priority = &p
	r.note(itemPriority)
	return nil
}

// askSLA asks how long the SLA should run from now, or to remove it. An
// answer is a length as config writes it ("24h", "none"), and needn't be
// one of the options: the picker also takes a length you type.
func (r *resolver) askSLA(i int) *Result {
	id, ok := r.answer(i)
	if !ok {
		opts := []picker.Option{{ID: action.NoSLA, Label: "No SLA", Current: r.in.Ticket.SLABreachesAt == ""}}
		for _, d := range action.SLAChoices {
			opts = append(opts, SLAOption(d))
		}
		return r.ask(i, "Set the SLA, counted from now", opts)
	}
	d, ok := action.ParseSLA(id)
	if !ok {
		return r.notOffered()
	}
	r.setSLA(d)
	return nil
}

// askMilestone asks which of the project's milestones the issue goes in,
// or none. An answer is the milestone's id, "" for none. Milestones belong
// to a project, so an issue outside one has nothing to pick from.
func (r *resolver) askMilestone(i int) *Result {
	t := r.in.Ticket
	if t.Project == "" {
		return r.fail("%s isn't in a project, so it has no milestones to pick from", t.Identifier)
	}
	if len(t.Milestones) == 0 {
		return r.fail("%s has no milestones", t.Project)
	}
	id, ok := r.answer(i)
	if !ok {
		opts := []picker.Option{{ID: "", Label: "No milestone", Current: t.MilestoneID == ""}}
		for _, m := range t.Milestones {
			opts = append(opts, picker.Option{ID: m.ID, Label: m.Name, Current: m.ID == t.MilestoneID})
		}
		return r.ask(i, "Set milestone", opts)
	}
	if id != "" && !slices.ContainsFunc(t.Milestones, func(m model.MilestoneChoice) bool { return m.ID == id }) {
		return r.notOffered()
	}
	r.milestone = &id
	r.note(itemMilestone)
	return nil
}

// SLAOption is the picker line for an SLA that runs d from now.
func SLAOption(d time.Duration) picker.Option {
	return picker.Option{ID: action.SLAShort(d), Label: action.SLAName(d), Detail: action.SLAShort(d)}
}

func (r *resolver) setSLA(d time.Duration) {
	r.sla = &d
	r.note(itemSLA)
}

// team moves to the team named *name, or the one picked when name is nil.
func (r *resolver) team(i int, name *string) *Result {
	all := r.in.Teams
	if all == nil {
		return &Result{Kind: NeedTeams}
	}
	var cands []model.Team
	if name != nil {
		n := *name
		for _, t := range all {
			if strings.EqualFold(t.Key, trim(n)) {
				cands = append(cands, t)
				break
			}
		}
		if len(cands) == 0 {
			names := make([]string, len(all))
			for k, t := range all {
				names[k] = t.Name
			}
			for _, k := range r.matchName(names, n) {
				cands = append(cands, all[k])
			}
		}
		if len(cands) == 0 {
			return r.fail("no team like \"%s\"", n)
		}
		if len(cands) == 1 {
			return r.moveTo(cands[0])
		}
	} else {
		// Asking where to move it: anywhere but where it is.
		for _, t := range all {
			if t.ID != r.in.Ticket.TeamID {
				cands = append(cands, t)
			}
		}
		if len(cands) == 0 {
			return r.fail("there's no other team to move to")
		}
	}
	id, ok := r.answer(i)
	if !ok {
		opts := make([]picker.Option, len(cands))
		for k, t := range cands {
			opts[k] = picker.Option{ID: t.ID, Label: t.Name, Detail: t.Key}
		}
		title := "Move to which team?"
		if name != nil {
			title = fmt.Sprintf("Which team is \"%s\"?", *name)
		}
		return r.ask(i, title, opts)
	}
	t, ok := byID(cands, id, func(t model.Team) string { return t.ID })
	if !ok {
		return r.notOffered()
	}
	return r.moveTo(t)
}

func (r *resolver) moveTo(t model.Team) *Result {
	if t.ID == r.target.id {
		return nil
	}
	// Statuses and team labels belong to a team: one picked before the
	// move would be sent to the wrong team.
	if r.state != nil {
		return r.fail("the status is set before the team changes; put the team step first")
	}
	for _, l := range r.labels {
		if l.TeamID != "" && !r.onTicket(l.ID) {
			return r.fail("label \"%s\" is added before the team changes; put the team step first", l.Name)
		}
	}
	r.target = target{t.ID, t.Key}
	r.note(itemTeam)
	return nil
}

// status sets the status named *name, or the one picked when name is nil.
func (r *resolver) status(i int, name *string) *Result {
	choices, ok := r.data()
	if !ok {
		return r.needTeam()
	}
	cands := choices.States
	if name != nil {
		n := *name
		names := make([]string, len(cands))
		for k, s := range cands {
			names[k] = s.Name
		}
		found := r.matchName(names, n)
		if len(found) == 0 {
			return r.fail("no status like \"%s\" in %s", n, r.target.key)
		}
		picked := make([]model.State, len(found))
		for k, f := range found {
			picked[k] = cands[f]
		}
		cands = picked
		if len(cands) == 1 {
			return r.setStatus(cands[0])
		}
	} else if len(cands) == 0 {
		return r.fail("%s has no statuses", r.target.key)
	}
	id, ok := r.answer(i)
	if !ok {
		opts := make([]picker.Option, len(cands))
		for k, s := range cands {
			opts[k] = picker.Option{
				ID:        s.ID,
				Label:     s.Name,
				Current:   s.ID == r.in.Ticket.StateID,
				StateType: s.Type,
				Color:     s.Color,
			}
		}
		title := "Set status"
		if name != nil {
			title = fmt.Sprintf("Which status is \"%s\"?", *name)
		}
		return r.ask(i, title, opts)
	}
	s, ok := byID(cands, id, func(s model.State) string { return s.ID })
	if !ok {
		return r.notOffered()
	}
	return r.setStatus(s)
}

func (r *resolver) setStatus(s model.State) *Result {
	r.state = &s
	r.note(itemStatus)
	return nil
}

func (r *resolver) addLabels(i int, names []string) *Result {
	choices, ok := r.data()
	if !ok {
		return r.needTeam()
	}
	usable := r.usableLabels(choices)
	// Every name's candidates first: a step has one answer, so it may ask
	// about one name only.
	per := make([][]model.Label, len(names))
	unclear := -1
	for k, n := range names {
		per[k] = r.labelCandidates(usable, n)
		if len(per[k]) == 0 {
			return r.fail("no label like \"%s\" in %s", n, r.target.key)
		}
		if len(per[k]) > 1 {
			if unclear >= 0 {
				return r.fail("\"%s\" and \"%s\" each need a pick; give each its own step", names[unclear], n)
			}
			unclear = k
		}
	}
	for k, n := range names {
		cands := per[k]
		l := cands[0]
		if len(cands) > 1 {
			id, ok := r.answer(i)
			if !ok {
				return r.ask(i, fmt.Sprintf("Which label is \"%s\"?", n), r.labelOptions(cands))
			}
			if l, ok = byID(cands, id, labelID); !ok {
				return r.notOffered()
			}
		}
		r.addLabel(l)
	}
	return nil
}

func (r *resolver) askLabel(i int) *Result {
	choices, ok := r.data()
	if !ok {
		return r.needTeam()
	}
	var cands []model.Label
	for _, l := range r.usableLabels(choices) {
		if !l.IsGroup {
			cands = append(cands, l)
		}
	}
	if len(cands) == 0 {
		return r.fail("%s has no labels", r.target.key)
	}
	id, ok := r.answer(i)
	if !ok {
		return r.ask(i, "Add label", r.labelOptions(cands))
	}
	l, ok := byID(cands, id, labelID)
	if !ok {
		return r.notOffered()
	}
	r.addLabel(l)
	return nil
}

// usableLabels is the target team's labels and the workspace's, groups
// included.
func (r *resolver) usableLabels(choices model.TeamChoices) []model.Label {
	var out []model.Label
	for _, l := range choices.Labels {
		if l.TeamID == "" || l.TeamID == r.target.id {
			out = append(out, l)
		}
	}
	return out
}

// labelCandidates is the labels name could mean. A group can't go on a
// ticket, so a group stands for its children.
func (r *resolver) labelCandidates(usable []model.Label, name string) []model.Label {
	names := make([]string, len(usable))
	for k, l := range usable {
		names[k] = l.Name
	}
	var out []model.Label
	for _, k := range r.matchName(names, name) {
		l := usable[k]
		if !l.IsGroup {
			out = appendNew(out, l, labelID)
			continue
		}
		for _, c := range usable {
			if !c.IsGroup && c.ParentID == l.ID {
				out = appendNew(out, c, labelID)
			}
		}
	}
	return out
}

func (r *resolver) labelOptions(labels []model.Label) []picker.Option {
	opts := make([]picker.Option, len(labels))
	for k, l := range labels {
		opts[k] = picker.Option{ID: l.ID, Label: l.Name, Current: r.onTicket(l.ID)}
	}
	return opts
}

// addLabel puts l on the ticket, pushing out any other label from its
// group (Linear allows one per group).
func (r *resolver) addLabel(l model.Label) {
	if r.indexOf(l.ID) >= 0 {
		return
	}
	if group := l.ParentID; group != "" {
		for j := 0; j < len(r.labels); {
			x := r.labels[j]
			if x.ParentID != group {
				j++
				continue
			}
			r.labels = slices.Delete(r.labels, j, j+1)
			if r.onTicket(x.ID) {
				r.replaced = append(r.replaced, replaced{by: l.ID, old: x})
				continue
			}
			// x was itself added by this action: what it replaced, l
			// replaces now.
			for k := range r.replaced {
				if r.replaced[k].by == x.ID {
					r.replaced[k].by = l.ID
				}
			}
		}
	}
	r.labels = append(r.labels, l)
	r.items = append(r.items, item{kind: itemAdd, label: l})
}

// removeLabels takes the named labels off, if the ticket has them. A
// group's name takes off whichever of its children the ticket has. Names
// must match exactly: removing never guesses. A name no label has is a
// typo, and fails rather than doing nothing unnoticed.
func (r *resolver) removeLabels(names []string) *Result {
	choices, ok := r.data()
	if !ok {
		return r.needTeam()
	}
	usable := r.usableLabels(choices)
	has := r.in.Ticket.Current.Labels
	for _, n := range names {
		known := false
		for _, l := range has {
			if sameName(l.Name, n) {
				known = true
				r.drop(l)
			}
		}
		for _, g := range usable {
			if !sameName(g.Name, n) {
				continue
			}
			known = true
			if g.IsGroup {
				for _, l := range has {
					if l.ParentID == g.ID {
						r.drop(l)
					}
				}
			}
		}
		if !known {
			return r.fail("no label like \"%s\" in %s", n, r.target.key)
		}
	}
	return nil
}

func (r *resolver) drop(l model.Label) {
	j := r.indexOf(l.ID)
	if j < 0 {
		return
	}
	r.labels = slices.Delete(r.labels, j, j+1)
	r.items = append(r.items, item{kind: itemRemove, label: l})
}

func (r *resolver) assign(i int, name string) *Result {
	choices, ok := r.data()
	if !ok {
		return r.needTeam()
	}
	everyone := allPeople(choices)
	if strings.EqualFold(trim(name), "me") {
		return r.setAssignee(choices, viewer(choices, everyone))
	}
	// Each person twice: by name, then by short name.
	names := make([]string, 0, 2*len(everyone))
	for _, p := range everyone {
		names = append(names, p.Name, p.DisplayName)
	}
	var cands []model.Person
	for _, k := range r.matchName(names, name) {
		cands = appendNew(cands, everyone[k/2], personID)
	}
	if len(cands) == 0 {
		return r.fail("no one like \"%s\"", name)
	}
	if len(cands) == 1 {
		return r.setAssignee(choices, cands[0])
	}
	id, ok := r.answer(i)
	if !ok {
		opts := make([]picker.Option, len(cands))
		for k, p := range cands {
			opts[k] = picker.PersonOption(p, r.in.Ticket.AssigneeID)
		}
		return r.ask(i, fmt.Sprintf("Who is \"%s\"?", name), opts)
	}
	p, ok := byID(cands, id, personID)
	if !ok {
		return r.notOffered()
	}
	return r.setAssignee(choices, p)
}

// askAssignee asks who: you, nobody (id ""), your team, then everyone else.
func (r *resolver) askAssignee(i int) *Result {
	choices, ok := r.data()
	if !ok {
		return r.needTeam()
	}
	everyone := allPeople(choices)
	me := viewer(choices, everyone)
	current := r.in.Ticket.AssigneeID
	id, ok := r.answer(i)
	if !ok {
		opts := []picker.Option{
			{ID: me.ID, Label: "Me", Detail: me.Name, Current: me.ID == current},
			{ID: "", Label: "Unassigned", Current: current == ""},
		}
		for _, p := range everyone {
			if p.ID != me.ID {
				opts = append(opts, picker.PersonOption(p, current))
			}
		}
		return r.ask(i, "Assign to", opts)
	}
	if id == "" {
		r.assignee = &assignee{clear: true}
		r.note(itemAssign)
		return nil
	}
	if id == me.ID {
		return r.setAssignee(choices, me)
	}
	p, ok := byID(everyone, id, personID)
	if !ok {
		return r.notOffered()
	}
	return r.setAssignee(choices, p)
}

func (r *resolver) setAssignee(choices model.TeamChoices, p model.Person) *Result {
	r.assignee = &assignee{person: p, me: p.ID == choices.ViewerID}
	r.note(itemAssign)
	return nil
}

// allPeople is the team's people, then the rest of the workspace.
func allPeople(choices model.TeamChoices) []model.Person {
	var out []model.Person
	for _, p := range slices.Concat(choices.People, choices.Others) {
		out = appendNew(out, p, personID)
	}
	return out
}

// finish turns everything resolved into what to send, and the summary.
func (r *resolver) finish() Result {
	t := r.in.Ticket
	moved := r.target.id != t.TeamID
	// With no status step, a move keeps the status as near as the new team
	// allows.
	var fallback *model.State
	if moved && r.state == nil {
		choices, ok := r.data()
		if !ok {
			return *r.needTeam()
		}
		s, ok := sameStatus(choices.States, t)
		if !ok {
			return *r.fail("%s has no status like %s", r.target.key, t.StateName)
		}
		fallback = &s
	}
	if moved {
		// The old team's labels can't come along.
		r.labels = slices.DeleteFunc(r.labels, r.isOldTeams)
	}

	// Marking it a duplicate needs the issue it duplicates, as in Linear.
	// One already a duplicate is linked already.
	var dup *Original
	if s := r.state; s != nil && s.Type == model.StateDuplicate && t.StateType != model.StateDuplicate {
		if r.in.DuplicateOf == nil {
			return Result{Kind: NeedOriginal}
		}
		dup = r.in.DuplicateOf
	}

	var c model.Changes
	if moved {
		id := r.target.id
		c.TeamID = &id
		c.ClearCycle = t.Current.CycleID != ""
	}
	if s := cmp.Or(r.state, fallback); s != nil && s.ID != t.StateID {
		id := s.ID
		c.StateID = &id
	}
	if a := r.assignee; a != nil {
		switch {
		case a.clear && t.AssigneeID != "":
			c.Assignee = &model.AssigneeChange{Clear: true}
		case !a.clear && a.person.ID != t.AssigneeID:
			c.Assignee = &model.AssigneeChange{ID: a.person.ID}
		}
	}
	if r.priority != nil {
		if v := r.priority.LinearValue(); v != t.Priority {
			c.Priority = &v
		}
	}
	if r.sla != nil {
		switch d := *r.sla; {
		case d > 0:
			// Always a change: it counts from now, whatever it was.
			c.SLA = &model.SLAChange{For: d}
		case t.SLABreachesAt != "":
			c.SLA = &model.SLAChange{Clear: true}
		}
	}
	if id := r.milestone; id != nil && *id != t.MilestoneID {
		c.MilestoneID = id
	}
	for _, l := range r.labels {
		if !r.onTicket(l.ID) {
			c.AddLabelIDs = append(c.AddLabelIDs, l.ID)
		}
	}
	for _, l := range t.Current.Labels {
		if r.indexOf(l.ID) < 0 {
			c.RemoveLabelIDs = append(c.RemoveLabelIDs, l.ID)
		}
	}

	return Result{Kind: Ready, Plan: Plan{
		Changes:     c,
		Summary:     r.summarize(c, fallback, dup),
		Runs:        r.runs,
		NothingToDo: c.Empty() && len(r.runs) == 0 && dup == nil,
		Loose:       r.loose,
		DuplicateOf: dup,
	}}
}

// summarize gives one line per change actually sent, in step order, then
// the commands.
func (r *resolver) summarize(c model.Changes, fallback *model.State, dup *Original) []string {
	t := r.in.Ticket
	var lines []string
	// Label ids already given a line.
	told := map[string]bool{}
	for _, it := range r.items {
		switch it.kind {
		case itemTeam:
			if c.TeamID == nil {
				continue
			}
			lines = append(lines, "team → "+r.target.key)
			if fallback != nil && c.StateID != nil {
				lines = append(lines, "status → "+fallback.Name)
			}
			for _, l := range t.Current.Labels {
				if !r.isOldTeams(l) || !slices.Contains(c.RemoveLabelIDs, l.ID) || told[l.ID] {
					continue
				}
				told[l.ID] = true
				lines = append(lines, fmt.Sprintf("− label %s (%s only)", l.Name, t.TeamKey))
			}
			if c.ClearCycle {
				lines = append(lines, "cycle removed")
			}
		case itemStatus:
			if c.StateID != nil && r.state != nil {
				line := "status → " + r.state.Name
				if dup != nil {
					line += " of " + dup.Identifier
				}
				lines = append(lines, line)
			}
		case itemAssign:
			switch {
			case c.Assignee == nil:
			case c.Assignee.Clear:
				lines = append(lines, "unassign")
			case r.assignee.me:
				lines = append(lines, "assign → you")
			default:
				lines = append(lines, "assign → "+r.assignee.person.Name)
			}
		case itemPriority:
			if c.Priority != nil {
				lines = append(lines, "priority → "+priorityName(*r.priority))
			}
		case itemSLA:
			switch {
			case c.SLA == nil:
			case c.SLA.Clear:
				lines = append(lines, "SLA removed")
			default:
				lines = append(lines, "SLA → "+action.SLAName(c.SLA.For)+" from now")
			}
		case itemMilestone:
			switch {
			case c.MilestoneID == nil:
			case *c.MilestoneID == "":
				lines = append(lines, "milestone removed")
			default:
				lines = append(lines, "milestone → "+r.milestoneName(*c.MilestoneID))
			}
		case itemAdd:
			l := it.label
			if !slices.Contains(c.AddLabelIDs, l.ID) || told[l.ID] {
				continue
			}
			told[l.ID] = true
			old, found := model.Label{}, false
			for _, rep := range r.replaced {
				if rep.by == l.ID && slices.Contains(c.RemoveLabelIDs, rep.old.ID) && !told[rep.old.ID] {
					old, found = rep.old, true
					break
				}
			}
			if found {
				told[old.ID] = true
				lines = append(lines, old.Name+" → "+l.Name)
			} else {
				lines = append(lines, "+ label "+l.Name)
			}
		case itemRemove:
			l := it.label
			if !slices.Contains(c.RemoveLabelIDs, l.ID) || told[l.ID] {
				continue
			}
			told[l.ID] = true
			lines = append(lines, "− label "+l.Name)
		}
	}
	// Every label sent gets a line, even if no step above claimed it.
	for _, l := range r.labels {
		if slices.Contains(c.AddLabelIDs, l.ID) && !told[l.ID] {
			lines = append(lines, "+ label "+l.Name)
		}
	}
	for _, l := range t.Current.Labels {
		if slices.Contains(c.RemoveLabelIDs, l.ID) && !told[l.ID] {
			lines = append(lines, "− label "+l.Name)
		}
	}
	for _, template := range r.runs {
		lines = append(lines, "then run "+firstChars(template, 40))
	}
	return lines
}

// milestoneName is the name of the project's milestone id.
func (r *resolver) milestoneName(id string) string {
	for _, m := range r.in.Ticket.Milestones {
		if m.ID == id {
			return m.Name
		}
	}
	return id
}

// note gives kind a summary place; team, status, assign, priority, SLA and
// milestone get one each, however many steps set them.
func (r *resolver) note(kind itemKind) {
	for _, it := range r.items {
		if it.kind == kind {
			return
		}
	}
	r.items = append(r.items, item{kind: kind})
}

// matchName is Match, noting when what it found isn't the whole name.
func (r *resolver) matchName(names []string, want string) []int {
	found := Match(names, want)
	if len(found) > 0 && !sameName(names[found[0]], want) {
		r.loose = true
	}
	return found
}

func (r *resolver) data() (model.TeamChoices, bool) {
	for _, d := range r.in.TeamData {
		if d.TeamID == r.target.id {
			return d.Choices, true
		}
	}
	return model.TeamChoices{}, false
}

func (r *resolver) answer(i int) (string, bool) {
	id, ok := r.in.Answers[i]
	return id, ok
}

func (r *resolver) onTicket(id string) bool {
	return slices.ContainsFunc(r.in.Ticket.Current.Labels, func(l model.Label) bool { return l.ID == id })
}

func (r *resolver) indexOf(id string) int {
	return slices.IndexFunc(r.labels, func(l model.Label) bool { return l.ID == id })
}

func (r *resolver) isOldTeams(l model.Label) bool {
	return l.TeamID != "" && l.TeamID == r.in.Ticket.TeamID
}

func (r *resolver) ask(i int, title string, opts []picker.Option) *Result {
	return &Result{Kind: Question, Ask: Ask{Step: i, Title: title, Options: opts}}
}

func (r *resolver) needTeam() *Result {
	return &Result{Kind: NeedTeam, TeamID: r.target.id}
}

func (r *resolver) fail(format string, args ...any) *Result {
	return &Result{Kind: Failed, Reason: fmt.Sprintf(format, args...)}
}

// notOffered refuses an answer that isn't among the choices rather than
// send it.
func (r *resolver) notOffered() *Result {
	return r.fail("that choice isn't offered any more")
}

// sameStatus is the new team's status nearest t's: the same name, else
// the first of the same type.
func sameStatus(states []model.State, t Ticket) (model.State, bool) {
	for _, s := range states {
		if sameName(s.Name, t.StateName) {
			return s, true
		}
	}
	for _, s := range states {
		if s.Type == t.StateType {
			return s, true
		}
	}
	return model.State{}, false
}

func viewer(choices model.TeamChoices, everyone []model.Person) model.Person {
	if p, ok := byID(everyone, choices.ViewerID, personID); ok {
		return p
	}
	return model.Person{ID: choices.ViewerID}
}

func labelID(l model.Label) string   { return l.ID }
func personID(p model.Person) string { return p.ID }

func byID[T any](items []T, id string, idOf func(T) string) (T, bool) {
	for _, x := range items {
		if idOf(x) == id {
			return x, true
		}
	}
	var zero T
	return zero, false
}

func appendNew[T any](list []T, x T, idOf func(T) string) []T {
	if _, ok := byID(list, idOf(x), idOf); ok {
		return list
	}
	return append(list, x)
}

func priorityName(p action.Priority) string {
	switch p {
	case action.PriorityUrgent:
		return "Urgent"
	case action.PriorityHigh:
		return "High"
	case action.PriorityMedium:
		return "Medium"
	case action.PriorityLow:
		return "Low"
	}
	return "none"
}

// firstChars is the first n characters of s, never splitting one.
func firstChars(s string, n int) string {
	count := 0
	for i := range s {
		if count == n {
			return s[:i]
		}
		count++
	}
	return s
}

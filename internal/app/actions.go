package app

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"slices"
	"sort"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/upsertco/mash/internal/action"
	"github.com/upsertco/mash/internal/bookmarks"
	"github.com/upsertco/mash/internal/config"
	"github.com/upsertco/mash/internal/fuzzy"
	"github.com/upsertco/mash/internal/linear"
	"github.com/upsertco/mash/internal/model"
	"github.com/upsertco/mash/internal/picker"
	"github.com/upsertco/mash/internal/prompt"
	"github.com/upsertco/mash/internal/resolve"
)

// A run goes: fetch the issue as it is now → resolve its steps, loading
// teams and team data as asked and opening a picker for each question →
// the summary (unless the action doesn't confirm) → one update to Linear
// in the background → its commands, filled in from the issue as it is
// after the update → the footer says how it went.

// ------------------------------------------------------------ the menu

// MenuEntry is one row of the action menu.
type MenuEntry struct {
	Slug        string
	Description string
	Builtin     bool
	// The key that runs it from the list, in its short form ("^s" for
	// ctrl+s); "" when none is bound. Shown as a reminder: inside the menu,
	// typing searches.
	Key string
}

// menuEntries is the action menu: the built-in actions, then config's in
// config order, each described by its steps and with the key bound to it.
func menuEntries(cfg config.Config) []MenuEntry {
	// An action bound to several keys shows the first.
	keyOf := map[string]string{}
	for _, b := range cfg.Bindings {
		if _, ok := keyOf[b.Action]; !ok {
			keyOf[b.Action] = b.Key.Short()
		}
	}
	out := make([]MenuEntry, 0, len(config.BuiltinActions)+len(cfg.Actions))
	for _, b := range config.BuiltinActions {
		e := MenuEntry{Slug: b, Builtin: true, Key: keyOf[b]}
		if b == "bookmark" {
			// Done at once, with nothing to pick, so it's described like
			// config's actions rather than drawn with "…".
			e.Description = "add or remove (kept on this machine)"
		}
		out = append(out, e)
	}
	for _, a := range cfg.Actions {
		out = append(out, MenuEntry{Slug: a.Slug, Description: action.Describe(a.AllSteps()), Key: keyOf[a.Slug]})
	}
	return out
}

// slugFirst is more than any description match can score, so slug
// matches come first.
const slugFirst = 1000

// searchMenu is the menu as narrowed by what you've typed: everything in
// menu order when nothing is typed, else the fuzzy matches, best first. A
// match in the slug always ranks above one found only in the description.
func searchMenu(entries []MenuEntry, query string) []MenuEntry {
	q := strings.Trim(query, " ")
	if q == "" {
		return slices.Clone(entries)
	}
	type hit struct {
		entry MenuEntry
		score int
	}
	var hits []hit
	for _, e := range entries {
		if s, ok := fuzzy.Score(q, e.Slug); ok {
			hits = append(hits, hit{e, s + slugFirst})
		} else if s, ok := fuzzy.Score(q, e.Description); ok {
			hits = append(hits, hit{e, s})
		}
	}
	sort.SliceStable(hits, func(i, j int) bool { return hits[i].score > hits[j].score })
	out := make([]MenuEntry, len(hits))
	for i, h := range hits {
		out[i] = h.entry
	}
	return out
}

// openMenu (space) opens the action menu on the selected issue, with an
// empty search. Typing goes to the input.
func (m *Model) openMenu() {
	if m.activeTab() == nil {
		return
	}
	if _, ok := m.selected(); !ok {
		m.setStatus(statusErr, "no issue selected")
		return
	}
	m.cancelWaitingRun()
	m.resetInput("")
	m.menuChoice = 0
	m.mode = modeMenu
}

// menuView is the menu's entries as narrowed by the search, best first.
func (m *Model) menuView() []MenuEntry {
	return searchMenu(menuEntries(m.cfg), m.input.Value())
}

func (m *Model) onMenuKey(msg tea.KeyPressMsg) {
	shown := m.menuView()
	switch {
	case is(msg, "esc"):
		m.mode = modeNormal
	case is(msg, "down", "ctrl+n", "tab"):
		if m.menuChoice+1 < len(shown) {
			m.menuChoice++
		}
	case is(msg, "up", "ctrl+p", "shift+tab"):
		m.menuChoice = max(0, m.menuChoice-1)
	case is(msg, "enter"):
		if m.menuChoice >= len(shown) {
			return
		}
		m.mode = modeNormal
		m.startAction(shown[m.menuChoice].Slug)
	default:
		// Everything else edits the search; the best match is on top.
		m.editInput(msg)
		m.menuChoice = 0
	}
}

// teamAction is the built-in "team": move the issue to a team you pick.
var teamAction = action.Action{Slug: "team", Steps: []action.Step{{Kind: action.StepAsk, Ask: action.AskTeam}}}

// noConfirm is for a built-in that changes the one thing you just picked,
// as assign and status do: the pick is the confirmation.
var noConfirm = false

// priorityAction, slaAction and milestoneAction are the built-in
// "priority", "sla" and "milestone": set the issue's priority, how long
// its SLA runs from now, or which of its project's milestones it's in, to
// what you pick.
var (
	priorityAction  = action.Action{Slug: "priority", Steps: []action.Step{{Kind: action.StepAsk, Ask: action.AskPriority}}, Confirm: &noConfirm}
	slaAction       = action.Action{Slug: "sla", Steps: []action.Step{{Kind: action.StepAsk, Ask: action.AskSLA}}, Confirm: &noConfirm}
	milestoneAction = action.Action{Slug: "milestone", Steps: []action.Step{{Kind: action.StepAsk, Ask: action.AskMilestone}}, Confirm: &noConfirm}
)

// startAction runs the action named name on the selected issue, from the
// menu or a keybinding.
func (m *Model) startAction(name string) {
	// A run still waiting for data gives way to what you asked for now,
	// saying so (the new action's own footer, if any, follows).
	m.cancelWaitingRun()
	m.dropRun()
	switch name {
	case "assign":
		m.startPick(picker.Assignee)
		return
	case "status":
		m.startPick(picker.Status)
		return
	case "team":
		// Like an action that asks for a team: the picker, then the
		// summary of what the move changes (status, labels, cycle).
		m.beginRun(teamAction)
		return
	case "priority":
		m.beginRun(priorityAction)
		return
	case "sla":
		m.beginRun(slaAction)
		return
	case "milestone":
		m.beginRun(milestoneAction)
		return
	case "comment":
		m.startComment()
		return
	case "reply":
		m.startReply()
		return
	case "react":
		m.startReact()
		return
	case "bookmark":
		m.toggleBookmark()
		return
	}
	for _, a := range m.cfg.Actions {
		if a.Slug != name {
			continue
		}
		// Only commands, and nothing to confirm: just run them.
		if !a.HasLinearStep() && !a.Confirms() {
			m.runCommands(a)
		} else {
			m.beginRun(a)
		}
		return
	}
	m.setStatus(statusErr, fmt.Sprintf("no action named %q", name))
}

// ------------------------------------------------------------ bookmarks

// toggleBookmark (b) bookmarks the selected issue, or takes its bookmark
// back, and refreshes the Bookmarks tab to match. The file is a few lines,
// so it's written here rather than in the background.
func (m *Model) toggleBookmark() {
	issue, ok := m.selected()
	if !ok {
		m.setStatus(statusErr, "no issue selected")
		return
	}
	path := m.cfg.File.BookmarksPath
	if path == "" {
		m.setStatus(statusErr, "no config directory to keep bookmarks in")
		return
	}
	added, err := bookmarks.Toggle(path, issue.Identifier)
	if err != nil {
		m.setStatus(statusErr, "couldn't save bookmarks: "+err.Error())
		return
	}
	if added {
		m.setStatus(statusOK, "bookmarked "+issue.Identifier)
	} else {
		m.setStatus(statusOK, issue.Identifier+" is no longer bookmarked")
	}
	for i, t := range m.tabs {
		if t.spec.Source.Kind == model.SourceBookmarks {
			m.reload(i)
		}
	}
}

// ------------------------------------------------------------ assign and status

// startPick (a or S) opens the picker on the selected issue.
func (m *Model) startPick(kind picker.Kind) {
	if m.activeTab() == nil {
		return
	}
	issue, ok := m.selected()
	if !ok {
		m.setStatus(statusErr, "no issue selected")
		return
	}
	if issue.TeamID == "" {
		m.setStatus(statusErr, "refresh first (r): this list is from before mash knew teams")
		return
	}
	current := issue.StateID
	if kind == picker.Assignee {
		current = issue.AssigneeID
	}
	m.pick = &pick{kind: kind, uuid: issue.UUID, identifier: issue.Identifier, teamID: issue.TeamID, currentID: current}
	m.resetInput("")
	m.mode = modePick
	m.loadChoices(issue.TeamID)
	m.placePick()
}

func (m *Model) closePick() {
	m.pick = nil
	m.resetInput("")
	m.mode = modeNormal
}

type pickState int

const (
	pickLoading pickState = iota
	pickFailed
	pickReady
)

// pickView is what the open picker shows right now: its options narrowed
// by what's typed, and how many there are before narrowing, so the box
// can keep its size while you type.
type pickView struct {
	state   pickState
	err     string
	options []picker.Option
	total   int
}

func (m *Model) pickView() pickView {
	p := m.pick
	if p == nil {
		return pickView{}
	}
	if p.forRun {
		opts := picker.Narrow(p.fixed, m.input.Value())
		if p.typed != nil {
			opts = withTyped(opts, p.fixed, p.typed, m.input.Value())
		}
		return pickView{state: pickReady, options: opts, total: len(p.fixed)}
	}
	slot := m.choices[p.teamID]
	if slot == nil || slot.result == nil {
		return pickView{}
	}
	if slot.result.err != nil {
		return pickView{state: pickFailed, err: slot.result.err.Error()}
	}
	all := picker.Options(p.kind, slot.result.choices, p.currentID, "")
	opts := all
	if q := m.input.Value(); q != "" {
		opts = picker.Options(p.kind, slot.result.choices, p.currentID, q)
	}
	return pickView{state: pickReady, options: opts, total: len(all)}
}

// withTyped is shown with the option typed makes of query, when it makes
// one: first, since it is exactly what was typed. An option of all's with
// the same id is that one, so it isn't listed twice.
func withTyped(shown, all []picker.Option, typed func(string) (picker.Option, bool), query string) []picker.Option {
	opt, ok := typed(query)
	if !ok {
		return shown
	}
	if i := slices.IndexFunc(all, func(o picker.Option) bool { return o.ID == opt.ID }); i >= 0 {
		opt = all[i]
	}
	out := []picker.Option{opt}
	for _, o := range shown {
		if o.ID != opt.ID {
			out = append(out, o)
		}
	}
	return out
}

// typedSLA is the picker line for an SLA length typed as config writes it
// ("36h", "5d").
func typedSLA(query string) (picker.Option, bool) {
	d, ok := action.ParseSLA(query)
	if !ok || d == 0 {
		return picker.Option{}, false
	}
	return resolve.SLAOption(d), true
}

// placePick starts the cursor on "Me", or on what the issue has now, once
// the choices are in.
func (m *Model) placePick() {
	p := m.pick
	if p == nil || p.placed {
		return
	}
	if v := m.pickView(); v.state == pickReady {
		kind := p.kind
		if p.onCurrent {
			kind = picker.Status
		}
		p.choice = picker.Start(kind, v.options)
		p.placed = true
	}
}

func (m *Model) onPickKey(msg tea.KeyPressMsg) {
	p := m.pick
	if p == nil {
		m.closePick()
		return
	}
	var opts []picker.Option
	if v := m.pickView(); v.state == pickReady {
		opts = v.options
	}
	switch {
	case is(msg, "esc"):
		// Esc in a run's picker cancels the whole action.
		if p.forRun {
			m.cancelRun()
		} else {
			m.closePick()
		}
	case is(msg, "enter"):
		if p.choice >= len(opts) {
			return
		}
		if !p.forRun {
			m.sendUpdate(opts[p.choice])
		} else if m.runEnterAccepted() {
			m.answer(opts[p.choice])
		}
	case is(msg, "down", "ctrl+n", "tab"):
		if p.choice+1 < len(opts) {
			p.choice++
		}
	case is(msg, "up", "ctrl+p", "shift+tab"):
		p.choice = max(0, p.choice-1)
	default:
		// Anything else edits what's typed; the list narrows and the
		// cursor goes back to the best match.
		m.editInput(msg)
		p.choice = 0
		p.placed = true
	}
}

// loadChoices fetches a team's choices, unless we have them or they're on
// the way. A failed fetch is tried again the next time a picker opens.
func (m *Model) loadChoices(teamID string) {
	slot := m.choices[teamID]
	if slot == nil {
		slot = &choicesSlot{}
		m.choices[teamID] = slot
	}
	if slot.loading {
		return
	}
	if slot.result != nil {
		if slot.result.err == nil {
			return
		}
		slot.result = nil
	}
	slot.loading = true
	ctx, client := m.ctx, m.client
	m.spawn(func() tea.Msg {
		c, err := client.TeamChoices(ctx, teamID)
		return choicesDoneMsg{teamID: teamID, choices: c, err: err}
	})
}

func (m *Model) onChoicesDone(msg choicesDoneMsg) {
	slot := m.choices[msg.teamID]
	if slot == nil {
		return
	}
	slot.loading = false
	slot.result = &msg
	m.placePick()
	// A run waiting on this team goes on, or stops if it can't.
	r := m.run
	if r == nil || r.waiting != waitTeam || r.waitTeam != msg.teamID {
		return
	}
	if msg.err != nil {
		m.failRun("couldn't load the team's statuses and labels: " + msg.err.Error())
		return
	}
	m.advance(byData)
}

// choicesLoading reports whether a team's choices are on their way.
func (m *Model) choicesLoading(teamID string) bool {
	slot := m.choices[teamID]
	return slot != nil && slot.loading
}

// sendUpdate sends the picked option to Linear and closes the picker.
func (m *Model) sendUpdate(opt picker.Option) {
	p := m.pick
	if p == nil {
		return
	}
	if p.kind == picker.Status && opt.StateType == model.StateDuplicate && !opt.Current {
		// As in Linear: a duplicate says which issue it duplicates.
		m.closePick()
		m.startOriginal(dupFor{uuid: p.uuid, identifier: p.identifier, stateID: opt.ID, stateName: opt.Label})
		return
	}
	defer m.closePick()
	if opt.Current {
		what := opt.Label
		if p.kind == picker.Assignee {
			switch {
			case opt.ID == "":
				what = "unassigned"
			case opt.Label == "Me":
				what = "yours"
			}
		}
		m.setStatus(statusInfo, fmt.Sprintf("%s is already %s", p.identifier, what))
		return
	}
	if m.updating {
		m.setStatus(statusInfo, "still sending the last change")
		return
	}
	var done, doing string
	switch {
	case p.kind == picker.Status:
		done = fmt.Sprintf("%s → %s", p.identifier, opt.Label)
		doing = "move " + p.identifier
	case opt.ID == "":
		done = "Unassigned " + p.identifier
	case opt.Label == "Me":
		done = fmt.Sprintf("Assigned %s to you", p.identifier)
	default:
		done = fmt.Sprintf("Assigned %s to %s", p.identifier, opt.Label)
	}
	if p.kind == picker.Assignee {
		doing = "assign " + p.identifier
	}
	m.setStatus(statusInfo, done+"…")
	ctx, client, kind, uuid, value := m.ctx, m.client, p.kind, p.uuid, opt.ID
	m.spawn(func() tea.Msg {
		var err error
		if kind == picker.Assignee {
			err = client.Assign(ctx, uuid, value)
		} else {
			err = client.Move(ctx, uuid, value)
		}
		return updatedMsg{done: done, doing: doing, err: err}
	})
	m.updating = true
}

func (m *Model) onUpdated(msg updatedMsg) {
	m.updating = false
	if msg.err != nil {
		m.setStatus(statusErr, fmt.Sprintf("couldn't %s: %s", msg.doing, msg.err))
		return
	}
	m.setStatus(statusOK, msg.done)
	// The issue may not belong in this tab any more, and its activity has
	// a new entry; a refresh shows both. Restarting it (rather than
	// waiting on one already running) makes sure it starts after the change.
	if m.activeTab() != nil {
		m.reload(m.active)
	}
	m.refreshPeek()
	m.restartRefreshTimer()
}

// ------------------------------------------------------------ runs

// trigger is what made a run go on: a key press (an answer, or starting
// the run), or data that arrived on its own.
type trigger int

const (
	byKey trigger = iota
	byData
)

type box int

const (
	boxPicker box = iota
	boxSummary
)

// enterGuard is how long Enter is ignored on a run's picker or summary
// that appeared on its own, so a key already on its way (meant for
// whatever was on screen) can't confirm it.
const enterGuard = 300 * time.Millisecond

// guardsEnter reports whether a run's box ignores Enter for a moment when
// it opens. The summary always does: confirming it writes to Linear, so
// two quick Enters (one answering a picker) mustn't send it unread. A
// picker only when data opened it, not a key.
func guardsEnter(b box, by trigger) bool {
	return b == boxSummary || by == byData
}

// enterAccepted reports whether Enter may answer or confirm a run's box
// shown at shownAt (zero: a key opened it) when it's now now.
func enterAccepted(shownAt, now time.Time) bool {
	return shownAt.IsZero() || now.Sub(shownAt) >= enterGuard
}

// showsSummary reports whether a run shows its summary before applying
// plan: when the action asks to, or when a name matched only loosely and
// may not be what the config meant, whatever the action says.
func showsSummary(a action.Action, plan resolve.Plan) bool {
	return a.Confirms() || plan.Loose
}

// afterUpdate is issue as an update left it, for the commands after it. A
// field Linear didn't send back ("") keeps the issue's own value.
func afterUpdate(issue model.Issue, u linear.Updated) model.Issue {
	if u.Identifier != "" {
		issue.Identifier = u.Identifier
	}
	if u.URL != "" {
		issue.URL = u.URL
	}
	if u.Branch != "" {
		issue.Branch = u.Branch
	}
	if u.Team != "" {
		issue.Team = u.Team
	}
	if u.Status != "" {
		issue.Status = u.Status
	}
	return issue
}

// beginRun starts a run of a on the selected issue: fetch the issue as it
// is now (when a step changes Linear) and go on.
func (m *Model) beginRun(a action.Action) {
	if m.applying {
		m.setStatus(statusInfo, "still applying the last action")
		return
	}
	if m.activeTab() == nil {
		return
	}
	issue, ok := m.selected()
	if !ok {
		m.setStatus(statusErr, "no issue selected")
		return
	}
	changesLinear := a.HasLinearStep()
	if changesLinear && issue.TeamID == "" {
		m.setStatus(statusErr, "refresh first (r): this list is from before mash knew teams")
		return
	}
	m.runID++
	r := &run{
		id:      m.runID,
		action:  action.Action{Slug: a.Slug, Steps: a.AllSteps(), Confirm: a.Confirm},
		ticket:  resolve.TicketOf(issue),
		uuid:    issue.UUID,
		issue:   issue,
		answers: map[int]string{},
	}
	if changesLinear {
		ctx, client, id, uuid := m.ctx, m.client, r.id, r.uuid
		m.spawn(func() tea.Msg {
			now, err := client.IssueNow(ctx, uuid)
			return labelsDoneMsg{runID: id, now: now, err: err}
		})
		r.waiting = waitLabels
	} else {
		// Only commands: no step looks at the labels.
		r.labelsLoaded = true
	}
	m.dropRun() // one run at a time (startAction has already dropped it)
	m.run = r
	if changesLinear {
		m.setStatus(statusInfo, a.Slug+": loading…")
	} else {
		m.advance(byKey)
	}
}

func (m *Model) onLabelsDone(msg labelsDoneMsg) {
	r := m.run
	if r == nil || r.id != msg.runID {
		return // for a run that was dropped
	}
	if msg.err != nil {
		m.failRun(fmt.Sprintf("couldn't load %s: %s", r.ticket.Identifier, msg.err))
		return
	}
	// The list the run started from can be minutes old: resolve against
	// the issue as Linear has it now.
	r.ticket = resolve.TicketNow(r.ticket.Identifier, msg.now)
	r.labelsLoaded = true
	m.advance(byData)
}

// loadTeams fetches the list of teams, unless it's on its way.
func (m *Model) loadTeams() {
	if m.teamsLoading {
		return
	}
	m.teamsLoading = true
	ctx, client := m.ctx, m.client
	m.spawn(func() tea.Msg {
		t, err := client.Teams(ctx)
		return teamsDoneMsg{teams: t, err: err}
	})
}

func (m *Model) onTeamsDone(msg teamsDoneMsg) {
	m.teamsLoading = false
	waiting := m.run != nil && m.run.waiting == waitTeams
	if msg.err != nil {
		// Not kept: the next run asks again.
		if waiting {
			m.failRun("couldn't load teams: " + msg.err.Error())
		}
		return
	}
	// Non-nil even when empty: nil means "not loaded" to resolve.
	m.allTeams = append([]model.Team{}, msg.teams...)
	if waiting {
		m.advance(byData)
	}
}

// advance works out the run as far as the data allows, then waits, asks,
// stops, or shows the summary. Called again whenever something it waits
// for arrives or a question is answered.
func (m *Model) advance(by trigger) {
	r := m.run
	if r == nil {
		return
	}
	// You've opened something else meanwhile (normally that already
	// cancelled it): its picker or summary must not take over keys meant
	// for that.
	if m.mode != modeNormal {
		m.setStatus(statusInfo, r.action.Slug+": cancelled")
		m.dropRun()
		return
	}
	if !r.labelsLoaded {
		r.waiting = waitLabels
		return
	}
	var data []resolve.TeamData
	for id, slot := range m.choices {
		if slot.result != nil && slot.result.err == nil {
			data = append(data, resolve.TeamData{TeamID: id, Choices: slot.result.choices})
		}
	}
	slices.SortFunc(data, func(a, b resolve.TeamData) int { return strings.Compare(a.TeamID, b.TeamID) })
	result := resolve.Resolve(resolve.Input{
		Steps:       r.action.Steps,
		Ticket:      r.ticket,
		Teams:       m.allTeams,
		TeamData:    data,
		Answers:     r.answers,
		DuplicateOf: r.original,
	})
	r.waiting = waitNone
	// A box that ignores Enter for a moment (see guardsEnter) counts from now.
	opened := m.now()
	r.shownAt = time.Time{}
	switch result.Kind {
	case resolve.NeedTeams:
		r.waiting = waitTeams
		m.loadTeams()
		m.setStatus(statusInfo, r.action.Slug+": loading…")
	case resolve.NeedTeam:
		r.waiting, r.waitTeam = waitTeam, result.TeamID
		m.loadChoices(result.TeamID)
		if !m.choicesLoading(result.TeamID) {
			m.failRun("couldn't start loading the team's statuses and labels")
			return
		}
		m.setStatus(statusInfo, r.action.Slug+": loading…")
	case resolve.Question:
		if guardsEnter(boxPicker, by) {
			r.shownAt = opened
		}
		m.askRun(r, result.Ask)
	case resolve.Failed:
		m.failRun(result.Reason)
	case resolve.NeedOriginal:
		if m.status.Kind == statusInfo {
			m.status.Kind = statusNone // done loading
		}
		m.startOriginal(dupFor{uuid: r.uuid, identifier: r.ticket.Identifier})
	case resolve.Ready:
		plan := result.Plan
		r.plan = &plan
		if plan.NothingToDo {
			m.setStatus(statusInfo, r.ticket.Identifier+": nothing to change")
			m.dropRun()
			return
		}
		if !showsSummary(r.action, plan) {
			m.apply()
			return
		}
		if m.status.Kind == statusInfo {
			m.status.Kind = statusNone // done loading
		}
		if guardsEnter(boxSummary, by) {
			r.shownAt = opened
		}
		m.mode = modeSummary
	}
}

// askRun opens the picker on a run's question.
func (m *Model) askRun(r *run, q resolve.Ask) {
	// Status questions draw their options in the states' colors.
	kind := picker.Assignee
	step := r.action.Steps[q.Step]
	if step.Kind == action.StepStatus || (step.Kind == action.StepAsk && step.Ask == action.AskStatus) {
		kind = picker.Status
	}
	m.pick = &pick{
		kind:       kind,
		uuid:       r.uuid,
		identifier: r.ticket.Identifier,
		fixed:      q.Options,
		forRun:     true,
		title:      q.Title,
	}
	if step.Kind == action.StepAsk {
		switch step.Ask {
		case action.AskPriority, action.AskMilestone:
			m.pick.onCurrent = true
		case action.AskSLA:
			m.pick.onCurrent = true
			m.pick.typed = typedSLA
		}
	}
	r.asking = q.Step
	m.resetInput("")
	m.mode = modePick
	m.placePick()
}

// answer records opt for the run's open question, and goes on.
func (m *Model) answer(opt picker.Option) {
	r := m.run
	if r == nil {
		m.closePick()
		return
	}
	// The unassigned option's id is "": unassign.
	r.answers[r.asking] = opt.ID
	m.closePick()
	m.advance(byKey)
}

// runEnterAccepted reports whether Enter may answer the run's picker or
// confirm its summary yet; see enterAccepted.
func (m *Model) runEnterAccepted() bool {
	if m.run == nil {
		return true
	}
	return enterAccepted(m.run.shownAt, m.now())
}

func (m *Model) onSummaryKey(msg tea.KeyPressMsg) {
	switch {
	case is(msg, "enter"):
		if m.runEnterAccepted() {
			m.apply()
		}
	case is(msg, "esc", "q"):
		m.cancelRun()
	}
}

// cancelWaitingRun: leaving the list for another mode (menu, filter, help)
// cancels a run still waiting for data, so it can't pop up over what you
// opened.
func (m *Model) cancelWaitingRun() {
	r := m.run
	if r == nil || r.waiting == waitNone {
		return
	}
	m.setStatus(statusInfo, r.action.Slug+": cancelled")
	m.dropRun()
}

// cancelRun is esc on a run's picker or summary: stop, having sent nothing.
func (m *Model) cancelRun() {
	r := m.run
	if r == nil {
		m.closePick()
		return
	}
	m.setStatus(statusInfo, r.action.Slug+": cancelled; nothing changed")
	m.dropRun()
}

// failRun stops the run with an error in the footer, prefixed with its
// name.
func (m *Model) failRun(why string) {
	r := m.run
	if r == nil {
		return
	}
	m.setStatus(statusErr, r.action.Slug+": "+why)
	m.dropRun()
}

// dropRun forgets the run that isn't applying, with its picker or summary.
func (m *Model) dropRun() {
	if m.run == nil {
		return
	}
	if m.pick != nil && m.pick.forRun {
		m.closePick()
	}
	if m.mode == modeSummary {
		m.mode = modeNormal
	}
	m.run = nil
}

// apply sends the run's plan to Linear and runs its commands, in the
// background. The command owns the run from here.
func (m *Model) apply() {
	r := m.run
	if r == nil || r.plan == nil {
		return
	}
	if m.applying {
		m.setStatus(statusInfo, "still applying the last action")
		return
	}
	if m.mode == modeSummary {
		m.mode = modeNormal
	}
	m.run = nil
	if !r.plan.Changes.Empty() {
		m.setStatus(statusInfo, fmt.Sprintf("%s: updating %s…", r.action.Slug, r.ticket.Identifier))
	} else {
		m.setStatus(statusInfo, fmt.Sprintf("running %s…", r.action.Slug))
	}
	ctx, client, templates, environ := m.ctx, m.client, m.cfg.Templates, slices.Clone(m.environ)
	m.spawn(func() tea.Msg {
		return actionAppliedMsg{run: r, outcome: applyRun(ctx, client, templates, environ, r)}
	})
	m.applying = true
}

// applyRun is the update (when there's anything to change), then the
// commands in order, stopping at the first failure. Runs in the
// background and touches only the run.
func applyRun(ctx context.Context, client Client, templates *prompt.Set, environ []string, r *run) outcome {
	var o outcome
	plan := r.plan
	issue := r.issue
	if d := plan.DuplicateOf; d != nil {
		// The link first: a duplicate status with nothing to say what it
		// duplicates is what this is here to stop.
		if err := client.MarkDuplicate(ctx, r.uuid, d.UUID); err != nil {
			o.updateFailed = err.Error()
			return o
		}
		o.linked = d.Identifier
	}
	if !plan.Changes.Empty() {
		u, err := client.Apply(ctx, r.uuid, plan.Changes)
		if err != nil {
			o.updateFailed = err.Error()
			return o
		}
		o.updated = true
		// The commands see the issue as it is now.
		issue = afterUpdate(issue, u)
	}
	o.identifier = issue.Identifier
	if len(plan.Runs) == 0 {
		return o
	}
	// The commands, and any templates, see the issue as it is now.
	o.runFailed = runCommandsWith(ctx, client, templates, issue, environ, plan.Runs)
	return o
}

func (m *Model) onActionApplied(msg actionAppliedMsg) {
	m.applying = false
	r, o := msg.run, msg.outcome
	name := r.action.Slug
	if o.updateFailed != "" {
		if o.linked != "" {
			m.setStatus(statusErr, fmt.Sprintf("%s: %s is linked as a duplicate of %s, but couldn't update it: %s", name, r.ticket.Identifier, o.linked, o.updateFailed))
			m.reloadAfterUpdate()
			return
		}
		m.setStatus(statusErr, fmt.Sprintf("%s: couldn't update %s, nothing changed: %s", name, r.ticket.Identifier, o.updateFailed))
		return
	}
	if o.updated {
		m.reloadAfterUpdate()
	}
	if o.runFailed != "" {
		if o.updated {
			m.setStatus(statusErr, fmt.Sprintf("✗ %s: %s was updated, but a command failed: %s", name, o.identifier, o.runFailed))
		} else {
			m.setStatus(statusErr, fmt.Sprintf("✗ %s: %s", name, o.runFailed))
		}
		return
	}
	if !o.updated {
		m.setStatus(statusOK, "✓ "+name)
		return
	}
	what := strings.Join(r.plan.Summary, " · ")
	if o.identifier == r.ticket.Identifier {
		m.setStatus(statusOK, fmt.Sprintf("✓ %s: %s: %s", name, o.identifier, what))
	} else {
		m.setStatus(statusOK, fmt.Sprintf("✓ %s: %s (now %s): %s", name, r.ticket.Identifier, o.identifier, what))
	}
}

// reloadAfterUpdate: as after assign or status, the issue may not belong
// in this tab any more, and its activity has a new entry.
func (m *Model) reloadAfterUpdate() {
	if m.activeTab() != nil {
		m.reload(m.active)
	}
	m.refreshPeek()
	m.restartRefreshTimer()
}

// ------------------------------------------------------------ commands

// runCommands runs an action made only of commands on the selected issue:
// one background command runs them in order, stopping at the first failure.
func (m *Model) runCommands(a action.Action) {
	if m.activeTab() == nil {
		return
	}
	issue, ok := m.selected()
	if !ok {
		m.setStatus(statusErr, "no issue selected")
		return
	}
	var commands []string
	for _, s := range a.AllSteps() {
		if s.Kind == action.StepRun {
			commands = append(commands, s.Value)
		}
	}
	m.setStatus(statusInfo, fmt.Sprintf("running %s…", a.Slug))
	ctx, client, templates, environ, name := m.ctx, m.client, m.cfg.Templates, slices.Clone(m.environ), a.Slug
	m.spawn(func() tea.Msg {
		// Rendering may fetch the issue for a template, so it happens here.
		if why := runCommandsWith(ctx, client, templates, issue, environ, commands); why != "" {
			return actionDoneMsg{name: name, message: why}
		}
		return actionDoneMsg{name: name, ok: true}
	})
}

// outputLimit is how much of a command's output is kept, from its end.
const outputLimit = 64 * 1024

// outputWait is how long a command's output may stay open after it exits:
// a job it started in the background can hold it open for good.
const outputWait = 2 * time.Second

// runShell runs command with /bin/sh and waits for it, and for a moment
// for its output to close. "" when it succeeds, else why it didn't: the
// last line it printed, or how it ended. Cancelling ctx (quitting) kills
// it and anything it started.
func runShell(ctx context.Context, command string, env []string) string {
	cmd := exec.CommandContext(ctx, "/bin/sh", "-c", command)
	cmd.Env = env
	ownGroup(cmd)
	cmd.WaitDelay = outputWait
	var stdout, stderr tail
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	err := cmd.Run()
	// It exited cleanly; only a background job kept its output open.
	if err == nil || errors.Is(err, exec.ErrWaitDelay) && ctx.Err() == nil {
		return ""
	}
	exitErr, exited := errors.AsType[*exec.ExitError](err)
	if !exited {
		return "couldn't run: " + err.Error()
	}
	if line, ok := lastLine(stderr.String()); ok {
		return line
	}
	if line, ok := lastLine(stdout.String()); ok {
		return line
	}
	if code := exitErr.ExitCode(); code >= 0 {
		return fmt.Sprintf("exited with code %d", code)
	}
	return "killed by a signal"
}

// tail keeps the last outputLimit bytes written to it.
type tail struct{ buf []byte }

func (t *tail) Write(p []byte) (int, error) {
	t.buf = append(t.buf, p...)
	if over := len(t.buf) - outputLimit; over > 0 {
		t.buf = append(t.buf[:0], t.buf[over:]...)
	}
	return len(p), nil
}

func (t *tail) String() string { return string(t.buf) }

// lastLine is text's last line that isn't blank, trailing space trimmed.
func lastLine(text string) (string, bool) {
	trimmed := strings.TrimRight(text, " \t\r\n")
	if trimmed == "" {
		return "", false
	}
	if i := strings.LastIndexByte(trimmed, '\n'); i >= 0 {
		return trimmed[i+1:], true
	}
	return trimmed, true
}

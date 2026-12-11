// Package model holds plain data types shared across the app. Nothing here
// talks to the network or the terminal.
//
// A few types live here rather than beside the code that uses them, so
// packages don't import each other in a cycle:
//   - Changes, so resolve needn't import linear.
//   - Favorite, so linear needn't import tabs.
package model

import (
	"slices"
	"time"
)

// RGB is a color as red, green, blue.
type RGB [3]uint8

// StateType is Linear's workflow-state `type`. State *names* are free-form
// per team, but the type is a fixed vocabulary, so colors and filters key
// off this.
type StateType string

const (
	StateTriage    StateType = "triage"
	StateBacklog   StateType = "backlog"
	StateUnstarted StateType = "unstarted"
	StateStarted   StateType = "started"
	StateCompleted StateType = "completed"
	StateCanceled  StateType = "canceled"
	StateDuplicate StateType = "duplicate"
	StateUnknown   StateType = "unknown"
)

// ParseStateType falls back to StateUnknown for anything new.
func ParseStateType(s string) StateType {
	switch t := StateType(s); t {
	case StateTriage, StateBacklog, StateUnstarted, StateStarted,
		StateCompleted, StateCanceled, StateDuplicate:
		return t
	}
	return StateUnknown
}

// Issue is one Linear issue, flattened for display.
type Issue struct {
	UUID       string
	Identifier string
	Title      string
	URL        string
	Branch     string
	Team       string
	Project    string
	Cycle      string
	Status     string
	StateType  StateType
	// The state's color in Linear, when it has one.
	StateColor *RGB
	// 0 = none, 1 = urgent, 2 = high, 3 = medium, 4 = low (Linear's scale).
	Priority    uint8
	Description string
	// When the SLA runs out, as Linear's ISO-8601 UTC string
	// ("2026-11-06T13:02:09.878Z"); "" when there's no SLA. Strings in this
	// one format sort in time order, so they're compared as text.
	SLABreachesAt string
	// ISO-8601 UTC, like SLABreachesAt.
	UpdatedAt string
	// ISO-8601 UTC. How old the issue is.
	CreatedAt string
	// The assignee's display name; "" when unassigned.
	Assignee string
	// The project milestone, if the issue has one.
	Milestone *Milestone
	// Linear's ids for the team, state and assignee, to change them with
	// ("" for no assignee).
	TeamID     string
	StateID    string
	AssigneeID string
}

// IssueRef is an issue as a reference to it shows: what the comment
// box's issue list offers.
type IssueRef struct {
	Identifier string
	Title      string
	StateType  StateType
	StateColor *RGB
}

// State is a workflow state a team offers.
type State struct {
	ID       string
	Name     string
	Type     StateType
	Color    *RGB
	Position float64
}

// Person is a Linear user.
type Person struct {
	ID string
	// Full name ("Ada Lovelace").
	Name string
	// The short name the list shows ("ada").
	DisplayName string
	// An agent or integration acting as a user (Linear's "app" users).
	App bool
}

// TeamChoices is a team's workflow states and people: what the status and
// assign pickers offer.
type TeamChoices struct {
	// You, so "Me" can go first.
	ViewerID string
	// In Linear's order: by type (triage first), then position.
	States []State
	// Active members, by name.
	People []Person
	// Everyone else active in the workspace, by name. Only offered once you
	// search, so the list itself stays your team.
	Others []Person
	// The team's labels plus the workspace's.
	Labels []Label
}

// Label is an issue label. Group labels hold others ("Blocked" holds
// "Blocked: Other"); a child names its group in ParentID.
type Label struct {
	ID   string
	Name string
	// "" : a workspace label, usable on any team.
	TeamID   string
	IsGroup  bool
	ParentID string
}

type Team struct {
	ID   string
	Key  string
	Name string
}

// IssueLabels is what an issue carries now: its labels and its cycle.
type IssueLabels struct {
	Labels []Label
	// "" when the issue is in no cycle.
	CycleID string
}

// IssueNow is an issue as Linear has it right now, fetched when an action
// starts: the list it was picked from can be minutes old.
type IssueNow struct {
	TeamID    string
	TeamKey   string
	StateID   string
	StateName string
	StateType StateType
	// "" when unassigned.
	AssigneeID string
	Priority   uint8
	// When the SLA runs out, as Issue.SLABreachesAt; "" when there's none.
	SLABreachesAt string
	Current       IssueLabels
	// The name of the issue's project, "" when it has none.
	Project string
	// That project's milestones, in the project's order.
	Milestones []MilestoneChoice
	// The milestone the issue is in, "" for none.
	MilestoneID string
}

// MilestoneChoice is a milestone an issue can be put in.
type MilestoneChoice struct {
	ID   string
	Name string
}

// Activity is what has happened on an issue: changes and comments, oldest
// first, with each comment's replies right after it.
type Activity struct {
	// Your Linear user id, to tell your reactions from everyone else's.
	ViewerID string
	Entries  []Entry
}

func (a Activity) CommentCount() int {
	n := 0
	for _, e := range a.Entries {
		if e.Comment != nil {
			n++
		}
	}
	return n
}

// Comment returns the nth comment, counting from the top in display order.
func (a Activity) Comment(n int) *Comment {
	e := a.CommentEntry(n)
	if e == nil {
		return nil
	}
	return e.Comment
}

// CommentEntry returns the entry holding the nth comment (for who wrote it
// and when).
func (a Activity) CommentEntry(n int) *Entry {
	i := 0
	for k := range a.Entries {
		if a.Entries[k].Comment == nil {
			continue
		}
		if i == n {
			return &a.Entries[k]
		}
		i++
	}
	return nil
}

// ThreadStart returns the comment that starts the nth comment's thread:
// itself, unless it's a reply. Replies come right after their thread's
// first comment.
func (a Activity) ThreadStart(n int) *Comment {
	var start *Comment
	i := 0
	for k := range a.Entries {
		c := a.Entries[k].Comment
		if c == nil {
			continue
		}
		if !c.Reply {
			start = c
		}
		if i == n {
			return start
		}
		i++
	}
	return nil
}

// Only is the activity with just these kinds of change. Comments always
// stay.
func (a Activity) Only(events []Event) Activity {
	out := Activity{ViewerID: a.ViewerID}
	for _, e := range a.Entries {
		if e.Comment != nil || slices.Contains(events, e.Event()) {
			out.Entries = append(out.Entries, e)
		}
	}
	return out
}

// Entry is one thing that happened. Exactly one of Status, Change and
// Comment is set.
type Entry struct {
	// ISO-8601 UTC.
	At string
	// Who: a person's display name, or an integration ("GitHub").
	Actor   string
	Status  *StatusChange
	Change  *Change
	Comment *Comment
}

// Event is the kind of change the entry is; "" for a comment.
func (e Entry) Event() Event {
	switch {
	case e.Status != nil:
		return EventStatus
	case e.Change != nil:
		return e.Change.Event
	}
	return ""
}

// Event is a kind of change the activity can show. The string values are
// the names config uses, so they're part of the config format.
type Event string

const (
	EventCreated     Event = "created"
	EventStatus      Event = "status"
	EventLabels      Event = "labels"
	EventAssignee    Event = "assignee"
	EventPriority    Event = "priority"
	EventEstimate    Event = "estimate"
	EventDueDate     Event = "due_date"
	EventTeam        Event = "team"
	EventProject     Event = "project"
	EventMilestone   Event = "milestone"
	EventCycle       Event = "cycle"
	EventParent      Event = "parent"
	EventTitle       Event = "title"
	EventDescription Event = "description"
	EventRelations   Event = "relations"
	EventAttachments Event = "attachments"
	EventSLA         Event = "sla"
	EventArchived    Event = "archived"
)

// AllEvents lists every event, in the order the config docs give them.
var AllEvents = []Event{EventCreated, EventStatus, EventLabels, EventAssignee,
	EventPriority, EventEstimate, EventDueDate, EventTeam, EventProject,
	EventMilestone, EventCycle, EventParent, EventTitle, EventDescription,
	EventRelations, EventAttachments, EventSLA, EventArchived}

// DefaultEvents is what the activity shows when config doesn't say.
func DefaultEvents() []Event {
	return []Event{EventCreated, EventStatus, EventLabels, EventAssignee,
		EventPriority, EventTeam, EventRelations, EventAttachments}
}

// Change is any change but a status change. Which fields are set depends
// on Event:
//   - labels, relations: Added and Removed. A relation reads like
//     "related to PMS-1" or "blocked by PMS-2".
//   - priority: FromPriority and ToPriority (Linear's 0-4).
//   - assignee, estimate, team, project, milestone, cycle, parent, title:
//     From and To, "" for none.
//   - due_date, sla: From and To, ISO-8601, "" for none.
//   - attachments: To is the attachment's title.
//   - archived: To is "archived", "deleted", "auto-closed" or
//     "auto-archived".
//   - created, description: nothing more.
type Change struct {
	Event          Event
	From, To       string
	Added, Removed []string
	FromPriority   uint8
	ToPriority     uint8
}

type StatusChange struct {
	From      string
	FromType  StateType
	FromColor *RGB
	To        string
	ToType    StateType
	ToColor   *RGB
}

type Comment struct {
	ID string
	// The person who wrote it; "" for an agent, an integration or someone
	// outside the workspace.
	AuthorID string
	// Markdown.
	Body string
	// Answers the comment above it in a thread (drawn indented).
	Reply     bool
	Reactions []Reaction
}

// ReactionBy returns your reaction with this emoji, if you've made one.
func (c Comment) ReactionBy(userID, emojiName string) *Reaction {
	for i := range c.Reactions {
		r := &c.Reactions[i]
		if r.UserID == userID && r.Emoji == emojiName {
			return r
		}
	}
	return nil
}

type Reaction struct {
	ID string
	// Linear's name for it ("+1"); package emoji turns it into a picture.
	Emoji  string
	UserID string
}

type Milestone struct {
	Name string
	// Position within its project (Linear's `sortOrder`, ascending).
	Order float64
}

// SortBy is how a tab's list is ordered. `s` cycles through these in
// declaration order.
type SortBy int

const (
	// Whatever order Linear returned.
	SortLinear SortBy = iota
	SortSLA
	// Grouped under a header row per milestone.
	SortMilestone
	SortPriority
	SortUpdated
	sortCount
)

func (s SortBy) Next() SortBy { return (s + 1) % sortCount }

func (s SortBy) Label() string {
	switch s {
	case SortSLA:
		return "SLA"
	case SortMilestone:
		return "milestone"
	case SortPriority:
		return "priority"
	case SortUpdated:
		return "recently updated"
	}
	return "Linear order"
}

// ParseSortBy reads a config name ("linear", "sla", "milestone",
// "priority", "updated").
func ParseSortBy(s string) (SortBy, bool) {
	switch s {
	case "linear":
		return SortLinear, true
	case "sla":
		return SortSLA, true
	case "milestone":
		return SortMilestone, true
	case "priority":
		return SortPriority, true
	case "updated":
		return SortUpdated, true
	}
	return SortLinear, false
}

// Column is a column in the issue list. The string values are the names
// config uses, so they're part of the config format.
type Column string

const (
	ColID Column = "id"
	// Stretches to fill whatever width the other columns leave.
	ColTitle    Column = "title"
	ColStatus   Column = "status"
	ColPriority Column = "priority"
	// Time until the SLA runs out, or how long ago it did.
	ColSLA Column = "sla"
	// Time since the issue was created.
	ColAge Column = "age"
	// Time since the issue last changed.
	ColUpdated   Column = "updated"
	ColProject   Column = "project"
	ColMilestone Column = "milestone"
	ColTeam      Column = "team"
	ColCycle     Column = "cycle"
	ColAssignee  Column = "assignee"
)

// AllColumns lists every column, in the order the config docs give them.
var AllColumns = []Column{ColID, ColTitle, ColStatus, ColPriority, ColSLA,
	ColAge, ColUpdated, ColProject, ColMilestone, ColTeam, ColCycle, ColAssignee}

// DefaultColumns is what a tab shows when config doesn't say otherwise.
func DefaultColumns() []Column {
	return []Column{ColID, ColStatus, ColTitle, ColPriority}
}

// SourceKind says where a tab's issues come from.
type SourceKind int

const (
	SourceMyIssues SourceKind = iota
	SourceView
	SourceProject
	// One issue, by identifier (`PMS-123`). From `mash PMS-123`.
	SourceIssue
	// A search of the whole workspace by words (the F box). ID is the
	// words; a whole identifier finds that one issue.
	SourceSearch
	// The issues in your bookmarks file (package bookmarks). ID is the
	// file's path.
	SourceBookmarks
)

// Source is where a tab's issues come from. ID is "" for SourceMyIssues,
// otherwise the view/project id (or slug), the issue identifier, the
// search term or the bookmarks file.
type Source struct {
	Kind SourceKind
	ID   string
}

// Favorite is a favorite from the Linear sidebar, reduced to what tabs need.
type Favorite struct {
	Kind FavoriteKind
	ID   string
	// Linear's slugId: the code at the end of the view's or project's URL.
	Slug      string
	Name      string
	SortOrder float64
}

type FavoriteKind int

const (
	FavoriteIssueView FavoriteKind = iota
	FavoriteProject
	FavoriteUnsupported
)

// AssigneeChange sets or clears an assignee. Clear wins over ID.
type AssigneeChange struct {
	ID    string
	Clear bool
}

// Changes is one issueUpdate's worth of edits. Only the set fields change.
// When sent to Linear, `assigneeId`, `cycleId` and `projectMilestoneId` are
// written as JSON null to unassign and to leave the cycle or the milestone,
// since Linear reads an absent field as "leave it".
type Changes struct {
	TeamID   *string
	StateID  *string
	Assignee *AssigneeChange
	Priority *uint8
	SLA      *SLAChange
	// The milestone to put the issue in; "" takes it out of the one it has.
	MilestoneID *string
	// Leave the current cycle (moving teams drops the old team's cycle).
	ClearCycle     bool
	AddLabelIDs    []string
	RemoveLabelIDs []string
}

// SLAChange sets the issue's SLA to run For from when the change is sent,
// or removes it when Clear.
type SLAChange struct {
	Clear bool
	For   time.Duration
}

// Empty reports whether nothing would change.
func (c Changes) Empty() bool {
	return c.TeamID == nil && c.StateID == nil && c.Assignee == nil &&
		c.Priority == nil && c.SLA == nil && c.MilestoneID == nil && !c.ClearCycle &&
		len(c.AddLabelIDs) == 0 && len(c.RemoveLabelIDs) == 0
}

// Prompt is what a template sees of one issue, as Linear has it now.
type Prompt struct {
	Issue Issue
	// The team's name ("PMS Engineering"); Issue.Team is its key.
	TeamName    string
	Labels      []PromptLabel
	Relations   []PromptRelation
	SubIssues   []PromptIssue
	Attachments []PromptAttachment
	// Top-level comments, oldest first, each with its replies.
	Threads []PromptThread
	// The issue's project and milestone in full; nil when it has none.
	Project   *PromptProject
	Milestone *PromptMilestone
}

// PromptProject is a project as a template sees it. Dates are
// "YYYY-MM-DD", "" when not set; Progress is 0 to 1.
type PromptProject struct {
	ID, Slug, Name, URL string
	// The project status's name ("Implementation") and its type
	// (backlog, planned, started, paused, completed, canceled).
	Status, StatusType string
	// onTrack, atRisk, offTrack; "" when no update has set it.
	Health        string
	Progress      float64
	Start, Target string
	Lead          string
	// Team keys.
	Teams []string
	// In the project's own order.
	Milestones []PromptMilestone
}

// PromptMilestone is a project milestone. Progress is 0 to 1.
type PromptMilestone struct {
	Name, Target string
	Progress     float64
	// Linear's milestone status: done, next, overdue, unstarted.
	Status string
}

// PromptLabel is a label; Group is its parent label's name, "" when it
// isn't in a group.
type PromptLabel struct{ Name, Group string }

// PromptIssue is another issue: ID is its identifier ("PMS-123"), Status
// its state's name.
type PromptIssue struct{ ID, Title, Status string }

// PromptRelation is the issues related one way: Type is related, blocks,
// blocked-by, duplicate-of or duplicated-by.
type PromptRelation struct {
	Type   string
	Issues []PromptIssue
}

// PromptAttachment is a link on the issue, such as a GitHub PR. Source is
// Linear's sourceType ("github", "api", ...); Created is ISO-8601 UTC.
type PromptAttachment struct{ Title, Subtitle, URL, Source, Created string }

// PromptThread is a top-level comment and its replies, oldest first. ID is
// the top-level comment's, even when that comment is left out.
type PromptThread struct {
	ID       string
	Comments []PromptComment
}

// PromptComment is one comment; Created is ISO-8601 UTC.
type PromptComment struct{ ID, Author, Created, Body string }

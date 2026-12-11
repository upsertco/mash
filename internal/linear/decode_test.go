package linear

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/upsertco/mash/internal/model"
)

func TestIssueRef(t *testing.T) {
	good := []struct{ in, want string }{
		{"PMS-123", "PMS-123"},
		{"pms-123", "PMS-123"},
		{"https://linear.app/acme/issue/PMS-11574/innsist-load-fields", "PMS-11574"},
		{"https://linear.app/acme/issue/PMS-11574", "PMS-11574"},
		{"a1b-7", "A1B-7"},
	}
	for _, tt := range good {
		got, ok := IssueRef(tt.in)
		if !ok || got != tt.want {
			t.Errorf("IssueRef(%q) = %q, %v; want %q", tt.in, got, ok, tt.want)
		}
	}
	for _, bad := range []string{"--list", "PMS", "PMS-", "-123", "PMS-12a", "1PMS-2", "https://linear.app/acme/project/x"} {
		if got, ok := IssueRef(bad); ok {
			t.Errorf("IssueRef(%q) = %q, want not an issue", bad, got)
		}
	}
}

func wantKind(t *testing.T, err, kind error) {
	t.Helper()
	if !errors.Is(err, kind) {
		t.Fatalf("err = %v, want %v", err, kind)
	}
}

func TestDecodePageReadsASingleIssueOrSaysItWasntFound(t *testing.T) {
	src := model.Source{Kind: model.SourceIssue, ID: "PMS-1"}
	p, err := decodePage(src, []byte(`{"data":{"issue":{"id":"u1","identifier":"PMS-1","title":"One","url":"u","branchName":"b",
 "state":{"name":"Todo","type":"unstarted"},"team":{"key":"PMS"}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(p.issues) != 1 || p.issues[0].Identifier != "PMS-1" {
		t.Fatalf("issues = %+v", p.issues)
	}
	if p.nextCursor != "" {
		t.Errorf("nextCursor = %q, want none", p.nextCursor)
	}

	_, err = decodePage(src, []byte(`{"data":{"issue":null}}`))
	wantKind(t, err, ErrNotFound)
	if err.Error() != "not found (check the id, or whether you can access it)" {
		t.Errorf("message = %q", err.Error())
	}
}

func TestDecodeActivity(t *testing.T) {
	a, err := decodeActivity([]byte(`{"data":{"viewer":{"id":"me"},"issue":{
 "history":{"nodes":[
  {"createdAt":"2026-11-03T00:00:00Z","botActor":{"name":"GitHub"},
   "fromState":{"name":"In Progress","type":"started"},"toState":{"name":"In Review","type":"started","color":"#0f783c"}},
  {"createdAt":"2026-11-02T12:00:00Z","actor":{"displayName":"drew"},"fromState":null,"toState":null},
  {"createdAt":"2026-11-01T00:00:00Z","actor":{"displayName":"drew"},
   "fromState":{"name":"Todo","type":"unstarted"},"toState":{"name":"In Progress","type":"started"}}
 ]},
 "comments":{"nodes":[
  {"id":"r2","body":"second reply","createdAt":"2026-11-04T00:00:00Z","parent":{"id":"c1"},"user":{"displayName":"ann"}},
  {"id":"c2","body":"later","createdAt":"2026-11-03T12:00:00Z","parent":null,"botActor":{"name":"Slack"}},
  {"id":"r1","body":"first reply","createdAt":"2026-11-02T06:00:00Z","parent":{"id":"c1"},"user":{"id":"u-bob","displayName":"bob","app":true}},
  {"id":"c1","body":"hello","createdAt":"2026-11-02T00:00:00Z","parent":null,"user":{"id":"u-drew","displayName":"drew"},
   "reactions":[{"id":"x1","emoji":"+1","user":{"id":"me"}}]}
 ]}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if a.ViewerID != "me" {
		t.Errorf("ViewerID = %q", a.ViewerID)
	}
	want := []string{"status", "c1", "r1", "r2", "status", "c2"}
	if len(a.Entries) != len(want) {
		t.Fatalf("got %d entries, want %d", len(a.Entries), len(want))
	}
	for i, w := range want {
		e := a.Entries[i]
		switch {
		case e.Status != nil && w != "status", e.Comment != nil && e.Comment.ID != w:
			t.Errorf("entry %d = %+v, want %s", i, e, w)
		}
	}
	if a.Entries[0].Actor != "drew" || a.Entries[4].Actor != "GitHub" || a.Entries[5].Actor != "Slack" {
		t.Errorf("actors = %q, %q, %q", a.Entries[0].Actor, a.Entries[4].Actor, a.Entries[5].Actor)
	}
	if !a.Entries[2].Comment.Reply || a.Entries[1].Comment.Reply {
		t.Error("reply flags wrong")
	}
	moved := a.Entries[4].Status
	if moved.FromColor != nil {
		t.Errorf("FromColor = %v, want nil", moved.FromColor)
	}
	if moved.ToColor == nil || *moved.ToColor != (model.RGB{0x0f, 0x78, 0x3c}) {
		t.Errorf("ToColor = %v", moved.ToColor)
	}

	if n := a.CommentCount(); n != 4 {
		t.Errorf("CommentCount = %d", n)
	}
	c1 := a.Comment(0)
	// An agent (bob) and an integration (Slack) have no author to mention.
	if c1.AuthorID != "u-drew" || a.Comment(1).AuthorID != "" || a.Comment(3).AuthorID != "" {
		t.Errorf("authors = %q, %q, %q", c1.AuthorID, a.Comment(1).AuthorID, a.Comment(3).AuthorID)
	}
	if r := c1.ReactionBy("me", "+1"); r == nil || r.ID != "x1" {
		t.Errorf("ReactionBy(+1) = %v", r)
	}
	if r := c1.ReactionBy("me", "tada"); r != nil {
		t.Errorf("ReactionBy(tada) = %v, want nil", r)
	}
	if c := a.Comment(3); c == nil || c.ID != "c2" {
		t.Errorf("Comment(3) = %v", c)
	}
	if c := a.Comment(4); c != nil {
		t.Errorf("Comment(4) = %v, want nil", c)
	}

	_, err = decodeActivity([]byte(`{"data":{"viewer":{"id":"me"},"issue":null}}`))
	wantKind(t, err, ErrNotFound)
}

// Shaped like PMS-11759's real history, plus a few kinds it didn't have.
func TestDecodeActivityChanges(t *testing.T) {
	a, err := decodeActivity([]byte(`{"data":{"viewer":{"id":"me"},"issue":{
 "createdAt":"2026-11-09T18:44:45Z","creator":{"displayName":"ashley"},
 "history":{"nodes":[
  {"createdAt":"2026-11-09T21:41:39Z","actor":{"displayName":"drew"},"toAssignee":{"displayName":"drew"}},
  {"createdAt":"2026-11-09T19:08:41Z","actor":{"displayName":"workup"},
   "addedLabels":[{"name":"Investigated"}],"removedLabels":[],
   "relationChanges":[{"identifier":"PMS-11604","type":"ar"},{"identifier":"MSG-6879","type":"ar"},
     {"identifier":"PMS-1","type":"ab"},{"identifier":"PMS-2","type":"rx"},{"identifier":"PMS-3","type":"br"}]},
  {"createdAt":"2026-11-09T18:45:48Z","botActor":{"name":"Linear"}},
  {"createdAt":"2026-11-09T18:45:02Z","actor":{"displayName":"agent"},
   "fromState":{"name":"Triage","type":"triage"},"toState":{"name":"Triage","type":"triage"},
   "fromTeam":{"key":"ONC"},"toTeam":{"key":"PMS"}},
  {"createdAt":"2026-11-09T18:44:48Z","botActor":{"name":"Linear"},"toSlaBreachesAt":"2026-11-12T18:44:48Z"},
  {"createdAt":"2026-11-09T22:00:00Z","actor":{"displayName":"drew"},
   "fromPriority":0,"toPriority":1,"fromEstimate":null,"toEstimate":0.5,
   "fromCycle":{"number":41,"name":null},"toCycle":{"number":42,"name":"Sprint 42"},
   "fromTitle":"old","toTitle":"new","updatedDescription":true,
   "attachment":{"title":"PR #12"},"autoClosed":true}
 ]},
 "comments":{"nodes":[{"id":"c1","body":"hi","createdAt":"2026-11-09T23:00:00Z","user":{"displayName":"ann"}}]}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	type row struct {
		at    string
		actor string
		event model.Event
	}
	var got []row
	for _, e := range a.Entries {
		got = append(got, row{e.At[11:16], e.Actor, e.Event()})
	}
	want := []row{
		{"18:44", "ashley", model.EventCreated},
		{"18:44", "Linear", model.EventSLA},
		// The team move's Triage → Triage isn't a status change.
		{"18:45", "agent", model.EventTeam},
		// The empty entry gives nothing.
		{"19:08", "workup", model.EventLabels},
		{"19:08", "workup", model.EventRelations},
		{"21:41", "drew", model.EventAssignee},
		{"22:00", "drew", model.EventPriority},
		{"22:00", "drew", model.EventEstimate},
		{"22:00", "drew", model.EventCycle},
		{"22:00", "drew", model.EventTitle},
		{"22:00", "drew", model.EventDescription},
		{"22:00", "drew", model.EventAttachments},
		{"22:00", "drew", model.EventArchived},
		{"23:00", "ann", ""},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("got  %v\nwant %v", got, want)
	}

	change := func(i int) model.Change { return *a.Entries[i].Change }
	if c := change(2); c.From != "ONC" || c.To != "PMS" {
		t.Errorf("team %+v", c)
	}
	if c := change(3); !slices.Equal(c.Added, []string{"Investigated"}) || len(c.Removed) != 0 {
		t.Errorf("labels %+v", c)
	}
	// Grouped by kind; resolved blockers (br) left out.
	if c := change(4); !slices.Equal(c.Added, []string{"related to PMS-11604, MSG-6879", "blocked by PMS-1"}) ||
		!slices.Equal(c.Removed, []string{"blocking PMS-2"}) {
		t.Errorf("relations %+v", c)
	}
	if c := change(5); c.From != "" || c.To != "drew" {
		t.Errorf("assignee %+v", c)
	}
	if c := change(6); c.FromPriority != 0 || c.ToPriority != 1 {
		t.Errorf("priority %+v", c)
	}
	if c := change(7); c.From != "" || c.To != "0.5" {
		t.Errorf("estimate %+v", c)
	}
	if c := change(8); c.From != "Cycle 41" || c.To != "Sprint 42" {
		t.Errorf("cycle %+v", c)
	}
	if c := change(12); c.To != "auto-closed" {
		t.Errorf("archived %+v", c)
	}

	// Only keeps the kinds asked for, and comments always.
	only := a.Only([]model.Event{model.EventTeam, model.EventTitle})
	if len(only.Entries) != 3 || only.Entries[0].Event() != model.EventTeam ||
		only.Entries[2].Comment == nil || only.ViewerID != "me" {
		t.Errorf("Only = %+v", only)
	}
}

func TestDecodeActivityActorFallbacks(t *testing.T) {
	a, err := decodeActivity([]byte(`{"data":{"viewer":{"id":"me"},"issue":{
 "history":{"nodes":[
  {"createdAt":"1","botActor":{"name":null},"fromState":{"name":"A","type":"started"},"toState":{"name":"B","type":"started"}},
  {"createdAt":"2","fromState":{"name":"A","type":"started"},"toState":{"name":"B","type":"started"}}
 ]},
 "comments":{"nodes":[
  {"id":"c1","createdAt":"3","botActor":{"name":null}},
  {"id":"c2","createdAt":"4","externalUser":{"name":null}},
  {"id":"c3","createdAt":"5","externalUser":{"name":"Ext"}},
  {"id":"c4","createdAt":"6"}
 ]}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"Linear", "Linear", "integration", "someone", "Ext", "someone"}
	for i, w := range want {
		if got := a.Entries[i].Actor; got != w {
			t.Errorf("entry %d actor = %q, want %q", i, got, w)
		}
	}
}

func TestDecodeFavoritesKeepsIssueViewsAndProjects(t *testing.T) {
	favs, err := decodeFavorites([]byte(`{"data":{"favorites":{"nodes":[
 {"type":"project","sortOrder":-2,"customView":null,"project":{"id":"p1","slugId":"ps1","name":"Room Queue"}},
 {"type":"customView","sortOrder":-1,"customView":{"id":"v1","slugId":"vs1","name":"My Projects","modelName":"Project"},"project":null},
 {"type":"customView","sortOrder":0,"customView":{"id":"v2","slugId":"vs2","name":"Triage","modelName":"Issue"},"project":null},
 {"type":"label","sortOrder":1,"customView":null,"project":null}
]}}}`))
	if err != nil {
		t.Fatal(err)
	}
	wantKinds := []model.FavoriteKind{model.FavoriteProject, model.FavoriteUnsupported, model.FavoriteIssueView, model.FavoriteUnsupported}
	if len(favs) != len(wantKinds) {
		t.Fatalf("got %d favorites", len(favs))
	}
	for i, k := range wantKinds {
		if favs[i].Kind != k {
			t.Errorf("favs[%d].Kind = %v, want %v", i, favs[i].Kind, k)
		}
	}
	if favs[2].Name != "Triage" || favs[2].ID != "v2" || favs[2].Slug != "vs2" {
		t.Errorf("favs[2] = %+v", favs[2])
	}
	if favs[0].Slug != "ps1" {
		t.Errorf("favs[0] = %+v", favs[0])
	}
	if favs[0].SortOrder != -2 {
		t.Errorf("favs[0].SortOrder = %v", favs[0].SortOrder)
	}
}

const viewPageFixture = `{"data":{"customView":{"name":"Unblocked Triage","issues":{
 "pageInfo":{"hasNextPage":true,"endCursor":"c1"},
 "nodes":[
  {"id":"u1","identifier":"PMS-11582","title":"Stop card transfers","url":"https://linear.app/x/issue/PMS-11582",
   "branchName":"drew/pms-11582-stop","priority":3,"description":"#### Hotel\nSomewhere",
   "state":{"name":"Triage","type":"triage"},"team":{"key":"PMS"},"project":null,"cycle":null},
  {"id":"u2","identifier":"PMS-11581","title":"Room number missing","url":"https://linear.app/x/issue/PMS-11581",
   "branchName":"drew/pms-11581-room","priority":0,"description":null,
   "state":{"id":"s-prog","name":"In Progress","type":"started","color":"#f2c94c"},"team":{"id":"t-pms","key":"PMS"},
   "project":{"name":"RMS"},"cycle":{"number":48,"name":null},"extraField":"ignored",
   "slaBreachesAt":"2026-11-06T13:02:09.878Z","updatedAt":"2026-11-02T10:00:00.000Z",
   "createdAt":"2026-10-30T08:00:00.000Z","assignee":{"id":"u-drew","displayName":"drew"},
   "projectMilestone":{"name":"QA / Testing","sortOrder":1941}}
 ]}}}}`

func TestDecodePageFlattensIssueNodes(t *testing.T) {
	p, err := decodePage(model.Source{Kind: model.SourceView, ID: "v"}, []byte(viewPageFixture))
	if err != nil {
		t.Fatal(err)
	}
	if p.name != "Unblocked Triage" || p.nextCursor != "c1" || len(p.issues) != 2 {
		t.Fatalf("page = %q %q %d", p.name, p.nextCursor, len(p.issues))
	}

	a, b := p.issues[0], p.issues[1]
	checks := []struct{ got, want string }{
		{a.Identifier, "PMS-11582"},
		{a.Branch, "drew/pms-11582-stop"},
		{a.Description, "#### Hotel\nSomewhere"},
		{a.Project, ""},
		{a.Cycle, ""},
		{b.Project, "RMS"},
		{b.Cycle, "Cycle 48"},
		{b.Description, ""},
		{b.SLABreachesAt, "2026-11-06T13:02:09.878Z"},
		{a.SLABreachesAt, ""},
		{b.UpdatedAt, "2026-11-02T10:00:00.000Z"},
		{b.CreatedAt, "2026-10-30T08:00:00.000Z"},
		{b.Assignee, "drew"},
		{a.Assignee, ""},
		{b.TeamID, "t-pms"},
		{b.StateID, "s-prog"},
		{b.AssigneeID, "u-drew"},
		{a.AssigneeID, ""},
	}
	for i, c := range checks {
		if c.got != c.want {
			t.Errorf("check %d: got %q, want %q", i, c.got, c.want)
		}
	}
	if a.StateType != model.StateTriage {
		t.Errorf("StateType = %v", a.StateType)
	}
	if a.Priority != 3 {
		t.Errorf("Priority = %d", a.Priority)
	}
	if b.Milestone == nil || b.Milestone.Name != "QA / Testing" || b.Milestone.Order != 1941 {
		t.Errorf("Milestone = %+v", b.Milestone)
	}
	if a.Milestone != nil {
		t.Errorf("a.Milestone = %+v, want nil", a.Milestone)
	}
	if a.StateColor != nil {
		t.Errorf("a.StateColor = %v, want nil", a.StateColor)
	}
	if b.StateColor == nil || *b.StateColor != (model.RGB{0xf2, 0xc9, 0x4c}) {
		t.Errorf("b.StateColor = %v", b.StateColor)
	}
}

func TestDecodePageClampsPriority(t *testing.T) {
	p, err := decodePage(model.Source{Kind: model.SourceIssue, ID: "X-1"}, []byte(`{"data":{"issue":{"identifier":"X-1","priority":9,"state":{"name":"s","type":"started"},"team":{"key":"X"},"cycle":{"number":3,"name":"Sprint"}}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if p.issues[0].Priority != 4 {
		t.Errorf("Priority = %d, want 4", p.issues[0].Priority)
	}
	if p.issues[0].Cycle != "Sprint" {
		t.Errorf("Cycle = %q, want the cycle's own name", p.issues[0].Cycle)
	}
}

func TestDecodeChoices(t *testing.T) {
	p, err := decodeChoices([]byte(`{"data":{"viewer":{"id":"u-me"},
 "users":{"pageInfo":{"hasNextPage":true,"endCursor":"c9"},"nodes":[
  {"id":"u-z","name":"zed Last","displayName":"zed"},
  {"id":"u-me","name":"Andrew Example","displayName":"drew"},
  {"id":"u-out","name":"Bea Outside","displayName":"bea"},
  {"id":"u-out2","name":"","displayName":"al"}]},
 "team":{
 "states":{"nodes":[
  {"id":"s3","name":"In Review","type":"started","color":"#0f783c","position":1002},
  {"id":"s1","name":"Triage","type":"triage","color":"#FC7840","position":0},
  {"id":"s2","name":"In Progress","type":"started","color":"#f2c94c","position":2},
  {"id":"s4","name":"Done","type":"completed","position":3}]},
 "members":{"nodes":[
  {"id":"u-z","name":"zed Last","displayName":"zed","active":true},
  {"id":"u-gone","name":"Former Person","displayName":"former","active":false},
  {"id":"u-me","name":"Andrew Example","displayName":"drew","active":true}]}
}}}`))
	if err != nil {
		t.Fatal(err)
	}
	c := p.choices
	if p.nextUsers != "c9" || c.ViewerID != "u-me" {
		t.Errorf("nextUsers = %q, ViewerID = %q", p.nextUsers, c.ViewerID)
	}
	var names []string
	for _, s := range c.States {
		names = append(names, s.Name)
	}
	if got := strings.Join(names, ","); got != "Triage,In Progress,In Review,Done" {
		t.Errorf("states = %s", got)
	}
	if c.States[3].Color != nil {
		t.Errorf("Done color = %v, want nil", c.States[3].Color)
	}
	if len(c.People) != 2 || c.People[0].Name != "Andrew Example" || c.People[1].DisplayName != "zed" {
		t.Errorf("people = %+v", c.People)
	}

	// Search also covers the rest of the workspace: not you, not your team.
	others := finishOthers(c, c.Others)
	if len(others) != 2 {
		t.Fatalf("others = %+v", others)
	}
	if others[0].Name != "al" { // no full name: the short one
		t.Errorf("others[0] = %+v", others[0])
	}
	if others[1].Name != "Bea Outside" {
		t.Errorf("others[1] = %+v", others[1])
	}

	more, next, err := decodeUsers([]byte(`{"data":{"users":{"pageInfo":{"hasNextPage":false,"endCursor":"c10"},"nodes":[{"id":"u-q","name":"Q","displayName":"q"}]}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if next != "" || more[0].ID != "u-q" {
		t.Errorf("users page = %+v, next %q", more, next)
	}

	_, err = decodeChoices([]byte(`{"data":{"viewer":{"id":"u-me"},"team":null}}`))
	wantKind(t, err, ErrNotFound)
}

func TestDecodePageReportsGraphQLErrorsAndMissingViews(t *testing.T) {
	_, err := decodePage(model.Source{Kind: model.SourceMyIssues}, []byte(`{"errors":[{"message":"Authentication required"}],"data":null}`))
	wantKind(t, err, ErrAPI)
	if err.Error() != "Authentication required" {
		t.Errorf("message = %q", err.Error())
	}

	_, err = decodePage(model.Source{Kind: model.SourceProject, ID: "p"}, []byte(`{"data":{"project":null}}`))
	wantKind(t, err, ErrNotFound)
}

func TestDecodeReportsBadResponses(t *testing.T) {
	_, err := decodeFavorites([]byte(`<html>`))
	wantKind(t, err, ErrBadResponse)
	if err.Error() != "unexpected response from Linear" {
		t.Errorf("message = %q", err.Error())
	}
	_, err = decodeFavorites([]byte(`{"data":null}`))
	wantKind(t, err, ErrBadResponse)
	if err.Error() != "Linear returned no data" {
		t.Errorf("message = %q", err.Error())
	}
	_, err = decodeFavorites([]byte(`{"data":{"favorites":{"nodes":"nope"}}}`))
	wantKind(t, err, ErrBadResponse)
}

func TestLabelsDecodeWithGroupsAndTeams(t *testing.T) {
	labels, next, err := decodeLabels([]byte(`{"data":{"issueLabels":{"pageInfo":{"hasNextPage":true,"endCursor":"c2"},"nodes":[
{"id":"g1","name":"Blocked","isGroup":true,"team":null,"parent":null},
{"id":"c1","name":"Blocked: Other","isGroup":false,"team":null,"parent":{"id":"g1"}},
{"id":"t1","name":"Bug","isGroup":false,"team":{"id":"team-1"},"parent":null}
]}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if next != "c2" || len(labels) != 3 {
		t.Fatalf("next = %q, labels = %+v", next, labels)
	}
	want := []model.Label{
		{ID: "g1", Name: "Blocked", IsGroup: true},
		{ID: "c1", Name: "Blocked: Other", ParentID: "g1"},
		{ID: "t1", Name: "Bug", TeamID: "team-1"},
	}
	for i := range want {
		if labels[i] != want[i] {
			t.Errorf("labels[%d] = %+v, want %+v", i, labels[i], want[i])
		}
	}
}

func TestLabelsPageOnUntilTheLastOne(t *testing.T) {
	labels, next, err := decodeLabels([]byte(`{"data":{"issueLabels":{"pageInfo":{"hasNextPage":false,"endCursor":"c9"},"nodes":[]}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if next != "" || len(labels) != 0 {
		t.Errorf("next = %q, labels = %+v", next, labels)
	}
}

func TestTheIssueAsItIsNowDecodesEveryFieldARunNeeds(t *testing.T) {
	now, err := decodeIssueNow([]byte(`{"data":{"issue":{
 "team":{"id":"team-int","key":"INT"},
 "state":{"id":"st-1","name":"Blocked INT","type":"started"},
 "assignee":{"id":"u-ada"},
 "priority":3,"slaBreachesAt":"2026-11-06T13:02:09.878Z",
 "labels":{"nodes":[{"id":"l1","name":"Bug","isGroup":false,"team":{"id":"team-int"},"parent":null}]},
 "cycle":{"id":"cy2"}
}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if now.TeamID != "team-int" || now.TeamKey != "INT" || now.StateID != "st-1" || now.StateName != "Blocked INT" {
		t.Errorf("now = %+v", now)
	}
	if now.StateType != model.StateStarted || now.AssigneeID != "u-ada" || now.Priority != 3 {
		t.Errorf("now = %+v", now)
	}
	if now.SLABreachesAt != "2026-11-06T13:02:09.878Z" {
		t.Errorf("SLA = %q", now.SLABreachesAt)
	}
	if len(now.Current.Labels) != 1 || now.Current.Labels[0].TeamID != "team-int" || now.Current.CycleID != "cy2" {
		t.Errorf("current = %+v", now.Current)
	}

	// Unassigned, no SLA, no cycle.
	bare, err := decodeIssueNow([]byte(`{"data":{"issue":{"team":{"id":"t","key":"T"},"state":{"id":"s","name":"Todo","type":"unstarted"},
 "assignee":null,"priority":0,"slaBreachesAt":null,"labels":{"nodes":[]},"cycle":null}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if bare.AssigneeID != "" || bare.SLABreachesAt != "" || bare.Current.CycleID != "" {
		t.Errorf("bare = %+v", bare)
	}

	_, err = decodeIssueNow([]byte(`{"data":{"issue":null}}`))
	wantKind(t, err, ErrNotFound)
}

func TestTheIssueAsItIsNowHasItsProjectsMilestonesInOrder(t *testing.T) {
	now, err := decodeIssueNow([]byte(`{"data":{"issue":{
 "team":{"id":"t","key":"T"},"state":{"id":"s","name":"Todo","type":"unstarted"},"labels":{"nodes":[]},
 "project":{"name":"Apollo","projectMilestones":{"nodes":[
   {"id":"m-beta","name":"Beta","sortOrder":20.5},
   {"id":"m-alpha","name":"Alpha","sortOrder":-3}]}},
 "projectMilestone":{"id":"m-beta"}
}}}`))
	if err != nil {
		t.Fatal(err)
	}
	want := []model.MilestoneChoice{{ID: "m-alpha", Name: "Alpha"}, {ID: "m-beta", Name: "Beta"}}
	if now.Project != "Apollo" || now.MilestoneID != "m-beta" || !slices.Equal(now.Milestones, want) {
		t.Errorf("now = %+v", now)
	}

	// In a project, but in none of its milestones.
	none, err := decodeIssueNow([]byte(`{"data":{"issue":{
 "team":{"id":"t","key":"T"},"state":{"id":"s","name":"Todo","type":"unstarted"},"labels":{"nodes":[]},
 "project":{"name":"Apollo","projectMilestones":{"nodes":[{"id":"m-alpha","name":"Alpha","sortOrder":1}]}},
 "projectMilestone":null
}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if none.Project != "Apollo" || none.MilestoneID != "" || len(none.Milestones) != 1 {
		t.Errorf("none = %+v", none)
	}

	// In no project.
	bare, err := decodeIssueNow([]byte(`{"data":{"issue":{
 "team":{"id":"t","key":"T"},"state":{"id":"s","name":"Todo","type":"unstarted"},"labels":{"nodes":[]},
 "project":null,"projectMilestone":null}}}`))
	if err != nil {
		t.Fatal(err)
	}
	if bare.Project != "" || bare.MilestoneID != "" || len(bare.Milestones) != 0 {
		t.Errorf("bare = %+v", bare)
	}
}

func TestTheIssueQueryAsksForItsProjectsMilestones(t *testing.T) {
	for _, want := range []string{"project { name projectMilestones(first: 50) { nodes { id name sortOrder } } }", "projectMilestone { id }"} {
		if !strings.Contains(issueNowQuery, want) {
			t.Errorf("issueNowQuery doesn't ask for %s", want)
		}
	}
}

func TestTheIssueQueryAsksForAtMostAPageOfLabels(t *testing.T) {
	if !strings.Contains(issueNowQuery, "labels(first: 250)") {
		t.Error("issueNowQuery doesn't ask for labels(first: 250)")
	}
}

func TestCompareIgnoreCase(t *testing.T) {
	tests := []struct {
		a, b string
		less bool
	}{
		{"al", "Bea", true},
		{"Bea", "al", false},
		{"bea", "Bea Outside", true},
		{"Zed", "zed", false},
	}
	for _, tt := range tests {
		if got := compareIgnoreCase(tt.a, tt.b) < 0; got != tt.less {
			t.Errorf("compareIgnoreCase(%q, %q) < 0 = %v", tt.a, tt.b, got)
		}
	}
}

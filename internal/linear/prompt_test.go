package linear

import (
	"errors"
	"reflect"
	"testing"

	"github.com/delianides/linear-tui/internal/model"
)

// promptBody wraps issue fields (JSON, without braces) in a promptQuery
// answer with the fields every issue has.
func promptBody(fields string) []byte {
	return []byte(`{"data":{"issue":{
	  "id":"u1","identifier":"PMS-1","title":"A","url":"https://linear.app/acme/issue/PMS-1/a",
	  "branchName":"drew/pms-1-a","priority":0,"description":"D",
	  "state":{"id":"s1","name":"Triage","type":"triage","color":"#aaaaaa"},
	  "team":{"id":"t1","key":"PMS","name":"PMS Engineering"},
	  "labels":{"nodes":[]},"relations":{"nodes":[]},"inverseRelations":{"nodes":[]},
	  "children":{"nodes":[]},"attachments":{"nodes":[]},"comments":{"nodes":[]}` + fields + `}}}`)
}

func mustPrompt(t *testing.T, fields string) model.Prompt {
	t.Helper()
	p, err := decodePrompt(promptBody(fields))
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestPromptIssueAndTeamName(t *testing.T) {
	p := mustPrompt(t, "")
	if p.Issue.Identifier != "PMS-1" || p.Issue.Branch != "drew/pms-1-a" || p.Issue.Team != "PMS" || p.Issue.Status != "Triage" {
		t.Fatalf("issue = %+v", p.Issue)
	}
	if p.TeamName != "PMS Engineering" {
		t.Fatalf("team name = %q", p.TeamName)
	}
}

func TestPromptLabelsKeepGroupAndOrder(t *testing.T) {
	p := mustPrompt(t, `,"labels":{"nodes":[
	  {"name":"Synxis SPH","parent":{"name":"PMS / Integration Type"}},
	  {"name":"Oncall","parent":null}]}`)
	want := []model.PromptLabel{{Name: "Synxis SPH", Group: "PMS / Integration Type"}, {Name: "Oncall"}}
	if !reflect.DeepEqual(p.Labels, want) {
		t.Fatalf("labels = %+v", p.Labels)
	}
}

func TestPromptRelationsMergeBothWaysAndSort(t *testing.T) {
	p := mustPrompt(t, `,"relations":{"nodes":[
	  {"type":"related","relatedIssue":{"identifier":"QA-1359","title":"Q","state":{"name":"Todo"}}},
	  {"type":"related","relatedIssue":{"identifier":"PMS-11828","title":"P","state":{"name":"Triage"}}},
	  {"type":"blocks","relatedIssue":{"identifier":"PMS-3","title":"B","state":{"name":"Todo"}}},
	  {"type":"duplicate","relatedIssue":{"identifier":"PMS-6","title":"O","state":{"name":"Done"}}},
	  {"type":"similar","relatedIssue":{"identifier":"PMS-9","title":"S","state":{"name":"Todo"}}}]},
	  "inverseRelations":{"nodes":[
	  {"type":"blocks","issue":{"identifier":"PMS-4","title":"C","state":{"name":"Todo"}}},
	  {"type":"duplicate","issue":{"identifier":"PMS-5","title":"E","state":{"name":"Duplicate"}}},
	  {"type":"similar","issue":{"identifier":"PMS-8","title":"S","state":{"name":"Todo"}}}]}`)
	want := []model.PromptRelation{
		{Type: "related", Issues: []model.PromptIssue{{ID: "PMS-11828", Title: "P", Status: "Triage"}, {ID: "QA-1359", Title: "Q", Status: "Todo"}}},
		{Type: "blocks", Issues: []model.PromptIssue{{ID: "PMS-3", Title: "B", Status: "Todo"}}},
		{Type: "blocked-by", Issues: []model.PromptIssue{{ID: "PMS-4", Title: "C", Status: "Todo"}}},
		{Type: "duplicate-of", Issues: []model.PromptIssue{{ID: "PMS-6", Title: "O", Status: "Done"}}},
		{Type: "duplicated-by", Issues: []model.PromptIssue{{ID: "PMS-5", Title: "E", Status: "Duplicate"}}},
	}
	if !reflect.DeepEqual(p.Relations, want) {
		t.Fatalf("relations = %+v", p.Relations)
	}
}

func TestPromptThreadsGroupRepliesOldestFirst(t *testing.T) {
	// Newest first, as the API sends them.
	p := mustPrompt(t, `,"comments":{"nodes":[
	  {"id":"r1","body":"reply","createdAt":"2026-11-13T15:30:00.000Z","parent":{"id":"c1"},"user":{"name":"Ada"}},
	  {"id":"c2","body":"second","createdAt":"2026-11-13T15:20:00.000Z","parent":null,"user":{"name":"Bo"}},
	  {"id":"c1","body":"first","createdAt":"2026-11-13T15:10:00.000Z","parent":null,"user":{"name":"Cy"}}]}`)
	want := []model.PromptThread{
		{ID: "c1", Comments: []model.PromptComment{
			{ID: "c1", Author: "Cy", Created: "2026-11-13T15:10:00.000Z", Body: "first"},
			{ID: "r1", Author: "Ada", Created: "2026-11-13T15:30:00.000Z", Body: "reply"},
		}},
		{ID: "c2", Comments: []model.PromptComment{{ID: "c2", Author: "Bo", Created: "2026-11-13T15:20:00.000Z", Body: "second"}}},
	}
	if !reflect.DeepEqual(p.Threads, want) {
		t.Fatalf("threads = %+v", p.Threads)
	}
}

func TestPromptDropsTheAgentSessionRootButKeepsItsID(t *testing.T) {
	root := `{"id":"s1","body":"This thread is for an agent session with workup.","createdAt":"2026-11-13T15:05:20.283Z","parent":null,"user":null,"botActor":{"name":"Linear"}}`
	p := mustPrompt(t, `,"comments":{"nodes":[
	  {"id":"r1","body":"Triage Info","createdAt":"2026-11-13T15:05:20.636Z","parent":{"id":"s1"},"user":{"name":"Workup"}},`+root+`]}`)
	want := []model.PromptThread{{ID: "s1", Comments: []model.PromptComment{
		{ID: "r1", Author: "Workup", Created: "2026-11-13T15:05:20.636Z", Body: "Triage Info"},
	}}}
	if !reflect.DeepEqual(p.Threads, want) {
		t.Fatalf("threads = %+v", p.Threads)
	}
	// With no replies, there's no thread at all.
	if p := mustPrompt(t, `,"comments":{"nodes":[`+root+`]}`); len(p.Threads) != 0 {
		t.Fatalf("threads = %+v", p.Threads)
	}
}

func TestPromptCommentAuthor(t *testing.T) {
	p := mustPrompt(t, `,"comments":{"nodes":[
	  {"id":"c3","body":"x","createdAt":"3","parent":null,"user":null,"botActor":null,"externalUser":{"name":"Ext"}},
	  {"id":"c2","body":"x","createdAt":"2","parent":null,"user":null,"botActor":{"name":"Bot"}},
	  {"id":"c1","body":"x","createdAt":"1","parent":null,"user":{"name":"Person"},"botActor":{"name":"Bot"}}]}`)
	var got []string
	for _, th := range p.Threads {
		got = append(got, th.Comments[0].Author)
	}
	if want := []string{"Person", "Bot", "Ext"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("authors = %v", got)
	}
}

func TestPromptAttachmentsOldestFirst(t *testing.T) {
	p := mustPrompt(t, `,"attachments":{"nodes":[
	  {"title":"New","subtitle":null,"url":"https://b","sourceType":"github","createdAt":"2026-11-12T00:00:00.000Z"},
	  {"title":"Old","subtitle":"draft","url":"https://a","sourceType":"api","createdAt":"2026-10-06T00:00:00.000Z"}]}`)
	want := []model.PromptAttachment{
		{Title: "Old", Subtitle: "draft", URL: "https://a", Source: "api", Created: "2026-10-06T00:00:00.000Z"},
		{Title: "New", URL: "https://b", Source: "github", Created: "2026-11-12T00:00:00.000Z"},
	}
	if !reflect.DeepEqual(p.Attachments, want) {
		t.Fatalf("attachments = %+v", p.Attachments)
	}
}

func TestPromptSubIssuesKeepAPIOrder(t *testing.T) {
	p := mustPrompt(t, `,"children":{"nodes":[
	  {"identifier":"EE-2950","title":"Close","state":{"name":"In Review"}},
	  {"identifier":"EE-2938","title":"Zombies","state":{"name":"Done"}}]}`)
	want := []model.PromptIssue{{ID: "EE-2950", Title: "Close", Status: "In Review"}, {ID: "EE-2938", Title: "Zombies", Status: "Done"}}
	if !reflect.DeepEqual(p.SubIssues, want) {
		t.Fatalf("sub-issues = %+v", p.SubIssues)
	}
}

func TestPromptProjectAndMilestone(t *testing.T) {
	p := mustPrompt(t, `,"project":{"id":"p1","slugId":"261b70359f46","name":"Innsist","url":"https://linear.app/acme/project/innsist-261b70359f46",
	    "status":{"name":"Implementation","type":"started"},"health":"onTrack","progress":0.4,
	    "startDate":"2026-10-09","targetDate":"2026-12-31","lead":{"name":"Drew"},
	    "teams":{"nodes":[{"key":"PMS"},{"key":"INT"}]},
	    "projectMilestones":{"nodes":[
	      {"name":"QA","targetDate":"2026-12-18","progress":0,"status":"unstarted","sortOrder":3},
	      {"name":"Design","targetDate":null,"progress":100,"status":"done","sortOrder":1},
	      {"name":"Build","targetDate":"2026-12-11","progress":42.86,"status":"unstarted","sortOrder":2}]}},
	  "projectMilestone":{"name":"Build","sortOrder":2,"targetDate":"2026-12-11","progress":42.86,"status":"unstarted"}`)
	if p.Issue.Project != "Innsist" || p.Issue.Milestone == nil || p.Issue.Milestone.Name != "Build" {
		t.Fatalf("issue = %+v", p.Issue)
	}
	build := model.PromptMilestone{Name: "Build", Target: "2026-12-11", Progress: 0.4286, Status: "unstarted"}
	want := &model.PromptProject{
		ID: "p1", Slug: "261b70359f46", Name: "Innsist", URL: "https://linear.app/acme/project/innsist-261b70359f46",
		Status: "Implementation", StatusType: "started", Health: "onTrack", Progress: 0.4,
		Start: "2026-10-09", Target: "2026-12-31", Lead: "Drew", Teams: []string{"PMS", "INT"},
		// The project's own milestone order; progress 0 to 1 like the project's.
		Milestones: []model.PromptMilestone{
			{Name: "Design", Progress: 1, Status: "done"},
			build,
			{Name: "QA", Target: "2026-12-18", Status: "unstarted"},
		},
	}
	if !reflect.DeepEqual(p.Project, want) {
		t.Fatalf("project = %+v", p.Project)
	}
	if !reflect.DeepEqual(p.Milestone, &build) {
		t.Fatalf("milestone = %+v", p.Milestone)
	}
}

func TestPromptWithoutAProject(t *testing.T) {
	p := mustPrompt(t, `,"project":null,"projectMilestone":null`)
	if p.Project != nil || p.Milestone != nil {
		t.Fatalf("project %+v, milestone %+v", p.Project, p.Milestone)
	}
	// A project with no lead, health or dates.
	p = mustPrompt(t, `,"project":{"id":"p1","slugId":"s","name":"N","url":"u","status":{"name":"Backlog","type":"backlog"},
	    "health":null,"progress":0,"startDate":null,"targetDate":null,"lead":null,"teams":{"nodes":[]},"projectMilestones":{"nodes":[]}}`)
	if p.Project == nil || p.Project.Lead != "" || p.Project.Health != "" || p.Project.Target != "" || p.Project.Teams == nil || p.Project.Milestones == nil {
		t.Fatalf("project = %+v", p.Project)
	}
}

func TestPromptIssueNotFound(t *testing.T) {
	_, err := decodePrompt([]byte(`{"data":{"issue":null}}`))
	var e *Error
	if !errors.As(err, &e) || e.Kind != ErrNotFound {
		t.Fatalf("err = %v", err)
	}
}

// promptNodeJSON is one issue as promptsQuery returns it.
func promptNodeJSON(uuid, identifier string) string {
	return `{"id":"` + uuid + `","identifier":"` + identifier + `","title":"T","url":"u","branchName":"b",
	  "priority":0,"description":"",
	  "state":{"id":"s1","name":"Todo","type":"unstarted","color":"#aaaaaa"},
	  "team":{"id":"t1","key":"PMS","name":"PMS Engineering"},
	  "labels":{"nodes":[]},"relations":{"nodes":[]},"inverseRelations":{"nodes":[]},
	  "children":{"nodes":[]},"attachments":{"nodes":[]},
	  "comments":{"nodes":[{"id":"c1","body":"hi","createdAt":"2026-01-01T00:00:00Z","parent":null,
	    "user":{"name":"Ada"},"botActor":null,"externalUser":null}]}}`
}

func TestPromptsBatchesAndKeepsTheOrderAsked(t *testing.T) {
	old := promptBatch
	promptBatch = 2
	t.Cleanup(func() { promptBatch = old })
	f := newFake(t,
		// Linear's order, not the order asked.
		`{"data":{"issues":{"nodes":[`+promptNodeJSON("u2", "PMS-2")+`,`+promptNodeJSON("u1", "PMS-1")+`]}}}`,
		`{"data":{"issues":{"nodes":[`+promptNodeJSON("u3", "PMS-3")+`]}}}`,
	)
	got, err := f.client().Prompts(t.Context(), []string{"u1", "u2", "u3"})
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, p := range got {
		ids = append(ids, p.Issue.Identifier)
	}
	if !reflect.DeepEqual(ids, []string{"PMS-1", "PMS-2", "PMS-3"}) {
		t.Fatalf("ids = %v", ids)
	}
	if f.count() != 2 {
		t.Fatalf("%d requests, want 2", f.count())
	}
	if want := []any{"u1", "u2"}; !reflect.DeepEqual(f.sent(t, 0).Variables["ids"], want) {
		t.Fatalf("first batch = %v", f.sent(t, 0).Variables["ids"])
	}
	if want := []any{"u3"}; !reflect.DeepEqual(f.sent(t, 1).Variables["ids"], want) {
		t.Fatalf("second batch = %v", f.sent(t, 1).Variables["ids"])
	}
	// Each one decoded like Prompt: threads and team name.
	if got[0].TeamName != "PMS Engineering" || len(got[0].Threads) != 1 || got[0].Threads[0].Comments[0].Author != "Ada" {
		t.Fatalf("prompt = %+v", got[0])
	}
}

func TestPromptsMatchesIdentifiersToo(t *testing.T) {
	f := newFake(t, `{"data":{"issues":{"nodes":[`+promptNodeJSON("u1", "PMS-1")+`]}}}`)
	got, err := f.client().Prompts(t.Context(), []string{"PMS-1"})
	if err != nil || len(got) != 1 {
		t.Fatalf("got %v, %v", got, err)
	}
}

func TestPromptsLeavesOutIssuesLinearDoesntReturn(t *testing.T) {
	f := newFake(t, `{"data":{"issues":{"nodes":[`+promptNodeJSON("u2", "PMS-2")+`]}}}`)
	got, err := f.client().Prompts(t.Context(), []string{"u1", "u2"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Issue.Identifier != "PMS-2" {
		t.Fatalf("got %+v", got)
	}
}

func TestPromptsOfNothingSendsNothing(t *testing.T) {
	f := newFake(t, `{}`)
	got, err := f.client().Prompts(t.Context(), nil)
	if err != nil || len(got) != 0 || f.count() != 0 {
		t.Fatalf("got %v, %v, %d requests", got, err, f.count())
	}
}

func TestPromptOfAnUnknownIssueIsNotFound(t *testing.T) {
	f := newFake(t, `{"errors":[{"message":"Entity not found: Issue"}],"data":null}`)
	_, err := f.client().Prompt(t.Context(), "PMS-999999")
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
}

func TestPromptsErrorStops(t *testing.T) {
	f := newFake(t, `{"errors":[{"message":"Query too complex"}]}`)
	if _, err := f.client().Prompts(t.Context(), []string{"u1"}); err == nil {
		t.Fatal("no error")
	}
}

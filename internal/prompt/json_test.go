package prompt

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/delianides/linear-tui/internal/model"
)

func render(t *testing.T, text string, p model.Prompt) (string, error) {
	t.Helper()
	s := mustLoad(t, "", Entry{Name: "t", Text: text})
	return s.Render("t", p)
}

func TestJSONEscapesText(t *testing.T) {
	p := model.Prompt{Issue: model.Issue{Title: "say \"hi\"\n<b>&"}}
	out, err := render(t, "{{json .title}}", p)
	if err != nil {
		t.Fatal(err)
	}
	if out != `"say \"hi\"\n<b>&"` {
		t.Fatalf("got %s", out)
	}
}

func TestJSONIndent(t *testing.T) {
	out, err := render(t, `{{json_indent (dict "a" 1)}}`, sample)
	if err != nil {
		t.Fatal(err)
	}
	if out != "{\n  \"a\": 1\n}" {
		t.Fatalf("got %q", out)
	}
}

func TestDictAndList(t *testing.T) {
	out, err := render(t, `{{json (dict "id" .id "n" (list 1 "two"))}}`, sample)
	if err != nil {
		t.Fatal(err)
	}
	if out != `{"id":"PMS-1","n":[1,"two"]}` {
		t.Fatalf("got %s", out)
	}
}

func TestDictNeedsPairs(t *testing.T) {
	if _, err := render(t, `{{dict "a"}}`, sample); err == nil || !strings.Contains(err.Error(), "pairs") {
		t.Fatalf("err = %v", err)
	}
}

func TestDictKeysAreStrings(t *testing.T) {
	if _, err := render(t, `{{dict 1 2}}`, sample); err == nil || !strings.Contains(err.Error(), "key") {
		t.Fatalf("err = %v", err)
	}
}

func TestBuiltinJSONTemplateDumpsTheIssue(t *testing.T) {
	s := mustLoad(t, "")
	out := mustRender(t, s, "json", sample)
	if !strings.HasSuffix(out, "}\n") {
		t.Fatalf("want indented JSON and a newline, got %q", out)
	}
	var got map[string]any
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	if got["id"] != "PMS-1" || got["title"] != "A" {
		t.Fatalf("got %v", got)
	}
}

func TestJSONIsATemplateYouCanName(t *testing.T) {
	s := mustLoad(t, "")
	if !s.Has("json") {
		t.Fatal("no json template")
	}
}

var list = List{
	Name:   "Triage",
	Capped: true,
	Issues: []model.Prompt{
		{Issue: model.Issue{Identifier: "PMS-1", Title: "A"}},
		{Issue: model.Issue{Identifier: "PMS-2", Title: "B"}},
	},
}

func TestRenderListGivesNameCappedAndIssues(t *testing.T) {
	s := mustLoad(t, "", Entry{Name: "t", Text: `{{.name}} {{.capped}}:{{range .issues}} {{.id}}={{.title}}{{end}}`})
	out, err := s.RenderList("t", list)
	if err != nil {
		t.Fatal(err)
	}
	if out != "Triage true: PMS-1=A PMS-2=B" {
		t.Fatalf("got %q", out)
	}
}

func TestBuiltinJSONTemplateDumpsAList(t *testing.T) {
	s := mustLoad(t, "")
	out, err := s.RenderList("json", list)
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Name   string           `json:"name"`
		Capped bool             `json:"capped"`
		Issues []map[string]any `json:"issues"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err)
	}
	if got.Name != "Triage" || !got.Capped || len(got.Issues) != 2 || got.Issues[1]["id"] != "PMS-2" {
		t.Fatalf("got %+v", got)
	}
}

func TestAListTemplateCanRenderEachIssueWithAgent(t *testing.T) {
	s := mustLoad(t, "", Entry{Name: "t", Text: `{{range .issues}}{{template "agent" .}}{{"\n---\n"}}{{end}}`})
	out, err := s.RenderList("t", list)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "Work on Linear issue PMS-1:") || !strings.Contains(out, "Work on Linear issue PMS-2:") {
		t.Fatalf("got %q", out)
	}
}

func TestEmptyListIsAnEmptyArray(t *testing.T) {
	s := mustLoad(t, "", Entry{Name: "t", Text: `{{json .issues}}`})
	out, err := s.RenderList("t", List{Name: "x"})
	if err != nil {
		t.Fatal(err)
	}
	if out != "[]" {
		t.Fatalf("got %q", out)
	}
}

func TestDataHasTheListFields(t *testing.T) {
	issue := model.Issue{
		Identifier:    "PMS-1",
		StateType:     model.StateStarted,
		Assignee:      "ada",
		Priority:      2,
		Cycle:         "Cycle 42",
		Milestone:     &model.Milestone{Name: "Beta"},
		SLABreachesAt: "2026-11-20T10:00:00.000Z",
		CreatedAt:     "2026-11-01T10:00:00.000Z",
		UpdatedAt:     "2026-11-02T10:00:00.000Z",
	}
	d := Data(model.Prompt{Issue: issue})
	want := map[string]any{
		"state_type": "started",
		"assignee":   "ada",
		"priority":   "high",
		"cycle":      "Cycle 42",
		"milestone":  "Beta",
		"sla":        "2026-11-20T10:00:00.000Z",
		"created":    "2026-11-01T10:00:00.000Z",
		"updated":    "2026-11-02T10:00:00.000Z",
	}
	for k, v := range want {
		if d[k] != v {
			t.Errorf("%s = %v, want %v", k, d[k], v)
		}
	}
}

func TestDataPriorityNamesAndNoMilestone(t *testing.T) {
	for p, name := range map[uint8]string{0: "none", 1: "urgent", 2: "high", 3: "medium", 4: "low"} {
		d := Data(model.Prompt{Issue: model.Issue{Priority: p}})
		if d["priority"] != name {
			t.Errorf("priority %d = %v", p, d["priority"])
		}
		if d["milestone"] != "" {
			t.Errorf("milestone = %v", d["milestone"])
		}
	}
}

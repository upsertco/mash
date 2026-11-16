package prompt

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/delianides/linear-tui/internal/linear"
	"github.com/delianides/linear-tui/internal/model"
)

// testdata/pms.json is a promptQuery answer and testdata/pms.txt what
// Linear's "copy context for agent" gave for the same issue, both scrubbed
// of real names. pms.txt's comment bodies are the API's: Linear rewrites
// some markdown in them on export, and ltui doesn't.

func TestAgentReproducesLinear(t *testing.T) {
	body, err := os.ReadFile("testdata/pms.json")
	if err != nil {
		t.Fatal(err)
	}
	want, err := os.ReadFile("testdata/pms.txt")
	if err != nil {
		t.Fatal(err)
	}
	p, err := linear.DecodePrompt(body)
	if err != nil {
		t.Fatal(err)
	}
	got := mustRender(t, mustLoad(t, ""), "agent", p)
	if w := strings.TrimRight(string(want), "\n"); got != w {
		t.Fatalf("agent differs from Linear's:\n%s", lineDiff(w, got))
	}
}

func TestAgentSyntheticBlocks(t *testing.T) {
	p := model.Prompt{
		Issue:     model.Issue{Identifier: "EE-1", Title: "X", Branch: "drew/ee-1-x"},
		TeamName:  "Eng",
		Relations: []model.PromptRelation{{Type: "blocks", Issues: []model.PromptIssue{{ID: "EE-2", Title: "Y", Status: "Todo"}}}},
		SubIssues: []model.PromptIssue{{ID: "EE-3", Title: "A", Status: "Todo"}, {ID: "EE-4", Title: "B", Status: "Done"}},
		Attachments: []model.PromptAttachment{
			{Title: "PR", URL: "https://github.com/o/r/pull/1", Source: "github"},
			{Title: "Doc", Subtitle: "draft", URL: "https://example.com/d", Source: "api"},
		},
	}
	want := `Work on Linear issue EE-1:

Suggested branch name: drew/ee-1-x

<issue identifier="EE-1">
<title>X</title>
<team name="Eng"/>
<issue-relations>
<blocks>
<issue-ref identifier="EE-2" title="Y"/>
</blocks>
</issue-relations>
<sub-issues>
<issue-ref identifier="EE-3" title="A" status="Todo"/>
<issue-ref identifier="EE-4" title="B" status="Done"/>
</sub-issues>
<attachments>
<attachment title="PR" url="https://github.com/o/r/pull/1" source="github"/>
<attachment title="Doc" subtitle="draft" url="https://example.com/d" source="api"/>
</attachments>
</issue>`
	if got := mustRender(t, mustLoad(t, ""), "agent", p); got != want {
		t.Fatalf("got:\n%s", lineDiff(want, got))
	}
}

func TestAgentLayerCanBeReplaced(t *testing.T) {
	p := model.Prompt{
		Issue:   model.Issue{Identifier: "EE-1", Title: "X"},
		Threads: []model.PromptThread{{ID: "t1", Comments: []model.PromptComment{{ID: "c1", Author: "Ada", Body: "hi"}}}},
	}
	s := mustLoad(t, "", Entry{Name: "mine", Text: `{{define "agent.comment"}}[{{.author}}: {{.body}}]{{end}}`})
	got := mustRender(t, s, "agent", p)
	if !strings.HasSuffix(got, `<comment-thread comment-id="t1">[Ada: hi]</comment-thread>`) {
		t.Fatalf("got:\n%s", got)
	}
}

func TestAnEmptyDefineBlanksABuiltinLayer(t *testing.T) {
	p := model.Prompt{Issue: model.Issue{Identifier: "EE-1"}, Labels: []model.PromptLabel{{Name: "Bug"}}}
	dir := configDir(t, map[string]string{"templates/tweaks.md": `{{define "agent.labels"}}{{end}}`})
	got := mustRender(t, mustLoad(t, dir), "agent", p)
	if strings.Contains(got, "<label>") || !strings.HasPrefix(got, "Work on Linear issue EE-1:") {
		t.Fatalf("got:\n%s", got)
	}
}

func TestADefinesOnlyAgentFileKeepsTheBuiltinBody(t *testing.T) {
	p := model.Prompt{Issue: model.Issue{Identifier: "EE-1"}, Labels: []model.PromptLabel{{Name: "Bug"}}}
	dir := configDir(t, map[string]string{"templates/agent.md": `{{define "agent.labels"}}{{end}}`})
	got := mustRender(t, mustLoad(t, dir), "agent", p)
	if strings.Contains(got, "<label>") || !strings.HasPrefix(got, "Work on Linear issue EE-1:") {
		t.Fatalf("got:\n%s", got)
	}
}

// lineDiff shows the first line where want and got differ, with context.
func lineDiff(want, got string) string {
	w, g := strings.Split(want, "\n"), strings.Split(got, "\n")
	for i := 0; i < max(len(w), len(g)); i++ {
		var wl, gl string
		if i < len(w) {
			wl = w[i]
		}
		if i < len(g) {
			gl = g[i]
		}
		if wl != gl || i >= len(w) || i >= len(g) {
			return fmt.Sprintf("line %d (want %d lines, got %d):\nwant: %q\ngot:  %q", i+1, len(w), len(g), wl, gl)
		}
	}
	return "(same lines)"
}

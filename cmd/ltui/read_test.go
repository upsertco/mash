package main

import (
	"bytes"
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/delianides/linear-tui/internal/config"
	"github.com/delianides/linear-tui/internal/linear"
	"github.com/delianides/linear-tui/internal/model"
)

// readClient serves show and list from fixed answers, and records the
// issues whose details were fetched.
type readClient struct {
	favs    []model.Favorite
	issues  map[model.Source]linear.IssuesResult
	prompts map[string]model.Prompt // by uuid or identifier
	fetched [][]string
}

func (c *readClient) Favorites(context.Context) ([]model.Favorite, error) { return c.favs, nil }

func (c *readClient) Issues(_ context.Context, s model.Source) (linear.IssuesResult, error) {
	res, ok := c.issues[s]
	if !ok {
		return linear.IssuesResult{}, &linear.Error{Kind: linear.ErrNotFound, Message: "Entity not found"}
	}
	return res, nil
}

func (c *readClient) Prompt(_ context.Context, id string) (model.Prompt, error) {
	p, ok := c.prompts[id]
	if !ok {
		return model.Prompt{}, &linear.Error{Kind: linear.ErrNotFound, Message: "not found"}
	}
	return p, nil
}

func (c *readClient) Prompts(_ context.Context, ids []string) ([]model.Prompt, error) {
	c.fetched = append(c.fetched, ids)
	var out []model.Prompt
	for _, id := range ids {
		if p, ok := c.prompts[id]; ok {
			out = append(out, p)
		}
	}
	return out, nil
}

func issue(uuid, id string, priority uint8, milestone string) model.Issue {
	i := model.Issue{UUID: uuid, Identifier: id, Title: "Title " + id, Priority: priority, Project: "Room Queue"}
	if milestone != "" {
		i.Milestone = &model.Milestone{Name: milestone, Order: map[string]float64{"Alpha": 1, "Beta": 2}[milestone]}
	}
	return i
}

// newReadClient knows issues u1..u3 and these sources:
// My Issues (u1), the favorite view v1 "Triage" (u1, u2, u3 in Linear's
// order u3, u1, u2), the favorite project p1 "Room Queue" slug "rq1"
// (u1 no milestone, u2 "Beta", u3 "Alpha"), and project "other".
func newReadClient() *readClient {
	u1, u2, u3 := issue("u1", "PMS-1", 4, ""), issue("u2", "PMS-2", 1, "Beta"), issue("u3", "PMS-3", 2, "Alpha")
	c := &readClient{
		favs: []model.Favorite{
			{Kind: model.FavoriteIssueView, ID: "v1", Slug: "vs1", Name: "Triage", SortOrder: 1},
			{Kind: model.FavoriteProject, ID: "p1", Slug: "rq1", Name: "Room Queue", SortOrder: 2},
		},
		issues: map[model.Source]linear.IssuesResult{
			{Kind: model.SourceMyIssues}:          {Issues: []model.Issue{u1}},
			{Kind: model.SourceView, ID: "v1"}:    {Name: "Triage", Issues: []model.Issue{u3, u1, u2}},
			{Kind: model.SourceProject, ID: "p1"}: {Name: "Room Queue", Issues: []model.Issue{u1, u2, u3}},
			{Kind: model.SourceProject, ID: "other"}: {
				Name: "Other Project", Issues: []model.Issue{u1, u2, u3}, Capped: true,
			},
		},
		prompts: map[string]model.Prompt{},
	}
	for _, i := range []model.Issue{u1, u2, u3} {
		p := model.Prompt{Issue: i}
		c.prompts[i.UUID] = p
		c.prompts[i.Identifier] = p
	}
	return c
}

// readConfig is a config with a `line` template and extra TOML.
func readConfig(t *testing.T, extra string) config.Config {
	t.Helper()
	src := extra + `
[[templates]]
name = "line"
text = "{{.name}}{{if .capped}}+{{end}}:{{range .issues}} {{.id}}{{end}}"
`
	cfg, err := config.Parse(src, "config.toml")
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

func doList(t *testing.T, c *readClient, cfg config.Config, source, tmpl string) (int, string, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := listIssues(t.Context(), c, cfg, source, tmpl, &out, &errOut)
	return code, out.String(), errOut.String()
}

func doShow(t *testing.T, c *readClient, cfg config.Config, id, tmpl string) (int, string, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := showIssue(t.Context(), c, cfg, id, tmpl, &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestParseShowAndList(t *testing.T) {
	for _, tc := range []struct {
		argv               []string
		cmd, target, templ string
	}{
		{[]string{"show", "pms-1"}, "show", "PMS-1", "json"},
		{[]string{"show", "PMS-1", "-t", "agent"}, "show", "PMS-1", "agent"},
		{[]string{"show", "--template", "agent", "https://linear.app/acme/issue/PMS-9/x"}, "show", "PMS-9", "agent"},
		{[]string{"list", "Unblocked Triage", "--template=line"}, "list", "Unblocked Triage", "line"},
		{[]string{"list", "me"}, "list", "me", "json"},
	} {
		a, bad := parseArgs(tc.argv)
		if bad != "" || a.command != tc.cmd || a.target != tc.target || a.template != tc.templ {
			t.Errorf("%v → %+v (%q)", tc.argv, a, bad)
		}
	}
}

func TestParseShowAndListMistakes(t *testing.T) {
	for _, tc := range []struct {
		argv []string
		want string
	}{
		{[]string{"show"}, "ltui: show needs an issue (like PMS-123)\n"},
		{[]string{"show", "bogus"}, "ltui: bogus isn't an issue (like PMS-123)\n"},
		{[]string{"show", "PMS-1", "PMS-2"}, "ltui: show takes one issue\n"},
		{[]string{"list"}, "ltui: list needs a tab, view or project (or me)\n"},
		{[]string{"list", "a", "b"}, "ltui: list takes one tab, view or project\n"},
		{[]string{"list", "me", "-t"}, "ltui: -t needs a template name\n"},
		{[]string{"list", "me", "--wat"}, "ltui: list doesn't take --wat\n"},
	} {
		_, bad := parseArgs(tc.argv)
		if bad != tc.want {
			t.Errorf("%v → %q, want %q", tc.argv, bad, tc.want)
		}
	}
}

func TestShowRendersTheIssueThroughTheTemplate(t *testing.T) {
	cfg := readConfig(t, "")
	code, out, errOut := doShow(t, newReadClient(), cfg, "PMS-2", "agent")
	if code != 0 || !strings.HasPrefix(out, "Work on Linear issue PMS-2:") || errOut != "" {
		t.Fatalf("code %d, out %q, err %q", code, out, errOut)
	}
}

func TestShowDefaultsToJSON(t *testing.T) {
	code, out, _ := doShow(t, newReadClient(), readConfig(t, ""), "PMS-2", "json")
	var got map[string]any
	if err := json.Unmarshal([]byte(out), &got); err != nil || code != 0 {
		t.Fatalf("code %d, %v: %q", code, err, out)
	}
	if got["id"] != "PMS-2" || got["priority"] != "urgent" || got["milestone"] != "Beta" {
		t.Fatalf("got %v", got)
	}
}

func TestShowUnknownIssue(t *testing.T) {
	code, out, errOut := doShow(t, newReadClient(), readConfig(t, ""), "PMS-9", "json")
	if code != 1 || out != "" || errOut != "ltui: no issue PMS-9 (check the id, or whether you can access it)\n" {
		t.Fatalf("code %d, out %q, err %q", code, out, errOut)
	}
}

func TestUnknownTemplateListsTheTemplates(t *testing.T) {
	code, out, errOut := doShow(t, newReadClient(), readConfig(t, ""), "PMS-1", "nope")
	if code != 2 || out != "" || errOut != "ltui: no template \"nope\"; there's agent, json, line\n" {
		t.Fatalf("code %d, out %q, err %q", code, out, errOut)
	}
}

func TestATemplateErrorIsReported(t *testing.T) {
	cfg := readConfig(t, "[[templates]]\nname = \"bad\"\ntext = \"{{.nope}}\"\n")
	code, out, errOut := doShow(t, newReadClient(), cfg, "PMS-1", "bad")
	if code != 1 || out != "" || !strings.HasPrefix(errOut, "ltui: template bad: ") {
		t.Fatalf("code %d, out %q, err %q", code, out, errOut)
	}
}

func TestListATabByNameInTheTUIsOrder(t *testing.T) {
	c := newReadClient()
	// Room Queue is a project: milestone order (Alpha, Beta, then none).
	code, out, errOut := doList(t, c, readConfig(t, ""), "room queue", "line")
	if code != 0 || out != "Room Queue: PMS-3 PMS-2 PMS-1" {
		t.Fatalf("code %d, out %q, err %q", code, out, errOut)
	}
	if want := [][]string{{"u3", "u2", "u1"}}; !reflect.DeepEqual(c.fetched, want) {
		t.Fatalf("fetched %v", c.fetched)
	}
}

func TestListFollowsTheTabsSortRule(t *testing.T) {
	cfg := readConfig(t, "[[sort]]\ntab = \"Triage\"\nby = \"priority\"\n")
	_, out, _ := doList(t, newReadClient(), cfg, "Triage", "line")
	if out != "Triage: PMS-2 PMS-3 PMS-1" {
		t.Fatalf("out %q", out)
	}
	// Without a rule, a view keeps Linear's order.
	_, out, _ = doList(t, newReadClient(), readConfig(t, ""), "Triage", "line")
	if out != "Triage: PMS-3 PMS-1 PMS-2" {
		t.Fatalf("out %q", out)
	}
}

func TestListAHiddenTab(t *testing.T) {
	cfg := readConfig(t, "hide = [\"Triage\"]\n")
	code, out, _ := doList(t, newReadClient(), cfg, "Triage", "line")
	if code != 0 || out != "Triage: PMS-3 PMS-1 PMS-2" {
		t.Fatalf("code %d, out %q", code, out)
	}
}

func TestListMeIsMyIssues(t *testing.T) {
	cfg := readConfig(t, "show_my_issues = false\n")
	code, out, _ := doList(t, newReadClient(), cfg, "me", "line")
	if code != 0 || out != "My Issues: PMS-1" {
		t.Fatalf("code %d, out %q", code, out)
	}
}

func TestListAURLOfAFavoriteUsesItsTab(t *testing.T) {
	cfg := readConfig(t, "[[sort]]\ntab = \"Room Queue\"\nby = \"priority\"\n")
	_, out, _ := doList(t, newReadClient(), cfg, "https://linear.app/acme/project/room-queue-rq1", "line")
	if out != "Room Queue: PMS-2 PMS-3 PMS-1" {
		t.Fatalf("out %q", out)
	}
}

func TestListAProjectURLThatIsntATab(t *testing.T) {
	code, out, _ := doList(t, newReadClient(), readConfig(t, ""), "https://linear.app/acme/project/other-project-other", "line")
	if code != 0 || out != "Other Project+: PMS-3 PMS-2 PMS-1" {
		t.Fatalf("code %d, out %q", code, out)
	}
}

func TestListABareIDTriesAViewThenAProject(t *testing.T) {
	code, out, _ := doList(t, newReadClient(), readConfig(t, ""), "other", "line")
	if code != 0 || out != "Other Project+: PMS-3 PMS-2 PMS-1" {
		t.Fatalf("code %d, out %q", code, out)
	}
}

func TestListSomethingUnknown(t *testing.T) {
	code, out, errOut := doList(t, newReadClient(), readConfig(t, ""), "Nope Tab", "line")
	want := "ltui: no tab, view or project \"Nope Tab\"; tabs: My Issues, Triage, Room Queue\n"
	if code != 1 || out != "" || errOut != want {
		t.Fatalf("code %d, out %q, err %q", code, out, errOut)
	}
}

func TestAnIssueTemplateOnAListSaysToLoop(t *testing.T) {
	code, _, errOut := doList(t, newReadClient(), readConfig(t, ""), "me", "agent")
	if code != 1 || !strings.Contains(errOut, `{{range .issues}}{{template "agent" .}}{{end}}`) {
		t.Fatalf("code %d, err %q", code, errOut)
	}
}

func TestListDefaultJSONHasNameCappedAndIssues(t *testing.T) {
	_, out, _ := doList(t, newReadClient(), readConfig(t, ""), "other", "json")
	var got struct {
		Name   string           `json:"name"`
		Capped bool             `json:"capped"`
		Issues []map[string]any `json:"issues"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatalf("%v: %q", err, out)
	}
	if got.Name != "Other Project" || !got.Capped || len(got.Issues) != 3 || got.Issues[0]["id"] != "PMS-3" {
		t.Fatalf("got %+v", got)
	}
}

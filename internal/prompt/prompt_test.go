package prompt

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/delianides/linear-tui/internal/model"
)

var sample = model.Prompt{Issue: model.Issue{Identifier: "PMS-1", Title: "A"}}

// configDir makes a config directory holding files (path → content).
func configDir(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for name, content := range files {
		p := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func mustLoad(t *testing.T, dir string, entries ...Entry) *Set {
	t.Helper()
	s, err := Load(dir, entries)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func mustRender(t *testing.T, s *Set, name string, p model.Prompt) string {
	t.Helper()
	out, err := s.Render(name, p)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestLoadReadsTheTemplatesDirectory(t *testing.T) {
	dir := configDir(t, map[string]string{"templates/short.md": "{{.id}}: {{.title}}"})
	s := mustLoad(t, dir)
	if !s.Has("short") {
		t.Fatalf("no short template; have %v", s.Names())
	}
	if got := mustRender(t, s, "short", sample); got != "PMS-1: A" {
		t.Fatalf("got %q", got)
	}
}

func TestNoConfigDirStillHasTheBuiltin(t *testing.T) {
	s := mustLoad(t, "")
	if !s.Has("agent") || s.Has("agent.comment") {
		t.Fatalf("names = %v", s.Names())
	}
}

func TestLoadEntriesTextAndFile(t *testing.T) {
	dir := configDir(t, map[string]string{"b.tmpl": "b {{.title}}"})
	s := mustLoad(t, dir, Entry{Name: "a", Text: "x{{.id}}"}, Entry{Name: "b", File: "b.tmpl"})
	if got := mustRender(t, s, "a", sample); got != "xPMS-1" {
		t.Fatalf("a = %q", got)
	}
	if got := mustRender(t, s, "b", sample); got != "b A" {
		t.Fatalf("b = %q", got)
	}
}

func TestEntryNeedsTextOrFileNotBoth(t *testing.T) {
	for _, e := range []Entry{{Name: "x"}, {Name: "x", Text: "t", File: "f"}} {
		if _, err := Load("", []Entry{e}); err == nil || !strings.Contains(err.Error(), `"x"`) {
			t.Fatalf("%+v: err = %v", e, err)
		}
	}
}

func TestBadEntryName(t *testing.T) {
	if _, err := Load("", []Entry{{Name: "Has Space", Text: "x"}}); err == nil {
		t.Fatal("no error")
	}
}

func TestUserTemplateReplacesABuiltinLayer(t *testing.T) {
	s := mustLoad(t, "", Entry{Name: "mine", Text: `{{define "agent"}}custom{{end}}{{template "agent" .}}`})
	if got := mustRender(t, s, "mine", sample); got != "custom" {
		t.Fatalf("got %q", got)
	}
	if got := mustRender(t, s, "agent", sample); got != "custom" {
		t.Fatalf("agent = %q", got)
	}
}

func TestTemplatesCanUseEachOther(t *testing.T) {
	dir := configDir(t, map[string]string{"templates/parts.md": `{{define "head"}}# {{.id}}{{end}}`})
	s := mustLoad(t, dir, Entry{Name: "full", Text: `{{template "head" .}} {{.title}}`})
	if got := mustRender(t, s, "full", sample); got != "# PMS-1 A" {
		t.Fatalf("got %q", got)
	}
}

func TestTwoUserSourcesDefiningTheSameNameIsAnError(t *testing.T) {
	dir := configDir(t, map[string]string{"templates/x.md": `{{define "part"}}a{{end}}`})
	_, err := Load(dir, []Entry{{Name: "y", Text: `{{define "part"}}b{{end}}`}})
	if err == nil {
		t.Fatal("no error")
	}
	for _, want := range []string{`"part"`, "x.md", `[[templates]] "y"`} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("err = %v; want it to mention %s", err, want)
		}
	}
	// A file and an entry with the same name, too.
	dir = configDir(t, map[string]string{"templates/same.md": "a"})
	if _, err := Load(dir, []Entry{{Name: "same", Text: "b"}}); err == nil {
		t.Fatal("no error for two templates named same")
	}
}

func TestFileFunctionReadsRelativeToTheTemplatesDir(t *testing.T) {
	dir := configDir(t, map[string]string{"templates/rules.txt": "be kind"})
	s := mustLoad(t, dir,
		Entry{Name: "r", Text: `{{file "rules.txt"}}`},
		Entry{Name: "abs", Text: `{{file "` + filepath.Join(dir, "templates", "rules.txt") + `"}}`},
		Entry{Name: "missing", Text: `{{file "nope.txt"}}`})
	if got := mustRender(t, s, "r", sample); got != "be kind" {
		t.Fatalf("r = %q", got)
	}
	if got := mustRender(t, s, "abs", sample); got != "be kind" {
		t.Fatalf("abs = %q", got)
	}
	if _, err := s.Render("missing", sample); err == nil {
		t.Fatal("no error for a missing file")
	}
}

func TestFileFunctionReadsAtRenderTime(t *testing.T) {
	dir := configDir(t, map[string]string{"templates/rules.txt": "old"})
	s := mustLoad(t, dir, Entry{Name: "r", Text: `{{file "rules.txt"}}`})
	if err := os.WriteFile(filepath.Join(dir, "templates", "rules.txt"), []byte("new"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got := mustRender(t, s, "r", sample); got != "new" {
		t.Fatalf("got %q", got)
	}
}

func TestMissingKeyIsAnError(t *testing.T) {
	s := mustLoad(t, "", Entry{Name: "typo", Text: "{{.titel}}"})
	_, err := s.Render("typo", sample)
	if err == nil || !strings.Contains(err.Error(), "titel") {
		t.Fatalf("err = %v", err)
	}
}

func TestAttrEscapes(t *testing.T) {
	s := mustLoad(t, "", Entry{Name: "a", Text: `{{attr "a\"<b>&"}}`})
	if got := mustRender(t, s, "a", sample); got != "a&quot;&lt;b&gt;&amp;" {
		t.Fatalf("got %q", got)
	}
}

func TestBadTemplateNameInDirectory(t *testing.T) {
	dir := configDir(t, map[string]string{"templates/Bad Name.md": "x"})
	_, err := Load(dir, nil)
	if err == nil || !strings.Contains(err.Error(), "Bad Name.md") {
		t.Fatalf("err = %v", err)
	}
}

func TestParseErrorNamesTheSource(t *testing.T) {
	dir := configDir(t, map[string]string{"templates/broken.md": "{{.id"})
	_, err := Load(dir, nil)
	if err == nil || !strings.Contains(err.Error(), "broken.md") {
		t.Fatalf("err = %v", err)
	}
}

// Fragments for {{file}} go in a subfolder, so markdown with "{{" in it
// can't stop ltui from starting.
func TestFragmentsInASubfolderAreNotTemplates(t *testing.T) {
	dir := configDir(t, map[string]string{"templates/parts/rules.md": "use {{ handlebars }}"})
	s := mustLoad(t, dir, Entry{Name: "r", Text: `{{file "parts/rules.md"}}`})
	if s.Has("rules") {
		t.Fatal("a fragment became a template")
	}
	if got := mustRender(t, s, "r", sample); got != "use {{ handlebars }}" {
		t.Fatalf("got %q", got)
	}
}

func TestOtherFilesInTheTemplatesDirAreNotTemplates(t *testing.T) {
	dir := configDir(t, map[string]string{"templates/rules.txt": "{{ not a template"})
	s := mustLoad(t, dir)
	if s.Has("rules") {
		t.Fatal("a .txt file became a template")
	}
}

func TestDataInlineRule(t *testing.T) {
	one := model.PromptComment{ID: "c", Body: "single line"}
	multi := model.PromptComment{ID: "m", Body: "two\nlines"}
	p := model.Prompt{Threads: []model.PromptThread{
		{ID: "a", Comments: []model.PromptComment{one}},
		{ID: "b", Comments: []model.PromptComment{one, one}},
		{ID: "c", Comments: []model.PromptComment{multi}},
	}}
	threads := Data(p)["threads"].([]map[string]any)
	for i, want := range []bool{true, false, false} {
		if threads[i]["inline"] != want {
			t.Fatalf("thread %d inline = %v", i, threads[i]["inline"])
		}
		for _, c := range threads[i]["comments"].([]map[string]any) {
			if c["inline"] != want {
				t.Fatalf("thread %d comment inline = %v", i, c["inline"])
			}
		}
	}
}

func TestDataKeys(t *testing.T) {
	d := Data(model.Prompt{Issue: model.Issue{Identifier: "PMS-1", Team: "PMS", Status: "Todo"}, TeamName: "PMS Engineering"})
	for _, k := range []string{"id", "uuid", "title", "url", "branch", "team", "team_name", "project", "status",
		"description", "labels", "relations", "sub_issues", "attachments", "threads"} {
		if _, ok := d[k]; !ok {
			t.Fatalf("no key %q", k)
		}
	}
	if d["team"] != "PMS" || d["team_name"] != "PMS Engineering" || d["status"] != "Todo" {
		t.Fatalf("data = %v", d)
	}
}

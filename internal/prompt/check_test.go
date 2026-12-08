package prompt

import (
	"fmt"
	"reflect"
	"strings"
	"testing"
)

// checkOne is the one problem Check finds in the template text, failing
// the test when it finds none or several.
func checkOne(t *testing.T, text string) Problem {
	t.Helper()
	got := mustLoad(t, "", Entry{Name: "t", Text: text}).Check()
	if len(got) != 1 {
		t.Fatalf("%s: %d problems, want 1: %v", text, len(got), got)
	}
	return got[0]
}

func TestCheckFindsANameThatDoesNotExist(t *testing.T) {
	dir := configDir(t, map[string]string{"templates/typo.md": "{{.id}}: {{.titel}}"})
	got := mustLoad(t, dir).Check()
	if len(got) != 1 {
		t.Fatalf("problems = %v", got)
	}
	p := got[0]
	if p.Name != "typo" || !strings.Contains(p.Source, "typo.md") || !strings.Contains(p.Err.Error(), "titel") {
		t.Fatalf("problem = %+v", p)
	}
}

// A mistake inside a list is only met when the list has something in it,
// so the made-up issue has to fill every one.
func TestCheckFindsAMistakeInsideEachList(t *testing.T) {
	for _, text := range []string{
		`{{range .labels}}{{.nope}}{{end}}`,
		`{{range .relations}}{{.nope}}{{end}}`,
		`{{range .relations}}{{range .issues}}{{.nope}}{{end}}{{end}}`,
		`{{range .sub_issues}}{{.nope}}{{end}}`,
		`{{range .attachments}}{{.nope}}{{end}}`,
		`{{range .threads}}{{.nope}}{{end}}`,
		`{{range .threads}}{{range .comments}}{{.nope}}{{end}}{{end}}`,
		`{{with .project_info}}{{.nope}}{{end}}`,
		`{{with .project_info}}{{range .milestones}}{{.nope}}{{end}}{{end}}`,
		`{{with .milestone_info}}{{.nope}}{{end}}`,
	} {
		if p := checkOne(t, text); !strings.Contains(p.Err.Error(), "nope") {
			t.Errorf("%s: problem = %v", text, p.Err)
		}
	}
}

// emptyPlaces is where v, what a template sees, has nothing for a template
// to meet: an empty list or a missing value.
func emptyPlaces(path string, v any) []string {
	rv := reflect.ValueOf(v)
	switch {
	case v == nil:
		return []string{path}
	case rv.Kind() == reflect.Slice:
		if rv.Len() == 0 {
			return []string{path}
		}
		var out []string
		for i := range rv.Len() {
			out = append(out, emptyPlaces(fmt.Sprintf("%s[%d]", path, i), rv.Index(i).Interface())...)
		}
		return out
	case rv.Kind() == reflect.Map:
		var out []string
		for _, k := range rv.MapKeys() {
			out = append(out, emptyPlaces(path+"."+k.String(), rv.MapIndex(k).Interface())...)
		}
		return out
	}
	return nil
}

// Whatever Data gains later, the made-up issue has to fill it, or Check
// stops seeing mistakes there.
func TestTheMadeUpIssueLeavesNothingEmpty(t *testing.T) {
	if empty := emptyPlaces("", Data(madeUpIssue())); len(empty) != 0 {
		t.Fatalf("the made-up issue has nothing at %v", empty)
	}
}

func TestCheckFindsAProjectUsedWithoutAskingWhetherThereIsOne(t *testing.T) {
	p := checkOne(t, `{{.project_info.name}}`)
	if !strings.Contains(p.Err.Error(), "no project") {
		t.Fatalf("problem = %v; want it to say the issue has no project", p.Err)
	}
}

func TestCheckPassesATemplateThatAsksFirst(t *testing.T) {
	s := mustLoad(t, "", Entry{Name: "t", Text: `{{with .project_info}}{{.name}}{{end}}{{range .labels}}{{.name}}{{end}}`})
	if got := s.Check(); len(got) != 0 {
		t.Fatalf("problems = %v", got)
	}
}

func TestCheckPassesTheBuiltins(t *testing.T) {
	if got := mustLoad(t, "").Check(); len(got) != 0 {
		t.Fatalf("problems = %v", got)
	}
}

func TestCheckPassesATemplateForAList(t *testing.T) {
	s := mustLoad(t, "", Entry{Name: "t", Text: `{{.name}}{{if .capped}}+{{end}}{{range .issues}} {{.id}}{{end}}`})
	if got := s.Check(); len(got) != 0 {
		t.Fatalf("problems = %v", got)
	}
}

// A list template fails on one issue for want of .issues, which isn't its
// mistake. The mistake to report is the one it makes on a list.
func TestCheckReportsAListTemplatesOwnMistake(t *testing.T) {
	p := checkOne(t, `{{range .issues}}{{.titel}}{{end}}`)
	if !strings.Contains(p.Err.Error(), "titel") {
		t.Fatalf("problem = %v", p.Err)
	}
}

// The template that fails is "whole", but the line to fix is in parts.md.
func TestCheckSaysWhichFileALayersMistakeIsIn(t *testing.T) {
	dir := configDir(t, map[string]string{
		"templates/whole.md": `{{template "part" .}}`,
		"templates/parts.md": `{{define "part"}}{{.titel}}{{end}}`,
	})
	var whole []Problem
	for _, p := range mustLoad(t, dir).Check() {
		if p.Name == "whole" {
			whole = append(whole, p)
		}
	}
	if len(whole) != 1 || !strings.HasSuffix(whole[0].Source, "parts.md") {
		t.Fatalf("problems for whole = %+v", whole)
	}
}

// Load already reported it, and it can't be rendered to look for more.
func TestCheckLeavesOutATemplateThatDidNotLoad(t *testing.T) {
	s := mustLoad(t, "", Entry{Name: "broken", Text: "{{.id"}, Entry{Name: "fine", Text: "{{.id}}"})
	if got := s.Check(); len(got) != 0 {
		t.Fatalf("problems = %v", got)
	}
}

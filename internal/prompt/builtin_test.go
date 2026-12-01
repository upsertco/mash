package prompt

import (
	"os"
	"strings"
	"testing"

	"github.com/upsertco/mash/internal/linear"
	"github.com/upsertco/mash/internal/model"
)

// fullPrompt is an issue with every part the agent template writes.
func fullPrompt(t *testing.T) model.Prompt {
	t.Helper()
	body, err := os.ReadFile("testdata/pms.json")
	if err != nil {
		t.Fatal(err)
	}
	p, err := linear.DecodePrompt(body)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestTheBuiltinTemplatesAreAgentAndJSON(t *testing.T) {
	if got := strings.Join(BuiltinNames(), " "); got != "agent json" {
		t.Fatalf("got %q", got)
	}
	for _, name := range BuiltinNames() {
		text, ok := Builtin(name)
		if !ok || !strings.Contains(text, "mash --print-template "+name) {
			t.Errorf("%s: its source doesn't say how it was printed (%v)", name, ok)
		}
	}
	for _, name := range []string{"nope", "agent.issue", "../prompt", ""} {
		if _, ok := Builtin(name); ok {
			t.Errorf("%q is not a built-in template", name)
		}
	}
}

// What --print-template prints is meant to be saved in templates/, so a
// built-in's source has to load as a user's file and render the same.
func TestABuiltinSavedAsAUsersTemplateRendersTheSame(t *testing.T) {
	p := fullPrompt(t)
	builtins := mustLoad(t, "")
	for _, name := range BuiltinNames() {
		text, _ := Builtin(name)
		want := mustRender(t, builtins, name, p)

		own := mustLoad(t, configDir(t, map[string]string{"templates/" + name + ".md": text}))
		if got := mustRender(t, own, name, p); got != want {
			t.Errorf("%s saved under its own name:\n%s", name, lineDiff(want, got))
		}

		other := mustLoad(t, configDir(t, map[string]string{"templates/mine.md": text}))
		if got := mustRender(t, other, "mine", p); got != want {
			t.Errorf("%s saved as mine:\n%s", name, lineDiff(want, got))
		}
		if got := mustRender(t, other, name, p); got != want {
			t.Errorf("%s, with a copy saved as mine:\n%s", name, lineDiff(want, got))
		}
	}
}

func TestASavedAgentWithItsTextDeletedUsesTheBuiltinText(t *testing.T) {
	text, _ := Builtin("agent")
	_, layers, found := strings.Cut(text, `{{- define "agent.issue" -}}`)
	if !found {
		t.Fatal("the agent template has no agent.issue layer")
	}
	layers = `{{- define "agent.issue" -}}` + strings.ReplaceAll(layers, "title>", "name>")
	p := fullPrompt(t)
	got := mustRender(t, mustLoad(t, configDir(t, map[string]string{"templates/agent.md": layers})), "agent", p)
	if !strings.HasPrefix(got, "Work on Linear issue ") || !strings.Contains(got, "<name>") || strings.Contains(got, "<title>") {
		t.Fatalf("got:\n%s", got)
	}
}

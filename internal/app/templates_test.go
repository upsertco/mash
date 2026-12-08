package app

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/upsertco/mash/internal/model"
)

// templateRun loads issue 7 with cfg's extra TOML and the given template
// data, then runs the action slug to the end.
func templateRun(t *testing.T, extra, slug string, p model.Prompt) *harness {
	t.Helper()
	h := loaded(t, testConfig(t, extra), issue(7, "A"))
	h.client.prompts = map[string]model.Prompt{"u7": p}
	h.m.startAction(slug)
	h.run(h.m.flush())
	return h
}

func readOut(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("%v; status %q", err, "")
	}
	return string(b)
}

var prompt7 = model.Prompt{Issue: issue(7, "A"), TeamName: "PMS Engineering"}

func TestATemplateActionWritesTheRenderedPrompt(t *testing.T) {
	out := filepath.Join(t.TempDir(), "out")
	h := templateRun(t, `
[[templates]]
name = "t"
text = "{{.id}} {{.team_name}}"

[[actions]]
slug = "note"
command = "printf %s {{template.t}} > `+out+`"
`, "note", prompt7)
	h.wantStatus("✓ note")
	if got := readOut(t, out); got != "PMS-7 PMS Engineering" {
		t.Fatalf("wrote %q", got)
	}
	if !slices.Contains(h.client.calls, "Prompt u7") {
		t.Fatalf("calls = %v", h.client.calls)
	}
}

func TestTemplateTextIsShellQuoted(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "out")
	body := "it's $(touch " + filepath.Join(dir, "BAD") + ") `touch " + filepath.Join(dir, "BAD2") + "` }} {{"
	p := prompt7
	p.Threads = []model.PromptThread{{ID: "c1", Comments: []model.PromptComment{{ID: "c1", Body: body}}}}
	h := templateRun(t, `
[[templates]]
name = "t"
text = "{{range .threads}}{{range .comments}}{{.body}}{{end}}{{end}}"

[[actions]]
slug = "note"
command = "printf %s {{template.t}} > `+out+`"
`, "note", p)
	h.wantStatus("✓ note")
	if got := readOut(t, out); got != body {
		t.Fatalf("wrote %q", got)
	}
	for _, f := range []string{"BAD", "BAD2"} {
		if _, err := os.Stat(filepath.Join(dir, f)); err == nil {
			t.Fatalf("the comment ran a command (%s exists)", f)
		}
	}
}

func TestTheTemplateIsAlsoInTheEnvironment(t *testing.T) {
	out := filepath.Join(t.TempDir(), "out")
	h := templateRun(t, `
[[templates]]
name = "my-t"
text = "{{.title}}"

[[actions]]
slug = "note"
command = ": {{template.my-t}}; printf %s \"$LINEAR_TEMPLATE_MY_T\" > `+out+`"
`, "note", prompt7)
	h.wantStatus("✓ note")
	if got := readOut(t, out); got != "A" {
		t.Fatalf("wrote %q", got)
	}
}

func TestActionsWithoutTemplatesDontFetch(t *testing.T) {
	out := filepath.Join(t.TempDir(), "out")
	h := templateRun(t, `
[[actions]]
slug = "note"
command = "printf %s {{id}} > `+out+`"
`, "note", prompt7)
	h.wantStatus("✓ note")
	for _, c := range h.client.calls {
		if strings.HasPrefix(c, "Prompt") {
			t.Fatalf("fetched: %v", h.client.calls)
		}
	}
}

func TestATemplateErrorFailsTheAction(t *testing.T) {
	out := filepath.Join(t.TempDir(), "out")
	h := templateRun(t, `
[[templates]]
name = "t"
text = "{{.titel}}"

[[actions]]
slug = "note"
command = "printf %s {{template.t}} > `+out+`"
`, "note", prompt7)
	if s := h.m.status.Text; !strings.HasPrefix(s, "✗ note: template t:") || !strings.Contains(s, "titel") {
		t.Fatalf("status = %q", s)
	}
	if _, err := os.Stat(out); err == nil {
		t.Fatal("the command ran")
	}
}

// noPromptFetch fails the test if the issue was fetched for its templates.
func noPromptFetch(t *testing.T, h *harness) {
	t.Helper()
	for _, c := range h.client.calls {
		if strings.HasPrefix(c, "Prompt") {
			t.Fatalf("fetched the issue for a template that can't render: %v", h.client.calls)
		}
	}
}

func TestAnActionWhoseTemplateDidNotLoadSaysWhyAndRunsNothing(t *testing.T) {
	out := filepath.Join(t.TempDir(), "out")
	h := templateRun(t, `
[[templates]]
name = "t"
text = "{{.id"

[[actions]]
slug = "note"
command = "printf %s {{template.t}} > `+out+`"
`, "note", prompt7)
	if s := h.m.status.Text; !strings.HasPrefix(s, "✗ note: ") || !strings.Contains(s, `[[templates]] "t"`) {
		t.Fatalf("status = %q", s)
	}
	if _, err := os.Stat(out); err == nil {
		t.Fatal("the command ran")
	}
	noPromptFetch(t, h)
}

func TestAnActionNamingATemplateThereIsNoneOfSaysSoAndRunsNothing(t *testing.T) {
	out := filepath.Join(t.TempDir(), "out")
	h := templateRun(t, `
[[actions]]
slug = "note"
command = "printf %s {{template.nope}} > `+out+`"
`, "note", prompt7)
	if s := h.m.status.Text; !strings.HasPrefix(s, `✗ note: no template "nope"`) {
		t.Fatalf("status = %q", s)
	}
	if _, err := os.Stat(out); err == nil {
		t.Fatal("the command ran")
	}
	noPromptFetch(t, h)
}

// One broken template leaves an action that uses another working.
func TestABrokenTemplateLeavesOtherActionsWorking(t *testing.T) {
	out := filepath.Join(t.TempDir(), "out")
	h := templateRun(t, `
[[templates]]
name = "broken"
text = "{{.id"

[[templates]]
name = "fine"
text = "{{.id}}"

[[actions]]
slug = "note"
command = "printf %s {{template.fine}} > `+out+`"
`, "note", prompt7)
	h.wantStatus("✓ note")
	if got := readOut(t, out); got != "PMS-7" {
		t.Fatalf("wrote %q", got)
	}
}

func TestStartingWithTemplateProblemsSaysHowToSeeThem(t *testing.T) {
	one := "[[templates]]\nname = \"a\"\ntext = \"{{.id\"\n"
	h := loaded(t, testConfig(t, one), issue(7, "A"))
	h.wantStatus(`✗ 1 template problem: run "mash check" to see it`)
	// On the screen, with the list it didn't stop from loading.
	h.wantScreen(`1 template problem: run "mash check" to see it`)
	h.wantScreen("PMS-7")

	two := one + "\n[[actions]]\nslug = \"note\"\ncommand = \"echo {{template.nope}}\"\n"
	h = loaded(t, testConfig(t, two), issue(7, "A"))
	h.wantStatus(`✗ 2 template problems: run "mash check" to see them`)
}

func TestStartingWithSoundTemplatesSaysNothing(t *testing.T) {
	h := loaded(t, testConfig(t, ""), issue(7, "A"))
	h.wantStatus("")
}

func TestAPromptFetchErrorFailsTheAction(t *testing.T) {
	out := filepath.Join(t.TempDir(), "out")
	h := loaded(t, testConfig(t, `
[[actions]]
slug = "note"
command = "printf %s {{template.agent}} > `+out+`"
`), issue(7, "A"))
	h.client.promptErr = errors.New("network down")
	h.m.startAction("note")
	h.run(h.m.flush())
	h.wantStatus("✗ note: couldn't load PMS-7 for its templates: network down")
	if _, err := os.Stat(out); err == nil {
		t.Fatal("the command ran")
	}
}

func TestTemplatesAreFetchedAfterTheUpdate(t *testing.T) {
	out := filepath.Join(t.TempDir(), "out")
	h := loaded(t, testConfig(t, `
[[templates]]
name = "t"
text = "{{.status}}"

[[actions]]
slug = "block-and-note"
confirm = false
steps = [{ status = "Blocked" }, { run = "printf %s {{template.t}} > `+out+`" }]
`), issue(7, "A"))
	h.client.now = model.IssueNow{TeamID: "pms", TeamKey: "PMS", StateID: "s-triage", StateName: "Triage", StateType: model.StateTriage}
	blocked := issue(7, "A")
	blocked.Status = "Blocked"
	h.client.prompts = map[string]model.Prompt{"u7": {Issue: blocked}}
	h.m.startAction("block-and-note")
	h.run(h.m.flush())
	if !strings.HasPrefix(h.m.status.Text, "✓ block-and-note") {
		t.Fatalf("status = %q; calls %v", h.m.status.Text, h.client.calls)
	}
	apply, fetch := slices.Index(h.client.calls, "Apply"), slices.Index(h.client.calls, "Prompt u7")
	if apply < 0 || fetch < apply {
		t.Fatalf("calls = %v", h.client.calls)
	}
	if got := readOut(t, out); got != "Blocked" {
		t.Fatalf("wrote %q", got)
	}
}

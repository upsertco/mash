package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTemplatesInlineAndUsedByAnAction(t *testing.T) {
	cfg := parseOK(t, `
[[templates]]
name = "t"
text = "{{.id}}"

[[actions]]
slug = "say"
command = "echo {{template.t}}"
`)
	if !cfg.Templates.Has("t") {
		t.Fatalf("templates = %v", cfg.Templates.Names())
	}
}

func TestBuiltinAgentNeedsNoConfig(t *testing.T) {
	cfg := parseOK(t, `
[[actions]]
slug = "copy-prompt"
steps = [{ run = "printf %s {{template.agent}} | pbcopy" }]
`)
	if !cfg.Templates.Has("agent") {
		t.Fatal("no agent template")
	}
}

// problems is each of the config's problems as one line.
func problems(cfg Config) []string {
	out := make([]string, len(cfg.Problems))
	for i, p := range cfg.Problems {
		out[i] = p.Source + ": " + p.Err.Error()
	}
	return out
}

// A template being wrong shouldn't lock you out of mash: the config
// loads, and says what is wrong.
func TestAnActionNamingATemplateThereIsNoneOfIsAProblemNotAnError(t *testing.T) {
	for _, src := range []string{
		"[[actions]]\nslug = \"say\"\ncommand = \"echo {{template.nope}}\"\n",
		"[[actions]]\nslug = \"say\"\nsteps = [{ run = \"echo {{template.nope}}\" }]\n",
	} {
		cfg := parseOK(t, src)
		got := problems(cfg)
		if len(got) != 1 || !strings.Contains(got[0], `action "say"`) || !strings.Contains(got[0], "no template of that name; there's agent, json") {
			t.Fatalf("%s\nproblems = %q", src, got)
		}
		if cfg.Problems[0].Name != "nope" {
			t.Fatalf("problem = %+v", cfg.Problems[0])
		}
	}
}

func TestATemplateThatDoesNotParseIsAProblemNotAnError(t *testing.T) {
	cfg := parseOK(t, `
[[templates]]
name = "t"
text = "{{.id"

[[actions]]
slug = "say"
command = "echo {{template.t}}"
`)
	// One problem: the template's. The action names a template that is
	// there, so it has nothing of its own to report.
	got := problems(cfg)
	if len(got) != 1 || !strings.Contains(got[0], `[[templates]] "t"`) {
		t.Fatalf("problems = %q", got)
	}
	if slugs(cfg.Actions)[0] != "say" {
		t.Fatalf("actions = %v", slugs(cfg.Actions))
	}
}

func TestAConfigWithSoundTemplatesHasNoProblems(t *testing.T) {
	cfg := parseOK(t, "[[templates]]\nname = \"t\"\ntext = \"{{.id}}\"\n\n[[actions]]\nslug = \"say\"\ncommand = \"echo {{template.t}}\"\n")
	if len(cfg.Problems) != 0 {
		t.Fatalf("problems = %q", problems(cfg))
	}
}

func TestTemplateNeedsTextOrFile(t *testing.T) {
	expectErr(t, `
[[templates]]
name = "t"
`, "exactly one of text or file")
}

func TestLoadReadsTemplatesBesideTheConfig(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "templates"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "templates", "x.md"), []byte("{{.title}}"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "y.tmpl"), []byte("{{.id}}"), 0o644); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "config.toml")
	src := `
[[templates]]
name = "y"
file = "y.tmpl"

[[actions]]
slug = "say"
command = "echo {{template.x}} {{template.y}}"
`
	if err := os.WriteFile(path, []byte(src), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if !cfg.Templates.Has("x") || !cfg.Templates.Has("y") {
		t.Fatalf("templates = %v", cfg.Templates.Names())
	}
}

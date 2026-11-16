package config

import (
	"os"
	"path/filepath"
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

func TestActionNamingAnUnknownTemplate(t *testing.T) {
	expectErr(t, `
[[actions]]
slug = "say"
command = "echo {{template.nope}}"
`, `action "say": no template "nope"`)
	expectErr(t, `
[[actions]]
slug = "say"
steps = [{ run = "echo {{template.nope}}" }]
`, `no template "nope"`)
}

func TestTemplateParseErrorIsAConfigError(t *testing.T) {
	expectErr(t, `
[[templates]]
name = "t"
text = "{{.id"
`, `[[templates]] "t"`)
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

package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/upsertco/mash/internal/config"
	"github.com/upsertco/mash/internal/linear"
)

// configHome makes a config directory holding files (path under mash/ →
// content), points mash at it, and is the mash directory.
func configHome(t *testing.T, files map[string]string) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", home)
	dir := filepath.Join(home, "mash")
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

// check runs `mash check` with no API key: it must not need one.
func check(t *testing.T) (code int, stdout, stderr string) {
	t.Helper()
	return runWith(t, nil, "check")
}

func wantAll(t *testing.T, text string, wants ...string) {
	t.Helper()
	for _, want := range wants {
		if !strings.Contains(text, want) {
			t.Fatalf("no %q in:\n%s", want, text)
		}
	}
}

func TestCheckPassesSoundTemplatesWithoutAnAPIKey(t *testing.T) {
	dir := configHome(t, map[string]string{
		"config.toml":       "[[actions]]\nslug = \"note\"\ncommand = \"echo {{template.fine}}\"\n",
		"templates/fine.md": "{{.id}}: {{.title}}{{range .labels}} {{.name}}{{end}}",
	})
	code, out, errOut := check(t)
	if code != 0 || errOut != "" {
		t.Fatalf("code %d, stderr %q, out %q", code, errOut, out)
	}
	wantAll(t, out, "no problems", filepath.Join(dir, "config.toml"), "agent, fine, json")
}

func TestCheckPassesWithNoConfigAtAll(t *testing.T) {
	configHome(t, nil)
	if code, out, errOut := check(t); code != 0 || errOut != "" || !strings.Contains(out, "no problems") {
		t.Fatalf("code %d, stderr %q, out %q", code, errOut, out)
	}
}

func TestCheckReportsATemplateThatDoesNotLoad(t *testing.T) {
	dir := configHome(t, map[string]string{"templates/broken.md": "{{.id", "templates/fine.md": "fine"})
	code, out, _ := check(t)
	if code != 1 {
		t.Fatalf("code %d, out %q", code, out)
	}
	wantAll(t, out, "1 template problem", filepath.Join(dir, "templates", "broken.md"), "template broken:", "unclosed action")
}

func TestCheckReportsANameMashDoesNotProvide(t *testing.T) {
	dir := configHome(t, map[string]string{"templates/typo.md": "{{.id}}\n{{.titel}}"})
	code, out, _ := check(t)
	if code != 1 {
		t.Fatalf("code %d, out %q", code, out)
	}
	// Where, what, and what to do about it.
	wantAll(t, out, filepath.Join(dir, "templates", "typo.md"), "typo:2:", `<.titel>`, "mash show")
}

func TestCheckReportsWhatAnIssueWithNoProjectWouldBreak(t *testing.T) {
	configHome(t, map[string]string{"templates/proj.md": "{{.project_info.name}}"})
	code, out, _ := check(t)
	if code != 1 {
		t.Fatalf("code %d, out %q", code, out)
	}
	wantAll(t, out, "no project", "{{with")
}

func TestCheckReportsAnActionNamingNoTemplate(t *testing.T) {
	configHome(t, map[string]string{"config.toml": "[[actions]]\nslug = \"note\"\ncommand = \"echo {{template.nope}}\"\n"})
	code, out, _ := check(t)
	if code != 1 {
		t.Fatalf("code %d, out %q", code, out)
	}
	wantAll(t, out, `action "note"`, "template nope:", "agent, json")
}

func TestCheckCountsEveryProblem(t *testing.T) {
	configHome(t, map[string]string{"templates/broken.md": "{{.id", "templates/typo.md": "{{.titel}}"})
	code, out, _ := check(t)
	if code != 1 {
		t.Fatalf("code %d, out %q", code, out)
	}
	wantAll(t, out, "2 template problems", "broken.md", "typo.md")
}

func TestCheckReportsAConfigThatDoesNotLoad(t *testing.T) {
	configHome(t, map[string]string{"config.toml": "acions = []\n"})
	code, out, errOut := check(t)
	if code != 1 || out != "" || !strings.Contains(errOut, "config error") || !strings.Contains(errOut, "acions") {
		t.Fatalf("code %d, out %q, stderr %q", code, out, errOut)
	}
}

func TestCheckTakesNoArguments(t *testing.T) {
	code, out, errOut := runWith(t, nil, "check", "superpowers")
	if code != 2 || out != "" || errOut != "mash: check takes no arguments: it checks the config and every template\n" {
		t.Fatalf("code %d, out %q, stderr %q", code, out, errOut)
	}
	if code, out, _ := runWith(t, nil, "check", "--help"); code != 0 || out != usage {
		t.Fatalf("check --help: code %d, out %q", code, out)
	}
}

// A template being wrong used to be a config error, which stopped mash
// from starting at all.
func TestMashStartsWithATemplateThatDoesNotLoad(t *testing.T) {
	configHome(t, map[string]string{"templates/broken.md": "{{.id"})
	started := 0
	var problems int
	tui := func(_ *linear.Client, cfg config.Config, _ string, _ []string) error {
		started++
		problems = len(cfg.Problems)
		return nil
	}
	var out, errOut bytes.Buffer
	env := map[string]string{"LINEAR_API_KEY": "lin_api_made_up"}
	code := run(nil, &out, &errOut, func(k string) string { return env[k] }, tui)
	if code != 0 || started != 1 || problems != 1 || errOut.String() != "" {
		t.Fatalf("code %d, started %d, problems %d, stderr %q", code, started, problems, errOut.String())
	}
}

func TestShowAndListWithATemplateThatDidNotLoadSayWhy(t *testing.T) {
	cfg := readConfig(t, "[[templates]]\nname = \"bad\"\ntext = \"{{.id\"\n")
	want := "mash: template bad can't be used: [[templates]] \"bad\": "

	code, out, errOut := doShow(t, newReadClient(), cfg, "PMS-1", "bad")
	if code != 1 || out != "" || !strings.HasPrefix(errOut, want) || !strings.Contains(errOut, "mash check") {
		t.Fatalf("show: code %d, out %q, err %q", code, out, errOut)
	}
	c := newReadClient()
	code, out, errOut = doList(t, c, cfg, "me", "bad")
	if code != 1 || out != "" || !strings.HasPrefix(errOut, want) {
		t.Fatalf("list: code %d, out %q, err %q", code, out, errOut)
	}
	if len(c.fetched) != 0 {
		t.Fatalf("list fetched issues for a template that can't render: %v", c.fetched)
	}
}

func TestShowWithAnotherTemplateWorksWhileOneIsBroken(t *testing.T) {
	cfg := readConfig(t, "[[templates]]\nname = \"bad\"\ntext = \"{{.id\"\n\n[[templates]]\nname = \"id\"\ntext = \"{{.id}}\"\n")
	code, out, errOut := doShow(t, newReadClient(), cfg, "PMS-1", "id")
	if code != 0 || out != "PMS-1" || errOut != "" {
		t.Fatalf("code %d, out %q, err %q", code, out, errOut)
	}
}

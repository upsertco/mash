package main

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/upsertco/mash/internal/config"
	"github.com/upsertco/mash/internal/linear"
	"github.com/upsertco/mash/internal/model"
	"github.com/upsertco/mash/internal/prompt"
)

func TestSampleConfigParses(t *testing.T) {
	if _, err := config.Parse(config.Sample, "config.example.toml"); err != nil {
		t.Fatal(err)
	}
}

func noTUI(t *testing.T) tuiFunc {
	return func(*linear.Client, config.Config, string, []string) error {
		t.Fatal("the TUI started")
		return nil
	}
}

func runWith(t *testing.T, env map[string]string, argv ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code = run(argv, &out, &errOut, func(k string) string { return env[k] }, noTUI(t))
	return code, out.String(), errOut.String()
}

func TestHelpAndSampleConfigPrintToStdout(t *testing.T) {
	for _, arg := range []string{"--help", "-h"} {
		code, out, _ := runWith(t, nil, arg)
		if code != 0 || out != usage {
			t.Fatalf("%s: code %d, out %q", arg, code, out)
		}
	}
	if !strings.Contains(usage, "config.toml") {
		t.Fatal("the usage names the old config file")
	}
	code, out, _ := runWith(t, nil, "--print-config")
	if code != 0 || out != config.Sample {
		t.Fatalf("--print-config: code %d", code)
	}
}

func TestPrintTemplatePrintsABuiltinTemplatesSource(t *testing.T) {
	for _, name := range []string{"agent", "json"} {
		want, ok := prompt.Builtin(name)
		if !ok {
			t.Fatalf("no built-in %s", name)
		}
		for _, argv := range [][]string{{"--print-template", name}, {"--print-template=" + name}} {
			// No API key and no config: it reads neither.
			code, out, errOut := runWith(t, nil, argv...)
			if code != 0 || out != want || errOut != "" {
				t.Errorf("%q: code %d, stderr %q, out %q", argv, code, errOut, out)
			}
		}
	}
}

func TestPrintTemplateNeedsABuiltinTemplate(t *testing.T) {
	for _, tt := range []struct {
		argv []string
		want string
	}{
		{[]string{"--print-template"}, "mash: --print-template needs a built-in template: agent or json\n"},
		{[]string{"--print-template", "short"}, "mash: no built-in template \"short\"; there's agent, json\n"},
		{[]string{"--print-template="}, "mash: no built-in template \"\"; there's agent, json\n"},
		{[]string{"--print-template", "agent.issue"}, "mash: no built-in template \"agent.issue\"; there's agent, json\n"},
	} {
		code, out, errOut := runWith(t, nil, tt.argv...)
		if code != 2 || out != "" || errOut != tt.want {
			t.Errorf("%q: code %d, out %q, stderr %q", tt.argv, code, out, errOut)
		}
	}
}

func TestBadArgumentsExitWithTwo(t *testing.T) {
	code, _, errOut := runWith(t, nil, "bogus")
	if code != 2 || !strings.HasPrefix(errOut, "mash: bogus isn't an option or an issue (like PMS-123)\n\n") || !strings.HasSuffix(errOut, usage) {
		t.Fatalf("code %d, stderr %q", code, errOut)
	}
	code, _, errOut = runWith(t, nil, "PMS-1", "pms-2")
	if code != 2 || errOut != "mash: give one issue at a time\n" {
		t.Fatalf("code %d, stderr %q", code, errOut)
	}
}

func TestAnIssueCanBeGivenByIdentifierOrURL(t *testing.T) {
	for arg, want := range map[string]string{
		"pms-123": "PMS-123",
		"https://linear.app/acme/issue/PMS-9/some-title": "PMS-9",
	} {
		a, bad := parseArgs([]string{arg})
		if bad != "" || a.openIssue != want {
			t.Errorf("%s → %q (%q)", arg, a.openIssue, bad)
		}
	}
	a, _ := parseArgs([]string{"--list"})
	if !a.list {
		t.Error("--list")
	}
}

func TestAnIssueCanBeGivenAsAnOption(t *testing.T) {
	const url = "https://linear.app/acme/issue/PMS-9/some-title"
	tests := []struct {
		argv  []string
		issue string
		again []string
	}{
		// A bare issue is tidied for the terminal; an option's value is
		// handed back exactly as it was typed.
		{[]string{"pms-123"}, "PMS-123", []string{"PMS-123"}},
		{[]string{url}, "PMS-9", []string{"PMS-9"}},
		{[]string{"--issue", "pms-123"}, "PMS-123", []string{"--issue", "pms-123"}},
		{[]string{"--issue=PMS-123"}, "PMS-123", []string{"--issue=PMS-123"}},
		{[]string{"--issue", url}, "PMS-9", []string{"--issue", url}},
		{nil, "", nil},
	}
	for _, tt := range tests {
		a, bad := parseArgs(tt.argv)
		if bad != "" || a.openIssue != tt.issue || strings.Join(a.again, " ") != strings.Join(tt.again, " ") {
			t.Errorf("%q → issue %q, again %q (%q)", tt.argv, a.openIssue, a.again, bad)
		}
	}
}

func TestAnIssueOptionWithoutAnIssueExitsWithTwo(t *testing.T) {
	for _, tt := range []struct {
		argv []string
		want string
	}{
		{[]string{"--issue"}, "mash: --issue needs an issue (like PMS-123)\n"},
		{[]string{"--issue", "bogus"}, "mash: --issue needs an issue (like PMS-123), not \"bogus\"\n"},
		{[]string{"--issue="}, "mash: --issue needs an issue (like PMS-123), not \"\"\n"},
		{[]string{"--issue", "PMS-1", "PMS-2"}, "mash: give one issue at a time\n"},
	} {
		code, _, errOut := runWith(t, nil, tt.argv...)
		if code != 2 || errOut != tt.want {
			t.Errorf("%q: code %d, stderr %q", tt.argv, code, errOut)
		}
	}
}

func TestAMissingAPIKeySaysHowToMakeOne(t *testing.T) {
	code, _, errOut := runWith(t, map[string]string{}, "--list")
	if code != 1 || !strings.HasPrefix(errOut, "mash: LINEAR_API_KEY is not set.\n") || !strings.Contains(errOut, "export LINEAR_API_KEY=lin_api_...") {
		t.Fatalf("code %d, stderr %q", code, errOut)
	}
}

// listClient serves --list from fixed answers.
type listClient struct {
	linear.Client
	favs   []model.Favorite
	issues map[model.Source]linear.IssuesResult
	fail   map[model.Source]error
}

func (c *listClient) Favorites(context.Context) ([]model.Favorite, error) { return c.favs, nil }

func (c *listClient) Issues(_ context.Context, s model.Source) (linear.IssuesResult, error) {
	return c.issues[s], c.fail[s]
}

func TestListPrintsEachTabItsIssuesAndTheActions(t *testing.T) {
	cfg, err := config.Parse("", "config.toml")
	if err != nil {
		t.Fatal(err)
	}
	view := model.Source{Kind: model.SourceView, ID: "v1"}
	client := &listClient{
		favs: []model.Favorite{{Kind: model.FavoriteIssueView, ID: "v1", Name: "Fav"}},
		issues: map[model.Source]linear.IssuesResult{
			{Kind: model.SourceMyIssues}: {Issues: []model.Issue{{Identifier: "PMS-1", Status: "Todo", Title: "One"}}, Capped: true},
		},
		fail: map[model.Source]error{view: &linear.Error{Kind: linear.ErrAPI, Message: "nope"}},
	}
	var out, errOut bytes.Buffer
	if code := listTabs(t.Context(), client, cfg, &out, &errOut); code != 0 {
		t.Fatalf("code %d: %s", code, errOut.String())
	}
	want := "My Issues (1+)\n" +
		"  PMS-1      Todo         One\n" +
		"\n" +
		"Fav: error: nope\n" +
		"\n" +
		"Actions: open copy-id copy-branch copy-url\n"
	if out.String() != want {
		t.Fatalf("got:\n%s\nwant:\n%s", out.String(), want)
	}
}

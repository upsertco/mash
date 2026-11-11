package main

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"github.com/delianides/linear-tui/internal/config"
	"github.com/delianides/linear-tui/internal/linear"
	"github.com/delianides/linear-tui/internal/model"
)

func TestSampleConfigParses(t *testing.T) {
	if _, err := config.Parse(config.Sample, "config.example.toml"); err != nil {
		t.Fatal(err)
	}
}

func noTUI(t *testing.T) tuiFunc {
	return func(*linear.Client, config.Config, string) error {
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

func TestBadArgumentsExitWithTwo(t *testing.T) {
	code, _, errOut := runWith(t, nil, "bogus")
	if code != 2 || !strings.HasPrefix(errOut, "ltui: bogus isn't an option or an issue (like PMS-123)\n\n") || !strings.HasSuffix(errOut, usage) {
		t.Fatalf("code %d, stderr %q", code, errOut)
	}
	code, _, errOut = runWith(t, nil, "PMS-1", "pms-2")
	if code != 2 || errOut != "ltui: give one issue at a time\n" {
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

func TestAMissingAPIKeySaysHowToMakeOne(t *testing.T) {
	code, _, errOut := runWith(t, map[string]string{}, "--list")
	if code != 1 || !strings.HasPrefix(errOut, "ltui: LINEAR_API_KEY is not set.\n") || !strings.Contains(errOut, "export LINEAR_API_KEY=lin_api_...") {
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

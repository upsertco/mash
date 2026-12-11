package config

import (
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/upsertco/mash/internal/action"
	"github.com/upsertco/mash/internal/emoji"
	"github.com/upsertco/mash/internal/model"
)

func parseOK(t *testing.T, src string) Config {
	t.Helper()
	cfg, err := Parse(src, "config.toml")
	if err != nil {
		t.Fatalf("Parse:\n%s\nerror: %v", src, err)
	}
	return cfg
}

func expectErr(t *testing.T, src, want string) {
	t.Helper()
	_, err := Parse(src, "config.toml")
	if err == nil {
		t.Fatalf("Parse:\n%s\nwanted an error containing %q", src, want)
	}
	if !strings.Contains(err.Error(), want) {
		t.Errorf("wanted %q in: %v", want, err)
	}
}

func slugs(actions []action.Action) []string {
	out := make([]string, len(actions))
	for i, a := range actions {
		out[i] = a.Slug
	}
	return out
}

func TestEmptyConfigGivesBuiltinActions(t *testing.T) {
	cfg := parseOK(t, "")
	if !cfg.File.ShowMyIssues {
		t.Error("show_my_issues should default to true")
	}
	if len(cfg.Actions) != 4 {
		t.Errorf("got %d actions, want 4", len(cfg.Actions))
	}
}

func TestAStepCanAskForTheMilestone(t *testing.T) {
	cfg := parseOK(t, "[[actions]]\nslug = \"schedule\"\nsteps = [{ ask = \"milestone\" }]\n")
	got := cfg.Actions[0].Steps
	if want := []action.Step{{Kind: action.StepAsk, Ask: action.AskMilestone}}; !reflect.DeepEqual(got, want) {
		t.Errorf("steps = %+v, want %+v", got, want)
	}
	expectErr(t, "[[actions]]\nslug = \"milestone\"\ncommand = \"true\"\n", `action "milestone": that's a built-in action; pick another slug`)
}

func TestStepsParseAndLegacyCommandWorks(t *testing.T) {
	cfg := parseOK(t, `
[[actions]]
slug = "misrouted"
steps = [{ ask = "team" }, { add_labels = ["Misrouted"] }]

[[actions]]
slug = "legacy"
command = "true"
`)
	if len(cfg.Actions) != 6 {
		t.Fatalf("got %d actions, want 6", len(cfg.Actions))
	}
	want := []action.Step{
		{Kind: action.StepAsk, Ask: action.AskTeam},
		{Kind: action.StepAddLabels, Labels: []string{"Misrouted"}},
	}
	got := cfg.Actions[0].Steps
	if len(got) != 2 || got[0].Kind != want[0].Kind || got[0].Ask != want[0].Ask ||
		got[1].Kind != want[1].Kind || !slices.Equal(got[1].Labels, want[1].Labels) {
		t.Errorf("steps = %+v", got)
	}
}

func TestEveryStepKindParses(t *testing.T) {
	cfg := parseOK(t, `
[[actions]]
slug = "all"
steps = [
    { status = "Done" }, { team = "Platform" },
    { add_labels = ["Bug"] }, { remove_labels = ["Triage", "Other"] },
    { assign = "me" }, { unassign = true }, { priority = "urgent" },
    { ask = "labels" }, { run = "open {{url}}" },
]
`)
	got := action.Describe(cfg.Actions[0].Steps)
	want := "→ Done, team → Platform, + Bug, − Triage, − Other, assign → me, unassign, priority urgent, labels…, open {{url}}"
	if got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
	if !cfg.Actions[0].Confirms() {
		t.Error("an action with Linear steps confirms")
	}
}

func TestActionNeedsStepsOrCommandNotBoth(t *testing.T) {
	expectErr(t, "[[actions]]\nslug = \"x\"\n", `action "x" needs steps or command`)
	expectErr(t, "[[actions]]\nslug = \"x\"\ncommand = \"true\"\nsteps = [{ unassign = true }]\n", `action "x": use steps or command, not both`)
}

func TestDefaultActionsAreReplacedBySlug(t *testing.T) {
	cfg := parseOK(t, "[[actions]]\nslug = \"open\"\ncommand = \"open -a Safari {{url}}\"\n")
	if len(cfg.Actions) != 4 || cfg.Actions[0].Command != "open -a Safari {{url}}" {
		t.Errorf("got %+v", cfg.Actions)
	}
	// Any other slug is just another action.
	more := parseOK(t, "[[actions]]\nslug = \"browser\"\ncommand = \"true\"\n")
	if len(more.Actions) != 5 {
		t.Errorf("got %d actions, want 5", len(more.Actions))
	}
}

func TestUserActionsMergeWithDefaultsAndDisableWorks(t *testing.T) {
	cfg := parseOK(t, `
# comments are allowed
disable_defaults = ["copy-branch"]

[[actions]]
slug = "worktree"
command = "wt switch --create {{branch}}"
`)
	if got, want := slugs(cfg.Actions), []string{"worktree", "open", "copy-id", "copy-url"}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestSlugs(t *testing.T) {
	expectErr(t, "[[actions]]\nslug = \"assign\"\ncommand = \"true\"\n", `action "assign": that's a built-in action; pick another slug`)
	expectErr(t, "[[actions]]\nslug = \"Copy Branch\"\ncommand = \"true\"\n", `action slug "Copy Branch": use lowercase letters, digits and dashes`)
	expectErr(t, "[[actions]]\nslug = \"-x\"\ncommand = \"true\"\n", `action slug "-x"`)
	expectErr(t, "[[actions]]\ncommand = \"true\"\n", `action slug ""`)
	expectErr(t, "[[actions]]\nslug = \"x\"\ncommand = \"true\"\n[[actions]]\nslug = \"x\"\ncommand = \"false\"\n", `two actions have the slug "x"`)
	cfg := parseOK(t, "[[actions]]\nslug = \"start-2\"\ncommand = \"true\"\n")
	if cfg.Actions[0].Slug != "start-2" {
		t.Errorf("got %q", cfg.Actions[0].Slug)
	}
}

func TestLegacyNameAndKeySayWhatToWrite(t *testing.T) {
	expectErr(t, "[[actions]]\nname = \"triage\"\nkey = \"t\"\ncommand = \"true\"\n",
		`action "triage": actions no longer have name or key; write slug = "triage" and bind a key in [[keybindings]]`)
	expectErr(t, "[[actions]]\nslug = \"triage\"\nkey = \"t\"\ncommand = \"true\"\n", "actions no longer have name or key")
}

func TestBadPlaceholdersTabsAndDisabledDefaults(t *testing.T) {
	expectErr(t, "[[actions]]\nslug = \"a\"\ncommand = \"echo {{nope}}\"\n", "unknown placeholder {{nope}}")
	expectErr(t, "[[actions]]\nslug = \"a\"\ncommand = \"echo {{id\"\n", `action "a": a "{{" is never closed with "}}"`)
	expectErr(t, "[[actions]]\nslug = \"a\"\ncommand = \"echo {{}}\"\n", "unknown placeholder {{}}")
	expectErr(t, "[[tabs]]\nlabel = \"x\"\n", "exactly one of view or project")
	expectErr(t, "[[tabs]]\nview = \"a\"\nproject = \"b\"\n", "exactly one of view or project")
	expectErr(t, "disable_defaults = [\"nope\"]\n", `no default action "nope"`)
}

func TestBadStepsAreCaught(t *testing.T) {
	step := func(s string) string { return "[[actions]]\nslug = \"x\"\nsteps = [" + s + "]\n" }
	tests := []struct{ step, want string }{
		{`{ run = "echo {{nope}}" }`, "unknown placeholder {{nope}}"},
		{`{ add_labels = [] }`, `action "x": add_labels needs at least one label`},
		{`{ add_labels = ["Bug", " "] }`, "add_labels has an empty name"},
		{`{ status = " " }`, `action "x": status has an empty name`},
		{`{ status = "a", team = "b" }`, "each step has exactly one key, like { status = \"Done\" }; this one has status, team"},
		{`{}`, "each step has exactly one key"},
		{`"Done"`, "each step is a table with one key"},
		{`{ stauts = "Done" }`, `unknown step "stauts"; use status, team, add_labels, remove_labels, assign, unassign, priority, sla, ask, run or action`},
		{`{ action = " " }`, `action "x": action has an empty name`},
		{`{ action = true }`, `write action like { action = "copy-url" }`},
		{`{ status = 1 }`, `write status like { status = "Done" }`},
		{`{ add_labels = "Bug" }`, `write add_labels like { add_labels = ["Bug"] }`},
		{`{ unassign = false }`, "write unassign like { unassign = true }"},
		{`{ priority = "soon" }`, `priority "soon": use none, urgent, high, medium or low`},
		{`{ ask = "cycle" }`, `ask "cycle": use status, team, labels, assignee, priority, sla or milestone`},
		{`{ sla = "soon" }`, `sla "soon": use how long it runs`},
		{`{ sla = "0h" }`, `sla "0h": use how long it runs`},
		{`{ sla = 24 }`, `write sla like { sla = "24h" }`},
	}
	for _, tt := range tests {
		expectErr(t, step(tt.step), tt.want)
	}
}

func TestAnActionStepPutsThatActionsStepsInItsPlace(t *testing.T) {
	cfg := parseOK(t, `
[[actions]]
slug = "status-tab"
confirm = false
steps = [{ ask = "status" }, { action = "tab" }, { action = "copy-url" }]

[[actions]]
slug = "tab"
steps = [{ add_labels = ["Seen"] }, { action = "note" }]

[[actions]]
slug = "note"
command = "echo {{status}}"
`)
	a := cfg.Actions[0]
	want := []action.Step{
		{Kind: action.StepAsk, Ask: action.AskStatus},
		{Kind: action.StepAddLabels, Labels: []string{"Seen"}},
		{Kind: action.StepRun, Value: "echo {{status}}"},
		{Kind: action.StepRun, Value: "printf %s {{url}} | pbcopy"},
	}
	if !reflect.DeepEqual(a.Steps, want) {
		t.Fatalf("steps = %+v", a.Steps)
	}
	// The outer action's confirm decides.
	if a.Confirms() {
		t.Error("status-tab confirms")
	}
	// The chained ones are still actions of their own, expanded too.
	if got := cfg.Actions[1].Steps; len(got) != 2 || got[1].Kind != action.StepRun {
		t.Errorf("tab = %+v", got)
	}
	if cfg.Actions[2].Command != "echo {{status}}" || len(cfg.Actions[2].Steps) != 0 {
		t.Errorf("note = %+v", cfg.Actions[2])
	}
}

func TestBadActionStepsAreCaughtOnLoad(t *testing.T) {
	expectErr(t, "[[actions]]\nslug = \"a\"\nsteps = [{ action = \"nope\" }]\n", `action "a": no action "nope" to run`)
	expectErr(t, "disable_defaults = [\"copy-url\"]\n[[actions]]\nslug = \"a\"\nsteps = [{ action = \"copy-url\" }]\n",
		`action "a": runs "copy-url", which disable_defaults turns off`)
	expectErr(t, "[[actions]]\nslug = \"a\"\nsteps = [{ action = \"status\" }]\n",
		`action "a": "status" is built in, so it can't be a step; write { ask = "status" }`)
	expectErr(t, "[[actions]]\nslug = \"a\"\nsteps = [{ action = \"milestone\" }]\n",
		`action "a": "milestone" is built in, so it can't be a step; write { ask = "milestone" }`)
	expectErr(t, "[[actions]]\nslug = \"a\"\nsteps = [{ action = \"comment\" }]\n", `"comment" is built in, so it can't be a step`)
	expectErr(t, "[[actions]]\nslug = \"a\"\nsteps = [{ action = \"a\" }]\n", `action "a" runs itself: a → a`)
	expectErr(t, `
[[actions]]
slug = "a"
steps = [{ action = "b" }]

[[actions]]
slug = "b"
steps = [{ run = "true" }, { action = "a" }]
`, `action "a" runs itself: a → b → a`)
}

func TestKeybindingsAddToDefaultsReplaceAndUnbind(t *testing.T) {
	cfg := parseOK(t, `
unbind = ["c"]

[[actions]]
slug = "triage"
steps = [{ unassign = true }]

[[actions]]
slug = "blocked"
steps = [{ unassign = true }]

[[keybindings]]
key = "t"
action = "triage"

[[keybindings]]
key = "e"
action = "blocked"
`)
	// Defaults a S P D M T R b remain, then the new t and the replaced e: 10 in all.
	var got []string
	for _, b := range cfg.Bindings {
		got = append(got, b.Key.String()+"="+b.Action)
	}
	if want := []string{"a=assign", "S=status", "P=priority", "D=sla", "M=milestone", "T=team", "R=reply", "b=bookmark", "t=triage", "e=blocked"}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
	if plain := parseOK(t, ""); len(plain.Bindings) != 10 {
		t.Errorf("got %d default bindings, want 10", len(plain.Bindings))
	}
}

func TestBoundAction(t *testing.T) {
	cfg := parseOK(t, `
[[actions]]
slug = "blocked"
steps = [{ unassign = true }]

[[keybindings]]
key = "ctrl+b"
action = "blocked"
`)
	if a, ok := cfg.BoundAction(tea.KeyPressMsg{Code: 'b', Mod: tea.ModCtrl}); !ok || a != "blocked" {
		t.Errorf("ctrl+b: got %q, %v", a, ok)
	}
	if a, ok := cfg.BoundAction(tea.KeyPressMsg{Code: 's', ShiftedCode: 'S', Mod: tea.ModShift, Text: "S"}); !ok || a != "status" {
		t.Errorf("S: got %q, %v", a, ok)
	}
	// Plain b is its own key, not ctrl+b.
	if a, ok := cfg.BoundAction(tea.KeyPressMsg{Code: 'b', Text: "b"}); !ok || a != "bookmark" {
		t.Errorf("b: got %q, %v", a, ok)
	}
}

func TestBadKeybindingsAreCaught(t *testing.T) {
	defs := "[[actions]]\nslug = \"triage\"\nsteps = [{ unassign = true }]\n"
	kb := func(key, act string) string {
		return "[[keybindings]]\nkey = \"" + key + "\"\naction = \"" + act + "\"\n"
	}
	expectErr(t, defs+kb("t", "tirage"), `keybinding "t": no action "tirage"`)
	expectErr(t, defs+kb("j", "triage"), `keybinding "j": j is one of mash's own keys`)
	expectErr(t, defs+kb("ctrl+", "triage"), `keybinding "ctrl+": not a key`)
	expectErr(t, defs+kb("t", "triage")+kb("t", "triage"), `two keybindings for "t"`)
	expectErr(t, "unbind = [\"x\"]\n", `unbind: "x" has no default binding`)
	// Built-in actions can be bound.
	parseOK(t, kb("ctrl+s", "status"))
}

func TestSyntaxErrorReportsFileAndLine(t *testing.T) {
	_, err := Parse("show_preview = false\nshow_my_issues = maybe\n", "config.toml")
	if err == nil || !strings.HasPrefix(err.Error(), "config.toml:2:") {
		t.Errorf("got %v", err)
	}
}

func TestWrongTypeNamesTheKey(t *testing.T) {
	expectErr(t, "show_preview = true\nrefresh_seconds = \"often\"\n", `config.toml:2: refresh_seconds should be a whole number, not a string (in quotes)`)
	expectErr(t, "[[actions]]\nsteps = 1\n", "actions.steps should be a list [...], not a whole number")
}

func TestUnknownKeyIsAnErrorNotSilentlyIgnored(t *testing.T) {
	expectErr(t, "show_preview = true\nacions = []\n", `config.toml:2: unknown setting "acions"; settings are show_my_issues, actions,`)
	expectErr(t, "[[actions]]\nslug = \"x\"\ncommand = \"true\"\nnmae = \"x\"\n", `config.toml:4: [[actions]] has no "nmae"; use slug, steps, command or confirm`)
	expectErr(t, "[[columns]]\ntab = \"x\"\nshow = [\"id\"]\nhdie = true\n", `config.toml:4: [[columns]] has no "hdie"; use tab or show`)
	expectErr(t, "[weird]\nx = 1\n", `config.toml:1: unknown setting "weird"`)
	// A top-level setting written below a section header lands in it.
	expectErr(t, "[[columns]]\ntab = \"x\"\nshow = [\"id\"]\n\n# done\norder = [\"x\"]\n",
		`config.toml:6: [[columns]] has no "order"; use tab or show. order is a top-level setting: move it above the first [[...]] section`)
	// Keys in inline tables and a key named in a comment.
	expectErr(t, "# hdie = 1\ntabs = [{ view = \"v\", lable = \"x\" }]\n", `config.toml:2: [[tabs]] has no "lable"; use view, project or label`)
}

func TestSortRules(t *testing.T) {
	cfg := parseOK(t, "[[sort]]\ntab = \"Unblocked Triage\"\nby = \"sla\"\n")
	if got := cfg.File.Sort[0].SortBy(); got != model.SortSLA {
		t.Errorf("got %v", got)
	}
	expectErr(t, "[[sort]]\ntab = \"x\"\nby = \"soonest\"\n", `sort for "x": unknown sort "soonest"; use linear, sla, milestone, priority or updated`)
}

func TestColumnRules(t *testing.T) {
	cfg := parseOK(t, "[[columns]]\ntab = \"Unblocked Triage\"\nshow = [\"id\", \"title\", \"sla\", \"age\"]\n")
	want := []model.Column{model.ColID, model.ColTitle, model.ColSLA, model.ColAge}
	if !slices.Equal(cfg.File.Columns[0].Show, want) {
		t.Errorf("got %v", cfg.File.Columns[0].Show)
	}
	expectErr(t, "[[columns]]\ntab = \"x\"\nshow = []\n", "at least one column")
	expectErr(t, "[[columns]]\ntab = \"x\"\nshow = [\"sla\", \"id\", \"sla\"]\n", `"sla" is listed twice`)
	expectErr(t, "[[columns]]\ntab = \"x\"\nshow = [\"colour\"]\n", `columns for "x": unknown column "colour"; use id, title,`)
}

func TestShowPreview(t *testing.T) {
	if parseOK(t, "").File.ShowPreview {
		t.Error("show_preview should default to off")
	}
	if !parseOK(t, "show_preview = true").File.ShowPreview {
		t.Error("show_preview = true should open it")
	}
}

func TestReactions(t *testing.T) {
	def := parseOK(t, "").Reactions
	if len(def) != len(emoji.Defaults()) || def[0].Glyph != "👍" {
		t.Errorf("defaults: %+v", def)
	}
	mine := parseOK(t, `reactions = ["🎉", "eyes", ":fire:"]`).Reactions
	if mine[0].Name != "tada" || mine[1].Name != "eyes" || mine[2].Glyph != "🔥" {
		t.Errorf("mine: %+v", mine)
	}
	if none := parseOK(t, "reactions = []").Reactions; len(none) != 0 {
		t.Errorf("none: %+v", none)
	}
	// Decoding over the defaults mustn't change them for the next load.
	parseOK(t, `reactions = ["fire"]`)
	if d := emoji.Defaults(); d[0] != "+1" {
		t.Errorf("defaults changed: %v", d)
	}
	expectErr(t, `reactions = ["blorp"]`, `don't know "blorp"`)
	expectErr(t, `reactions = ["+1", "👍"]`, "listed twice")
	expectErr(t, `reactions = ["+1", "-1", "heart", "tada", "eyes", "rocket", "fire", "joy", "pray", "100"]`, "at most 9")
}

func TestActivityEvents(t *testing.T) {
	if got := parseOK(t, "").File.Activity; !slices.Equal(got, model.DefaultEvents()) {
		t.Errorf("default %v", got)
	}
	mine := parseOK(t, `activity = ["status", "due_date", "sla"]`).File.Activity
	if !slices.Equal(mine, []model.Event{model.EventStatus, model.EventDueDate, model.EventSLA}) {
		t.Errorf("mine %v", mine)
	}
	if none := parseOK(t, "activity = []").File.Activity; len(none) != 0 {
		t.Errorf("none %v", none)
	}
	expectErr(t, `activity = ["comments"]`, `unknown event "comments"; use created, status, labels`)
	expectErr(t, `activity = ["labels", "labels"]`, `"labels" is listed twice`)
}

func TestRefreshSeconds(t *testing.T) {
	if got := parseOK(t, "").File.RefreshSeconds; got != 120 {
		t.Errorf("default %d", got)
	}
	if got := parseOK(t, "refresh_seconds = 0").File.RefreshSeconds; got != 0 {
		t.Errorf("off %d", got)
	}
	expectErr(t, "refresh_seconds = 5", "at least 15")
	expectErr(t, "refresh_seconds = -1", "at least 15")
}

func TestExtractID(t *testing.T) {
	tests := []struct{ in, want string }{
		{"https://linear.app/acme/view/unblocked-triage-694d0489ca85", "694d0489ca85"},
		{"https://linear.app/acme/project/ohip-migration-a1b2c3/overview", "a1b2c3"},
		{"plain-id", "plain-id"},
		{"https://linear.app/acme/view/", ""},
		{"https://linear.app/acme/view", "https://linear.app/acme/view"},
	}
	for _, tt := range tests {
		if got := ExtractID(tt.in); got != tt.want {
			t.Errorf("ExtractID(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

func TestSampleParses(t *testing.T) {
	cfg, err := Parse(Sample, "config.example.toml")
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Actions) != 4 {
		t.Errorf("the sample's actions are all commented out; got %v", slugs(cfg.Actions))
	}
}

// The sample's commented-out examples, switched on, must parse too.
func TestSampleExamplesParse(t *testing.T) {
	// Example lines are "# key = ...", "# [[section]]", or the lines of a
	// multi-line steps list; prose isn't.
	example := regexp.MustCompile(`^# ([a-z_]+ = .*|\[\[[a-z]+\]\]|    \{.*\},|\])$`)
	var b strings.Builder
	for line := range strings.SplitSeq(Sample, "\n") {
		if example.MatchString(line) {
			b.WriteString(strings.TrimPrefix(line, "# ") + "\n")
		}
	}
	src := b.String()
	cfg, err := Parse(src, "examples.toml")
	if err != nil {
		t.Fatalf("%v\n%s", err, src)
	}
	if got, want := slugs(cfg.Actions), []string{"misrouted", "blocked", "triage", "worktree", "copy-prompt", "send-prompt", "open", "copy-id", "copy-url"}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v\n%s", got, want, src)
	}
	if len(cfg.File.Tabs) != 2 || len(cfg.File.Columns) != 1 || len(cfg.File.Sort) != 1 || len(cfg.Bindings) != 11 || !cfg.Templates.Has("short") {
		t.Errorf("examples didn't all switch on:\n%s", src)
	}
	// A template that is wrong no longer fails Parse, so ask.
	if wrong := slices.Concat(cfg.Problems, cfg.Templates.Check()); len(wrong) != 0 {
		t.Errorf("the sample's templates have problems: %v", wrong)
	}
}

func TestUserConfigParses(t *testing.T) {
	src, err := os.ReadFile("testdata/user-config.toml")
	if err != nil {
		t.Fatal(err)
	}
	cfg := parseOK(t, string(src))
	if got, want := slugs(cfg.Actions), []string{"triage", "misrouted", "blocked", "open", "copy-id", "copy-branch", "copy-url"}; !slices.Equal(got, want) {
		t.Errorf("actions %v, want %v", got, want)
	}
	if blocked := cfg.Actions[2]; blocked.Confirms() || len(blocked.Steps) != 2 {
		t.Errorf("blocked: %+v", blocked)
	}
	if !slices.Equal(cfg.File.Order, []string{"My Issues", "Unblocked Triage"}) {
		t.Errorf("order %v", cfg.File.Order)
	}
	if len(cfg.File.Columns) != 1 || len(cfg.File.Columns[0].Show) != 7 {
		t.Errorf("columns %+v", cfg.File.Columns)
	}
	if last := cfg.Bindings[len(cfg.Bindings)-1]; last.Key.String() != "t" || last.Action != "triage" {
		t.Errorf("bindings %+v", cfg.Bindings)
	}
}

func TestLoad(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.toml")

	// Missing file: the defaults.
	cfg, err := Load(path)
	if err != nil || len(cfg.Actions) != 4 || !cfg.File.ShowMyIssues {
		t.Fatalf("missing file: %+v, %v", cfg, err)
	}
	if want := filepath.Join(dir, "bookmarks"); cfg.File.BookmarksPath != want {
		t.Errorf("bookmarks path = %q, want %q", cfg.File.BookmarksPath, want)
	}
	// Written in the file, it's an unknown key: not a setting.
	expectErr(t, `BookmarksPath = "/tmp/x"`, "")

	if err := os.WriteFile(path, []byte("show_preview = true\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if cfg, err := Load(path); err != nil || !cfg.File.ShowPreview {
		t.Fatalf("file: %+v, %v", cfg.File, err)
	}

	// A config.zon left beside a missing config.toml is pointed out.
	other := t.TempDir()
	if err := os.WriteFile(filepath.Join(other, "config.zon"), []byte(".{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err = Load(filepath.Join(other, "config.toml"))
	if err == nil || !strings.Contains(err.Error(), "config.zon") || !strings.Contains(err.Error(), "mash --print-config") {
		t.Errorf("zon: got %v", err)
	}
}

func TestDefaultPath(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", "/xdg")
	if p, err := DefaultPath(); err != nil || p != "/xdg/mash/config.toml" {
		t.Errorf("xdg: %q, %v", p, err)
	}
	t.Setenv("XDG_CONFIG_HOME", "")
	t.Setenv("HOME", "/home/ada")
	if p, err := DefaultPath(); err != nil || p != "/home/ada/.config/mash/config.toml" {
		t.Errorf("home: %q, %v", p, err)
	}
	t.Setenv("HOME", "")
	if _, err := DefaultPath(); err != ErrNoHome {
		t.Errorf("no home: %v", err)
	}
}

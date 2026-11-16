package app

import (
	"context"
	"errors"
	"os/exec"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/delianides/linear-tui/internal/config"
	"github.com/delianides/linear-tui/internal/linear"
	"github.com/delianides/linear-tui/internal/model"
)

// testConfigTOML is the commented-out examples from config.example.toml,
// switched on.
const testConfigTOML = `
[[actions]]
slug = "misrouted"
steps = [{ ask = "team" }, { add_labels = ["Misrouted"] }]

[[actions]]
slug = "blocked"
confirm = false
steps = [{ status = "Blocked" }, { add_labels = ["Blocked: Other"] }]

[[actions]]
slug = "triage"
confirm = false
steps = [{ assign = "me" }, { run = "echo {{id}}" }]

[[actions]]
slug = "worktree"
command = "wt switch --create {{branch}}"

[[keybindings]]
key = "ctrl+b"
action = "blocked"

[[keybindings]]
key = "t"
action = "triage"
`

func testConfig(t *testing.T, extra string) config.Config {
	t.Helper()
	cfg, err := config.Parse(extra+testConfigTOML, "config.toml")
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

// fakeClient answers like Linear, from what each test sets. Calls are
// recorded by method name.
type fakeClient struct {
	mu    sync.Mutex
	calls []string

	favorites []model.Favorite
	issues    map[model.Source]linear.IssuesResult
	issuesErr error
	activity  map[string]model.Activity
	choices   map[string]model.TeamChoices
	teams     []model.Team
	now       model.IssueNow
	updated   linear.Updated
	applied   []model.Changes
	assigned  []string
	moved     []string
	// "<duplicate uuid> <original uuid>" per MarkDuplicate.
	duplicates   []string
	duplicateErr error
	comments     []string
	// Issue search answers by term.
	search    map[string][]model.IssueRef
	reacts    []string
	downloads map[string][]byte
	// Template data by issue uuid.
	prompts   map[string]model.Prompt
	promptErr error
}

func (f *fakeClient) record(call string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, call)
}

func (f *fakeClient) called(prefix string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, c := range f.calls {
		if strings.HasPrefix(c, prefix) {
			n++
		}
	}
	return n
}

func (f *fakeClient) Favorites(context.Context) ([]model.Favorite, error) {
	f.record("Favorites")
	return f.favorites, nil
}

func (f *fakeClient) Issues(_ context.Context, s model.Source) (linear.IssuesResult, error) {
	f.record("Issues " + s.ID)
	if f.issuesErr != nil {
		return linear.IssuesResult{}, f.issuesErr
	}
	return f.issues[s], nil
}

func (f *fakeClient) Activity(_ context.Context, id string) (model.Activity, error) {
	f.record("Activity " + id)
	return f.activity[id], nil
}

func (f *fakeClient) React(_ context.Context, commentID, emoji string) error {
	f.record("React")
	f.reacts = append(f.reacts, commentID+" "+emoji)
	return nil
}

func (f *fakeClient) Unreact(_ context.Context, reactionID string) error {
	f.record("Unreact")
	f.reacts = append(f.reacts, "-"+reactionID)
	return nil
}

func (f *fakeClient) Comment(_ context.Context, issueID, body, parentID string) error {
	f.record("Comment")
	f.comments = append(f.comments, issueID+"|"+parentID+"|"+body)
	return nil
}

func (f *fakeClient) SearchIssues(_ context.Context, term string) ([]model.IssueRef, error) {
	f.record("SearchIssues " + term)
	return f.search[term], nil
}

func (f *fakeClient) TeamChoices(_ context.Context, teamID string) (model.TeamChoices, error) {
	f.record("TeamChoices " + teamID)
	c, ok := f.choices[teamID]
	if !ok {
		return c, errors.New("no such team")
	}
	return c, nil
}

func (f *fakeClient) Teams(context.Context) ([]model.Team, error) {
	f.record("Teams")
	return f.teams, nil
}

func (f *fakeClient) IssueNow(context.Context, string) (model.IssueNow, error) {
	f.record("IssueNow")
	return f.now, nil
}

func (f *fakeClient) Apply(_ context.Context, _ string, ch model.Changes) (linear.Updated, error) {
	f.record("Apply")
	f.applied = append(f.applied, ch)
	return f.updated, nil
}

func (f *fakeClient) Assign(_ context.Context, issueID, assigneeID string) error {
	f.record("Assign")
	f.assigned = append(f.assigned, issueID+" "+assigneeID)
	return nil
}

func (f *fakeClient) Move(_ context.Context, issueID, stateID string) error {
	f.record("Move")
	f.moved = append(f.moved, issueID+" "+stateID)
	return nil
}

func (f *fakeClient) MarkDuplicate(_ context.Context, issueID, originalID string) error {
	f.record("MarkDuplicate")
	f.duplicates = append(f.duplicates, issueID+" "+originalID)
	return f.duplicateErr
}

func (f *fakeClient) Prompt(_ context.Context, id string) (model.Prompt, error) {
	f.record("Prompt " + id)
	if f.promptErr != nil {
		return model.Prompt{}, f.promptErr
	}
	return f.prompts[id], nil
}

func (f *fakeClient) Download(_ context.Context, url string, _ int64) ([]byte, error) {
	f.record("Download")
	b, ok := f.downloads[url]
	if !ok {
		return nil, errors.New("HTTP 404")
	}
	return b, nil
}

// harness drives a Model the way Bubble Tea would, running each command
// it returns straight away, except timers and the editor, which it keeps
// for the test to fire.
type harness struct {
	t      *testing.T
	m      *Model
	client *fakeClient
	clock  time.Time
	timers []tea.Msg
	raws   []string
	editor []editorRun
	quit   bool
}

type editorRun struct {
	cmd     *exec.Cmd
	command *editorCommand
	done    tea.ExecCallback
}

func newHarness(t *testing.T, cfg config.Config, client *fakeClient, opts Options) *harness {
	t.Helper()
	opts.Client = client
	opts.Config = cfg
	if opts.Getenv == nil {
		dir := t.TempDir()
		opts.Getenv = func(k string) string {
			switch k {
			case "TMPDIR":
				return dir
			case "EDITOR":
				return "true"
			}
			return ""
		}
	}
	if opts.Environ == nil {
		opts.Environ = []string{"PATH=/usr/bin:/bin"}
	}
	h := &harness{t: t, client: client, clock: time.Date(2026, 11, 9, 12, 0, 0, 0, time.UTC)}
	h.m = New(context.Background(), opts)
	h.m.now = func() time.Time { return h.clock }
	h.m.tick = func(_ time.Duration, msg tea.Msg) tea.Cmd {
		h.timers = append(h.timers, msg)
		return nil
	}
	h.m.exec = func(c tea.ExecCommand, fn tea.ExecCallback) tea.Cmd {
		ec := c.(*editorCommand)
		h.editor = append(h.editor, editorRun{ec.Cmd, ec, fn})
		return nil
	}
	h.run(h.m.Init())
	h.send(tea.WindowSizeMsg{Width: 120, Height: 30})
	return h
}

// send delivers messages and everything they set off.
func (h *harness) send(msgs ...tea.Msg) {
	for _, msg := range msgs {
		_, cmd := h.m.Update(msg)
		h.run(cmd)
	}
}

var cmdType = reflect.TypeOf(tea.Cmd(nil))

func (h *harness) run(cmd tea.Cmd) {
	queue := []tea.Cmd{cmd}
	for len(queue) > 0 {
		c := queue[0]
		queue = queue[1:]
		if c == nil {
			continue
		}
		switch msg := c().(type) {
		case nil:
		case tea.BatchMsg:
			queue = append(queue, msg...)
		case tea.RawMsg:
			h.raws = append(h.raws, msg.Msg.(string))
		case tea.QuitMsg:
			h.quit = true
		default:
			// tea.Sequence's message is a []tea.Cmd under its own name.
			if v := reflect.ValueOf(msg); v.Kind() == reflect.Slice && v.Type().Elem() == cmdType {
				for i := range v.Len() {
					queue = append(queue, v.Index(i).Interface().(tea.Cmd))
				}
				continue
			}
			_, next := h.m.Update(msg)
			queue = append(queue, next)
		}
	}
}

// fire sends the timers of type T that are waiting, and forgets them.
func fire[T tea.Msg](h *harness) {
	var keep, due []tea.Msg
	for _, msg := range h.timers {
		if _, ok := msg.(T); ok {
			due = append(due, msg)
		} else {
			keep = append(keep, msg)
		}
	}
	h.timers = keep
	h.send(due...)
}

// keys presses keys by name: one character, "ctrl+x", or a key name.
func (h *harness) keys(names ...string) {
	for _, n := range names {
		h.send(press(n))
	}
}

func (h *harness) typeText(s string) {
	for _, r := range s {
		h.send(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
}

func press(name string) tea.KeyPressMsg {
	special := map[string]tea.KeyPressMsg{
		"enter":      {Code: tea.KeyEnter},
		"ctrl+enter": {Code: tea.KeyEnter, Mod: tea.ModCtrl},
		"esc":        {Code: tea.KeyEscape},
		"tab":        {Code: tea.KeyTab},
		"shift+tab":  {Code: tea.KeyTab, Mod: tea.ModShift},
		"space":      {Code: tea.KeySpace, Text: " "},
		"up":         {Code: tea.KeyUp},
		"down":       {Code: tea.KeyDown},
		"left":       {Code: tea.KeyLeft},
		"right":      {Code: tea.KeyRight},
		"pgdown":     {Code: tea.KeyPgDown},
		"pgup":       {Code: tea.KeyPgUp},
		"backspace":  {Code: tea.KeyBackspace},
	}
	if k, ok := special[name]; ok {
		return k
	}
	if rest, ok := strings.CutPrefix(name, "ctrl+"); ok {
		return tea.KeyPressMsg{Code: []rune(rest)[0], Mod: tea.ModCtrl}
	}
	r := []rune(name)[0]
	return tea.KeyPressMsg{Code: r, Text: name}
}

// screen is the frame as plain text.
func (h *harness) screen() string { return ansi.Strip(h.m.render()) }

func (h *harness) wantScreen(needle string) {
	h.t.Helper()
	if s := h.screen(); !strings.Contains(s, needle) {
		h.t.Fatalf("screen lacks %q:\n%s", needle, s)
	}
}

func (h *harness) wantNotScreen(needle string) {
	h.t.Helper()
	if s := h.screen(); strings.Contains(s, needle) {
		h.t.Fatalf("screen has %q:\n%s", needle, s)
	}
}

func (h *harness) wantStatus(want string) {
	h.t.Helper()
	if h.m.status.Text != want {
		h.t.Fatalf("status = %q, want %q", h.m.status.Text, want)
	}
}

// Fixtures.

var myIssues = model.Source{Kind: model.SourceMyIssues}

func issue(n int, title string) model.Issue {
	id := "PMS-" + itoa(n)
	return model.Issue{
		UUID:       "u" + itoa(n),
		Identifier: id,
		Title:      title,
		URL:        "https://linear.app/x/issue/" + id,
		Branch:     "me/pms-" + itoa(n),
		Team:       "PMS",
		TeamID:     "pms",
		Status:     "Triage",
		StateType:  model.StateTriage,
		StateID:    "s-triage",
		UpdatedAt:  "2026-11-09T10:00:00.000Z",
		CreatedAt:  "2026-11-01T10:00:00.000Z",
	}
}

func itoa(n int) string { return strconv.Itoa(n) }

func pmsChoices() model.TeamChoices {
	return model.TeamChoices{
		ViewerID: "me",
		States: []model.State{
			{ID: "s-triage", Name: "Triage", Type: model.StateTriage},
			{ID: "s-todo", Name: "Todo", Type: model.StateUnstarted},
			{ID: "s-blocked", Name: "Blocked", Type: model.StateStarted},
		},
		People: []model.Person{{ID: "me", Name: "Drew Me", DisplayName: "drew"}, {ID: "ada", Name: "Ada Lovelace", DisplayName: "ada"}},
		Labels: []model.Label{{ID: "l-other", Name: "Blocked: Other"}, {ID: "l-mis", Name: "Misrouted"}},
	}
}

// loaded is a harness whose My Issues tab holds the given issues.
func loaded(t *testing.T, cfg config.Config, issues ...model.Issue) *harness {
	t.Helper()
	client := &fakeClient{
		issues:  map[model.Source]linear.IssuesResult{myIssues: {Issues: issues}},
		choices: map[string]model.TeamChoices{"pms": pmsChoices()},
	}
	return newHarness(t, cfg, client, Options{})
}

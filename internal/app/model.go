// Package app is mash's terminal UI: state and event handling (Update),
// drawing (View), and the background work (fetches, actions, images, the
// comment editor) that feeds it.
//
// One Model owns all the state. Background work runs as tea.Cmds, which
// only touch the client and their own copies, and hand their results back
// as messages. Results that can go stale (a refresh, a run's fetches, the
// activity wait, timers) carry an id, so one that was overtaken is ignored.
package app

import (
	"context"
	"fmt"
	"os"
	"time"

	"charm.land/bubbles/v2/textarea"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"github.com/atotto/clipboard"

	"github.com/upsertco/mash/internal/action"
	"github.com/upsertco/mash/internal/config"
	"github.com/upsertco/mash/internal/draft"
	"github.com/upsertco/mash/internal/images"
	"github.com/upsertco/mash/internal/mention"
	"github.com/upsertco/mash/internal/model"
	"github.com/upsertco/mash/internal/picker"
	"github.com/upsertco/mash/internal/preview"
	"github.com/upsertco/mash/internal/resolve"
	"github.com/upsertco/mash/internal/tabs"
)

type mode int

const (
	modeNormal mode = iota
	modeFilter
	modeHelp
	modeReact
	modePick
	modeReply
	modeCompose
	modeMenu
	modeSummary
	modeFind
)

type statusKind int

const (
	statusNone statusKind = iota
	statusInfo
	statusOK
	statusErr
)

// Status is the footer's message.
type Status struct {
	Kind statusKind
	Text string
	// Bumped on every message, so a timeout for an older one is ignored.
	id int
}

// Options is what main hands the app.
type Options struct {
	Client Client
	Config config.Config
	// The issue given on the command line (`mash PMS-123`), upper-cased; ""
	// for none. It gets a tab of its own, after the rest, and the app opens
	// on it full screen.
	OpenIssue string
	// The terminal draws kitty Unicode placeholders.
	Graphics bool
	// Pixels per cell, as far as we know at startup.
	Cell images.CellSize
	// Reads the cell size from the terminal on a resize; nil to skip.
	CellSizeFromTTY func() (images.CellSize, bool)
	// The process environment, for actions' commands and the editor.
	// nil means the real one.
	Getenv  func(string) string
	Environ []string
}

// Model is the whole app.
type Model struct {
	ctx    context.Context
	cancel context.CancelFunc
	client Client
	cfg    config.Config

	getenv  func(string) string
	environ []string

	// Seams for tests: the clock, timers, the editor and the preview.
	now  func() time.Time
	tick func(d time.Duration, msg tea.Msg) tea.Cmd
	exec func(c tea.ExecCommand, fn tea.ExecCallback) tea.Cmd
	// Reads the clipboard for ctrl+v in a text box.
	readClipboard func() (string, error)
	buildPreview  func(preview.Input) preview.Doc

	// Commands queued while handling one message; Update returns them.
	pending []tea.Cmd

	width, height int

	tabs   []*Tab
	active int
	mode   mode
	input  textinput.Model
	// Starts from config's show_preview; p toggles it.
	showPreview bool
	// The preview fills the screen in place of the list. Enter opens it,
	// esc goes back.
	fullscreen bool
	openIssue  string
	// The search box (F), while it's open.
	find *finder
	// An issue picked in the search box, read full screen in place of the
	// active tab's selection, and whether full screen was on before it.
	peek     *model.Issue
	peekBack bool
	status   Status
	quitting bool

	// Bumped every time the refresh timer restarts; a tick with an older id
	// is ignored (Go timers here can't be stopped, only outdated).
	refreshID int

	preview previewState

	// Activity per issue uuid.
	activity map[string]*activitySlot
	// The issue whose activity we'll fetch once the selection stops moving.
	// See activityFor.
	activityWait *activityWait
	// Bumped every time the wait starts over.
	activityWaitID int
	// Bumped whenever an activity result changes, so the preview rebuilds.
	activityGen int

	// The react panel (mode react) and the reply picker (mode reply): the
	// comment picked, counting comments from the top, and the emoji under
	// the cursor.
	reactTarget int
	reactChoice int
	// Scroll the picked comment into view on the next layout.
	reactFollow bool
	// A reaction is on its way to Linear.
	reacting bool

	// The assign or status picker (mode pick). Typing goes to input.
	pick *pick
	// Each team's states and people, by team id. Fetched the first time a
	// picker opens on one of its issues.
	choices map[string]*choicesSlot
	// An assignment or status change is on its way to Linear.
	updating bool

	// The comment being written, if any (mode compose).
	compose *compose
	// Where the terminal's cursor goes: in the comment box's text, when
	// it's drawn.
	composeCursor *tea.Cursor
	// Comments written but not posted yet, by compose.key. Kept until
	// posted or emptied, for this session.
	drafts map[string]string
	// A comment is on its way to Linear.
	commenting bool
	// The editor has been asked for and hasn't closed yet. Keys and new
	// comments wait until it has: keys typed before it took the terminal
	// would otherwise start a second one.
	editing bool

	// The action menu's highlighted row (mode menu).
	menuChoice int
	// The action being worked out: loading, asking, or showing its summary
	// (mode summary). nil once it's applying: the command has it then.
	run *run
	// Bumped for every run; see run.id.
	runID int
	// A run is on its way to Linear or running its commands. One at a time.
	applying bool
	// The workspace's teams, once fetched; nil until then.
	allTeams     []model.Team
	teamsLoading bool

	// Pictures by URL.
	pictures map[string]*picture
	ids      images.IDs
	// Bumped whenever a picture's state changes, so the preview rebuilds.
	imagesGen   int
	graphics    bool
	cell        images.CellSize
	cellFromTTY func() (images.CellSize, bool)
}

// New makes the app. Nothing is fetched until Init.
func New(ctx context.Context, opts Options) *Model {
	ctx, cancel := context.WithCancel(ctx)
	in := textinput.New()
	in.Prompt = ""
	st := in.Styles()
	st.Cursor.Blink = false
	in.SetStyles(st)
	in.Focus()

	m := &Model{
		ctx:           ctx,
		cancel:        cancel,
		client:        opts.Client,
		cfg:           opts.Config,
		getenv:        opts.Getenv,
		environ:       opts.Environ,
		now:           time.Now,
		tick:          func(d time.Duration, msg tea.Msg) tea.Cmd { return tea.Tick(d, func(time.Time) tea.Msg { return msg }) },
		exec:          tea.Exec,
		readClipboard: clipboard.ReadAll,
		buildPreview:  preview.Build,
		input:         in,
		showPreview:   opts.Config.File.ShowPreview,
		openIssue:     opts.OpenIssue,
		activity:      map[string]*activitySlot{},
		choices:       map[string]*choicesSlot{},
		drafts:        map[string]string{},
		pictures:      map[string]*picture{},
		graphics:      opts.Graphics,
		cell:          opts.Cell,
		cellFromTTY:   opts.CellSizeFromTTY,
	}
	if m.getenv == nil {
		m.getenv = os.Getenv
	}
	if m.environ == nil {
		m.environ = os.Environ()
	}
	if m.cell.Width <= 0 || m.cell.Height <= 0 {
		m.cell = images.DefaultCellSize
	}
	// mash starts with templates that are wrong, so that one doesn't lock
	// the user out of everything else. `mash check` has room to say what is
	// wrong with each; the status line only has room to point there.
	switch n := len(opts.Config.Problems); {
	case n == 1:
		m.setStatus(statusErr, `✗ 1 template problem: run "mash check" to see it`)
	case n > 1:
		m.setStatus(statusErr, fmt.Sprintf(`✗ %d template problems: run "mash check" to see them`, n))
	}
	return m
}

// UserQuit is whether the app ended because the user quit it (q or
// ctrl+c), and not because it was killed or lost its terminal.
func (m *Model) UserQuit() bool { return m.quitting }

// Init shows the tabs we know about before favorites arrive, and starts
// loading.
func (m *Model) Init() tea.Cmd {
	for _, spec := range m.buildSpecs(nil) {
		m.tabs = append(m.tabs, newTab(spec))
		m.reload(len(m.tabs) - 1)
	}
	// Opened with an issue: start on its tab, reading it full screen.
	if m.openIssue != "" {
		m.active = len(m.tabs) - 1
		m.fullscreen = true
	}
	m.spawn(m.fetchFavorites())
	m.restartRefreshTimer()
	if m.graphics {
		m.spawn(tea.Raw(images.RequestCellSize))
	}
	return m.flush()
}

// buildSpecs is the tabs from config and favorites, plus the command-line
// issue's tab.
func (m *Model) buildSpecs(favs []model.Favorite) []tabs.TabSpec {
	specs := tabs.Build(m.cfg.File, favs)
	if m.openIssue == "" {
		return specs
	}
	return append(specs, tabs.TabSpec{
		Label:      m.openIssue,
		Source:     model.Source{Kind: model.SourceIssue, ID: m.openIssue},
		FixedLabel: true,
		Sort:       model.SortLinear,
		Columns:    model.DefaultColumns(),
	})
}

// spawn queues a command to return from this Update.
func (m *Model) spawn(c tea.Cmd) {
	if c != nil {
		m.pending = append(m.pending, c)
	}
}

func (m *Model) flush() tea.Cmd {
	cmds := m.pending
	m.pending = nil
	return tea.Batch(cmds...)
}

func (m *Model) activeTab() *Tab {
	if m.active < 0 || m.active >= len(m.tabs) {
		return nil
	}
	return m.tabs[m.active]
}

// selected is the issue keys act on: the one picked in the search box
// while it's open full screen, else the active tab's selected issue.
func (m *Model) selected() (model.Issue, bool) {
	if m.peek != nil {
		return *m.peek, true
	}
	t := m.activeTab()
	if t == nil {
		return model.Issue{}, false
	}
	return t.selected()
}

func (m *Model) setStatus(kind statusKind, text string) {
	m.status.Kind = kind
	m.status.Text = text
	m.status.id++
	// A success fades after a few seconds; info and errors stay.
	if kind == statusOK {
		m.spawn(m.tick(3*time.Second, statusTimeoutMsg{id: m.status.id}))
	}
}

// --------------------------------------------------------------- picker

// pick is the open assign or status picker.
type pick struct {
	kind       picker.Kind
	uuid       string
	identifier string
	teamID     string
	// The assignee or state the issue has now ("" for unassigned).
	currentID string
	// Index into the options as currently narrowed.
	choice int
	// Put the cursor on its starting option once the choices are in.
	placed bool
	// A run's question: these options instead of the team's choices, and
	// picking one answers it.
	forRun bool
	fixed  []picker.Option
	// The question, for a run's picker.
	title string
	// Start the cursor on what the issue has now, as a status picker does.
	onCurrent bool
	// For a run's question that also takes what you type (an SLA's
	// length): the option that typing makes, if it makes one.
	typed func(query string) (picker.Option, bool)
}

type choicesSlot struct {
	result  *choicesDoneMsg
	loading bool
}

// --------------------------------------------------------------- runs

type waitKind int

const (
	waitNone waitKind = iota
	waitLabels
	waitTeams
	waitTeam
)

// run is an action with Linear steps, from the moment it starts until its
// result is reported. Owned by the model until it applies; then by the
// apply command, until it comes back as actionAppliedMsg.
type run struct {
	// Tells this run's fetches from those of a run that was dropped.
	id int
	// A copy, with a legacy command turned into its run step.
	action action.Action
	ticket resolve.Ticket
	uuid   string
	// The issue as it was when the run started, for run templates.
	issue model.Issue
	// Per step index: the id picked when it asked. Missing until then.
	answers map[int]string
	// The issue it duplicates, once picked (a duplicate status asks).
	original *resolve.Original
	plan     *resolve.Plan
	// The issue's labels and cycle are in (with the rest of ticket, fresh
	// from Linear).
	labelsLoaded bool
	// What it waits for before it can go on, if anything.
	waiting  waitKind
	waitTeam string
	// The step the open picker answers.
	asking int
	// When its summary, or a picker that appeared on its own (data
	// arrived), opened; zero for a picker a key opened. See guardsEnter.
	shownAt time.Time
}

// --------------------------------------------------------------- comments

// compose is a comment being written, from c or R until it's posted or
// put away.
type compose struct {
	// Which draft this is: the issue's uuid, or for a reply, the uuid, "/"
	// and the id of the comment that starts the thread.
	key       string
	uuid      string
	updatedAt string
	note      draft.Note
	// For a reply: the comment that starts the thread (Linear's threads
	// are one level deep, so a reply to a reply goes there too).
	parentID string
	// The temporary file the editor has open, while it does.
	path string

	area textarea.Model
	// Showing the text rendered, as it will look posted (ctrl+r).
	previewing bool
	// Esc asked whether to keep the text as a draft, and waits for y, n
	// or esc.
	closing bool
	// What a reply starts with: a mention of who it answers. Left as it
	// is, it isn't worth keeping as a draft.
	prefill string
	// The issue's team: its people to mention, and its key, which "#117"
	// means.
	teamID  string
	teamKey string
	// The issue's assignee's handle, "" for none: someone on the ticket.
	assignee string
	// The workspace's URL key, for the profile links mentions become.
	org string
	// Handles picked from the list or put in for a reply, lower-cased, as
	// Linear spells them. Turned into mentions on posting, along with
	// anyone in the team's people.
	handles map[string]string

	// The word at the cursor, the suggestion picked in its list, and the
	// word (and row) esc closed the list on.
	token     mention.Token
	choice    int
	closed    mention.Token
	closedRow int
	// Linear's answers by search term, and the latest search's id: only
	// the latest one's pause goes on to ask.
	searched map[string]*searchResult
	searchID int
}

// --------------------------------------------------------------- activity

type activityResult struct {
	// The issue's updatedAt when this was asked for. Once the issue has
	// changed since, its activity is fetched again.
	updatedAt string
	activity  *model.Activity
	err       string
}

type activitySlot struct {
	// The latest answer. It stays on screen while a newer one loads.
	result  *activityResult
	loading bool
}

type activityWait struct{ uuid, updatedAt string }

// --------------------------------------------------------------- images

type picture struct {
	state preview.ImageState
	id    uint32
	enc   images.Encoded
	// The size of each of its placements in the terminal, by placement id.
	// Transmit makes placement 1; the preview asks for one more per other
	// size it draws the picture at.
	placed map[uint32]size
}

type size struct{ cols, rows int }

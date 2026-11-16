package app

import (
	"context"

	"github.com/delianides/linear-tui/internal/images"
	"github.com/delianides/linear-tui/internal/linear"
	"github.com/delianides/linear-tui/internal/model"
)

// Client is what the app asks of Linear. *linear.Client is the real one;
// tests use a fake.
type Client interface {
	Favorites(ctx context.Context) ([]model.Favorite, error)
	Issues(ctx context.Context, source model.Source) (linear.IssuesResult, error)
	Activity(ctx context.Context, issueID string) (model.Activity, error)
	React(ctx context.Context, commentID, emojiName string) error
	Unreact(ctx context.Context, reactionID string) error
	Comment(ctx context.Context, issueID, body, parentID string) error
	SearchIssues(ctx context.Context, term string) ([]model.IssueRef, error)
	TeamChoices(ctx context.Context, teamID string) (model.TeamChoices, error)
	Teams(ctx context.Context) ([]model.Team, error)
	IssueNow(ctx context.Context, issueID string) (model.IssueNow, error)
	Apply(ctx context.Context, issueID string, ch model.Changes) (linear.Updated, error)
	Assign(ctx context.Context, issueID, assigneeID string) error
	Move(ctx context.Context, issueID, stateID string) error
	MarkDuplicate(ctx context.Context, issueID, originalID string) error
	Download(ctx context.Context, url string, limit int64) ([]byte, error)
	// Prompt is what a template needs from the issue, fetched now.
	Prompt(ctx context.Context, issueID string) (model.Prompt, error)
}

var _ Client = (*linear.Client)(nil)

// Messages from background work and timers back to Update.

// fetchedMsg is a tab's issues, or the favorites, as fetched (or why not).
type fetchedMsg struct {
	favorites bool
	source    model.Source
	// The tab's generation when this was asked for; a newer refresh makes
	// it stale.
	generation int
	issues     linear.IssuesResult
	favs       []model.Favorite
	err        error
}

// actionDoneMsg is an action made only of commands, finished.
type actionDoneMsg struct {
	name    string
	ok      bool
	message string
}

type statusTimeoutMsg struct{ id int }

// refreshDueMsg is the background refresh timer going off. Carries the
// timer's id so a timer that was replaced (tab switch, r) is ignored.
type refreshDueMsg struct{ id int }

// activityDueMsg: the selection has settled on an issue; fetch its
// activity. Carries the wait's id, like refreshDueMsg.
type activityDueMsg struct{ id int }

type activityDoneMsg struct {
	uuid string
	// The issue's updatedAt when this was asked for.
	updatedAt string
	activity  model.Activity
	err       error
}

// reactedMsg is a reaction added or taken back (or why not).
type reactedMsg struct {
	// The issue's uuid and updatedAt, to fetch its activity again after.
	uuid, updatedAt string
	glyph           string
	add             bool
	err             error
}

type choicesDoneMsg struct {
	teamID  string
	choices model.TeamChoices
	err     error
}

// updatedMsg is an assignment or status change sent (or why not).
type updatedMsg struct {
	// What to say when it worked, and what we were trying when it didn't.
	done, doing string
	err         error
}

type commentedMsg struct {
	// The draft it came from, to drop once it's posted.
	key        string
	uuid       string
	updatedAt  string
	identifier string
	parentID   string
	err        error
}

// labelsDoneMsg is a run's issue as it is now (labels, cycle, team,
// status...), fetched before resolving its steps.
type labelsDoneMsg struct {
	runID int
	now   model.IssueNow
	err   error
}

type teamsDoneMsg struct {
	teams []model.Team
	err   error
}

// outcome is how applying a run went.
type outcome struct {
	// The update went to Linear and was accepted.
	updated bool
	// The identifier of the issue it was linked to as a duplicate, when it
	// was.
	linked string
	// Why the update failed; then no command ran.
	updateFailed string
	// Why a command failed; the ones after it didn't run.
	runFailed string
	// The identifier after the update (a team move changes it).
	identifier string
}

// actionAppliedMsg is a run back from Linear and its commands.
type actionAppliedMsg struct {
	run     *run
	outcome outcome
}

// imageLoadedMsg is a picture downloaded and encoded (or why not).
type imageLoadedMsg struct {
	url string
	enc images.Encoded
	err error
}

// imageSentMsg: the picture's transmit has been written to the terminal,
// so its placeholder cells may be drawn.
type imageSentMsg struct{ url string }

// editorClosedMsg is the comment editor quitting: err is nil when it exited
// cleanly. path is the file it had open, which ties it to its compose.
type editorClosedMsg struct {
	path string
	err  error
}

// searchDueMsg: typing paused on an issue reference; search for it unless
// a newer search has started since. See compose.searchID.
type searchDueMsg struct {
	id   int
	term string
}

// searchDoneMsg is Linear's answer to an issue search.
type searchDoneMsg struct {
	term string
	refs []model.IssueRef
	err  error
}

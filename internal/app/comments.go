package app

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/delianides/linear-tui/internal/columns"
	"github.com/delianides/linear-tui/internal/draft"
	"github.com/delianides/linear-tui/internal/mention"
	"github.com/delianides/linear-tui/internal/model"
)

// maxCommentFile is the most of the edited file read back.
const maxCommentFile = 1024 * 1024

// startComment (c) writes a new comment on the selected issue.
func (m *Model) startComment() {
	if m.activeTab() == nil {
		return
	}
	issue, ok := m.selected()
	if !ok {
		m.setStatus(statusErr, "no issue selected")
		return
	}
	m.beginCompose(issue, -1)
}

// startReply (R) picks a comment to reply to, starting with the one you're
// reading.
func (m *Model) startReply() {
	if m.activeTab() == nil {
		return
	}
	issue, ok := m.selected()
	if !ok {
		m.setStatus(statusErr, "no issue selected")
		return
	}
	// Comments live in the preview, so make sure there is one.
	if m.preview.area == nil {
		m.fullscreen = true
	}
	a := m.readyActivity(issue.UUID)
	if a == nil {
		m.setStatus(statusInfo, "activity is still loading; try again in a moment")
		return
	}
	n := a.CommentCount()
	if n == 0 {
		m.setStatus(statusInfo, "no comments to reply to; c writes a new one")
		return
	}
	m.reactTarget = m.commentOnScreen(issue.UUID, n)
	m.reactFollow = true
	m.mode = modeReply
}

func (m *Model) onReplyKey(msg tea.KeyPressMsg) {
	switch {
	case is(msg, "esc", "q", "R"):
		m.mode = modeNormal
	case is(msg, "j", "down"):
		m.moveReactTarget(1)
	case is(msg, "k", "up"):
		m.moveReactTarget(-1)
	case is(msg, "enter"):
		m.mode = modeNormal
		if issue, ok := m.selected(); ok {
			m.beginCompose(issue, m.reactTarget)
		}
	}
}

// beginCompose opens the comment box on issue: a new comment (replyTo <
// 0), or a reply to its replyTo'th comment, which shows above the text.
// What you wrote last time is back; a reply starts by mentioning who
// you're answering.
func (m *Model) beginCompose(issue model.Issue, replyTo int) {
	if m.editing {
		return // the editor hasn't closed yet
	}
	if m.commenting {
		m.setStatus(statusInfo, "still posting the last comment")
		return
	}
	c := &compose{
		key:       issue.UUID,
		uuid:      issue.UUID,
		updatedAt: issue.UpdatedAt,
		note:      draft.Note{Identifier: issue.Identifier, Title: issue.Title},
		teamID:    issue.TeamID,
		teamKey:   teamKey(issue.Identifier),
		assignee:  issue.Assignee,
		org:       mention.Org(issue.URL),
		handles:   map[string]string{},
		searched:  map[string]*searchResult{},
	}
	placeholder := "Write a comment…"
	if replyTo >= 0 {
		act := m.readyActivity(issue.UUID)
		if act == nil {
			m.setStatus(statusInfo, "activity is still loading; try again in a moment")
			return
		}
		// The comment answered, and the one that starts its thread.
		e := act.CommentEntry(replyTo)
		thread := act.ThreadStart(replyTo)
		if e == nil || thread == nil {
			return
		}
		ago := columns.Ago(e.At, m.now())
		if ago != "" {
			ago += " ago"
		}
		c.note.ReplyTo = &draft.ReplyTo{Author: e.Actor, Ago: ago, Body: e.Comment.Body}
		c.parentID = thread.ID
		c.key = issue.UUID + "/" + thread.ID
		placeholder = "Write a reply…"
		// A person, and not you: mention them, so they hear about it.
		if id := e.Comment.AuthorID; id != "" && id != act.ViewerID && e.Actor != "" {
			c.prefill = "@" + e.Actor + " "
			c.handles[strings.ToLower(e.Actor)] = e.Actor
		}
	}
	text, ok := m.drafts[c.key]
	if !ok {
		text = c.prefill
	}
	m.closeCompose()
	c.area = newCommentArea(placeholder)
	m.compose = c
	m.mode = modeCompose
	m.sizeCompose()
	c.area.SetValue(text)
	m.composeMoved()
	if c.teamID != "" {
		m.loadChoices(c.teamID)
	}
}

// teamKey is the team part of an identifier: "PMS" for "PMS-117".
func teamKey(identifier string) string {
	key, _, _ := strings.Cut(identifier, "-")
	return key
}

func (m *Model) closeCompose() {
	m.compose = nil
	if m.mode == modeCompose {
		m.mode = modeNormal
	}
}

// env is an environment variable, "" when unset.
func (m *Model) env(name string) string { return m.getenv(name) }

// openEditor writes the draft to a file and hands the terminal to the
// editor on it; editorClosed carries on once it quits.
func (m *Model) openEditor() {
	c := m.compose
	if c == nil || m.editing {
		return
	}
	dir := strings.TrimRight(m.env("TMPDIR"), "/")
	if dir == "" {
		dir = "/tmp"
	}
	c.path = fmt.Sprintf("%s/ltui-%s-%d.md", dir, c.note.Identifier, m.now().UnixNano())
	text := draft.Template(m.drafts[c.key], c.note)
	if err := writeNew(c.path, text); err != nil {
		m.setStatus(statusErr, "couldn't write the comment to a file: "+err.Error())
		m.closeCompose()
		return
	}
	// Through the shell, so an editor setting with arguments ("code -w") works.
	editor := m.env("VISUAL")
	if editor == "" {
		editor = m.env("EDITOR")
	}
	if editor == "" {
		editor = "vi"
	}
	cmd := &editorCommand{Cmd: exec.Command("/bin/sh", "-c", editor+` "$1"`, "ltui", c.path)}
	path := c.path
	m.spawn(m.exec(cmd, func(err error) tea.Msg {
		// Bubble Tea passes on its own error from taking the terminal back
		// even when the editor exited cleanly; what the editor did is what
		// counts. Its err stands only when the editor never ran.
		if cmd.ran {
			err = cmd.err
		}
		return editorClosedMsg{path: path, err: err}
	}))
	m.editing = true
}

// editorCommand runs the editor for tea.Exec, remembering how the editor
// itself ended.
type editorCommand struct {
	*exec.Cmd
	ran bool
	err error
}

func (c *editorCommand) Run() error {
	c.ran = true
	c.err = c.Cmd.Run()
	return c.err
}

// The editor gets the terminal, unless set otherwise.
func (c *editorCommand) SetStdin(r io.Reader) {
	if c.Stdin == nil {
		c.Stdin = r
	}
}

func (c *editorCommand) SetStdout(w io.Writer) {
	if c.Stdout == nil {
		c.Stdout = w
	}
}

func (c *editorCommand) SetStderr(w io.Writer) {
	if c.Stderr == nil {
		c.Stderr = w
	}
}

// writeNew writes a file that mustn't exist yet.
func writeNew(path, text string) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(text); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// editorClosed puts what you wrote in the editor back in the comment box.
// err is nil when the editor exited cleanly; otherwise the box keeps what
// it had. A close for any file but the current compose's is ignored.
func (m *Model) editorClosed(path string, err error) {
	// The terminal forgot the pictures while the editor had the screen.
	m.retransmitImages()
	c := m.compose
	if c == nil || path != c.path {
		return
	}
	m.editing = false
	defer os.Remove(c.path)
	if err != nil {
		// Like `:cq` in vim: quitting with an error leaves things as they were.
		if _, exited := errors.AsType[*exec.ExitError](err); exited {
			m.setStatus(statusInfo, "the editor quit with an error, so the text is as it was")
		} else {
			m.setStatus(statusErr, "couldn't open your editor: "+err.Error())
		}
		return
	}
	text, err := readLimited(c.path, maxCommentFile)
	if err != nil {
		m.setStatus(statusErr, "couldn't read the comment back: "+err.Error())
		return
	}
	body := draft.Extract(text)
	m.drafts[c.key] = body
	c.area.SetValue(body)
	m.composeMoved()
}

func readLimited(path string, limit int64) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return "", err
	}
	if int64(len(b)) > limit {
		return "", fmt.Errorf("it's over %d bytes", limit)
	}
	return string(b), nil
}

// postComment sends what's in the box, with each @handle of someone in
// the workspace turned into a mention. It stays a draft until Linear has
// it.
func (m *Model) postComment() {
	c := m.compose
	if c == nil {
		return
	}
	text := strings.TrimRight(c.area.Value(), " \t\r\n")
	if strings.TrimSpace(text) == "" {
		m.setStatus(statusInfo, "nothing written yet")
		return
	}
	m.drafts[c.key] = text
	body := mention.ToLinear(mention.IssueNumbers(text, c.teamKey), c.org, m.knownHandle)
	job := commentedMsg{key: c.key, uuid: c.uuid, updatedAt: c.updatedAt, identifier: c.note.Identifier, parentID: c.parentID}
	ctx, client := m.ctx, m.client
	m.spawn(func() tea.Msg {
		job.err = client.Comment(ctx, job.uuid, body, job.parentID)
		return job
	})
	m.commenting = true
	m.closeCompose()
	m.setStatus(statusInfo, fmt.Sprintf("posting on %s…", job.identifier))
}

// knownHandle is a handle as Linear spells it, when it's someone the box
// knows: picked from the list, the person a reply answers, or anyone in
// the team's people.
func (m *Model) knownHandle(h string) (string, bool) {
	c := m.compose
	lower := strings.ToLower(h)
	if got, ok := c.handles[lower]; ok {
		return got, true
	}
	people, _ := m.people()
	for _, p := range people {
		if strings.ToLower(p.DisplayName) == lower {
			return p.DisplayName, true
		}
	}
	return "", false
}

func (m *Model) onCommented(msg commentedMsg) {
	m.commenting = false
	reply := msg.parentID != ""
	if msg.err != nil {
		again := "c"
		if reply {
			again = "R on that thread"
		}
		m.setStatus(statusErr, fmt.Sprintf("couldn't post on %s: %s (draft kept; %s to try again)", msg.identifier, msg.err, again))
		return
	}
	delete(m.drafts, msg.key)
	verb := "Commented"
	if reply {
		verb = "Replied"
	}
	m.setStatus(statusOK, fmt.Sprintf("%s on %s", verb, msg.identifier))
	m.loadActivity(msg.uuid, msg.updatedAt)
}

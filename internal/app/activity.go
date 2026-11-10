package app

import (
	"fmt"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/delianides/linear-tui/internal/model"
	"github.com/delianides/linear-tui/internal/preview"
)

// activityPause is how long the selection must rest on an issue before its
// activity is fetched, so moving through the list doesn't send a request
// per issue.
const activityPause = 300 * time.Millisecond

// activityFor is the previewed issue's activity, as far as we know it.
// Asks for it when we don't have it or the issue has changed since, after
// a short pause.
func (m *Model) activityFor(issue model.Issue) preview.ActivityView {
	slot := m.activity[issue.UUID]
	if slot == nil {
		slot = &activitySlot{}
	}
	fresh := slot.result != nil && slot.result.updatedAt == issue.UpdatedAt
	if slot.loading || fresh {
		// Nothing to fetch for this one; drop a wait for one we moved past.
		if m.activityWait != nil && m.activityWait.uuid != issue.UUID {
			m.activityWait = nil
		}
	} else {
		m.waitForActivity(issue)
	}
	r := slot.result
	switch {
	case r == nil:
		return preview.ActivityView{State: preview.ActivityLoading}
	case r.activity == nil:
		return preview.ActivityView{State: preview.ActivityFailed, Err: r.err}
	}
	return preview.ActivityView{State: preview.ActivityReady, Activity: r.activity}
}

// readyActivity is the issue's activity, when we have it.
func (m *Model) readyActivity(uuid string) *model.Activity {
	slot := m.activity[uuid]
	if slot == nil || slot.result == nil {
		return nil
	}
	return slot.result.activity
}

func (m *Model) waitForActivity(issue model.Issue) {
	if m.activityWait != nil && m.activityWait.uuid == issue.UUID {
		return // already waiting
	}
	m.activityWait = &activityWait{uuid: issue.UUID, updatedAt: issue.UpdatedAt}
	m.activityWaitID++
	m.spawn(m.tick(activityPause, activityDueMsg{id: m.activityWaitID}))
}

func (m *Model) onActivityDue(id int) {
	if id != m.activityWaitID {
		return // the selection moved on
	}
	w := m.activityWait
	if w == nil {
		return
	}
	m.loadActivity(w.uuid, w.updatedAt)
	m.activityWait = nil
}

// loadActivity fetches an issue's activity now, unless that's already
// happening.
func (m *Model) loadActivity(uuid, updatedAt string) {
	slot := m.activity[uuid]
	if slot == nil {
		slot = &activitySlot{}
		m.activity[uuid] = slot
	}
	if slot.loading {
		return
	}
	slot.loading = true
	ctx, client := m.ctx, m.client
	m.spawn(func() tea.Msg {
		a, err := client.Activity(ctx, uuid)
		return activityDoneMsg{uuid: uuid, updatedAt: updatedAt, activity: a, err: err}
	})
}

func (m *Model) onActivityDone(msg activityDoneMsg) {
	slot := m.activity[msg.uuid]
	if slot == nil {
		return
	}
	slot.loading = false
	if msg.err != nil && slot.result != nil && slot.result.activity != nil {
		// Keep showing what we have. Marking it current stops it from
		// being asked for again on every redraw; r tries again.
		m.setStatus(statusErr, "couldn't refresh activity: "+msg.err.Error())
		slot.result.updatedAt = msg.updatedAt
		return
	}
	res := &activityResult{updatedAt: msg.updatedAt}
	if msg.err != nil {
		res.err = msg.err.Error()
	} else {
		a := msg.activity.Only(m.cfg.File.Activity)
		res.activity = &a
	}
	slot.result = res
	m.activityGen++
}

// ------------------------------------------------------------ reactions

// startReact (e) opens the react panel on the comment you're reading.
func (m *Model) startReact() {
	if len(m.cfg.Reactions) == 0 {
		m.setStatus(statusErr, "no reactions set up (see reactions in the config)")
		return
	}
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
		m.setStatus(statusInfo, "no comments to react to")
		return
	}
	m.reactTarget = m.commentOnScreen(issue.UUID, n)
	m.reactChoice = 0
	m.reactFollow = true
	m.mode = modeReact
}

// commentOnScreen is the comment you're most likely looking at: the last
// one that starts on screen, else the one you're partway through, else
// the newest.
func (m *Model) commentOnScreen(uuid string, n int) int {
	rows := m.preview.comments
	area := m.preview.area
	// Only trust positions laid out for this issue.
	if area == nil || len(rows) != n || m.preview.uuid != uuid {
		return n - 1
	}
	top := m.preview.scroll
	for i := n - 1; i >= 0; i-- {
		// Starts on screen, or above it (so you're partway through it).
		if rows[i].Top < top+area.height {
			return i
		}
	}
	return n - 1
}

func (m *Model) onReactKey(msg tea.KeyPressMsg) {
	n := len(m.cfg.Reactions)
	switch {
	case is(msg, "esc", "q", "e"):
		m.mode = modeNormal
	case is(msg, "j", "down"):
		m.moveReactTarget(1)
	case is(msg, "k", "up"):
		m.moveReactTarget(-1)
	case is(msg, "h", "left"):
		m.reactChoice = (m.reactChoice + n - 1) % n
	case is(msg, "l", "right"):
		m.reactChoice = (m.reactChoice + 1) % n
	case is(msg, "enter", "space"):
		m.sendReaction(m.reactChoice)
	default:
		if d, ok := digit(msg); ok && d <= n {
			m.sendReaction(d - 1)
		}
	}
}

func (m *Model) moveReactTarget(delta int) {
	issue, ok := m.selected()
	if !ok {
		return
	}
	a := m.readyActivity(issue.UUID)
	if a == nil {
		return
	}
	n := a.CommentCount()
	if n == 0 {
		return
	}
	m.reactTarget = max(0, min(m.reactTarget+delta, n-1))
	m.reactFollow = true
}

// sendReaction adds cfg.Reactions[choice] to the picked comment, or takes
// it back if it's already yours. Closes the panel.
func (m *Model) sendReaction(choice int) {
	m.mode = modeNormal
	if m.reacting {
		m.setStatus(statusInfo, "still sending the last reaction")
		return
	}
	issue, ok := m.selected()
	if !ok {
		return
	}
	slot := m.activity[issue.UUID]
	if slot == nil || slot.result == nil || slot.result.activity == nil {
		return
	}
	a := slot.result.activity
	c := a.Comment(m.reactTarget)
	if c == nil {
		return
	}
	e := m.cfg.Reactions[choice]
	mine := c.ReactionBy(a.ViewerID, e.Name)
	uuid, updatedAt := issue.UUID, slot.result.updatedAt
	add := mine == nil
	target := c.ID
	verb := "adding"
	if !add {
		target = mine.ID
		verb = "taking back"
	}
	m.setStatus(statusInfo, fmt.Sprintf("%s %s…", verb, e.Glyph))
	ctx, client := m.ctx, m.client
	m.spawn(func() tea.Msg {
		var err error
		if add {
			err = client.React(ctx, target, e.Name)
		} else {
			err = client.Unreact(ctx, target)
		}
		return reactedMsg{uuid: uuid, updatedAt: updatedAt, glyph: e.Glyph, add: add, err: err}
	})
	m.reacting = true
}

func (m *Model) onReacted(msg reactedMsg) {
	m.reacting = false
	if msg.err != nil {
		m.setStatus(statusErr, "couldn't react: "+msg.err.Error())
		return
	}
	what := "added"
	if !msg.add {
		what = "taken back"
	}
	m.setStatus(statusOK, msg.glyph+" "+what)
	m.loadActivity(msg.uuid, msg.updatedAt)
}

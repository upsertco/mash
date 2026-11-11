package app

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"

	"github.com/delianides/linear-tui/internal/images"
	"github.com/delianides/linear-tui/internal/keys"
	"github.com/delianides/linear-tui/internal/model"
)

// Update handles one message, then lays out what the next frame needs
// (scroll positions, the preview, the activity to fetch).
func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	m.handle(msg)
	if m.quitting {
		m.cancel()
		var ids []uint32
		for _, p := range m.pictures {
			// Any picture with an id may be in the terminal by now.
			if p.id != 0 {
				ids = append(ids, p.id)
			}
		}
		m.pending = nil
		if len(ids) > 0 {
			// Free the terminal's copies too, or it keeps the pixels around.
			return m, tea.Sequence(tea.Raw(images.Delete(ids...)), tea.Quit)
		}
		return m, tea.Quit
	}
	m.layout()
	return m, m.flush()
}

func (m *Model) handle(msg tea.Msg) {
	if cs, ok := images.CellSizeFromMsg(msg); ok {
		m.cell = cs
		return
	}
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		if m.cellFromTTY != nil {
			if cs, ok := m.cellFromTTY(); ok {
				m.cell = cs
			}
		}
	case tea.KeyPressMsg:
		m.onKey(msg)
	case tea.MouseWheelMsg:
		m.onWheel(msg)
	case fetchedMsg:
		m.onFetched(msg)
	case actionDoneMsg:
		if msg.ok {
			m.setStatus(statusOK, "✓ "+msg.name)
		} else {
			m.setStatus(statusErr, fmt.Sprintf("✗ %s: %s", msg.name, msg.message))
		}
	case statusTimeoutMsg:
		if msg.id == m.status.id && m.status.Kind == statusOK {
			m.status.Kind = statusNone
		}
	case refreshDueMsg:
		if msg.id == m.refreshID {
			m.refreshActive()
		}
	case activityDueMsg:
		m.onActivityDue(msg.id)
	case activityDoneMsg:
		m.onActivityDone(msg)
	case reactedMsg:
		m.onReacted(msg)
	case choicesDoneMsg:
		m.onChoicesDone(msg)
	case updatedMsg:
		m.onUpdated(msg)
	case commentedMsg:
		m.onCommented(msg)
	case labelsDoneMsg:
		m.onLabelsDone(msg)
	case teamsDoneMsg:
		m.onTeamsDone(msg)
	case actionAppliedMsg:
		m.onActionApplied(msg)
	case imageLoadedMsg:
		m.onImageLoaded(msg)
	case imageSentMsg:
		m.onImageSent(msg)
	case findDueMsg:
		m.onFindDue(msg)
	case findDoneMsg:
		m.onFindDone(msg)
	case peekFetchedMsg:
		m.onPeekFetched(msg)
	case editorClosedMsg:
		m.editorClosed(msg.path, msg.err)
	case searchDueMsg:
		m.onSearchDue(msg)
	case searchDoneMsg:
		m.onSearchDone(msg)
	default:
		// A paste, and the text input's own messages (its cursor blinks),
		// go to the input while one is open.
		m.onInputMsg(msg)
	}
}

// ------------------------------------------------------------ keys

// Lock keys change what a key types but don't make it a different key.
const lockMods = tea.ModCapsLock | tea.ModNumLock | tea.ModScrollLock

// is reports whether msg is any of the named keys: one character ("j",
// "G", "?"), "ctrl+" and a character, or a key name as Bubble Tea spells
// it ("enter", "esc", "shift+tab", "pgdown", "space").
func is(msg tea.KeyPressMsg, names ...string) bool {
	for _, name := range names {
		if r, size := utf8.DecodeRuneInString(name); size == len(name) {
			if (keys.Key{Rune: r}).Matches(msg) {
				return true
			}
			continue
		}
		if rest, ok := cutCtrl(name); ok {
			if (keys.Key{Rune: rest, Ctrl: true}).Matches(msg) {
				return true
			}
			continue
		}
		k := msg.Key()
		k.Mod &^= lockMods
		if k.Keystroke() == name {
			return true
		}
	}
	return false
}

func cutCtrl(name string) (rune, bool) {
	const prefix = "ctrl+"
	if len(name) <= len(prefix) || name[:len(prefix)] != prefix {
		return 0, false
	}
	r, size := utf8.DecodeRuneInString(name[len(prefix):])
	return r, size == len(name)-len(prefix)
}

// digit is the number key 1-9 pressed, if any.
func digit(msg tea.KeyPressMsg) (int, bool) {
	for n := 1; n <= 9; n++ {
		if (keys.Key{Rune: rune('0' + n)}).Matches(msg) {
			return n, true
		}
	}
	return 0, false
}

func (m *Model) onKey(msg tea.KeyPressMsg) {
	if m.editing {
		// Typed before the editor took the terminal; they were meant for
		// the editor, not the app.
		return
	}
	if is(msg, "ctrl+c") {
		m.quitting = true
		return
	}
	switch m.mode {
	case modeHelp:
		m.mode = modeNormal // any key closes help
	case modeFilter:
		m.onFilterKey(msg)
	case modeReact:
		m.onReactKey(msg)
	case modePick:
		m.onPickKey(msg)
	case modeReply:
		m.onReplyKey(msg)
	case modeCompose:
		m.onComposeKey(msg)
	case modeMenu:
		m.onMenuKey(msg)
	case modeSummary:
		m.onSummaryKey(msg)
	case modeFind:
		m.onFindKey(msg)
	case modeNormal:
		// An error stays visible until the next key press.
		if m.status.Kind == statusErr {
			m.status.Kind = statusNone
		}
		m.onNormalKey(msg)
		// Filter, help, the menu, or anything else that leaves the list
		// cancels a run still waiting for data.
		if m.mode != modeNormal {
			m.cancelWaitingRun()
		}
	}
}

func (m *Model) resetInput(value string) {
	m.input.SetValue(value)
	m.input.CursorEnd()
}

// editInput hands a key to the text input. ctrl+v reads the clipboard
// here rather than in the input, so its text arrives as a paste and gets
// the same cleaning.
func (m *Model) editInput(msg tea.KeyPressMsg) {
	if key.Matches(msg, m.input.KeyMap.Paste) {
		read := m.readClipboard
		m.spawn(func() tea.Msg {
			text, err := read()
			if err != nil || text == "" {
				return nil
			}
			return tea.PasteMsg{Content: text}
		})
		return
	}
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(msg)
	m.spawn(cmd)
}

// hasInput reports whether the current mode types into the text input.
func (m *Model) hasInput() bool {
	return m.mode == modeFilter || m.mode == modeMenu || m.mode == modePick || m.mode == modeFind
}

// onInputMsg hands a message that isn't a key to the text input, when one
// is open, and carries on as typing does if that changed the text. Pasted
// text loses its line breaks: these are one-line boxes.
func (m *Model) onInputMsg(msg tea.Msg) {
	if m.editing {
		return
	}
	// The comment box keeps a paste's line breaks.
	if m.mode == modeCompose && m.compose != nil {
		m.editCompose(msg)
		return
	}
	if !m.hasInput() {
		return
	}
	if p, ok := msg.(tea.PasteMsg); ok {
		p.Content = oneLine(p.Content)
		msg = p
	}
	before := m.input.Value()
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(msg)
	m.spawn(cmd)
	if m.input.Value() != before {
		m.inputEdited()
	}
}

// inputEdited follows a change to what's typed: the filter narrows the
// list; the menu and picker go back to the best match.
func (m *Model) inputEdited() {
	switch m.mode {
	case modeFilter:
		if t := m.activeTab(); t != nil {
			t.filter = m.input.Value()
			t.rebuild(t.selectedUUID())
		}
	case modeMenu:
		m.menuChoice = 0
	case modePick:
		if p := m.pick; p != nil {
			p.choice = 0
			p.placed = true
		}
	case modeFind:
		m.findEdited()
	}
}

// oneLine joins text's lines with a space, dropping blank ones.
func oneLine(text string) string {
	isBreak := func(r rune) bool { return r == '\r' || r == '\n' }
	if strings.IndexFunc(text, isBreak) < 0 {
		return text
	}
	return strings.Join(strings.FieldsFunc(text, isBreak), " ")
}

func (m *Model) onFilterKey(msg tea.KeyPressMsg) {
	t := m.activeTab()
	if t == nil {
		m.mode = modeNormal
		return
	}
	switch {
	case is(msg, "esc"):
		t.filter = ""
		m.mode = modeNormal
	case is(msg, "enter"):
		m.mode = modeNormal
		return
	default:
		m.editInput(msg)
		t.filter = m.input.Value()
	}
	t.rebuild(t.selectedUUID())
}

// onFullscreenKey handles keys that mean something different while the
// preview is full screen: moving keys scroll it instead. Returns false
// for keys that work the same either way.
func (m *Model) onFullscreenKey(msg tea.KeyPressMsg) bool {
	page := 10
	if m.preview.area != nil {
		page = max(1, m.preview.area.height-2)
	}
	switch {
	case is(msg, "esc", "enter"):
		// Reading an issue from the search box: back to where you were.
		if m.peek != nil {
			m.closePeek()
			return true
		}
		m.fullscreen = false
	case is(msg, "j", "down"):
		m.scrollPreview(1)
	case is(msg, "k", "up"):
		m.scrollPreview(-1)
	case is(msg, "pgdown"):
		// Not space: that opens the action menu.
		m.scrollPreview(page)
	case is(msg, "pgup"):
		m.scrollPreview(-page)
	case is(msg, "g", "home"):
		m.preview.scroll = 0
	case is(msg, "G", "end"):
		// Clamped to the last screenful by layout.
		m.preview.scroll = maxScroll
	default:
		return false
	}
	return true
}

func (m *Model) onNormalKey(msg tea.KeyPressMsg) {
	t := m.activeTab()
	if m.fullscreen && m.onFullscreenKey(msg) {
		return
	}
	switch {
	case is(msg, "q"):
		m.quitting = true
	case is(msg, "?"):
		m.mode = modeHelp
	case is(msg, "j", "down"):
		if t != nil {
			t.moveBy(1)
		}
	case is(msg, "k", "up"):
		if t != nil {
			t.moveBy(-1)
		}
	case is(msg, "ctrl+d", "ctrl+u"):
		// Half a page of the preview, like gh-dash. With the preview
		// hidden, page the list instead.
		down := is(msg, "ctrl+d")
		if a := m.preview.area; a != nil {
			half := max(1, a.height/2)
			if !down {
				half = -half
			}
			m.scrollPreview(half)
		} else if t != nil {
			if down {
				t.moveBy(10)
			} else {
				t.moveBy(-10)
			}
		}
	case is(msg, "pgdown"):
		if t != nil {
			t.moveBy(10)
		}
	case is(msg, "pgup"):
		if t != nil {
			t.moveBy(-10)
		}
	case is(msg, "g", "home"):
		if t != nil {
			t.cursor, _ = t.firstIssueRow()
		}
	case is(msg, "G", "end"):
		if t != nil {
			t.cursor, _ = t.lastIssueRow()
		}
	case is(msg, "s"):
		if t != nil {
			t.sortBy = t.sortBy.Next()
			t.rebuild(t.selectedUUID())
		}
	case is(msg, "]", "tab", "l", "right"):
		m.switchTab(1)
	case is(msg, "[", "shift+tab", "h", "left"):
		m.switchTab(-1)
	case is(msg, "p"):
		m.showPreview = !m.showPreview
	case is(msg, "enter"):
		m.fullscreen = true
	case is(msg, "space"):
		m.openMenu()
	case is(msg, "r"):
		m.refreshActive()
	case is(msg, "/"):
		if t != nil {
			m.resetInput(t.filter)
			m.mode = modeFilter
		}
	case is(msg, "F"):
		m.startFind()
	case is(msg, "esc"):
		if t != nil {
			t.filter = ""
			t.rebuild(t.selectedUUID())
		}
	default:
		if n, ok := digit(msg); ok {
			if n <= len(m.tabs) {
				m.selectTab(n - 1)
			}
		} else if name, ok := m.cfg.BoundAction(msg); ok {
			// a/S/c/R/e and the config's keybindings. Menu keys only work
			// inside the menu.
			m.startAction(name)
		}
	}
}

func (m *Model) switchTab(delta int) {
	n := len(m.tabs)
	if n == 0 {
		return
	}
	m.selectTab(((m.active+delta)%n + n) % n)
}

// selectTab switches to tab index. A tab you switch to is refreshed
// straight away and the background timer starts over for it. It opens on
// its list: a full-screen preview belongs to the issue you were reading.
func (m *Model) selectTab(index int) {
	m.closePeek()
	if index == m.active {
		return
	}
	m.active = index
	m.fullscreen = false
	m.refreshActive()
}

// ------------------------------------------------------------ mouse

func (m *Model) onWheel(msg tea.MouseWheelMsg) {
	var step int
	switch msg.Button {
	case tea.MouseWheelUp:
		step = -3
	case tea.MouseWheelDown:
		step = 3
	default:
		return
	}
	overPreview := m.preview.area != nil && msg.X >= m.preview.area.col
	if m.fullscreen || overPreview {
		// Scrolling the preview never changes the issue, so it's fine
		// under any box.
		m.scrollPreview(step)
	} else if t := m.activeTab(); t != nil && m.mode == modeNormal {
		// A box acts on the issue it opened on, so the list stays put.
		if step > 0 {
			t.moveBy(1)
		} else {
			t.moveBy(-1)
		}
	}
}

// ------------------------------------------------------------ fetching

func (m *Model) fetchFavorites() tea.Cmd {
	ctx, client := m.ctx, m.client
	return func() tea.Msg {
		favs, err := client.Favorites(ctx)
		return fetchedMsg{favorites: true, favs: favs, err: err}
	}
}

func (m *Model) reload(index int) {
	t := m.tabs[index]
	t.generation++
	t.state = tabLoading
	ctx, client, source, gen := m.ctx, m.client, t.spec.Source, t.generation
	m.spawn(func() tea.Msg {
		res, err := client.Issues(ctx, source)
		return fetchedMsg{source: source, generation: gen, issues: res, err: err}
	})
}

// refreshActive refreshes the active tab (and the activity of the issue
// you're reading) now, and starts the timer over.
func (m *Model) refreshActive() {
	if t := m.activeTab(); t != nil {
		// Already on its way; don't start a second fetch.
		if t.state != tabLoading {
			m.reload(m.active)
		}
		if m.preview.area != nil {
			if issue, ok := m.selected(); ok {
				m.loadActivity(issue.UUID, issue.UpdatedAt)
			}
		}
	}
	m.refreshPeek()
	m.restartRefreshTimer()
}

func (m *Model) restartRefreshTimer() {
	// Outdates the running timer, if any.
	m.refreshID++
	secs := m.cfg.File.RefreshSeconds
	if secs == 0 {
		return // turned off in config
	}
	m.spawn(m.tick(time.Duration(secs)*time.Second, refreshDueMsg{id: m.refreshID}))
}

func (m *Model) onFetched(msg fetchedMsg) {
	if msg.favorites {
		if msg.err != nil {
			m.setStatus(statusErr, "couldn't load favorites: "+msg.err.Error())
			return
		}
		m.applyFavorites(msg.favs)
		return
	}
	var t *Tab
	for _, c := range m.tabs {
		if c.spec.Source == msg.source && c.generation == msg.generation {
			t = c
			break
		}
	}
	if t == nil {
		return // the tab was removed or refreshed again; this is stale
	}
	// A failed refresh keeps the issues we already have on screen.
	if msg.err != nil && len(t.issues()) > 0 {
		m.setStatus(statusErr, fmt.Sprintf("couldn't refresh %s: %s", t.label(), msg.err))
		t.state = tabLoaded
		return
	}
	keep, near := t.selectedUUID(), t.cursor
	t.setResult(msg.issues, msg.err)
	t.state = tabLoaded
	if msg.err != nil {
		t.state = tabFailed
	} else if msg.issues.Name != "" {
		t.name = msg.issues.Name
	}
	t.rebuildNear(keep, near)
}

// applyFavorites rebuilds the tab list now that favorites are known. Tabs
// that already exist (same source) keep their data, selection and filter.
func (m *Model) applyFavorites(favs []model.Favorite) {
	specs := m.buildSpecs(favs)
	var activeSource *model.Source
	if t := m.activeTab(); t != nil {
		s := t.spec.Source
		activeSource = &s
	}
	old := m.tabs
	m.tabs = make([]*Tab, 0, len(specs))
	for _, spec := range specs {
		found := -1
		for i, t := range old {
			if t.spec.Source == spec.Source {
				found = i
				break
			}
		}
		if found >= 0 {
			t := old[found]
			old = append(old[:found:found], old[found+1:]...)
			t.spec = spec
			m.tabs = append(m.tabs, t)
		} else {
			m.tabs = append(m.tabs, newTab(spec))
			m.reload(len(m.tabs) - 1)
		}
	}
	m.active = 0
	if activeSource != nil {
		for i, t := range m.tabs {
			if t.spec.Source == *activeSource {
				m.active = i
			}
		}
	}
}

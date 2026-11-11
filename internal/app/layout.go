package app

import (
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/delianides/linear-tui/internal/images"
	"github.com/delianides/linear-tui/internal/issuesort"
	"github.com/delianides/linear-tui/internal/model"
	"github.com/delianides/linear-tui/internal/preview"
)

// maxScroll stands for "the bottom" until layout clamps it to the real one.
const maxScroll = 1 << 30

// reactPanelHeight is the react panel's box, under the preview text.
const reactPanelHeight = 3

// rect is an area of the screen, in cells.
type rect struct{ x, y, w, h int }

// previewArea is where the preview's scrolling part was last laid out, for
// mouse-wheel hit testing and paging.
type previewArea struct {
	// The content's left edge.
	col int
	// How many Body rows show under the pinned header.
	height int
}

type docKey struct {
	issue         model.Issue
	width, height int
	reactTarget   int
	// The SLA countdown is in minutes, so a rebuild a minute is enough,
	// and once more when its text changes, so it turns over with the
	// list's.
	minute      int64
	sla         string
	activityGen int
	imagesGen   int
	cell        images.CellSize
	graphics    bool
}

type previewState struct {
	// Rows the preview is scrolled down. Reset when the issue changes.
	scroll int
	// The issue the preview last showed.
	uuid string
	// nil while the preview is hidden.
	area *previewArea
	// Where each comment of the previewed issue was last laid out.
	comments []preview.CommentRows
	doc      preview.Doc
	key      docKey
	built    bool
}

// drawable reports whether the window is big enough to draw anything.
func (m *Model) drawable() bool { return m.height >= 4 && m.width >= 20 }

// listRows is how many issue rows fit under the column headers.
func (m *Model) listRows() int { return max(0, m.height-3-1) }

// previewWidth is the side pane's width when it's open; 0 when it's
// closed or the window is too narrow for it.
func (m *Model) previewWidth() int {
	if !m.showPreview || m.width < 90 {
		return 0
	}
	return max(36, m.width*2/5)
}

// previewPane is the area inside the preview pane (inside its border), or
// false when no preview shows.
func (m *Model) previewPane() (rect, bool) {
	if !m.drawable() {
		return rect{}, false
	}
	if _, ok := m.selected(); !ok {
		return rect{}, false
	}
	bodyH := m.height - 3
	if m.fullscreen {
		return rect{x: 1, y: 2, w: max(0, m.width-2), h: bodyH}, true
	}
	pw := m.previewWidth()
	if pw == 0 {
		return rect{}, false
	}
	return rect{x: m.width - pw + 1, y: 2, w: pw - 1, h: bodyH}, true
}

// previewContent is the text area of a pane: a column of margin each side
// and a blank row above the footer. The react panel, when open, takes the
// rows under it.
func (m *Model) previewContent(pane rect) rect {
	panel := 0
	if m.mode == modeReact {
		panel = reactPanelHeight
	}
	return rect{x: pane.x + 1, y: pane.y, w: max(0, pane.w-2), h: max(0, pane.h-1-panel)}
}

// layout works out what the next frame shows: the list's scroll, and the
// preview with its scroll clamped and the picked comment brought into
// view. Asking for the activity and pictures the preview needs happens
// here too.
func (m *Model) layout() {
	m.preview.area = nil
	if !m.drawable() {
		return
	}
	m.sizeInput()
	m.sizeCompose()
	if t := m.activeTab(); t != nil {
		t.keepCursorVisible(m.listRows())
	}
	pane, ok := m.previewPane()
	if !ok {
		return
	}
	issue, _ := m.selected()
	// A different issue starts at the top.
	if issue.UUID != m.preview.uuid {
		m.preview.uuid = issue.UUID
		m.preview.scroll = 0
	}
	c := m.previewContent(pane)
	act := m.activityFor(issue)
	doc := m.previewDoc(issue, c, act)
	if m.fetchImages(doc.Wanted) {
		doc = m.previewDoc(issue, c, act)
	}
	m.placeImages(doc.Placements)

	viewH := doc.ViewHeight(c.h)
	top := doc.MaxScroll(c.h)
	scroll := min(m.preview.scroll, top)
	if (m.mode == modeReact || m.mode == modeReply) && m.reactFollow {
		m.reactFollow = false
		if m.reactTarget < len(doc.Comments) {
			cm := doc.Comments[m.reactTarget]
			shown := min(cm.Height, viewH)
			if cm.Top < scroll || cm.Top+shown > scroll+viewH {
				scroll = min(max(cm.Top-1, 0), top) // a row of context above it
			}
		}
	}
	m.preview.scroll = scroll
	m.preview.area = &previewArea{col: c.x, height: viewH}
	m.preview.comments = doc.Comments
}

// previewDoc is the laid-out preview, rebuilt only when what it shows has
// changed.
func (m *Model) previewDoc(issue model.Issue, c rect, act preview.ActivityView) preview.Doc {
	target := -1
	if m.mode == modeReact || m.mode == modeReply {
		target = m.reactTarget
	}
	now := m.now()
	key := docKey{
		issue:       issue,
		width:       c.w,
		height:      c.h,
		reactTarget: target,
		minute:      now.Unix() / 60,
		sla:         slaText(issue, now),
		activityGen: m.activityGen,
		imagesGen:   m.imagesGen,
		cell:        m.cell,
		graphics:    m.graphics,
	}
	if m.preview.built && m.preview.key == key {
		return m.preview.doc
	}
	m.preview.doc = m.buildPreview(preview.Input{
		Issue:  issue,
		Width:  c.w,
		Height: c.h,
		// The list's clock, so the two agree.
		Now:         now,
		Images:      m.imageStates(),
		Graphics:    m.graphics,
		Cell:        m.cell,
		Activity:    act,
		ReactTarget: target,
	})
	m.preview.key = key
	m.preview.built = true
	return m.preview.doc
}

// slaText is the issue's SLA countdown at now, as the preview shows it.
func slaText(issue model.Issue, now time.Time) string {
	sla, _ := issuesort.SLAText(issue.SLABreachesAt, now)
	return sla.Text
}

func (m *Model) scrollPreview(delta int) {
	m.preview.scroll = max(0, min(m.preview.scroll+delta, maxScroll))
}

// ------------------------------------------------------------ images

const previewReady = preview.ImageReady

func (m *Model) imageStates() map[string]preview.Image {
	out := make(map[string]preview.Image, len(m.pictures))
	for url, p := range m.pictures {
		img := preview.Image{State: p.state}
		if p.state == preview.ImageReady {
			img.ID, img.PixelW, img.PixelH = p.id, p.enc.Width, p.enc.Height
		}
		out[url] = img
	}
	return out
}

// fetchImages starts downloading any of urls not already known. Reports
// whether it started any.
func (m *Model) fetchImages(urls []string) bool {
	if !m.graphics {
		return false
	}
	started := false
	for _, url := range urls {
		if _, ok := m.pictures[url]; ok {
			continue
		}
		m.pictures[url] = &picture{state: preview.ImageLoading}
		started = true
		ctx, client := m.ctx, m.client
		m.spawn(func() tea.Msg {
			b, err := client.Download(ctx, url, images.MaxBytes)
			if err != nil {
				return imageLoadedMsg{url: url, err: err}
			}
			enc, err := images.Encode(b)
			return imageLoadedMsg{url: url, enc: enc, err: err}
		})
	}
	if started {
		m.imagesGen++
	}
	return started
}

func (m *Model) onImageLoaded(msg imageLoadedMsg) {
	p := m.pictures[msg.url]
	if p == nil {
		return
	}
	if msg.err != nil {
		p.state = preview.ImageFailed
		m.imagesGen++
		return
	}
	p.id = m.ids.Next()
	p.enc = msg.enc
	// A first guess at its size; layout places it again if the preview
	// draws it at another.
	width := 80
	if pane, ok := m.previewPane(); ok {
		width = m.previewContent(pane).w
	}
	cols, rows := images.Fit(p.enc.Width, p.enc.Height, width, m.cell)
	p.placed = map[uint32]size{1: {max(1, cols), max(1, rows)}}
	url := msg.url
	// Drawn only once the transmit has gone out, so its cells never show
	// before the terminal has the picture.
	m.spawn(tea.Sequence(
		tea.Raw(transmit(p)),
		func() tea.Msg { return imageSentMsg{url: url} },
	))
}

// transmit sends p under its id and makes its placements: placement 1
// comes with the picture, the rest are placed after it, in the same write
// so they can't arrive first.
func transmit(p *picture) string {
	first := p.placed[1]
	out := images.Transmit(p.id, p.enc, first.cols, first.rows)
	for pid, sz := range p.placed {
		if pid != 1 {
			out += images.PlaceAt(p.id, pid, sz.cols, sz.rows)
		}
	}
	return out
}

func (m *Model) onImageSent(msg imageSentMsg) {
	p := m.pictures[msg.url]
	if p == nil || p.state != preview.ImageLoading || p.id == 0 {
		return
	}
	p.state = preview.ImageReady
	m.imagesGen++
}

// placeImages makes or resizes each placement whose drawn size changed.
// Placements of a picture whose transmit is still on its way wait: the
// picture isn't drawn until it's ready, and its next layout places them.
func (m *Model) placeImages(placements []preview.Placement) {
	if len(placements) == 0 {
		return
	}
	byID := make(map[uint32]*picture, len(m.pictures))
	for _, p := range m.pictures {
		if p.state == preview.ImageReady {
			byID[p.id] = p
		}
	}
	for _, pl := range placements {
		p := byID[pl.ID]
		want := size{pl.Cols, pl.Rows}
		if p == nil || p.placed[pl.Placement] == want {
			continue
		}
		p.placed[pl.Placement] = want
		m.spawn(tea.Raw(images.PlaceAt(p.id, pl.Placement, pl.Cols, pl.Rows)))
	}
}

// retransmitImages sends every picture that has an id again, under the
// same id, with its placements: the terminal forgets them while another
// program (the editor) has the screen. That includes a picture whose
// transmit was still on its way, which may have gone out just before the
// editor took over.
func (m *Model) retransmitImages() {
	for _, p := range m.pictures {
		if p.id != 0 && p.enc.Base64 != "" {
			m.spawn(tea.Raw(transmit(p)))
		}
	}
}

// sizeInput fits the text input to where the current mode draws it, so it
// scrolls sideways rather than running off.
func (m *Model) sizeInput() {
	w := 0
	switch m.mode {
	case modeFilter:
		w = m.width - 30
	case modeMenu:
		outer, _ := m.menuGeometry(menuEntries(m.cfg))
		w = outer.w - 2 - 4
	case modePick:
		w = m.pickerGeometry(m.pickView()).w - 2 - 4
	case modeFind:
		w = m.findGeometry().w - 2 - 4
	default:
		return
	}
	// A cell for the cursor after the text.
	m.input.SetWidth(max(1, w-1))
}

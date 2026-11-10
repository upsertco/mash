package preview

import (
	"fmt"
	"strings"
	"sync"

	"charm.land/lipgloss/v2"
	xansi "github.com/charmbracelet/x/ansi"

	"github.com/delianides/linear-tui/internal/columns"
	"github.com/delianides/linear-tui/internal/emoji"
	"github.com/delianides/linear-tui/internal/images"
	"github.com/delianides/linear-tui/internal/issuesort"
	"github.com/delianides/linear-tui/internal/markdown"
	"github.com/delianides/linear-tui/internal/mention"
	"github.com/delianides/linear-tui/internal/model"
)

var (
	accentText  = lipgloss.NewStyle().Foreground(Accent)
	accentBold  = accentText.Bold(true)
	boldText    = lipgloss.NewStyle().Bold(true)
	linkText    = lipgloss.NewStyle().Foreground(lipgloss.ANSIColor(75)).Underline(true)
	myReaction  = lipgloss.NewStyle().Foreground(Accent).Background(lipgloss.ANSIColor(237))
	theirs      = lipgloss.NewStyle().Background(lipgloss.ANSIColor(235))
	moreMarker  = lipgloss.NewStyle().Foreground(lipgloss.ANSIColor(0)).Background(lipgloss.ANSIColor(244))
	reactingTag = "  ◀ reacting to this"
)

// lines is a column of rows, each padded or cut to exactly width cells.
type lines struct {
	width int
	rows  []string
	// Gaps even at the top. Inside a comment the rows above belong to
	// someone else, so a gap is always wanted there.
	alwaysGap bool
}

func (l *lines) add(s string) { l.rows = append(l.rows, fit(s, l.width)) }

// gap is a blank row between blocks, but not at the very top.
func (l *lines) gap() {
	if l.alwaysGap || len(l.rows) > 0 {
		l.add("")
	}
}

// text lays out s x columns in, word-wrapped so it wraps under itself.
func (l *lines) text(s string, x int) {
	pad := strings.Repeat(" ", x)
	for _, part := range wrap(s, l.width-x) {
		l.add(pad + part)
	}
}

func wrap(s string, width int) []string {
	return strings.Split(lipgloss.Wrap(s, max(1, width), ""), "\n")
}

// fit pads s with spaces, or cuts it, to exactly w cells.
func fit(s string, w int) string {
	w = max(0, w)
	n := xansi.StringWidth(s)
	if n > w {
		s = xansi.Truncate(s, w, "")
		n = xansi.StringWidth(s)
	}
	return s + strings.Repeat(" ", w-n)
}

// builder holds what Build collects on the way down the document.
type builder struct {
	in         Input
	comments   []CommentRows
	wanted     []string
	wantedSet  map[string]bool
	placements []Placement
}

func build(in Input) Doc {
	in.Issue = cleanIssue(in.Issue)
	w := max(0, in.Width)
	b := &builder{in: in, wantedSet: map[string]bool{}}

	// The header sits in a box: a border, and a column of space inside it
	// on each side. Lay it out at that width first to measure it.
	head := &lines{width: max(0, w-4)}
	b.title(head)
	titleH := len(head.rows)
	b.fields(head)
	fullH := len(head.rows) + 2 // and the border above and below

	// Pin all of it, unless that takes more than a third of the pane: then
	// only the ID and title stay, and the fields scroll with the rest.
	pinFields := fullH*3 <= in.Height
	pinnedH := titleH + 2
	if pinFields {
		pinnedH = fullH
	}
	pinnedH = max(0, min(pinnedH, in.Height))

	body := &lines{width: w}
	if !pinFields {
		b.fields(body)
	}
	b.description(body)
	b.activity(body)

	return Doc{
		Width:      w,
		Pinned:     box(head.rows, w, pinnedH),
		Body:       body.rows,
		Comments:   b.comments,
		Wanted:     b.wanted,
		Placements: b.placements,
	}
}

// cleanIssue is issue with the one-line fields the header shows made safe
// to measure (see CleanLine). The description is Markdown's business.
func cleanIssue(issue model.Issue) model.Issue {
	for _, f := range []*string{&issue.Identifier, &issue.Title, &issue.Status, &issue.Assignee,
		&issue.Team, &issue.Project, &issue.Cycle, &issue.Branch} {
		*f = CleanLine(*f)
	}
	if issue.Milestone != nil {
		ms := *issue.Milestone
		ms.Name = CleanLine(ms.Name)
		issue.Milestone = &ms
	}
	return issue
}

// box draws content in a dim rounded border, height rows tall in all,
// cutting off content that doesn't fit.
func box(content []string, w, height int) []string {
	if height <= 0 {
		return nil
	}
	edge := func(left, right string) string {
		return fit(Dim.Render(left+strings.Repeat("─", max(0, w-2))+right), w)
	}
	out := []string{edge("╭", "╮")}
	side := Dim.Render("│")
	for i := 0; i < height-2; i++ {
		row := ""
		if i < len(content) {
			row = content[i]
		}
		out = append(out, fit(side+" "+fit(row, w-4)+" "+side, w))
	}
	if height > 1 {
		out = append(out, edge("╰", "╯"))
	}
	return out
}

// title is the ID, then the title beside it (wrapping under itself).
func (b *builder) title(l *lines) {
	issue := b.in.Issue
	id := accentBold.Render(issue.Identifier)
	name := boldText.Render(issue.Title)
	idW := xansi.StringWidth(issue.Identifier)
	x := idW + 2
	// Too narrow to sit beside the ID: under it instead.
	if x+12 > l.width {
		l.add(id)
		l.text(name, 0)
		return
	}
	for i, part := range wrap(name, l.width-x) {
		if i == 0 {
			l.add(id + strings.Repeat(" ", x-idW) + part)
		} else {
			l.add(strings.Repeat(" ", x) + part)
		}
	}
}

// field is one header field: an icon and its value.
type field struct {
	icon, value      string
	style, iconStyle lipgloss.Style
}

// priorityField is Linear's priority as a field; false for "no priority".
func priorityField(p uint8) (field, bool) {
	st := PriorityStyle(p)
	switch p {
	case 1:
		return field{Icons.Urgent, "Urgent", st, st}, true
	case 2:
		return field{Icons.High, "High", st, st}, true
	case 3:
		return field{Icons.Medium, "Medium", st, st}, true
	case 4:
		return field{Icons.Low, "Low", st, st}, true
	}
	return field{}, false
}

// fields are the ones that have a value, each an icon and its value, side
// by side and wrapping onto more rows as needed. The branch gets its own
// row.
func (b *builder) fields(l *lines) {
	issue := b.in.Issue
	plain := lipgloss.NewStyle()
	status := StateStyle(issue.StateType, issue.StateColor)
	list := []field{{StateShape(issue.StateType), issue.Status, status, status}}
	if issue.Assignee != "" {
		list = append(list, field{Icons.Assignee, issue.Assignee, plain, Dim})
	}
	if f, ok := priorityField(issue.Priority); ok {
		list = append(list, f)
	}
	if issue.Team != "" {
		list = append(list, field{Icons.Team, issue.Team, plain, Dim})
	}
	if issue.Project != "" {
		list = append(list, field{Icons.Project, issue.Project, plain, Dim})
	}
	if issue.Milestone != nil {
		list = append(list, field{Icons.Milestone, issue.Milestone.Name, plain, Dim})
	}
	if issue.Cycle != "" {
		list = append(list, field{Icons.Cycle, issue.Cycle, plain, Dim})
	}
	if sla, ok := issuesort.SLAText(issue.SLABreachesAt, b.in.Now); ok {
		st := SLAStyle(sla.Band)
		list = append(list, field{Icons.SLA, sla.Text, st, st})
	}

	var row strings.Builder
	at, col := 0, 0 // where row ends, and where the next field goes
	for _, f := range list {
		w := xansi.StringWidth(f.icon) + 1 + xansi.StringWidth(f.value)
		if col > 0 && col+w > l.width {
			l.add(row.String())
			row.Reset()
			at, col = 0, 0
		}
		row.WriteString(strings.Repeat(" ", col-at))
		row.WriteString(f.iconStyle.Render(f.icon) + " " + f.style.Render(f.value))
		at = col + w
		col += w + 3
	}
	l.add(row.String())

	if issue.Branch != "" {
		// Cut short with "…" rather than wrapped; `b` copies all of it.
		room := l.width - xansi.StringWidth(Icons.Branch) - 1
		branch := issue.Branch
		if xansi.StringWidth(branch) > room {
			branch = xansi.Truncate(branch, max(0, room-1), "") + "…"
		}
		l.add(Dim.Render(Icons.Branch) + " " + Dim.Render(branch))
	}
}

// heading is "── Activity ─────" across the pane.
func heading(l *lines, label string) {
	rest := l.width - 3 - xansi.StringWidth(label) - 1
	l.add(Dim.Render("──") + " " + accentBold.Render(label) + " " + Dim.Render(strings.Repeat("─", max(0, rest))))
}

// description is the description under its heading; nothing at all when
// it's empty.
func (b *builder) description(l *lines) {
	if strings.TrimSpace(b.in.Issue.Description) == "" {
		return
	}
	l.gap()
	heading(l, "Description")
	b.markdown(l, b.in.Issue.Description, true)
}

// markdown is rendered Markdown with a blank row between blocks (and
// before the first one too, when gapBefore). Glamour spaces the text;
// the gaps around pictures are ours.
func (b *builder) markdown(l *lines, src string, gapBefore bool) {
	for i, blk := range render(src, l.width) {
		if i > 0 || gapBefore {
			l.gap()
		}
		switch blk := blk.(type) {
		case markdown.Text:
			for _, line := range blk.Lines {
				l.add(line)
			}
		case markdown.Image:
			b.image(l, blk)
		}
	}
}

func (b *builder) image(l *lines, img markdown.Image) {
	if !b.in.Graphics {
		placeholder(l, "image", img, linkText)
		return
	}
	st, ok := b.in.Images[img.URL]
	if !ok {
		if !b.wantedSet[img.URL] {
			b.wantedSet[img.URL] = true
			b.wanted = append(b.wanted, img.URL)
		}
		placeholder(l, "loading image", img, Dim)
		return
	}
	switch st.State {
	case ImageLoading:
		placeholder(l, "loading image", img, Dim)
		return
	case ImageFailed:
		placeholder(l, "image failed", img, ErrText)
		return
	}
	cols, rows := images.Fit(st.PixelW, st.PixelH, l.width, b.in.Cell)
	if cols == 0 || rows == 0 {
		return
	}
	for _, row := range images.PlacementRows(st.ID, b.placement(st.ID, cols, rows), cols, rows) {
		l.add(row)
	}
}

// placement is the number of picture id's placement at cols×rows: the
// one already drawn at that size, or a new one. Past images.MaxPlacement
// sizes, the last one is shared (and shows cropped).
func (b *builder) placement(id uint32, cols, rows int) uint32 {
	var n uint32
	for _, q := range b.placements {
		if q.ID != id {
			continue
		}
		if q.Cols == cols && q.Rows == rows {
			return q.Placement
		}
		n = max(n, q.Placement)
	}
	if n >= images.MaxPlacement {
		return n
	}
	b.placements = append(b.placements, Placement{ID: id, Placement: n + 1, Cols: cols, Rows: rows})
	return n + 1
}

// placeholder stands in for a picture we can't show (yet): "[label: alt]",
// linked to it.
func placeholder(l *lines, label string, img markdown.Image, style lipgloss.Style) {
	alt := img.Alt
	if alt == "" {
		alt = "image"
	}
	l.text(xansi.SetHyperlink(img.URL)+style.Render(fmt.Sprintf("[%s: %s]", label, alt))+xansi.ResetHyperlink(), 0)
}

func (b *builder) ago(iso string) string {
	if t := columns.Ago(iso, b.in.Now); t != "" {
		return t + " ago"
	}
	return ""
}

func (b *builder) activity(l *lines) {
	l.gap()
	heading(l, "Activity")
	switch b.in.Activity.State {
	case ActivityLoading:
		l.add(Dim.Render("Loading…"))
		return
	case ActivityFailed:
		l.text(ErrText.Render("Couldn't load it: "+CleanLine(b.in.Activity.Err)), 0)
		return
	}
	a := b.in.Activity.Activity
	if a == nil || len(a.Entries) == 0 {
		l.add(Dim.Render("Nothing yet."))
		return
	}

	prevChange := false
	for _, e := range a.Entries {
		if e.Comment != nil {
			prevChange = false
			l.gap()
			b.comment(l, *a, e, *e.Comment)
			continue
		}
		// A run of changes stays together; comments get room.
		if !prevChange {
			l.gap()
		}
		prevChange = true
		var what string
		switch {
		case e.Status != nil:
			s := e.Status
			what = Dim.Render(" moved it from ") + StateStyle(s.FromType, s.FromColor).Render(CleanLine(s.From)) +
				Dim.Render(" to ") + StateStyle(s.ToType, s.ToColor).Render(CleanLine(s.To))
		case e.Change != nil:
			what = b.changeText(*e.Change)
		}
		l.text(Dim.Render("• ")+CleanLine(e.Actor)+what+Dim.Render("  "+b.ago(e.At)), 0)
	}
}

func (b *builder) comment(l *lines, a model.Activity, e model.Entry, c model.Comment) {
	picked := b.in.ReactTarget == len(b.comments)
	indent := 0
	if c.Reply {
		indent = 4
	}
	cl := &lines{width: max(0, l.width-indent)}

	author := boldText
	header := ""
	if c.Reply {
		header = Dim.Render("↳ ")
	}
	if picked {
		author = accentBold
	}
	header += author.Render(CleanLine(e.Actor)) + Dim.Render("  "+b.ago(e.At))
	if picked {
		header += accentText.Render(reactingTag)
	}
	cl.text(header, 0)

	inner := &lines{width: max(0, cl.width-2), alwaysGap: true}
	// Mentions arrive as profile links; read them as @handle.
	b.markdown(inner, mention.FromLinear(c.Body), false)
	if len(c.Reactions) > 0 {
		b.reactions(inner, a, c)
	}
	// A bar down the left of the body ties it to its author.
	bar := Dim.Render("│")
	if picked {
		bar = accentBold.Render("┃")
	}
	for _, row := range inner.rows {
		cl.add(bar + " " + row)
	}

	top := len(l.rows)
	for _, row := range cl.rows {
		l.add(strings.Repeat(" ", indent) + row)
	}
	b.comments = append(b.comments, CommentRows{Top: top, Height: len(cl.rows)})
}

// reactions is "👍 2  🎉 1", yours highlighted, in the order they were
// first used.
func (b *builder) reactions(l *lines, a model.Activity, c model.Comment) {
	var sb strings.Builder
	seen := map[string]bool{}
	for _, rx := range c.Reactions {
		if seen[rx.Emoji] {
			continue
		}
		seen[rx.Emoji] = true
		count := 0
		for _, p := range c.Reactions {
			if p.Emoji == rx.Emoji {
				count++
			}
		}
		look, ok := emoji.Glyph(rx.Emoji)
		if !ok {
			look = ":" + rx.Emoji + ":"
		}
		style := theirs
		if c.ReactionBy(a.ViewerID, rx.Emoji) != nil {
			style = myReaction
		}
		sb.WriteString(style.Render(fmt.Sprintf(" %s %d ", look, count)) + " ")
	}
	l.gap()
	l.text(sb.String(), 0)
}

// Rendering Markdown costs a parse and a Glamour pass, and Build reruns
// whenever anything on screen changes, so results are kept by source and
// width.
type mdKey struct {
	src   string
	width int
	muted bool
}

const mdCacheMax = 512

var mdCache = struct {
	sync.Mutex
	m map[mdKey][]markdown.Block
}{m: map[mdKey][]markdown.Block{}}

func render(src string, width int) []markdown.Block {
	return renderCached(src, width, false)
}

func renderCached(src string, width int, muted bool) []markdown.Block {
	key := mdKey{src, width, muted}
	mdCache.Lock()
	blocks, ok := mdCache.m[key]
	mdCache.Unlock()
	if ok {
		return blocks
	}
	renderFn := markdown.Render
	if muted {
		renderFn = markdown.RenderMuted
	}
	blocks, err := renderFn(src, width)
	if err != nil {
		blocks = nil
	}
	mdCache.Lock()
	if len(mdCache.m) >= mdCacheMax {
		clear(mdCache.m)
	}
	mdCache.m[key] = blocks
	mdCache.Unlock()
	return blocks
}

func (d Doc) view(scroll, height int) string {
	if height <= 0 {
		return ""
	}
	scroll = max(0, min(scroll, d.MaxScroll(height)))
	viewH := d.ViewHeight(height)
	blank := strings.Repeat(" ", d.Width)

	out := make([]string, 0, height)
	out = append(out, d.Pinned[:min(len(d.Pinned), height)]...)
	for i := range viewH {
		if j := scroll + i; j < len(d.Body) {
			out = append(out, d.Body[j])
		} else {
			out = append(out, blank)
		}
	}
	if scroll > 0 && viewH > 0 {
		out[len(d.Pinned)] = overlay(out[len(d.Pinned)], " ↑ ", d.Width-3, d.Width)
	}
	if len(d.Body) > scroll+viewH {
		out[height-1] = overlay(out[height-1], " ↓ more ", d.Width-8, d.Width)
	}
	return strings.Join(out, "\n")
}

// overlay draws a "more" marker over row at column col.
func overlay(row, marker string, col, width int) string {
	col = max(0, col)
	end := col + xansi.StringWidth(marker)
	s := fit(row, col) + "\x1b[m" + xansi.ResetHyperlink() + moreMarker.Render(marker)
	if end < width {
		s += xansi.TruncateLeft(row, end, "")
	}
	return fit(s, width)
}

// MarkdownLines renders Markdown the way the preview does, as lines no
// wider than width, for the comment box: a blank line between blocks and
// each picture as a placeholder. muted renders it quieter (see
// markdown.RenderMuted), for a quote.
func MarkdownLines(src string, width int, muted bool) []string {
	var out []string
	for i, blk := range renderCached(src, width, muted) {
		if i > 0 {
			out = append(out, "")
		}
		switch blk := blk.(type) {
		case markdown.Text:
			out = append(out, blk.Lines...)
		case markdown.Image:
			alt := blk.Alt
			if alt == "" {
				alt = "image"
			}
			out = append(out, Dim.Render(xansi.Truncate("[image: "+alt+"]", width, "…")))
		}
	}
	return out
}

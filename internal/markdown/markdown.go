// Package markdown renders issue descriptions and comments with Glamour,
// split around their images so the preview can put pictures between the
// pieces of text.
//
// The Markdown is parsed once with goldmark (the parser Glamour uses), so an
// image is only ever a real image node: `![x](y)` inside code stays text.
// The AST is then adjusted before Glamour renders it: each image the preview
// should show becomes a marker on a line of its own, each code block's text
// becomes a marker, and list items are marked where their text starts and
// ends. Glamour renders the whole document in one go, so lists, quotes and
// spacing come out as if the image were text; afterwards marker lines are
// swapped for Image blocks, code blocks are drawn on their background band,
// and list items are wrapped again with a hanging indent. What a list item
// holds after its text (more paragraphs, quotes, code, nested lists) is
// rendered as a document of its own, narrower, and indented under the text.
//
// Rendering costs a parse and a Glamour pass, so callers should keep the
// result for a given source and width rather than render every frame.
package markdown

import (
	"bytes"
	"regexp"
	"strconv"
	"strings"

	"charm.land/glamour/v2/ansi"
	"charm.land/lipgloss/v2"
	xansi "github.com/charmbracelet/x/ansi"
	"github.com/yuin/goldmark"
	gast "github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	east "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/renderer"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
)

// Block is one piece of rendered Markdown: Text or Image.
type Block interface{ isBlock() }

// Text is rendered Markdown, one styled string per line. No line is wider
// than the width it was rendered at; table rows that don't fit are cut off
// at the edge rather than wrapped, which would break the columns.
type Text struct{ Lines []string }

// Image is a picture to show between Text blocks.
type Image struct {
	URL string
	// The alt text; may be "".
	Alt string
}

func (Text) isBlock()  {}
func (Image) isBlock() {}

// Render renders src at width columns. Images in paragraphs, list items and
// quotes come back as Image blocks, in order; ones in headings, tables and
// link labels show as their alt text, linked to the picture. Blank input
// gives no blocks.
func Render(src string, width int) ([]Block, error) {
	return renderWith(src, width, false)
}

// RenderMuted is Render in quieter colors, for something quoted: text a
// little darker than the rest of the screen, bold text bright.
func RenderMuted(src string, width int) ([]Block, error) {
	return renderWith(src, width, true)
}

func renderWith(src string, width int, muted bool) ([]Block, error) {
	width = max(width, 1)
	if strings.TrimSpace(src) == "" {
		return nil, nil
	}
	// The markers must only come from the transform.
	src = stripMarkers(src)
	md := goldmark.New(
		goldmark.WithExtensions(extension.GFM, extension.DefinitionList),
		goldmark.WithParserOptions(parser.WithAutoHeadingID()),
	)
	t := transformer{source: []byte(src), muted: muted}
	doc := md.Parser().Parse(text.NewReader(t.source))
	t.transform(doc)
	return t.render(doc, width)
}

// render runs Glamour over doc (the whole document, or what a list item
// holds after its text) and splits the result into blocks.
func (t *transformer) render(doc gast.Node, width int) ([]Block, error) {
	var out bytes.Buffer
	r := renderer.NewRenderer(renderer.WithNodeRenderers(
		util.Prioritized(ansi.NewRenderer(ansi.Options{
			WordWrap:         width,
			InlineTableLinks: true,
			// Soft breaks are already spaces; what's left are hard breaks.
			PreserveNewLines: true,
			Styles:           style(t.muted),
		}), 1000),
	))
	if err := r.Render(&out, t.source, doc); err != nil {
		return nil, err
	}
	return t.split(out.String(), width)
}

// Markers stand in for things in the rendered text. Private-use characters
// keep them from matching anything a description could contain.
const (
	imageOpen  = "\uE000" // then the image's index, then imageClose
	imageClose = "\uE001"
	codeOpen   = "\uE002" // then the code block's index, then codeClose
	codeClose  = "\uE003"
	itemStart  = "\uE004" // where a list item's text starts
	itemEnd    = "\uE005"
	quoteBar   = "\uE006" // Glamour indents quotes with two of these a level
	rule       = "\uE007" // a horizontal rule, drawn to the edge of the pane
	nestOpen   = "\uE008" // then the index of what a list item holds, then nestClose
	nestClose  = "\uE009"

	markerFirst, markerLast = '\uE000', '\uE009'
)

// bar is the line drawn beside a quote, one per level.
const bar = "\x1b[38;5;" + dim + "m\u2502\x1b[m"

func imageMarker(i int) string { return imageOpen + strconv.Itoa(i) + imageClose }
func codeMarker(i int) string  { return codeOpen + strconv.Itoa(i) + codeClose }
func nestMarker(i int) string  { return nestOpen + strconv.Itoa(i) + nestClose }

func stripMarkers(s string) string {
	return strings.Map(func(r rune) rune {
		if r >= markerFirst && r <= markerLast {
			return -1
		}
		return r
	}, s)
}

// noURL is a link target url.Parse rejects. Glamour prints a link's target
// after its label; a target it can't parse is left out, and the label gets
// its hyperlink from escape codes put around it instead.
const noURL = "%"

type transformer struct {
	// The Markdown, plus the text of nodes the transform adds.
	source []byte
	// Quieter colors; see RenderMuted.
	muted  bool
	images []Image
	// Each code block's lines, verbatim.
	code [][]string
	// What list items hold after their text; see nest.
	nested []nested
}

// nested is what a list item holds after its text: more paragraphs, quotes,
// code, rules and nested lists, as a document of its own.
type nested struct {
	doc *gast.Document
	// How far right of the marker's column it goes: the width of the
	// item's bullet or number, to sit under the item's text.
	indent int
	// In a loose list (one with blank lines in it), a blank line goes
	// above and below.
	loose bool
}

// textNode adds s to the source and returns a text node showing it.
func (t *transformer) textNode(s string) *gast.Text {
	start := len(t.source)
	t.source = append(t.source, s...)
	return gast.NewTextSegment(text.NewSegment(start, len(t.source)))
}

// transform adjusts the AST for rendering. Nodes are collected first and
// changed after, so the walk never steps onto a node that was just moved.
func (t *transformer) transform(doc gast.Node) {
	var breaks []*gast.Text
	var images []*gast.Image
	var links []*gast.Link
	var code []gast.Node
	var items []gast.Node
	_ = gast.Walk(doc, func(n gast.Node, entering bool) (gast.WalkStatus, error) {
		if !entering {
			return gast.WalkContinue, nil
		}
		switch n := n.(type) {
		case *gast.Text:
			if n.SoftLineBreak() && !n.HardLineBreak() && n.Parent().Kind() != gast.KindCodeSpan {
				breaks = append(breaks, n)
			}
		case *gast.Image:
			// Images in a link's label are dealt with along with the link.
			if !inLink(n) {
				images = append(images, n)
			}
		case *gast.Link:
			links = append(links, n)
		case *gast.CodeBlock, *gast.FencedCodeBlock:
			code = append(code, n)
		case *gast.ListItem:
			items = append(items, n)
		}
		return gast.WalkContinue, nil
	})

	// A soft line break (a newline inside a paragraph) is a space. Glamour
	// already treats it so in paragraphs, but keeps the newline in list
	// items. Hard breaks stay.
	for _, n := range breaks {
		n.SetSoftLineBreak(false)
		n.Parent().InsertAfter(n.Parent(), n, t.textNode(" "))
	}
	for _, img := range images {
		t.image(img)
	}
	for _, l := range links {
		t.link(l)
	}
	for _, c := range code {
		t.codeBlock(c)
	}
	// Glamour wraps a list item's text back to the left edge, not under the
	// text. Marking where the text starts and ends lets split wrap it again
	// with a hanging indent.
	for _, item := range items {
		body := item.FirstChild()
		if body == nil || !inFlow(body) || body.FirstChild() == nil {
			continue
		}
		first := body.FirstChild()
		if first.Kind() == east.KindTaskCheckBox {
			// Glamour looks for the checkbox first, so the marker goes after it.
			body.InsertAfter(body, first, t.textNode(itemStart))
		} else {
			body.InsertBefore(body, first, t.textNode(itemStart))
		}
		body.AppendChild(body, t.textNode(itemEnd))
	}
	for _, item := range items {
		t.nest(item)
	}
}

// nest moves what a list item holds after its text into a document of its
// own, leaving a marker on a line of its own. Glamour would put those blocks
// at the item's left edge, and run a second paragraph into the first; split
// renders the document narrower instead and indents it under the text. An
// item that opens with a block (a quote, say) has it all moved, and the
// marker sits beside the bullet.
func (t *transformer) nest(item gast.Node) {
	first := item.FirstChild()
	if first == nil {
		return
	}
	list := item.Parent().(*gast.List)
	n := nested{doc: gast.NewDocument(), loose: !list.IsTight}
	host, rest := first, first.NextSibling()
	if inFlow(first) {
		if rest == nil {
			return
		}
		n.indent = markerWidth(item, list)
	} else {
		host, rest = gast.NewTextBlock(), first
		item.InsertBefore(item, first, host)
	}
	for c := rest; c != nil; {
		next := c.NextSibling()
		item.RemoveChild(item, c)
		n.doc.AppendChild(n.doc, asBlock(c))
		c = next
	}
	if host.ChildCount() > 0 {
		br := t.textNode("")
		br.SetHardLineBreak(true)
		host.AppendChild(host, br)
	}
	host.AppendChild(host, t.textNode(nestMarker(len(t.nested))))
	t.nested = append(t.nested, n)
}

// markerWidth is how wide Glamour draws a list item's bullet, checkbox or
// number, with the space after it.
func markerWidth(item gast.Node, list *gast.List) int {
	if !list.IsOrdered() {
		return 2
	}
	n := list.Start
	for p := item.PreviousSibling(); p != nil; p = p.PreviousSibling() {
		n++
	}
	return len(strconv.Itoa(n)) + 2
}

// asBlock makes a tight list item's text block a paragraph, which Glamour
// puts on lines of its own once it's out of the item.
func asBlock(n gast.Node) gast.Node {
	if n.Kind() != gast.KindTextBlock {
		return n
	}
	p := gast.NewParagraph()
	p.SetLines(n.Lines())
	for c := n.FirstChild(); c != nil; c = n.FirstChild() {
		n.RemoveChild(n, c)
		p.AppendChild(p, c)
	}
	return p
}

// codeBlock keeps a code block's lines for split to draw, and leaves a
// marker as its only line. Glamour still places the block (indented in a
// list, barred in a quote, with space around it), but would wrap long lines
// back to the left edge and can't paint the background across the pane.
func (t *transformer) codeBlock(n gast.Node) {
	var lines []string
	segs := n.Lines()
	for i := range segs.Len() {
		seg := segs.At(i)
		line := strings.TrimRight(string(seg.Value(t.source)), "\r\n")
		// Tabs have no fixed width in a terminal cell grid.
		lines = append(lines, strings.ReplaceAll(line, "\t", "    "))
	}
	if len(lines) == 0 {
		lines = []string{""}
	}
	m := codeMarker(len(t.code))
	t.code = append(t.code, lines)
	start := len(t.source)
	t.source = append(t.source, m...)
	marker := text.NewSegments()
	marker.Append(text.NewSegment(start, len(t.source)))
	n.SetLines(marker)
}

// image turns an image into a marker on a line of its own, or, where a
// picture can't go (headings, tables, emphasis), into a link showing its alt
// text.
func (t *transformer) image(img *gast.Image) {
	parent := img.Parent()
	url := cleanURL(string(img.Destination))
	if !inFlow(parent) {
		link := gast.NewLink()
		link.Destination = []byte(url)
		link.AppendChild(link, t.textNode(altText(img, t.source)))
		parent.ReplaceChild(parent, img, link)
		t.link(link)
		return
	}

	m := t.textNode(imageMarker(len(t.images)))
	t.images = append(t.images, Image{URL: url, Alt: string(img.Text(t.source))}) //nolint:staticcheck // plain text is what's wanted
	parent.ReplaceChild(parent, img, m)

	// Give the marker a line of its own. Spaces beside it would only end up
	// at the edge of a line, so they go.
	for p := m.PreviousSibling(); p != nil && isBlank(p, t.source); p = m.PreviousSibling() {
		parent.RemoveChild(parent, p)
	}
	for n := m.NextSibling(); n != nil && isBlank(n, t.source); n = m.NextSibling() {
		parent.RemoveChild(parent, n)
	}
	if prev := m.PreviousSibling(); prev != nil && !endsLine(prev) {
		if pt, ok := prev.(*gast.Text); ok {
			pt.Segment = pt.Segment.TrimRightSpace(t.source)
		}
		br := t.textNode("")
		br.SetSoftLineBreak(true)
		parent.InsertBefore(parent, m, br)
	}
	if next := m.NextSibling(); next != nil {
		m.SetSoftLineBreak(true)
		if nt, ok := next.(*gast.Text); ok {
			nt.Segment = nt.Segment.TrimLeftSpace(t.source)
		}
	}
}

// link keeps the label and drops the target Glamour would print after it,
// making the label a terminal hyperlink instead.
func (t *transformer) link(l *gast.Link) {
	url := cleanURL(string(l.Destination))
	// Images in a label can't be shown on their own line: use their alt text.
	var imgs []*gast.Image
	_ = gast.Walk(l, func(n gast.Node, entering bool) (gast.WalkStatus, error) {
		if img, ok := n.(*gast.Image); ok && entering {
			imgs = append(imgs, img)
		}
		return gast.WalkContinue, nil
	})
	for _, img := range imgs {
		img.Parent().ReplaceChild(img.Parent(), img, t.textNode(altText(img, t.source)))
	}
	if l.ChildCount() == 0 {
		l.AppendChild(l, t.textNode(url))
	}
	l.Destination = []byte(noURL)
	parent := l.Parent()
	parent.InsertBefore(parent, l, t.textNode(xansi.SetHyperlink(url)))
	parent.InsertAfter(parent, l, t.textNode(xansi.ResetHyperlink()))
}

func inLink(n gast.Node) bool {
	for p := n.Parent(); p != nil; p = p.Parent() {
		if p.Kind() == gast.KindLink {
			return true
		}
	}
	return false
}

func altText(img *gast.Image, source []byte) string {
	if alt := string(img.Text(source)); alt != "" { //nolint:staticcheck // plain text is what's wanted
		return alt
	}
	return "image"
}

// inFlow reports whether a picture can sit on its own line inside n: a
// paragraph or a list item's text.
func inFlow(n gast.Node) bool {
	k := n.Kind()
	return k == gast.KindParagraph || k == gast.KindTextBlock
}

func endsLine(n gast.Node) bool {
	t, ok := n.(*gast.Text)
	return ok && (t.SoftLineBreak() || t.HardLineBreak())
}

// isBlank reports whether n is text of nothing but spaces, with no line
// break of its own.
func isBlank(n gast.Node, source []byte) bool {
	t, ok := n.(*gast.Text)
	return ok && !endsLine(t) && strings.TrimSpace(string(t.Segment.Value(source))) == ""
}

// cleanURL strips the <...> Linear sometimes wraps link targets in.
func cleanURL(u string) string {
	u = strings.TrimSpace(u)
	if len(u) >= 2 && u[0] == '<' && u[len(u)-1] == '>' {
		return u[1 : len(u)-1]
	}
	return u
}

// ------------------------------------------------------------------ output

// split cuts Glamour's output into lines, swaps marker lines for images,
// code blocks and what list items hold, and tidies the spacing: one blank
// line between blocks, none at either end, and no trailing spaces.
func (t *transformer) split(rendered string, width int) ([]Block, error) {
	var blocks []Block
	var cur []string
	flush := func() {
		if cur = trimBlank(cur); len(cur) > 0 {
			blocks = append(blocks, Text{Lines: cur})
		}
		cur = nil
	}
	add := func(line string) {
		// A marker that couldn't be acted on (a list item that starts with
		// an image loses its bullet to the image) is dropped.
		line = stripMarkers(line)
		if isBlankLine(line) {
			// Glamour puts two blank lines between some blocks; one will do.
			// Gaps around images are the preview's to draw.
			if len(cur) == 0 || cur[len(cur)-1] == "" {
				return
			}
			line = ""
		}
		line = fit(trimRight(line), width)
		if isBare(line) && len(cur) > 0 && cur[len(cur)-1] == line {
			return // one blank row in a quote will do too
		}
		cur = append(cur, line)
	}

	// Glamour leaves a blank line before a code block but not after it, and
	// a loose list item's blocks get one below them too, so gap is added
	// when text follows (inside a quote, it carries the bar).
	gapNext, gap := false, ""
	for _, line := range drawBars(hangItems(strings.Split(rendered, "\n"), width)) {
		if i := markerOn(xansi.Strip(line), imageOpen, imageClose, len(t.images)); i >= 0 {
			flush()
			blocks = append(blocks, t.images[i])
			gapNext = false
			continue
		}
		if i, prefix := markerAt(line, codeOpen, codeClose, len(t.code)); i >= 0 {
			cur = append(cur, codeLines(t.code[i], prefix, width)...)
			gapNext, gap = true, gapLine(prefix)
			continue
		}
		if i, prefix := markerAt(line, nestOpen, nestClose, len(t.nested)); i >= 0 {
			n := t.nested[i]
			indent := strings.Repeat(" ", n.indent)
			lead, hang := prefix+indent, blankPrefix(prefix)+indent
			gap = gapLine(prefix)
			if n.loose && isBare(prefix) && len(cur) > 0 && !isBare(cur[len(cur)-1]) {
				cur = append(cur, gap)
			}
			sub, err := t.render(n.doc, max(1, width-xansi.StringWidth(lead)))
			if err != nil {
				return nil, err
			}
			for _, b := range sub {
				switch b := b.(type) {
				case Image:
					flush()
					blocks = append(blocks, b)
				case Text:
					for _, l := range b.Lines {
						if l == "" {
							cur = append(cur, gap)
							continue
						}
						cur = append(cur, fit(lead+l, width))
						lead = hang
					}
				}
			}
			gapNext = n.loose
			continue
		}
		if gapNext && !isBare(line) {
			cur = append(cur, gap)
		}
		gapNext = false
		if strings.Contains(line, rule) {
			line = drawRule(line, width)
		}
		add(line)
	}
	flush()
	return blocks, nil
}

// blankPrefix is what goes in front of a block's later lines: as wide as
// prefix, with its quote bars kept and anything else (a bullet) blanked.
func blankPrefix(prefix string) string {
	var sb strings.Builder
	for _, r := range xansi.Strip(prefix) {
		if r == '│' {
			sb.WriteString(bar)
		} else {
			sb.WriteString(strings.Repeat(" ", xansi.StringWidth(string(r))))
		}
	}
	return sb.String()
}

// gapLine is a blank line among lines that start with prefix: empty, or
// the quote bars alone.
func gapLine(prefix string) string {
	return strings.TrimRight(blankPrefix(prefix), " ")
}

// isBare reports whether a line shows nothing but quote bars.
func isBare(line string) bool {
	return strings.Trim(xansi.Strip(line), "│ ") == ""
}

// drawRule swaps a rule marker for a rule running to the edge of the pane.
func drawRule(line string, width int) string {
	line = trimRight(line)
	room := width - (xansi.StringWidth(line) - 1)
	return strings.Replace(line, rule, strings.Repeat("─", max(0, room)), 1)
}

// hangItems wraps each list item's text again so its later lines start
// under the text rather than under the bullet, keeping any quote bars in
// front. An item's text runs from its itemStart marker to its itemEnd
// marker; anything that can't be part of it (a blank line, another marker)
// ends it early.
func hangItems(lines []string, width int) []string {
	out := make([]string, 0, len(lines))
	for i := 0; i < len(lines); i++ {
		prefix, rest, ok := strings.Cut(lines[i], itemStart)
		if !ok {
			out = append(out, lines[i])
			continue
		}
		text := trimRight(rest)
		for !strings.Contains(text, itemEnd) && i+1 < len(lines) && continues(lines[i+1]) {
			i++
			text += " " + trimIndent(trimRight(lines[i]))
		}
		text = strings.Replace(text, itemEnd, "", 1)
		col := xansi.StringWidth(prefix)
		indent := hangingIndent(prefix)
		for j, l := range strings.Split(lipgloss.Wrap(trimRight(text), max(1, width-col), ""), "\n") {
			if j == 0 {
				out = append(out, prefix+l)
			} else {
				out = append(out, indent+l)
			}
		}
	}
	return out
}

// continues reports whether a line can carry on a list item's text.
func continues(line string) bool {
	if isBlankLine(line) {
		return false
	}
	for _, m := range []string{imageOpen, codeOpen, itemStart, nestOpen} {
		if strings.Contains(line, m) {
			return false
		}
	}
	return true
}

// trimIndent drops a line's indent (spaces and quote markers), keeping
// escape codes.
func trimIndent(line string) string {
	plain := xansi.Strip(line)
	n := xansi.StringWidth(plain) - xansi.StringWidth(strings.TrimLeft(plain, " "+quoteBar))
	if n == 0 {
		return line
	}
	return xansi.TruncateLeft(line, n, "")
}

// hangingIndent is the indent for an item's later lines: blank as wide as
// the prefix before its text, but with the prefix's quote markers kept.
func hangingIndent(prefix string) string {
	var sb strings.Builder
	for _, r := range xansi.Strip(prefix) {
		if string(r) == quoteBar {
			sb.WriteRune(r)
		} else {
			sb.WriteString(strings.Repeat(" ", xansi.StringWidth(string(r))))
		}
	}
	return sb.String()
}

// drawBars swaps the quote markers for bars, each pair becoming a bar and
// the space after it. Glamour opens and closes some quotes with a row of
// nothing but bars (before a list or a code block, after a list); those
// rows are dropped, as are ones beside an image, which starts or ends a
// Text block. Bare rows between a quote's blocks stay.
func drawBars(lines []string) []string {
	depth := make([]int, len(lines))
	for i, l := range lines {
		depth[i] = strings.Count(l, quoteBar)
	}
	out := make([]string, 0, len(lines))
	for i, l := range lines {
		if depth[i] == 0 {
			out = append(out, l)
			continue
		}
		edge := func(j int) bool {
			return j < 0 || j == len(lines) || depth[j] < depth[i] || strings.Contains(lines[j], imageOpen)
		}
		if isBlankLine(l) && (edge(i-1) || edge(i+1)) {
			continue
		}
		var sb strings.Builder
		for n := 0; ; n++ {
			before, after, ok := strings.Cut(l, quoteBar)
			sb.WriteString(before)
			if !ok {
				break
			}
			if n%2 == 0 {
				sb.WriteString(bar)
			} else {
				sb.WriteByte(' ')
			}
			l = after
		}
		out = append(out, sb.String())
	}
	return out
}

// markerAt finds an open...close marker on a line: the number in it (below
// n) and what comes before it (the indent, quote bar or bullet the block
// sits in), or -1.
func markerAt(line, open, close string, n int) (int, string) {
	i := markerOn(xansi.Strip(line), open, close, n)
	if i < 0 {
		return -1, ""
	}
	prefix, _, _ := strings.Cut(line, open)
	return i, prefix
}

// codeLines draws a code block as plain text one column in, on a background band that runs to the edge of the pane. Long
// lines wrap at any character, staying one column in. prefix goes in front
// of every line.
func codeLines(code []string, prefix string, width int) []string {
	const style = "\x1b[38;5;" + codeText + ";48;5;" + codeBg + "m"
	if prefix != "" {
		prefix += "\x1b[m"
	}
	room := width - xansi.StringWidth(prefix)
	indent := " "
	if room < 2 {
		indent = ""
	}
	room = max(1, room-len(indent))
	var out []string
	for _, line := range code {
		for _, part := range strings.Split(xansi.Hardwrap(line, room, true), "\n") {
			pad := strings.Repeat(" ", max(0, room-xansi.StringWidth(part)))
			out = append(out, fit(prefix+style+indent+part+pad+"\x1b[m", width))
		}
	}
	return out
}

// markerOn returns the number in the first start...end marker on a plain
// line, or -1 if there's none or it isn't below n.
func markerOn(plain, start, end string, n int) int {
	_, rest, ok := strings.Cut(plain, start)
	if !ok {
		return -1
	}
	num, _, ok := strings.Cut(rest, end)
	if !ok {
		return -1
	}
	i, err := strconv.Atoi(num)
	if err != nil || i < 0 || i >= n {
		return -1
	}
	return i
}

// isBlankLine reports whether a line shows nothing, quote markers aside.
func isBlankLine(line string) bool {
	return strings.TrimSpace(strings.ReplaceAll(xansi.Strip(line), quoteBar, "")) == ""
}

// trimRight drops trailing spaces (Glamour pads some lines to the width),
// keeping the escape codes after them.
func trimRight(line string) string {
	plain := xansi.Strip(line)
	trimmed := strings.TrimRight(plain, " ")
	if len(trimmed) == len(plain) {
		return line
	}
	return tidyTail(xansi.Truncate(line, xansi.StringWidth(trimmed), ""))
}

// trailingCodes matches the escape codes after a line's last character:
// SGR styles and OSC 8 hyperlinks.
var (
	trailingCodes = regexp.MustCompile(`(?:\x1b\[[0-9;:]*m|\x1b\]8;[^\x07\x1b]*(?:\x07|\x1b\\))+$`)
	hyperlinkCode = regexp.MustCompile(`\x1b\]8;[^\x07\x1b]*(?:\x07|\x1b\\)`)
)

// tidyTail replaces the styles left after a line's last character (Glamour
// styles each padding space, so a trimmed line can end in dozens of them)
// with one reset. Hyperlink codes there are kept.
func tidyTail(line string) string {
	loc := trailingCodes.FindStringIndex(line)
	if loc == nil {
		return line
	}
	tail := line[loc[0]:]
	var links strings.Builder
	for _, m := range hyperlinkCode.FindAllString(tail, -1) {
		links.WriteString(m)
	}
	return line[:loc[0]] + links.String() + "\x1b[m"
}

// fit cuts a line off at the width.
func fit(line string, width int) string {
	if xansi.StringWidth(line) <= width {
		return line
	}
	return xansi.Truncate(line, width, "")
}

// trimBlank drops blank lines from both ends. (Blank lines are "" by now;
// a blank line of code isn't, as it's painted.)
func trimBlank(lines []string) []string {
	for len(lines) > 0 && lines[0] == "" {
		lines = lines[1:]
	}
	for len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

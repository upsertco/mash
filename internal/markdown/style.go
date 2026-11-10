package markdown

import (
	"charm.land/glamour/v2/ansi"
	"charm.land/glamour/v2/styles"
)

// Preview colors (256-color indexes).
const (
	accent    = "141" // headings, list markers
	dim       = "244" // rules, quote bars
	quoteText = "246"
	codeText  = "250"
	codeBg    = "236"
	codeSpan  = "216"
	linkColor = "75"
	// RenderMuted's text, and its bold text.
	mutedText   = "242"
	mutedStrong = "15"
)

func ptr[T any](v T) *T { return &v }

// style is Glamour's dark style tuned for the preview pane: no outer
// margin, headings without their "##" prefixes, accent-colored list markers,
// checkboxes for tasks, a bar beside quotes and rules across the width.
func style(muted bool) ansi.StyleConfig {
	s := styles.DarkStyleConfig

	// Flush with the pane: no margin, no blank line above or below, and the
	// terminal's own text color.
	s.Document = ansi.StyleBlock{}

	s.Heading = ansi.StyleBlock{StylePrimitive: ansi.StylePrimitive{BlockSuffix: "\n", Bold: ptr(true)}}
	big := ansi.StyleBlock{StylePrimitive: ansi.StylePrimitive{Color: ptr(accent)}}
	s.H1, s.H2 = big, big
	s.H3, s.H4, s.H5, s.H6 = ansi.StyleBlock{}, ansi.StyleBlock{}, ansi.StyleBlock{}, ansi.StyleBlock{}

	s.Text = ansi.StylePrimitive{}
	s.Paragraph = ansi.StyleBlock{}
	s.Emph = ansi.StylePrimitive{Italic: ptr(true)}
	s.Strong = ansi.StylePrimitive{Bold: ptr(true)}
	s.Strikethrough = ansi.StylePrimitive{CrossedOut: ptr(true)}

	s.Code = ansi.StyleBlock{StylePrimitive: ansi.StylePrimitive{Color: ptr(codeSpan), BackgroundColor: ptr(codeBg)}}
	// Glamour only places code blocks (Render draws their lines), so no
	// syntax colors and no margin: the block's marker must sit at the
	// block's own column.
	s.CodeBlock = ansi.StyleCodeBlock{}

	s.BlockQuote = ansi.StyleBlock{
		StylePrimitive: ansi.StylePrimitive{Color: ptr(quoteText), Italic: ptr(true)},
		// Glamour prints the token Indent times and wraps the text at the
		// width less Indent, so the token must be one cell wide. split turns
		// each pair of markers into the bar and the space after it.
		Indent:      ptr(uint(2)),
		IndentToken: ptr(quoteBar),
	}

	s.List = ansi.StyleList{LevelIndent: 2}
	s.Item = ansi.StylePrimitive{BlockPrefix: "• ", Color: ptr(accent)}
	s.Enumeration = ansi.StylePrimitive{BlockPrefix: ". ", Color: ptr(accent)}
	s.Task = ansi.StyleTask{Ticked: "☑ ", Unticked: "☐ "}

	s.Link = ansi.StylePrimitive{Color: ptr(linkColor), Underline: ptr(true)}
	s.LinkText = s.Link
	s.Image = s.Link
	s.ImageText = s.Link

	// split draws the rule across whatever room is left beside it (in a
	// quote or a list, less than the width).
	s.HorizontalRule = ansi.StylePrimitive{Color: ptr(dim), Format: "\n" + rule + "\n"}

	s.Table = ansi.StyleTable{
		CenterSeparator: ptr("┼"),
		ColumnSeparator: ptr("│"),
		RowSeparator:    ptr("─"),
	}
	if muted {
		s.Text = ansi.StylePrimitive{Color: ptr(mutedText)}
		s.Strong = ansi.StylePrimitive{Color: ptr(mutedStrong), Bold: ptr(true)}
		s.BlockQuote.Color = ptr(mutedText)
	}
	return s
}

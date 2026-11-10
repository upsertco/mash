package markdown

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	xansi "github.com/charmbracelet/x/ansi"
)

// dump is a plain-text form of blocks for assertions: text lines without
// their styling, and images as "[image alt <url>]".
func dump(blocks []Block) string {
	var sb strings.Builder
	for _, b := range blocks {
		switch b := b.(type) {
		case Text:
			for _, l := range b.Lines {
				sb.WriteString(strings.TrimRight(xansi.Strip(l), " "))
				sb.WriteByte('\n')
			}
		case Image:
			fmt.Fprintf(&sb, "[image %s <%s>]\n", b.Alt, b.URL)
		}
	}
	return sb.String()
}

func render(t *testing.T, src string, width int) []Block {
	t.Helper()
	blocks, err := Render(src, width)
	if err != nil {
		t.Fatal(err)
	}
	return blocks
}

func expectRender(t *testing.T, src string, width int, want string) []Block {
	t.Helper()
	blocks := render(t, src, width)
	if got := dump(blocks); got != want {
		t.Errorf("got:\n%s\nwant:\n%s", got, want)
	}
	return blocks
}

// raw joins every text line with its escape codes, to look for styles.
func raw(blocks []Block) string {
	var sb strings.Builder
	for _, b := range blocks {
		if t, ok := b.(Text); ok {
			sb.WriteString(strings.Join(t.Lines, "\n"))
		}
	}
	return sb.String()
}

func TestHeadingsParagraphsAndSoftLineBreaks(t *testing.T) {
	blocks := expectRender(t, "#### Hotel\n\nThe Coeur d'Alene\nResort", 80, "Hotel\n\nThe Coeur d'Alene Resort\n")
	if !strings.Contains(raw(blocks), "\x1b[1mHotel") {
		t.Errorf("heading isn't bold: %q", raw(blocks))
	}
	// The top two levels are in the accent color.
	big := raw(render(t, "## Big", 80))
	if !strings.Contains(big, "38;5;141") || strings.Contains(big, "##") {
		t.Errorf("## heading = %q", big)
	}
}

func TestInlineStylesEscapesAndSnakeCase(t *testing.T) {
	blocks := expectRender(t,
		`**Submitted by:** a *b* `+"`code`"+` ~~gone~~ \_x\_ my_snake_case __strong__`, 80,
		"Submitted by: a b code gone _x_ my_snake_case strong\n")
	r := raw(blocks)
	for _, want := range []string{"\x1b[1mSubmitted by:", "\x1b[3mb", "\x1b[38;5;216;48;5;236mcode", "\x1b[9mgone", "\x1b[1mstrong"} {
		if !strings.Contains(r, want) {
			t.Errorf("missing %q in %q", want, r)
		}
	}
}

func TestLinksShowTheirLabelAsAHyperlink(t *testing.T) {
	blocks := expectRender(t,
		"See [PMS-9779](https://linear.app/x/PMS-9779) and [shot](<https://a.b/c d.png>) or <https://x.y>.", 80,
		"See PMS-9779 and shot or https://x.y.\n")
	r := raw(blocks)
	for _, want := range []string{
		xansi.SetHyperlink("https://linear.app/x/PMS-9779") + "\x1b[38;5;75;4mPMS-9779",
		xansi.SetHyperlink("https://a.b/c d.png"),
		xansi.ResetHyperlink(),
	} {
		if !strings.Contains(r, want) {
			t.Errorf("missing %q in %q", want, r)
		}
	}
	// An empty label shows the target.
	expectRender(t, "[](https://x.y/z)", 80, "https://x.y/z\n")
}

func TestImagesSplitTheText(t *testing.T) {
	expectRender(t, "Before ![image.png](https://uploads.linear.app/a/b) after", 80,
		"Before\n[image image.png <https://uploads.linear.app/a/b>]\nafter\n")
	expectRender(t, "![](https://uploads.linear.app/1)\n![two](<https://uploads.linear.app/2>)\ntext after", 80,
		"[image  <https://uploads.linear.app/1>]\n[image two <https://uploads.linear.app/2>]\ntext after\n")
	// In a list item and a quote too.
	expectRender(t, "- item with ![pic](https://u/p)\n- next\n\n> ![q](https://u/q)", 80,
		"• item with\n[image pic <https://u/p>]\n• next\n[image q <https://u/q>]\n")
}

func TestImagesThatCantStandAloneShowTheirAltText(t *testing.T) {
	blocks := expectRender(t,
		"## Logo ![logo](https://x/y.png)\n\n| a | b |\n|---|---|\n| ![](https://x/z.png) | c |\n\n[![badge](https://x/b.svg)](https://x/ci)", 40,
		"Logo logo\n\n a                  │ b\n────────────────────┼───────────────────\n image              │ c\n\nbadge\n")
	r := raw(blocks)
	for _, want := range []string{xansi.SetHyperlink("https://x/y.png"), xansi.SetHyperlink("https://x/z.png"), xansi.SetHyperlink("https://x/ci")} {
		if !strings.Contains(r, want) {
			t.Errorf("missing %q in %q", want, r)
		}
	}
}

func TestImagesInCodeStayText(t *testing.T) {
	expectRender(t, "`![a](b)`\n\n```\n![c](d)\n```", 80, "![a](b)\n\n ![c](d)\n")
}

func TestLists(t *testing.T) {
	expectRender(t,
		"1. Locate the reservation\n   for Oct 31.\n2. Confirm\n\n- [ ] todo\n- [x] done\n  * nested\n\n3. three\n4. four", 80,
		"1. Locate the reservation for Oct 31.\n2. Confirm\n\n☐ todo\n☑ done\n  • nested\n\n3. three\n4. four\n")
}

func TestListItemsWrapUnderTheirText(t *testing.T) {
	expectRender(t,
		"- a long list item that certainly needs to wrap onto more than one line\n  1. nested numbered item that also wraps around", 30,
		"• a long list item that\n  certainly needs to wrap onto\n  more than one line\n  1. nested numbered item that\n     also wraps around\n")
}

func TestListItemParagraphs(t *testing.T) {
	expectRender(t, "- a two\n\n  second", 20, "• a two\n\n  second\n")
	expectRender(t, "- item with two paragraphs\n\n  second para that wraps around\n- next", 20,
		"• item with two\n  paragraphs\n\n  second para that\n  wraps around\n\n• next\n")
	// Under a number, the paragraph lines up with the item's text.
	expectRender(t, "1. one\n\n   more words\n\n   last", 20, "1. one\n\n   more words\n\n   last\n")
	// After a nested list too.
	expectRender(t, "- a\n  - b\n\n  after", 20, "• a\n\n  • b\n\n  after\n")
	// In a quote, the bar carries on beside them.
	expectRender(t, "> - item\n>\n>   second para", 20, "│ • item\n│\n│   second para\n")
}

func TestBlocksInListItemsSitUnderTheText(t *testing.T) {
	expectRender(t, "- item\n  > quoted text that wraps around the edge", 20,
		"• item\n  │ quoted text that\n  │ wraps around the\n  │ edge\n")
	blocks := expectRender(t, "1. step\n\n   ```\n   code\n   ```\n2. next", 20, "1. step\n\n    code\n\n2. next\n")
	for _, l := range blocks[0].(Text).Lines {
		if strings.Contains(l, "48;5;236m") && (xansi.StringWidth(l) != 20 || !strings.HasPrefix(l, "   ")) {
			t.Errorf("code line in item = %q", l)
		}
	}
	expectRender(t, "- item\n\n  ---\n\n  after", 20, "• item\n\n  "+strings.Repeat("─", 18)+"\n\n  after\n")
	// An item that opens with a block keeps it beside the bullet.
	expectRender(t, "- > quoted text that wraps around", 20, "• │ quoted text that\n  │ wraps around\n")
	// Images in an item's later paragraphs still split the text.
	expectRender(t, "- a\n\n  b ![p](https://u/p) c", 20, "• a\n\n  b\n[image p <https://u/p>]\n  c\n")
}

func TestCodeFencesKeepLinesVerbatim(t *testing.T) {
	blocks := expectRender(t, "```python\ndef f(**kw):\n\n    return 1\n```\nafter", 30,
		" def f(**kw):\n\n     return 1\n\nafter\n")
	// Every code line is painted on the code background across the width.
	lines := blocks[0].(Text).Lines
	for _, l := range lines[:3] {
		if !strings.HasPrefix(l, "\x1b[38;5;250;48;5;236m") || xansi.StringWidth(l) != 30 {
			t.Errorf("code line %q isn't a full-width band", l)
		}
	}
	// Long lines wrap, keeping the indent.
	long := expectRender(t, "```\n"+strings.Repeat("x", 25)+"\n```", 20, " "+strings.Repeat("x", 19)+"\n xxxxxx\n")
	for _, l := range long[0].(Text).Lines {
		if xansi.StringWidth(l) != 20 {
			t.Errorf("wrapped code line %q is %d wide", l, xansi.StringWidth(l))
		}
	}
}

func TestQuotesRulesAndTables(t *testing.T) {
	expectRender(t, "> quoted\n> more\n\n---\n\n| Field | Value |\n|---|---|\n| room | **512** |", 30,
		"│ quoted more\n\n──────────────────────────────\n\n Field         │ Value\n───────────────┼──────────────\n room          │ 512\n")
}

func TestCodeInAQuoteKeepsTheBar(t *testing.T) {
	blocks := expectRender(t, "> run:\n>\n> ```\n> x := 1\n> ```", 20, "│ run:\n│\n│  x := 1\n")
	lines := blocks[0].(Text).Lines
	if last := lines[len(lines)-1]; xansi.StringWidth(last) != 20 || !strings.Contains(last, "48;5;236m") {
		t.Errorf("code line in quote = %q", last)
	}
	// Glamour opens a quote that starts with code with a bare bar row,
	// which goes.
	expectRender(t, "> ```\n> x\n> ```\n> after", 20, "│  x\n│\n│ after\n")
}

func TestTrailingStylesAreTidied(t *testing.T) {
	// Glamour styles the padding of quote lines space by space.
	blocks := render(t, "> short", 60)
	if l := blocks[0].(Text).Lines[0]; strings.Count(l, "\x1b[") > 4 {
		t.Errorf("quote line still carries its padding's styles: %q", l)
	}
	link := xansi.SetHyperlink("https://x") + "\x1b[1mx\x1b[m" + "\x1b[1m   \x1b[m" + xansi.ResetHyperlink() + "\x1b[2m\x1b[m"
	if got := tidyTail(trimRight(link)); got != xansi.SetHyperlink("https://x")+"\x1b[1mx"+xansi.ResetHyperlink()+"\x1b[m" {
		t.Errorf("tidyTail = %q", got)
	}
}

func TestHardLineBreaksStay(t *testing.T) {
	expectRender(t, "line one  \nline two\\\nline three", 80, "line one\nline two\nline three\n")
}

func TestUnclosedMarkersStayLiteral(t *testing.T) {
	expectRender(t, "2 * 3 and a ` tick and [x] y", 80, "2 * 3 and a ` tick and [x] y\n")
}

func TestEmptyInput(t *testing.T) {
	for _, src := range []string{"", "  \n\t\n"} {
		if blocks := render(t, src, 80); len(blocks) != 0 {
			t.Errorf("Render(%q) = %v, want nothing", src, blocks)
		}
	}
}

func TestCRLF(t *testing.T) {
	expectRender(t, "para\r\nnext\r\n\r\n- a\r\n- b\r\n", 80, "para next\n\n• a\n• b\n")
}

// A description the way Linear writes them.
const linearDescription = `## Summary

Guests at **The Coeur d'Alene Resort** can't check in when the reservation was made through the _group block_. See [PMS-9779](https://linear.app/canary/issue/PMS-9779/arrivals) for the earlier fix.

![image.png](https://uploads.linear.app/1c2d3e4f-aaaa-bbbb-cccc-000000000000/5a6b7c8d-1111-2222-3333-444444444444/9e8f7a6b-5555-6666-7777-888888888888)

### Steps to reproduce

1. Open the arrivals report for Oct 31 and find a reservation from the group block, then open it.
2. Click **Check in**.
3. See the error:

   ` + "```" + `
   PMSError: reservation 0042 is locked by another session (code=409)
   ` + "```" + `

### Acceptance criteria

- [ ] Group block reservations check in like any other
- [x] Error message names the locking session
- [ ] Add a regression test covering ` + "`group_block_id`" + `

> Reported by the front desk on 2026-11-02.

| Field | Value |
| --- | --- |
| Hotel | Coeur d'Alene |
| Room | 512 |

---

![Screenshot 2026-11-02 at 10.14.03.png](https://uploads.linear.app/1c2d3e4f-aaaa-bbbb-cccc-000000000000/0f0e0d0c-9999-8888-7777-666666666666/0a0b0c0d-4444-3333-2222-111111111111)
`

func TestLinearDescription(t *testing.T) {
	blocks := render(t, linearDescription, 60)
	var images []Image
	for _, b := range blocks {
		if img, ok := b.(Image); ok {
			images = append(images, img)
		}
	}
	if len(images) != 2 || images[0].Alt != "image.png" || images[1].Alt != "Screenshot 2026-11-02 at 10.14.03.png" ||
		!strings.HasPrefix(images[0].URL, "https://uploads.linear.app/1c2d3e4f-") {
		t.Errorf("images = %+v", images)
	}
	got := dump(blocks)
	text := raw(blocks)
	for _, want := range []string{
		"Summary\n\nGuests at The Coeur d'Alene Resort can't check in when the\n",
		"1. Open the arrivals report for Oct 31 and find a\n   reservation from the group block, then open it.\n2. Click Check in.\n3. See the error:\n",
		"PMSError: reservation 0042 is locked by another session",
		"☐ Group block reservations check in like any other\n☑ Error message names the locking session\n☐ Add a regression test covering group_block_id\n",
		"│ Reported by the front desk on 2026-11-02.\n",
		" Hotel",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in:\n%s", want, got)
		}
	}
	if strings.Contains(text, "uploads.linear.app") {
		t.Errorf("an image URL leaked into the text:\n%s", got)
	}
}

// Whatever the width, no line is wider than it, no marker leaks out, and
// there's never more than one blank line in a row.
func TestEveryWidthFits(t *testing.T) {
	for width := 1; width <= 100; width++ {
		blocks, err := Render(linearDescription, width)
		if err != nil {
			t.Fatalf("width %d: %v", width, err)
		}
		for _, b := range blocks {
			text, ok := b.(Text)
			if !ok {
				continue
			}
			if len(text.Lines) == 0 || isBlankLine(text.Lines[0]) || isBlankLine(text.Lines[len(text.Lines)-1]) {
				t.Errorf("width %d: text block starts or ends blank: %q", width, text.Lines)
			}
			for i, l := range text.Lines {
				if w := xansi.StringWidth(l); w > width {
					t.Errorf("width %d: line %q is %d wide", width, xansi.Strip(l), w)
				}
				if strings.ContainsFunc(l, func(r rune) bool { return r >= markerFirst && r <= markerLast }) {
					t.Errorf("width %d: marker in %q", width, l)
				}
				if i > 0 && l == "" && text.Lines[i-1] == "" {
					t.Errorf("width %d: two blank lines in a row", width)
				}
			}
		}
	}
}

func TestWrappedQuoteLinesKeepTheBar(t *testing.T) {
	expectRender(t, "> quote **bold** with a [link](https://x.y) and long long long long long long long words", 30,
		"│ quote bold with a link and\n│ long long long long long\n│ long long words\n")
}

func TestListsInQuotes(t *testing.T) {
	expectRender(t, "> - item in quote with long long long long long long long words long long", 30,
		"│ • item in quote with long\n│   long long long long long\n│   long words long long\n")
	expectRender(t, "> 1. first item that wraps around the edge\n> 2. second", 20,
		"│ 1. first item that\n│    wraps around\n│    the edge\n│ 2. second\n")
	expectRender(t, "> - [ ] todo item that wraps here\n> - [x] done", 20,
		"│ ☐ todo item that\n│   wraps here\n│ ☑ done\n")
	expectRender(t, "> - a\n>   - nested item that wraps around", 20,
		"│ • a\n│   • nested item\n│     that wraps\n│     around\n")
	expectRender(t, "> - a\n> - b\n>\n> after", 20, "│ • a\n│ • b\n│\n│ after\n")
}

func TestNestedQuotes(t *testing.T) {
	expectRender(t, "> outer\n>\n> > inner text that wraps around", 20,
		"│ outer\n│\n│ │ inner text that\n│ │ wraps around\n")
	expectRender(t, "> > - item that wraps around", 16,
		"│ │ • item that\n│ │   wraps\n│ │   around\n")
}

func TestRulesAndImagesInQuotes(t *testing.T) {
	// A rule stops at the edge of the pane rather than wrapping.
	blocks := expectRender(t, "> ---\n> x", 20, "│ "+strings.Repeat("─", 18)+"\n│\n│ x\n")
	if !strings.Contains(raw(blocks), "38;5;244m──") {
		t.Errorf("rule isn't dim: %q", raw(blocks))
	}
	// No bare bar row is left beside an image.
	expectRender(t, "> text\n>\n> ![x](https://u/x)\n>\n> more", 20,
		"│ text\n[image x <https://u/x>]\n│ more\n")
}

// sourceText is the letters and digits of s, which no rendering should
// lose or reorder. Task boxes become symbols and link targets go, so
// they're dropped first.
func sourceText(s string) string {
	s = strings.NewReplacer("[ ]", "", "[x]", "", "https://x.y", "").Replace(s)
	return strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			return r
		}
		return -1
	}, s)
}

// At every width, a quote's rows all carry the bar, none is too wide, and
// no text goes missing.
func TestQuotesAtEveryWidth(t *testing.T) {
	sources := []string{
		"> quote **bold** with a [link](https://x.y) and long long long long long long long words",
		"> - item in quote with long long long long long long long words long long",
		"> 1. first numbered item that wraps around the edge of the pane\n> 2. second item\n>\n> closing words after the list",
		"> - [ ] todo item that wraps around the edge of the pane\n> - [x] done item",
		"> - outer item with words\n>   - nested item that wraps around the edge of the pane",
		"> outer quote text\n>\n> > inner quote text that wraps around the edge of the pane",
		"> > - deeply quoted item that wraps around the edge of the pane",
		"> ```\n> code line\n> ```\n> after the code block some words",
		"> before the code\n>\n> ```\n> code line that is rather long indeed\n> ```",
		"> above the rule\n>\n> ---\n>\n> below the rule",
		"> ## Heading in a quote that wraps\n> body text",
		"> | col | other |\n> |---|---|\n> | cell | more |",
		"> - item with words\n>\n>   second paragraph that wraps around the edge of the pane",
		"> 1. step one\n>\n>    > quoted inside the item that wraps around the edge\n>\n>    ```\n>    code in the item\n>    ```",
	}
	for _, src := range sources {
		for width := 12; width <= 100; width++ {
			blocks, err := Render(src, width)
			if err != nil {
				t.Fatalf("width %d: %v", width, err)
			}
			var out strings.Builder
			for _, b := range blocks {
				text, ok := b.(Text)
				if !ok {
					t.Fatalf("width %d: unexpected block %v", width, b)
				}
				for _, l := range text.Lines {
					plain := xansi.Strip(l)
					if w := xansi.StringWidth(l); w > width {
						t.Errorf("%q width %d: line %q is %d wide", src, width, plain, w)
					}
					if !strings.HasPrefix(plain, "│") {
						t.Errorf("%q width %d: row %q has no bar", src, width, plain)
					}
					out.WriteString(plain)
				}
			}
			// Narrow tables cut their cells short on purpose.
			isTable := strings.Contains(src, "|---|")
			if got, want := sourceText(out.String()), sourceText(src); got != want && !isTable {
				t.Errorf("%q width %d: text\n%s\nwant\n%s\nfrom:\n%s", src, width, got, want, dump(blocks))
			}
		}
	}
}

// itemRow is how every non-blank row of a list starts: with its marker, or
// indented under the item's text.
var itemRow = regexp.MustCompile(`^(• |☐ |☑ |\d\. |  )`)

// At every width, a list's later paragraphs and blocks stay under the
// item's text, no line is too wide, and no text goes missing.
func TestListsAtEveryWidth(t *testing.T) {
	sources := []string{
		"- item with two paragraphs\n\n  second paragraph that wraps around the edge of the pane\n- next item",
		"1. first step with words\n\n   more words for the first step that wrap around\n2. second step",
		"- item\n  > quoted inside the item that wraps around the edge of the pane",
		"1. step\n\n   ```\n   code inside the item that is rather long\n   ```\n2. next step",
		"- above the rule\n\n  ---\n\n  below the rule",
		"- [ ] task with words\n\n  details for the task that wrap around the edge",
		"- outer\n  - nested item that wraps around the edge\n\n    nested paragraph after it\n\n  outer paragraph after the nested list",
		"- > quoted at the start of the item that wraps",
	}
	for _, src := range sources {
		for width := 12; width <= 100; width++ {
			blocks, err := Render(src, width)
			if err != nil {
				t.Fatalf("width %d: %v", width, err)
			}
			var out strings.Builder
			for _, b := range blocks {
				text, ok := b.(Text)
				if !ok {
					t.Fatalf("width %d: unexpected block %v", width, b)
				}
				for _, l := range text.Lines {
					plain := xansi.Strip(l)
					if w := xansi.StringWidth(l); w > width {
						t.Errorf("%q width %d: line %q is %d wide", src, width, plain, w)
					}
					if plain != "" && !itemRow.MatchString(plain) {
						t.Errorf("%q width %d: row %q isn't under its item", src, width, plain)
					}
					out.WriteString(plain)
				}
			}
			if got, want := sourceText(out.String()), sourceText(src); got != want {
				t.Errorf("%q width %d: text\n%s\nwant\n%s\nfrom:\n%s", src, width, got, want, dump(blocks))
			}
		}
	}
}

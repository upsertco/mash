// Package draft is writing a comment in your editor: the file mash hands
// it, and what gets posted from the file that comes back. Pure, so it can
// be tested.
//
// The file is your draft (empty the first time), a blank line, then a note
// in an HTML comment saying what you're writing and, for a reply, quoting
// the comment you're answering. Everything from the note's first line down
// is cut before posting.
package draft

import (
	"fmt"
	"strings"
)

// Marker starts mash's note. A line starting with this, and everything
// after it, is never posted.
const Marker = "<!-- mash:"

// ReplyTo is the comment a reply answers, quoted in the note.
type ReplyTo struct {
	Author string
	// "1d ago", or "" when unknown.
	Ago  string
	Body string
}

type Note struct {
	Identifier string
	Title      string
	// nil for a new comment.
	ReplyTo *ReplyTo
}

// Template is the file to edit: draft (what you wrote last time, or ""),
// then the note.
func Template(draft string, note Note) string {
	var b strings.Builder
	b.WriteString(draft)
	fmt.Fprintf(&b, "\n\n%s everything from this line down is removed before posting.\n", Marker)
	if r := note.ReplyTo; r != nil {
		fmt.Fprintf(&b, "Reply on %s \"%s\"\nto %s", note.Identifier, safe(note.Title), safe(r.Author))
		if r.Ago != "" {
			fmt.Fprintf(&b, ", %s", r.Ago)
		}
		b.WriteString(":\n\n")
		for line := range strings.SplitSeq(strings.TrimRight(r.Body, " \t\r\n"), "\n") {
			l := strings.TrimRight(line, " \t\r")
			if l != "" {
				b.WriteString("> ")
			} else {
				b.WriteString(">")
			}
			b.WriteString(safe(l))
			b.WriteByte('\n')
		}
		b.WriteString("\nSave an empty reply to cancel. -->\n")
	} else {
		fmt.Fprintf(&b, "Comment on %s \"%s\"\n\nSave an empty comment to cancel. -->\n", note.Identifier, safe(note.Title))
	}
	return b.String()
}

// safe writes every "-->" as "-- >", so it can't end the note early.
func safe(s string) string {
	return strings.ReplaceAll(s, "-->", "-- >")
}

// Extract is what to post from the edited file: everything above the note,
// without blank lines at the start or whitespace at the end. "" means don't
// post.
func Extract(text string) string {
	end := len(text)
	for line := 0; line < len(text); {
		if strings.HasPrefix(text[line:], Marker) {
			end = line
			break
		}
		nl := strings.IndexByte(text[line:], '\n')
		if nl < 0 {
			break
		}
		line += nl + 1
	}
	body := strings.TrimRight(text[:end], " \t\r\n")
	// Drop leading blank lines, but keep the first line's indentation.
	start := 0
loop:
	for i, c := range []byte(body) {
		switch c {
		case '\n':
			start = i + 1
		case ' ', '\t', '\r':
		default:
			break loop
		}
	}
	return body[start:]
}

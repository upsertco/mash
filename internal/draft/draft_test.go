package draft

import (
	"strings"
	"testing"
)

func TestNewCommentStartsEmptyWithNoteUnderIt(t *testing.T) {
	got := Template("", Note{Identifier: "PMS-1", Title: "Rooms not syncing"})
	want := "\n\n" +
		"<!-- ltui: everything from this line down is removed before posting.\n" +
		"Comment on PMS-1 \"Rooms not syncing\"\n" +
		"\n" +
		"Save an empty comment to cancel. -->\n"
	if got != want {
		t.Errorf("got\n%q\nwant\n%q", got, want)
	}
	if e := Extract(got); e != "" {
		t.Errorf("Extract = %q, want empty", e)
	}
}

func TestReplyQuotesCommentAndCantBeCutShort(t *testing.T) {
	got := Template("", Note{
		Identifier: "PMS-1",
		Title:      "Rooms not syncing",
		ReplyTo:    &ReplyTo{Author: "ann", Ago: "1d ago", Body: "First line\n\nsee a --> b\n"},
	})
	want := "\n\n" +
		"<!-- ltui: everything from this line down is removed before posting.\n" +
		"Reply on PMS-1 \"Rooms not syncing\"\n" +
		"to ann, 1d ago:\n" +
		"\n" +
		"> First line\n" +
		">\n" +
		"> see a -- > b\n" +
		"\n" +
		"Save an empty reply to cancel. -->\n"
	if got != want {
		t.Errorf("got\n%q\nwant\n%q", got, want)
	}
	// Only the last line closes the HTML comment.
	if n := strings.Count(got, "-->"); n != 1 {
		t.Errorf("%d \"-->\" in template, want 1", n)
	}
}

func TestDraftSurvivesRoundTrip(t *testing.T) {
	draft := "Checked in Opera:\n\n  - room 321\n  - room 402"
	if got := Extract(Template(draft, Note{Identifier: "PMS-1", Title: "x"})); got != draft {
		t.Errorf("got %q, want %q", got, draft)
	}
	// Typed above the note with blank lines around it.
	if got := Extract("\n\nHello\n\nworld\n\n\n" + Marker + " note\nmore -->\n"); got != "Hello\n\nworld" {
		t.Errorf("got %q", got)
	}
}

func TestWithoutNoteWholeFileIsComment(t *testing.T) {
	tests := []struct{ in, want string }{
		{"just text\n", "just text"},
		// A marker mid-line doesn't count.
		{"see " + Marker + " here\n", "see " + Marker + " here"},
		{"  \n\t\n", ""},
	}
	for _, tt := range tests {
		if got := Extract(tt.in); got != tt.want {
			t.Errorf("Extract(%q) = %q, want %q", tt.in, got, tt.want)
		}
	}
}

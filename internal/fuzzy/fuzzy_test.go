package fuzzy

import (
	"slices"
	"testing"
)

func mustScore(t *testing.T, query, text string) int {
	t.Helper()
	s, ok := Score(query, text)
	if !ok {
		t.Fatalf("Score(%q, %q) didn't match", query, text)
	}
	return s
}

func TestLettersInOrderMatchIgnoringCaseAndGaps(t *testing.T) {
	for _, tc := range []struct {
		query, text string
		want        bool
	}{
		{"blk", "blocked", true},
		{"BLK", "blocked", true},
		{"cpb", "copy-branch", true},
		{"kbl", "blocked", false},
		{"blk", "assign", false},
		{"blocked!", "blocked", false},
	} {
		if _, ok := Score(tc.query, tc.text); ok != tc.want {
			t.Errorf("Score(%q, %q) matched = %v, want %v", tc.query, tc.text, ok, tc.want)
		}
	}
	if s, ok := Score("", "anything"); !ok || s != 0 {
		t.Errorf("empty query = %d, %v; want 0, true", s, ok)
	}
}

func TestWordStartsAndRunsRankHigher(t *testing.T) {
	// "st": status has it at the start and in a row; misrouted scatters it.
	if mustScore(t, "st", "status") <= mustScore(t, "st", "misrouted") {
		t.Error("status should beat misrouted for st")
	}
	// "cb": c and b both start words in copy-branch.
	if mustScore(t, "cb", "copy-branch") <= mustScore(t, "cb", "comment-body-x") {
		t.Error("copy-branch should beat comment-body-x for cb")
	}
	// A run of letters beats the same letters spread out.
	if mustScore(t, "rep", "reply") <= mustScore(t, "rep", "react-pick") {
		t.Error("reply should beat react-pick for rep")
	}
}

func TestRankPutsBestFirstAndKeepsOrderOnTies(t *testing.T) {
	texts := []string{"assign", "misrouted", "status", "copy-id", "copy-branch"}
	for _, tc := range []struct {
		query string
		want  []int
	}{
		{"st", []int{2, 1}},
		// Same score: config order.
		{"copy", []int{3, 4}},
		{"", []int{0, 1, 2, 3, 4}},
		{"zzz", []int{}},
	} {
		if got := Rank(tc.query, texts); !slices.Equal(got, tc.want) {
			t.Errorf("Rank(%q) = %v, want %v", tc.query, got, tc.want)
		}
	}
}

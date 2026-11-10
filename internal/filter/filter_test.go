package filter

import (
	"testing"

	"github.com/delianides/linear-tui/internal/model"
)

func TestMatches(t *testing.T) {
	issue := model.Issue{
		UUID:       "u",
		Identifier: "PMS-10042",
		Title:      "UDF mapping for OHIP",
		Team:       "PMS",
		Project:    "OHIP Migration",
		Status:     "In Progress",
		StateType:  model.StateStarted,
	}
	for _, tc := range []struct {
		query string
		want  bool
	}{
		{"", true},
		{"pms-100", true},
		{"udf", true},
		{"in prog", true},
		{"migration", true},
		{"mews", false},
	} {
		if got := Matches(issue, tc.query); got != tc.want {
			t.Errorf("Matches(%q) = %v, want %v", tc.query, got, tc.want)
		}
	}
}

func TestContainsIgnoreCase(t *testing.T) {
	if !ContainsIgnoreCase("Blocked: Other", "OTHER") {
		t.Error("should match across case")
	}
	if !ContainsIgnoreCase("anything", "") {
		t.Error("an empty needle is everywhere")
	}
	if ContainsIgnoreCase("ab", "abc") {
		t.Error("a longer needle can't fit")
	}
}

// Package filter is the `/` filter: one case-insensitive text match against
// what a row shows.
package filter

import (
	"strings"

	"github.com/delianides/linear-tui/internal/model"
)

// Matches reports whether issue shows query in its identifier, title,
// status or project. A blank query matches everything.
func Matches(issue model.Issue, query string) bool {
	q := strings.Trim(query, " ")
	if q == "" {
		return true
	}
	for _, h := range []string{issue.Identifier, issue.Title, issue.Status, issue.Project} {
		if ContainsIgnoreCase(h, q) {
			return true
		}
	}
	return false
}

// ContainsIgnoreCase reports whether needle is somewhere in haystack,
// ignoring case.
func ContainsIgnoreCase(haystack, needle string) bool {
	return strings.Contains(strings.ToLower(haystack), strings.ToLower(needle))
}

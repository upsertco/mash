// Package fuzzy is fuzzy matching for the action menu's search, like fzf:
// the letters you type must appear in order, not necessarily side by side
// ("blk" finds "blocked"). Matches at the start of a word and runs of
// letters in a row rank higher, so "cb" prefers "copy-branch" to
// "comment-body".
package fuzzy

import (
	"slices"
	"unicode"
)

const (
	startBonus = 10
	wordBonus  = 8
	runBonus   = 6
)

// Score is how well query matches text, ignoring case; higher is better.
// ok is false when it doesn't match. An empty query matches everything
// with 0.
func Score(query, text string) (score int, ok bool) {
	t := []rune(text)
	at := 0    // next position in t to look from
	last := -1 // where the previous letter matched
	for _, q := range query {
		want := unicode.ToLower(q)
		for at < len(t) && unicode.ToLower(t[at]) != want {
			at++
		}
		if at == len(t) {
			return 0, false
		}
		i := at
		score++
		if i == 0 {
			score += startBonus
		} else if isSeparator(t[i-1]) {
			score += wordBonus
		}
		from := last + 1
		if last >= 0 && i == from {
			score += runBonus
		} else {
			score -= i - from // letters skipped over
		}
		last = i
		at = i + 1
	}
	return score, true
}

func isSeparator(c rune) bool {
	switch c {
	case ' ', '-', '_', '/', '.', ',', ':':
		return true
	}
	return false
}

// Rank returns the indexes of texts that match query, best first; equal
// scores keep their order.
func Rank(query string, texts []string) []int {
	type hit struct{ index, score int }
	var hits []hit
	for i, t := range texts {
		if s, ok := Score(query, t); ok {
			hits = append(hits, hit{i, s})
		}
	}
	slices.SortStableFunc(hits, func(a, b hit) int { return b.score - a.score })
	out := make([]int, len(hits))
	for i, h := range hits {
		out[i] = h.index
	}
	return out
}

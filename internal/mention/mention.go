// Package mention is the text side of @people and issue references in a
// comment: finding what the word at the cursor asks to complete, and
// turning @handles into the profile links Linear reads as mentions (and
// back). Pure, so it can be tested.
package mention

import (
	"regexp"
	"strings"
	"unicode"
)

type Kind int

const (
	None Kind = iota
	// "@dr": a person, by handle or name.
	Person
	// "#webhook", "#117" or "PMS-117": an issue, by identifier or title.
	Issue
)

// Token is what the word at the cursor asks to complete.
type Token struct {
	Kind Kind
	// Where the text a pick replaces starts, in runes on the line: the @
	// or #, or an identifier's first letter.
	Start int
	// What's typed after the @ or # (after a #, maybe a few words); a
	// whole identifier as typed.
	Query string
}

// At reads the word ending at col (a rune index) on line.
func At(line []rune, col int) Token {
	col = min(max(col, 0), len(line))
	start := col
	for start > 0 && isWord(line[start-1]) {
		start--
	}
	word := string(line[start:col])
	if start > 0 {
		trigger := line[start-1]
		if (trigger == '@' || trigger == '#') && boundary(line, start-1) {
			kind := Person
			if trigger == '#' {
				kind = Issue
			}
			return Token{Kind: kind, Start: start - 1, Query: word}
		}
	}
	if boundary(line, start) && identifierPrefix.MatchString(word) {
		return Token{Kind: Issue, Start: start, Query: word}
	}
	t, _ := hashWords(line, col)
	return t
}

// maxHashWords is how many words a # search runs over.
const maxHashWords = 4

// hashWords is a # search over a few words ("#webhook cert"), the way an
// issue's title is remembered.
func hashWords(line []rune, col int) (Token, bool) {
	spaces := 0
	for i := col - 1; i >= 0; i-- {
		switch r := line[i]; {
		case r == '#':
			if !boundary(line, i) || i+1 >= col || line[i+1] == ' ' {
				return Token{}, false
			}
			return Token{Kind: Issue, Start: i, Query: string(line[i+1 : col])}, true
		case r == ' ':
			if spaces++; spaces >= maxHashWords {
				return Token{}, false
			}
		case !isWord(r):
			return Token{}, false
		}
	}
	return Token{}, false
}

// identifierPrefix is an identifier being typed: a team key, a dash, and
// maybe some of the number. Team keys are upper case, which keeps words
// like "re-run" from opening a list.
var identifierPrefix = regexp.MustCompile(`^[A-Z][A-Z0-9]{0,6}-[0-9]*$`)

func isWord(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '.' || r == '_' || r == '-'
}

// boundary reports whether a token may start at i: the line's start, or
// after a space or an opening bracket or quote.
func boundary(line []rune, i int) bool {
	if i == 0 {
		return true
	}
	return unicode.IsSpace(line[i-1]) || strings.ContainsRune(`([{"'`, line[i-1])
}

// Org is the workspace's URL key ("acme") from an issue's URL
// (https://linear.app/acme/issue/…); "" when it isn't one.
func Org(issueURL string) string {
	rest, ok := strings.CutPrefix(issueURL, "https://linear.app/")
	if !ok {
		return ""
	}
	org, _, ok := strings.Cut(rest, "/")
	if !ok {
		return ""
	}
	return org
}

// profileLink is a mention as Linear writes it in a comment's markdown.
var profileLink = regexp.MustCompile(`https://linear\.app/[A-Za-z0-9_-]+/profiles/([A-Za-z0-9._-]+)`)

// FromLinear writes Linear's profile links as @handle, for reading.
func FromLinear(body string) string {
	return profileLink.ReplaceAllString(body, "@$1")
}

// ToLinear writes each @handle that known recognizes as a profile link, so
// Linear makes it a mention and tells them. known gets the handle as typed
// and returns it as Linear spells it. Code (`…` and fenced blocks) is left
// alone, and so is anything known doesn't recognize, like an email
// address's @. With no org, the text is returned as it is.
func ToLinear(body, org string, known func(string) (string, bool)) string {
	if org == "" {
		return body
	}
	return Replace(body, known, func(handle string) string {
		return "https://linear.app/" + org + "/profiles/" + handle
	})
}

// Bold writes each @handle known recognizes in bold Markdown, outside
// code, so it stands out once rendered. known nil means any handle.
func Bold(body string, known func(string) (string, bool)) string {
	if known == nil {
		known = func(h string) (string, bool) { return h, true }
	}
	return Replace(body, known, func(handle string) string { return "**@" + handle + "**" })
}

// Replace writes each @handle known recognizes as with(handle as known
// spells it), leaving code (`…` and fenced blocks) alone.
func Replace(body string, known func(string) (string, bool), with func(string) string) string {
	lines := strings.Split(body, "\n")
	fenced := false
	for i, l := range lines {
		if strings.HasPrefix(strings.TrimSpace(l), "```") {
			fenced = !fenced
			continue
		}
		if !fenced {
			lines[i] = replaceLine(l, known, with)
		}
	}
	return strings.Join(lines, "\n")
}

func replaceLine(line string, known func(string) (string, bool), with func(string) string) string {
	rs := []rune(line)
	var b strings.Builder
	inCode := false
	for i := 0; i < len(rs); i++ {
		r := rs[i]
		if r == '`' {
			inCode = !inCode
		}
		if r != '@' || inCode || !boundary(rs, i) {
			b.WriteRune(r)
			continue
		}
		end := i + 1
		for end < len(rs) && isWord(rs[end]) {
			end++
		}
		// "@drew." ends a sentence: try without the punctuation too.
		handle, ok := "", false
		for e := end; e > i+1; e-- {
			if handle, ok = known(string(rs[i+1 : e])); ok {
				end = e
				break
			}
			if !strings.ContainsRune(".-_", rs[e-1]) {
				break
			}
		}
		if !ok {
			b.WriteRune(r)
			continue
		}
		b.WriteString(with(handle))
		i = end - 1
	}
	return b.String()
}

// minIssueDigits is the fewest digits a bare #number needs to count as an
// issue, so "#1 priority" stays text.
const minIssueDigits = 3

// IssueNumbers writes each bare #number as an identifier on the team key
// ("#11701" → "PMS-11701"), which Linear links. Code is left alone, and so
// is a number with letters after it ("#123abc") or fewer than
// minIssueDigits digits. With no key, the text is returned as it is.
func IssueNumbers(body, key string) string {
	if key == "" {
		return body
	}
	lines := strings.Split(body, "\n")
	fenced := false
	for i, l := range lines {
		if strings.HasPrefix(strings.TrimSpace(l), "```") {
			fenced = !fenced
			continue
		}
		if !fenced {
			lines[i] = numbersLine(l, key)
		}
	}
	return strings.Join(lines, "\n")
}

func numbersLine(line, key string) string {
	rs := []rune(line)
	var b strings.Builder
	inCode := false
	for i := 0; i < len(rs); i++ {
		r := rs[i]
		if r == '`' {
			inCode = !inCode
		}
		if r != '#' || inCode || !boundary(rs, i) {
			b.WriteRune(r)
			continue
		}
		end := i + 1
		for end < len(rs) && rs[end] >= '0' && rs[end] <= '9' {
			end++
		}
		if end-i-1 < minIssueDigits || (end < len(rs) && unicode.IsLetter(rs[end])) {
			b.WriteRune(r)
			continue
		}
		b.WriteString(key + "-" + string(rs[i+1:end]))
		i = end - 1
	}
	return b.String()
}

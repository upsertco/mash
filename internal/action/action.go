package action

import (
	"errors"
	"fmt"
	"strings"

	"github.com/delianides/linear-tui/internal/model"
)

// Describe is a one-line summary of steps for the action menu.
func Describe(steps []Step) string {
	var b strings.Builder
	for i, s := range steps {
		if i > 0 {
			b.WriteString(", ")
		}
		switch s.Kind {
		case StepStatus:
			fmt.Fprintf(&b, "→ %s", s.Value)
		case StepTeam:
			fmt.Fprintf(&b, "team → %s", s.Value)
		case StepAssign:
			fmt.Fprintf(&b, "assign → %s", s.Value)
		case StepAddLabels:
			writeLabels(&b, "+ ", s.Labels)
		case StepRemoveLabels:
			writeLabels(&b, "− ", s.Labels)
		case StepUnassign:
			b.WriteString("unassign")
		case StepPriority:
			fmt.Fprintf(&b, "priority %s", s.Priority)
		case StepRun:
			b.WriteString(s.Value)
		case StepAsk:
			fmt.Fprintf(&b, "%s…", s.Ask)
		}
	}
	return b.String()
}

func writeLabels(b *strings.Builder, sign string, labels []string) {
	for i, l := range labels {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(sign)
		b.WriteString(l)
	}
}

// Field is a placeholder usable as {{Name}}, also exported to commands as
// the environment variable Env.
type Field struct {
	Name string
	Env  string
}

// Fields lists every placeholder, in the order the config docs give them.
var Fields = []Field{
	{"id", "LINEAR_ISSUE_ID"},
	{"uuid", "LINEAR_ISSUE_UUID"},
	{"title", "LINEAR_ISSUE_TITLE"},
	{"branch", "LINEAR_ISSUE_BRANCH"},
	{"url", "LINEAR_ISSUE_URL"},
	{"team", "LINEAR_ISSUE_TEAM"},
	{"project", "LINEAR_ISSUE_PROJECT"},
	{"status", "LINEAR_ISSUE_STATUS"},
}

// FieldValue is the issue's value for the placeholder name, or false when
// there's no such placeholder.
func FieldValue(issue model.Issue, name string) (string, bool) {
	switch name {
	case "id":
		return issue.Identifier, true
	case "uuid":
		return issue.UUID, true
	case "title":
		return issue.Title, true
	case "branch":
		return issue.Branch, true
	case "url":
		return issue.URL, true
	case "team":
		return issue.Team, true
	case "project":
		return issue.Project, true
	case "status":
		return issue.Status, true
	}
	return "", false
}

// ShellQuote wraps s in single quotes for /bin/sh. Inside single quotes
// nothing is special except the single quote itself, which is closed,
// escaped and reopened:
//
//	don't -> 'don'\''t'
func ShellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

var (
	ErrUnknownPlaceholder  = errors.New("unknown placeholder")
	ErrUnclosedPlaceholder = errors.New("unclosed placeholder")
)

// Render returns template with each {{name}} replaced by the issue's
// shell-quoted value.
func Render(template string, issue model.Issue) (string, error) {
	var b strings.Builder
	rest := template
	for {
		start := strings.Index(rest, "{{")
		if start < 0 {
			break
		}
		b.WriteString(rest[:start])
		after := rest[start+2:]
		end := strings.Index(after, "}}")
		if end < 0 {
			return "", ErrUnclosedPlaceholder
		}
		name := strings.Trim(after[:end], " ")
		value, ok := FieldValue(issue, name)
		if !ok {
			return "", fmt.Errorf("%w {{%s}}", ErrUnknownPlaceholder, name)
		}
		b.WriteString(ShellQuote(value))
		rest = after[end+2:]
	}
	b.WriteString(rest)
	return b.String(), nil
}

// FindBadPlaceholder checks a template without an issue. It returns the
// first bad placeholder name ("{{" if one is never closed) and true, or
// false when the template is fine. An empty name ("{{}}") is bad too.
func FindBadPlaceholder(template string) (string, bool) {
	rest := template
	for {
		start := strings.Index(rest, "{{")
		if start < 0 {
			return "", false
		}
		after := rest[start+2:]
		end := strings.Index(after, "}}")
		if end < 0 {
			return "{{", true
		}
		name := strings.Trim(after[:end], " ")
		if !isField(name) {
			return name, true
		}
		rest = after[end+2:]
	}
}

func isField(name string) bool {
	for _, f := range Fields {
		if f.Name == name {
			return true
		}
	}
	return false
}

// IssueEnv is the LINEAR_ISSUE_* variables for issue, as KEY=value pairs
// to append to exec.Cmd.Env.
func IssueEnv(issue model.Issue) []string {
	env := make([]string, 0, len(Fields))
	for _, f := range Fields {
		v, _ := FieldValue(issue, f.Name)
		env = append(env, f.Env+"="+v)
	}
	return env
}

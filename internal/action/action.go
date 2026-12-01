package action

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/upsertco/mash/internal/model"
	"github.com/upsertco/mash/internal/prompt"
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
		case StepSLA:
			if s.SLA == 0 {
				b.WriteString("SLA removed")
			} else {
				fmt.Fprintf(&b, "SLA %s", SLAShort(s.SLA))
			}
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

// TemplatePrefix starts a placeholder that names a template:
// {{template.agent}}.
const TemplatePrefix = "template."

// TemplateRefs is the names of the templates command uses, in order, each
// once.
func TemplateRefs(command string) []string {
	var names []string
	for _, p := range placeholders(command) {
		if name, ok := strings.CutPrefix(p, TemplatePrefix); ok && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	return names
}

// placeholders is the trimmed names between {{ and }} in command, up to
// an unclosed one.
func placeholders(command string) []string {
	var out []string
	rest := command
	for {
		start := strings.Index(rest, "{{")
		if start < 0 {
			return out
		}
		after := rest[start+2:]
		end := strings.Index(after, "}}")
		if end < 0 {
			return out
		}
		out = append(out, strings.Trim(after[:end], " "))
		rest = after[end+2:]
	}
}

// Render returns template with each {{name}} replaced by the issue's
// shell-quoted value, and each {{template.NAME}} by texts[NAME], also
// shell-quoted.
func Render(template string, issue model.Issue, texts map[string]string) (string, error) {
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
		if t, isTemplate := strings.CutPrefix(name, TemplatePrefix); isTemplate {
			value, ok = texts[t]
		}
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
		t, isTemplate := strings.CutPrefix(name, TemplatePrefix)
		if isTemplate && !prompt.ValidName(t) || !isTemplate && !isField(name) {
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

// TemplateEnv is LINEAR_TEMPLATE_<NAME>=text for each template text, NAME
// upper-cased with - as _, sorted, to append to exec.Cmd.Env.
func TemplateEnv(texts map[string]string) []string {
	env := make([]string, 0, len(texts))
	for name, text := range texts {
		env = append(env, "LINEAR_TEMPLATE_"+strings.ToUpper(strings.ReplaceAll(name, "-", "_"))+"="+text)
	}
	slices.Sort(env)
	return env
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

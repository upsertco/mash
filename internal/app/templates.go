package app

import (
	"context"
	"fmt"
	"slices"

	"github.com/delianides/linear-tui/internal/action"
	"github.com/delianides/linear-tui/internal/model"
	"github.com/delianides/linear-tui/internal/prompt"
)

// renderTemplates is the text of each template the commands use, by name,
// rendered from the issue as Linear has it now. Commands that use no
// template fetch nothing: nil, nil. Runs in the background.
func renderTemplates(ctx context.Context, client Client, set *prompt.Set, issue model.Issue, commands []string) (map[string]string, error) {
	var names []string
	for _, c := range commands {
		for _, n := range action.TemplateRefs(c) {
			if !slices.Contains(names, n) {
				names = append(names, n)
			}
		}
	}
	if len(names) == 0 {
		return nil, nil
	}
	p, err := client.Prompt(ctx, issue.UUID)
	if err != nil {
		return nil, fmt.Errorf("couldn't load %s for its templates: %w", issue.Identifier, err)
	}
	texts := make(map[string]string, len(names))
	for _, n := range names {
		text, err := set.Render(n, p)
		if err != nil {
			return nil, fmt.Errorf("template %s: %w", n, err)
		}
		texts[n] = text
	}
	return texts, nil
}

// runCommandsWith renders each command (templates included) and runs it,
// stopping at the first failure: "" when they all succeed, else why not.
func runCommandsWith(ctx context.Context, client Client, set *prompt.Set, issue model.Issue, environ []string, commands []string) string {
	texts, err := renderTemplates(ctx, client, set, issue, commands)
	if err != nil {
		return err.Error()
	}
	env := append(append(environ, action.IssueEnv(issue)...), action.TemplateEnv(texts)...)
	for _, c := range commands {
		command, err := action.Render(c, issue, texts)
		if err != nil {
			// Config checks templates when it loads, so this is a bug.
			return "bad command template"
		}
		if why := runShell(ctx, command, env); why != "" {
			return why
		}
	}
	return ""
}

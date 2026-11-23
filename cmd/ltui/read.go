package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/delianides/linear-tui/internal/config"
	"github.com/delianides/linear-tui/internal/issuesort"
	"github.com/delianides/linear-tui/internal/linear"
	"github.com/delianides/linear-tui/internal/model"
	"github.com/delianides/linear-tui/internal/prompt"
	"github.com/delianides/linear-tui/internal/tabs"
)

// reader is what show and list ask of Linear. Neither changes anything.
type reader interface {
	Favorites(ctx context.Context) ([]model.Favorite, error)
	Issues(ctx context.Context, source model.Source) (linear.IssuesResult, error)
	Prompt(ctx context.Context, issueID string) (model.Prompt, error)
	Prompts(ctx context.Context, ids []string) ([]model.Prompt, error)
}

// checkTemplate is "" when name is a template, else the message for
// stderr.
func checkTemplate(cfg config.Config, name string) string {
	if cfg.Templates.Has(name) {
		return ""
	}
	return fmt.Sprintf("ltui: no template %q; there's %s\n", name, strings.Join(cfg.Templates.Names(), ", "))
}

// showIssue prints one issue through the template.
func showIssue(ctx context.Context, c reader, cfg config.Config, id, templ string, out, stderr io.Writer) int {
	if bad := checkTemplate(cfg, templ); bad != "" {
		fmt.Fprint(stderr, bad)
		return 2
	}
	p, err := c.Prompt(ctx, id)
	if err != nil {
		if errors.Is(err, linear.ErrNotFound) {
			fmt.Fprintf(stderr, "ltui: no issue %s (check the id, or whether you can access it)\n", id)
		} else {
			fmt.Fprintf(stderr, "ltui: couldn't load %s: %s\n", id, err)
		}
		return 1
	}
	text, err := cfg.Templates.Render(templ, p)
	if err != nil {
		fmt.Fprintf(stderr, "ltui: template %s: %s\n", templ, err)
		return 1
	}
	fmt.Fprint(out, text)
	return 0
}

// listIssues prints the issues of a tab, view or project through the
// template, in the order the TUI shows them.
func listIssues(ctx context.Context, c reader, cfg config.Config, source, templ string, out, stderr io.Writer) int {
	if bad := checkTemplate(cfg, templ); bad != "" {
		fmt.Fprint(stderr, bad)
		return 2
	}
	favs, err := c.Favorites(ctx)
	if err != nil {
		fmt.Fprintf(stderr, "ltui: couldn't load favorites: %s\n", err)
		return 1
	}
	all := tabs.All(cfg.File, favs)
	spec, res, err := findList(ctx, c, all, source)
	if err != nil {
		fmt.Fprintf(stderr, "ltui: %s\n", err)
		return 1
	}

	name := spec.Label
	if !spec.FixedLabel && res.Name != "" {
		name = res.Name
	}
	every := make([]int, len(res.Issues))
	for i := range every {
		every[i] = i
	}
	var ids []string
	for _, row := range issuesort.Arrange(res.Issues, every, spec.Sort) {
		if row.Header == nil {
			ids = append(ids, res.Issues[row.Issue].UUID)
		}
	}
	issues, err := c.Prompts(ctx, ids)
	if err != nil {
		fmt.Fprintf(stderr, "ltui: couldn't load the issues of %s: %s\n", name, err)
		return 1
	}
	text, err := cfg.Templates.RenderList(templ, prompt.List{Name: name, Capped: res.Capped, Issues: issues})
	if err != nil {
		fmt.Fprintf(stderr, "ltui: template %s: %s\n", templ, err)
		if strings.Contains(err.Error(), "map has no entry for key") {
			// Most likely a template for one issue, like agent.
			fmt.Fprintf(stderr, "A list template sees .name, .capped and .issues. To render each issue with %s, loop:\n"+
				"    {{range .issues}}{{template %q .}}{{end}}\n", templ, templ)
		}
		return 1
	}
	fmt.Fprint(out, text)
	return 0
}

// findList is the list source names, with its issues in Linear's order:
// "me" for My Issues; a tab by its name, id, slug or URL (hidden ones
// too); a view or project URL; or a bare view or project id, tried as a
// view first. A list that isn't a tab sorts as a tab of its kind would.
func findList(ctx context.Context, c reader, all []tabs.TabSpec, source string) (tabs.TabSpec, linear.IssuesResult, error) {
	if source == "me" {
		source = "my_issues"
	}
	for _, t := range all {
		if t.Named(source) {
			res, err := c.Issues(ctx, t.Source)
			return t, res, err
		}
	}

	id := config.ExtractID(source)
	var kinds []model.SourceKind
	switch {
	case strings.Contains(source, "linear.app/") && strings.Contains(source, "/view/"):
		kinds = []model.SourceKind{model.SourceView}
	case strings.Contains(source, "linear.app/") && strings.Contains(source, "/project/"):
		kinds = []model.SourceKind{model.SourceProject}
	default:
		kinds = []model.SourceKind{model.SourceView, model.SourceProject}
	}
	var lastErr error
	for _, k := range kinds {
		spec := tabs.TabSpec{Source: model.Source{Kind: k, ID: id}, Sort: model.SortLinear}
		if k == model.SourceProject {
			spec.Sort = model.SortMilestone
		}
		res, err := c.Issues(ctx, spec.Source)
		if err == nil {
			return spec, res, nil
		}
		lastErr = err
	}
	// Linear words an unknown view or project as a GraphQL error ("Entity
	// not found", or a validation error for an id of the wrong shape).
	if errors.Is(lastErr, linear.ErrNotFound) || errors.Is(lastErr, linear.ErrAPI) {
		names := make([]string, len(all))
		for i, t := range all {
			names[i] = t.Label
		}
		return tabs.TabSpec{}, linear.IssuesResult{}, fmt.Errorf("no tab, view or project %q; tabs: %s", source, strings.Join(names, ", "))
	}
	return tabs.TabSpec{}, linear.IssuesResult{}, fmt.Errorf("couldn't load %s: %w", source, lastErr)
}

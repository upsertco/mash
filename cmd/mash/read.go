package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/upsertco/mash/internal/config"
	"github.com/upsertco/mash/internal/issuesort"
	"github.com/upsertco/mash/internal/linear"
	"github.com/upsertco/mash/internal/model"
	"github.com/upsertco/mash/internal/prompt"
	"github.com/upsertco/mash/internal/tabs"
)

// reader is what show and list ask of Linear. Neither changes anything.
type reader interface {
	Favorites(ctx context.Context) ([]model.Favorite, error)
	Issues(ctx context.Context, source model.Source) (linear.IssuesResult, error)
	Prompt(ctx context.Context, issueID string) (model.Prompt, error)
	Prompts(ctx context.Context, ids []string) ([]model.Prompt, error)
}

// checkTemplate is "" when name is a template that can render. Else it is
// the message for stderr and the exit status: 2 for a name that is no
// template (a mistake on the command line), 1 for one that didn't load.
func checkTemplate(cfg config.Config, name string) (string, int) {
	if !cfg.Templates.Has(name) {
		return fmt.Sprintf("mash: no template %q; there's %s\n", name, strings.Join(cfg.Templates.Names(), ", ")), 2
	}
	if err := cfg.Templates.Usable(name); err != nil {
		return fmt.Sprintf("mash: template %s can't be used: %s\n`mash check` checks every template without reading an issue.\n", name, err), 1
	}
	return "", 0
}

// showIssue prints one issue through the template.
func showIssue(ctx context.Context, c reader, cfg config.Config, id, templ string, out, stderr io.Writer) int {
	if bad, code := checkTemplate(cfg, templ); bad != "" {
		fmt.Fprint(stderr, bad)
		return code
	}
	p, err := c.Prompt(ctx, id)
	if err != nil {
		if errors.Is(err, linear.ErrNotFound) {
			fmt.Fprintf(stderr, "mash: no issue %s (check the id, or whether you can access it)\n", id)
		} else {
			fmt.Fprintf(stderr, "mash: couldn't load %s: %s\n", id, err)
		}
		return 1
	}
	text, err := cfg.Templates.Render(templ, p)
	if err != nil {
		fmt.Fprintf(stderr, "mash: template %s: %s\n", templ, err)
		return 1
	}
	fmt.Fprint(out, text)
	return 0
}

// listIssues prints the issues of a tab, view or project through the
// template, in the order the TUI shows them.
func listIssues(ctx context.Context, c reader, cfg config.Config, source, templ string, out, stderr io.Writer) int {
	if bad, code := checkTemplate(cfg, templ); bad != "" {
		fmt.Fprint(stderr, bad)
		return code
	}
	favs, err := c.Favorites(ctx)
	if err != nil {
		fmt.Fprintf(stderr, "mash: couldn't load favorites: %s\n", err)
		return 1
	}
	all := tabs.All(cfg.File, favs)
	spec, res, err := findList(ctx, c, all, source)
	if err != nil {
		fmt.Fprintf(stderr, "mash: %s\n", err)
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
		fmt.Fprintf(stderr, "mash: couldn't load the issues of %s: %s\n", name, err)
		return 1
	}
	text, err := cfg.Templates.RenderList(templ, prompt.List{Name: name, Capped: res.Capped, Issues: issues})
	if err != nil {
		fmt.Fprintf(stderr, "mash: template %s: %s\n", templ, err)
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

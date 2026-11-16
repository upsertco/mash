package prompt

import (
	"strings"

	"github.com/delianides/linear-tui/internal/model"
)

// Data is what a template sees as `.`: lower-case keys, the issue's own
// fields as the action placeholders name them, plus its labels,
// relations, sub-issues, attachments and comment threads.
func Data(p model.Prompt) map[string]any {
	i := p.Issue
	d := map[string]any{
		"id":          i.Identifier,
		"uuid":        i.UUID,
		"title":       i.Title,
		"url":         i.URL,
		"branch":      i.Branch,
		"team":        i.Team,
		"team_name":   p.TeamName,
		"project":     i.Project,
		"status":      i.Status,
		"description": i.Description,
	}

	labels := make([]map[string]any, len(p.Labels))
	for k, l := range p.Labels {
		labels[k] = map[string]any{"name": l.Name, "group": l.Group}
	}
	d["labels"] = labels

	relations := make([]map[string]any, len(p.Relations))
	for k, r := range p.Relations {
		relations[k] = map[string]any{"type": r.Type, "issues": issues(r.Issues)}
	}
	d["relations"] = relations

	d["sub_issues"] = issues(p.SubIssues)

	attachments := make([]map[string]any, len(p.Attachments))
	for k, a := range p.Attachments {
		attachments[k] = map[string]any{
			"title": a.Title, "subtitle": a.Subtitle, "url": a.URL, "source": a.Source, "created": a.Created,
		}
	}
	d["attachments"] = attachments

	threads := make([]map[string]any, len(p.Threads))
	for k, th := range p.Threads {
		inline := len(th.Comments) == 1 && !strings.Contains(th.Comments[0].Body, "\n")
		comments := make([]map[string]any, len(th.Comments))
		for n, c := range th.Comments {
			comments[n] = map[string]any{
				"id": c.ID, "author": c.Author, "created": c.Created, "body": c.Body, "inline": inline,
			}
		}
		threads[k] = map[string]any{"id": th.ID, "inline": inline, "comments": comments}
	}
	d["threads"] = threads
	return d
}

func issues(list []model.PromptIssue) []map[string]any {
	out := make([]map[string]any, len(list))
	for k, i := range list {
		out[k] = map[string]any{"id": i.ID, "title": i.Title, "status": i.Status}
	}
	return out
}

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
		"state_type":  string(i.StateType),
		"assignee":    i.Assignee,
		"priority":    priorityNames[min(int(i.Priority), len(priorityNames)-1)],
		"cycle":       i.Cycle,
		"milestone":   "",
		"sla":         i.SLABreachesAt,
		"created":     i.CreatedAt,
		"updated":     i.UpdatedAt,
	}
	if i.Milestone != nil {
		d["milestone"] = i.Milestone.Name
	}
	// The project and milestone in full: nil (JSON null, false to {{with}})
	// when the issue has none.
	d["project_info"], d["milestone_info"] = nil, nil
	if pr := p.Project; pr != nil {
		milestones := make([]map[string]any, len(pr.Milestones))
		for k, m := range pr.Milestones {
			milestones[k] = milestoneData(m)
		}
		d["project_info"] = map[string]any{
			"id": pr.ID, "slug": pr.Slug, "name": pr.Name, "url": pr.URL,
			"status": pr.Status, "status_type": pr.StatusType, "health": pr.Health,
			"progress": pr.Progress, "start": pr.Start, "target": pr.Target,
			"lead": pr.Lead, "teams": pr.Teams, "milestones": milestones,
		}
	}
	if m := p.Milestone; m != nil {
		d["milestone_info"] = milestoneData(*m)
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

func milestoneData(m model.PromptMilestone) map[string]any {
	return map[string]any{"name": m.Name, "target": m.Target, "progress": m.Progress, "status": m.Status}
}

// priorityNames is Linear's priority scale by number (0 none … 4 low).
var priorityNames = []string{"none", "urgent", "high", "medium", "low"}

func issues(list []model.PromptIssue) []map[string]any {
	out := make([]map[string]any, len(list))
	for k, i := range list {
		out[k] = map[string]any{"id": i.ID, "title": i.Title, "status": i.Status}
	}
	return out
}

package prompt

import (
	"errors"
	"fmt"
	"strings"
	"text/template"

	"github.com/upsertco/mash/internal/model"
)

// Check renders every template that loaded on made-up issues, and is what
// went wrong. It finds what loading can't: a name mash doesn't provide
// (`{{.titel}}`) is only an error when the template reaches it, and a
// template only reaches the inside of `{{range .labels}}` on an issue that
// has labels. So each template is tried on an issue with everything set and
// on one with nothing set.
//
// A template is for one issue or for a list of them, and nothing says
// which. It is fine if it renders either way.
func (s *Set) Check() []Problem {
	full, bare := madeUpIssue(), model.Prompt{}
	list := List{Name: "A made-up list", Capped: true, Issues: []model.Prompt{full, bare}}

	var out []Problem
	for _, name := range s.Names() {
		if _, broken := s.broken[name]; broken {
			continue
		}
		err := s.checkIssue(name, full, bare)
		if err == nil {
			continue
		}
		if _, listErr := s.RenderList(name, list); listErr == nil {
			continue
		} else if wantsAList(err) {
			err = listErr
		}
		out = append(out, Problem{Name: name, Source: s.sourceOf(name, err), Err: err})
	}
	return out
}

// checkIssue renders the template on an issue with everything set, then on
// one with nothing set, and is the first error.
func (s *Set) checkIssue(name string, full, bare model.Prompt) error {
	if _, err := s.Render(name, full); err != nil {
		return err
	}
	if _, err := s.Render(name, bare); err != nil {
		return fmt.Errorf("on an issue with no project, milestone, labels or comments: %w", err)
	}
	return nil
}

// wantsAList says whether err, from rendering on one issue, is the template
// asking for what only a list has.
func wantsAList(err error) bool {
	for _, key := range []string{"name", "capped", "issues"} {
		if strings.Contains(err.Error(), fmt.Sprintf("map has no entry for key %q", key)) {
			return true
		}
	}
	return false
}

// sourceOf is where the mistake behind err is written. The template name
// may be sound and the mistake in a layer it uses from another file; the
// error says which template was running.
func (s *Set) sourceOf(name string, err error) string {
	var exec template.ExecError
	if errors.As(err, &exec) {
		if source, ok := s.sources[exec.Name]; ok {
			return source
		}
	}
	if source, ok := s.sources[name]; ok {
		return source
	}
	return "built into mash"
}

// madeUpIssue is an issue with everything set and at least one of
// everything an issue can have several of. None of it is a real issue's.
func madeUpIssue() model.Prompt {
	milestone := model.PromptMilestone{Name: "Beta", Target: "2030-03-01", Progress: 0.5, Status: "next"}
	other := func(n int, title, status string) model.PromptIssue {
		return model.PromptIssue{ID: fmt.Sprintf("MADE-%d", n), Title: title, Status: status}
	}
	return model.Prompt{
		Issue: model.Issue{
			UUID:          "00000000-0000-4000-8000-000000000001",
			Identifier:    "MADE-1",
			Title:         "A made-up issue",
			URL:           "https://linear.app/made-up/issue/MADE-1/a-made-up-issue",
			Branch:        "made-1-a-made-up-issue",
			Team:          "MADE",
			Project:       "A made-up project",
			Cycle:         "Cycle 1",
			Status:        "In Progress",
			StateType:     model.StateStarted,
			Priority:      2,
			Description:   "What the issue is about.\n\nA second paragraph.",
			SLABreachesAt: "2030-01-03T09:00:00.000Z",
			UpdatedAt:     "2030-01-02T09:00:00.000Z",
			CreatedAt:     "2030-01-01T09:00:00.000Z",
			Assignee:      "ada",
			Milestone:     &model.Milestone{Name: milestone.Name, Order: 1},
		},
		TeamName: "Made-up Team",
		Labels:   []model.PromptLabel{{Name: "bug"}, {Name: "api", Group: "area"}},
		Relations: []model.PromptRelation{
			{Type: "related", Issues: []model.PromptIssue{other(2, "A related issue", "Todo")}},
			{Type: "blocked-by", Issues: []model.PromptIssue{other(3, "An issue in the way", "In Progress")}},
		},
		SubIssues: []model.PromptIssue{other(4, "A smaller part", "Done")},
		Attachments: []model.PromptAttachment{{
			Title: "A pull request", Subtitle: "Open", URL: "https://example.com/pull/1",
			Source: "github", Created: "2030-01-01T10:00:00.000Z",
		}},
		Threads: []model.PromptThread{
			{ID: "comment-1", Comments: []model.PromptComment{
				{ID: "comment-1", Author: "Ada", Created: "2030-01-01T11:00:00.000Z", Body: "A comment\non two lines."},
				{ID: "comment-2", Author: "Grace", Created: "2030-01-01T12:00:00.000Z", Body: "A reply."},
			}},
			{ID: "comment-3", Comments: []model.PromptComment{
				{ID: "comment-3", Author: "Grace", Created: "2030-01-02T08:00:00.000Z", Body: "A comment on one line."},
			}},
		},
		Project: &model.PromptProject{
			ID: "00000000-0000-4000-8000-000000000002", Slug: "0a1b2c3d4e5f", Name: "A made-up project",
			URL:    "https://linear.app/made-up/project/a-made-up-project-0a1b2c3d4e5f",
			Status: "Implementation", StatusType: "started", Health: "onTrack", Progress: 0.25,
			Start: "2030-01-01", Target: "2030-06-01", Lead: "Ada",
			Teams: []string{"MADE"}, Milestones: []model.PromptMilestone{milestone},
		},
		Milestone: &milestone,
	}
}

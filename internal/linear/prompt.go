package linear

import (
	"cmp"
	"context"
	"slices"
	"strconv"
	"strings"

	"github.com/delianides/linear-tui/internal/model"
)

// Prompt is what a template needs from the issue (uuid or identifier),
// fetched now.
func (c *Client) Prompt(ctx context.Context, issueID string) (model.Prompt, error) {
	body, err := c.post(ctx, promptQuery, map[string]any{"id": issueID}, anyFailure)
	if err != nil {
		return model.Prompt{}, err
	}
	return decodePrompt(body)
}

// DecodePrompt is decodePrompt, for tests in other packages that start
// from a saved promptQuery answer.
func DecodePrompt(body []byte) (model.Prompt, error) { return decodePrompt(body) }

type relNode struct {
	Identifier string `json:"identifier"`
	Title      string `json:"title"`
	State      struct {
		Name string `json:"name"`
	} `json:"state"`
}

func (r relNode) prompt() model.PromptIssue {
	return model.PromptIssue{ID: r.Identifier, Title: r.Title, Status: r.State.Name}
}

type promptNode struct {
	issueNode
	Labels struct {
		Nodes []struct {
			Name   string `json:"name"`
			Parent *struct {
				Name string `json:"name"`
			} `json:"parent"`
		} `json:"nodes"`
	} `json:"labels"`
	Relations struct {
		Nodes []struct {
			Type         string  `json:"type"`
			RelatedIssue relNode `json:"relatedIssue"`
		} `json:"nodes"`
	} `json:"relations"`
	InverseRelations struct {
		Nodes []struct {
			Type  string  `json:"type"`
			Issue relNode `json:"issue"`
		} `json:"nodes"`
	} `json:"inverseRelations"`
	Children struct {
		Nodes []relNode `json:"nodes"`
	} `json:"children"`
	Attachments struct {
		Nodes []struct {
			Title      string  `json:"title"`
			Subtitle   *string `json:"subtitle"`
			URL        string  `json:"url"`
			SourceType string  `json:"sourceType"`
			CreatedAt  string  `json:"createdAt"`
		} `json:"nodes"`
	} `json:"attachments"`
	Comments struct {
		Nodes []promptComment `json:"nodes"`
	} `json:"comments"`
}

type promptComment struct {
	ID           string  `json:"id"`
	Body         string  `json:"body"`
	CreatedAt    string  `json:"createdAt"`
	Parent       *idOnly `json:"parent"`
	User         *named  `json:"user"`
	BotActor     *named  `json:"botActor"`
	ExternalUser *named  `json:"externalUser"`
}

func (c promptComment) prompt() model.PromptComment {
	return model.PromptComment{ID: c.ID, Author: author(c.User, c.BotActor, c.ExternalUser), Created: c.CreatedAt, Body: c.Body}
}

// agentSessionRoot is Linear's own comment opening an agent session's
// thread, which Linear's agent context leaves out.
func (c promptComment) agentSessionRoot() bool {
	return c.User == nil && c.BotActor != nil && c.BotActor.nameOr("") == "Linear" &&
		strings.HasPrefix(c.Body, agentSessionPrefix)
}

// relationOrder is the order relation types are listed in.
var relationOrder = []string{"related", "blocks", "blocked-by", "duplicate-of", "duplicated-by"}

// outgoing and incoming name a relation type by which side of it this
// issue is on. Other types (similar: Linear's suggestions) are left out.
var (
	outgoing = map[string]string{"related": "related", "blocks": "blocks", "duplicate": "duplicate-of"}
	incoming = map[string]string{"related": "related", "blocks": "blocked-by", "duplicate": "duplicated-by"}
)

// agentSessionPrefix starts the comment Linear opens an agent session's
// thread with.
const agentSessionPrefix = "This thread is for an agent session"

func decodePrompt(body []byte) (model.Prompt, error) {
	var data struct {
		Issue *promptNode `json:"issue"`
	}
	if err := decode(body, &data); err != nil {
		return model.Prompt{}, err
	}
	n := data.Issue
	if n == nil {
		return model.Prompt{}, notFound()
	}
	p := model.Prompt{Issue: n.toIssue(), TeamName: n.Team.Name}
	for _, l := range n.Labels.Nodes {
		label := model.PromptLabel{Name: l.Name}
		if l.Parent != nil {
			label.Group = l.Parent.Name
		}
		p.Labels = append(p.Labels, label)
	}

	byType := map[string][]model.PromptIssue{}
	for _, r := range n.Relations.Nodes {
		if t, ok := outgoing[r.Type]; ok {
			byType[t] = append(byType[t], r.RelatedIssue.prompt())
		}
	}
	for _, r := range n.InverseRelations.Nodes {
		if t, ok := incoming[r.Type]; ok {
			byType[t] = append(byType[t], r.Issue.prompt())
		}
	}
	for _, t := range relationOrder {
		if issues := byType[t]; len(issues) > 0 {
			slices.SortFunc(issues, func(a, b model.PromptIssue) int { return compareIdentifiers(a.ID, b.ID) })
			p.Relations = append(p.Relations, model.PromptRelation{Type: t, Issues: issues})
		}
	}

	for _, c := range n.Children.Nodes {
		p.SubIssues = append(p.SubIssues, c.prompt())
	}

	for _, a := range n.Attachments.Nodes {
		att := model.PromptAttachment{Title: a.Title, URL: a.URL, Source: a.SourceType, Created: a.CreatedAt}
		if a.Subtitle != nil {
			att.Subtitle = *a.Subtitle
		}
		p.Attachments = append(p.Attachments, att)
	}
	slices.SortStableFunc(p.Attachments, func(a, b model.PromptAttachment) int { return strings.Compare(a.Created, b.Created) })

	comments := slices.Clone(n.Comments.Nodes)
	slices.SortStableFunc(comments, func(a, b promptComment) int {
		return strings.Compare(a.CreatedAt, b.CreatedAt)
	})
	thread := map[string]int{} // root id → index in p.Threads
	for _, c := range comments {
		if c.Parent != nil {
			continue
		}
		thread[c.ID] = len(p.Threads)
		th := model.PromptThread{ID: c.ID}
		if !c.agentSessionRoot() {
			th.Comments = append(th.Comments, c.prompt())
		}
		p.Threads = append(p.Threads, th)
	}
	for _, c := range comments {
		if c.Parent == nil {
			continue
		}
		i, ok := thread[c.Parent.ID]
		if !ok {
			// A reply whose top-level comment is past the 100 fetched.
			continue
		}
		p.Threads[i].Comments = append(p.Threads[i].Comments, c.prompt())
	}
	p.Threads = slices.DeleteFunc(p.Threads, func(t model.PromptThread) bool { return len(t.Comments) == 0 })
	return p, nil
}

// author is the first of the comment's user, bot and external user that
// has a name.
func author(people ...*named) string {
	for _, p := range people {
		if p == nil {
			continue
		}
		if name := p.nameOr(""); name != "" {
			return name
		}
	}
	return ""
}

// compareIdentifiers orders "PMS-3" before "PMS-11828": by team key, then
// by number.
func compareIdentifiers(a, b string) int {
	ak, an, _ := strings.Cut(a, "-")
	bk, bn, _ := strings.Cut(b, "-")
	if c := strings.Compare(ak, bk); c != 0 {
		return c
	}
	ai, aerr := strconv.Atoi(an)
	bi, berr := strconv.Atoi(bn)
	if aerr != nil || berr != nil {
		return strings.Compare(an, bn)
	}
	return cmp.Compare(ai, bi)
}

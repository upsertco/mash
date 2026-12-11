// Package linear talks to Linear's GraphQL API.
//
// Each query is a hand-written string with matching Go structs that
// encoding/json decodes the response into.
package linear

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/upsertco/mash/internal/bookmarks"
	"github.com/upsertco/mash/internal/model"
)

const (
	Host = "api.linear.app"
	// UploadsHost is where Linear stores images and attachments; it needs
	// the API key too.
	UploadsHost = "uploads.linear.app"
	Endpoint    = "https://" + Host + "/graphql"

	// MaxIssues is the most issues a tab holds. Linear pages at most 250 per
	// request, but smaller pages keep each request under Linear's
	// query-complexity limit.
	MaxIssues = 250
	pageSize  = 100

	// MaxDownloadBytes is the largest image Download is asked to fetch.
	MaxDownloadBytes = 16 * 1024 * 1024
)

// How long one try of a request may take, including reading the answer.
// A page of 100 issues comes back in a second or two.
const (
	requestTimeout  = 60 * time.Second
	downloadTimeout = 2 * time.Minute
)

// Client sends queries to Linear. It's safe for concurrent use: the app
// calls it from many goroutines at once.
type Client struct {
	http   *http.Client
	apiKey string
	// Where queries go. Only tests point it elsewhere.
	url string
	// Hosts the API key may be sent to. Only tests add to it.
	trusted map[string]bool
}

// New returns a client that authenticates with a Linear personal API key.
func New(apiKey string) *Client {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.DialContext = (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext
	t.TLSHandshakeTimeout = 10 * time.Second
	t.ResponseHeaderTimeout = 30 * time.Second
	t.IdleConnTimeout = 90 * time.Second
	// The app fetches every tab, activity and image at once, all from Linear.
	t.MaxIdleConnsPerHost = 16
	return &Client{
		http: &http.Client{
			Transport: t,
			// A redirect is an answer we don't expect; report its status
			// rather than follow it (and maybe carry the key elsewhere).
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		apiKey:  apiKey,
		url:     Endpoint,
		trusted: map[string]bool{Host: true, UploadsHost: true},
	}
}

// send makes one request and reads the whole response body, or at most
// limit+1 bytes of it when limit > 0. A nil payload is a GET. The API key is
// only ever sent to Linear's own hosts.
func (c *Client) send(ctx context.Context, url string, payload []byte, limit int64, timeout time.Duration) ([]byte, int, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	method, body := http.MethodGet, io.Reader(nil)
	if payload != nil {
		method, body = http.MethodPost, bytes.NewReader(payload)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		return nil, 0, err
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.trusted[req.URL.Hostname()] {
		// Linear wants the raw personal key here, not "Bearer <key>".
		req.Header.Set("Authorization", c.apiKey)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, 0, err
	}
	defer resp.Body.Close()
	r := io.Reader(resp.Body)
	if limit > 0 {
		r = io.LimitReader(r, limit+1)
	}
	out, err := io.ReadAll(r)
	if err != nil {
		return nil, 0, err
	}
	return out, resp.StatusCode, nil
}

// retryPolicy is when a request that failed may go again. Reads are always
// safe to repeat; a change only when it never left, or it could happen
// twice.
type retryPolicy int

const (
	anyFailure retryPolicy = iota
	unsentOnly
)

// neverSent reports whether err means the request never reached Linear: it
// failed while connecting. (net/http itself retries a request that failed
// on a reused connection before any of it was written.)
func neverSent(err error) bool {
	var op *net.OpError
	return errors.As(err, &op) && op.Op == "dial"
}

// post sends a query and returns the raw response body. vars become the
// GraphQL variables; nil sends an empty object, since Linear refuses
// `"variables":null` and `[]`.
func (c *Client) post(ctx context.Context, query string, vars map[string]any, retry retryPolicy) ([]byte, error) {
	if vars == nil {
		vars = map[string]any{}
	}
	payload, err := json.Marshal(struct {
		Query     string         `json:"query"`
		Variables map[string]any `json:"variables"`
	}{query, vars})
	if err != nil {
		return nil, err
	}

	body, status, err := c.send(ctx, c.url, payload, 0, requestTimeout)
	if err != nil {
		// Usually a connection that died while it sat in the pool. When one
		// has, the others have usually been idle at least as long, and after
		// a sleep or a network change they're all dead: drop them so the
		// second try gets a fresh one.
		c.http.CloseIdleConnections()
		if ctx.Err() != nil || (retry == unsentOnly && !neverSent(err)) {
			return nil, networkError(err)
		}
		body, status, err = c.send(ctx, c.url, payload, 0, requestTimeout)
		if err != nil {
			return nil, networkError(err)
		}
	}
	if status != http.StatusOK {
		// Linear usually explains a 4xx with a GraphQL error message.
		msg := firstErrorMessage(body)
		if msg == "" {
			msg = fmt.Sprintf("HTTP %d from Linear", status)
		}
		return nil, &Error{Kind: ErrHTTPStatus, Message: msg}
	}
	return body, nil
}

// orNull is s, or JSON null when it's "".
func orNull(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// Download GETs url (an image in a description), refusing anything over
// limit bytes (MaxDownloadBytes when limit isn't positive).
func (c *Client) Download(ctx context.Context, url string, limit int64) ([]byte, error) {
	if limit <= 0 {
		limit = MaxDownloadBytes
	}
	body, status, err := c.send(ctx, url, nil, limit, downloadTimeout)
	if err != nil {
		return nil, networkError(err)
	}
	if status != http.StatusOK {
		return nil, &Error{Kind: ErrHTTPStatus, Message: fmt.Sprintf("HTTP %d", status)}
	}
	if int64(len(body)) > limit {
		return nil, &Error{Kind: ErrTooLarge, Message: fmt.Sprintf("over %d bytes", limit)}
	}
	return body, nil
}

// Favorites lists the Linear sidebar's favorites.
func (c *Client) Favorites(ctx context.Context) ([]model.Favorite, error) {
	body, err := c.post(ctx, favoritesQuery, nil, anyFailure)
	if err != nil {
		return nil, err
	}
	return decodeFavorites(body)
}

// IssuesResult is a tab's issues.
type IssuesResult struct {
	// The view's or project's name; "" for My Issues and a single issue.
	Name   string
	Issues []model.Issue
	// More issues exist than MaxIssues.
	Capped bool
}

// Issues fetches every page for source, up to MaxIssues.
func (c *Client) Issues(ctx context.Context, source model.Source) (IssuesResult, error) {
	switch source.Kind {
	case model.SourceSearch:
		return c.searchTab(ctx, source.ID)
	case model.SourceBookmarks:
		return c.bookmarked(ctx, source.ID)
	}
	res, err := c.allPages(ctx, source)
	if err != nil && source.Kind == model.SourceIssue {
		// Linear's own wording for a wrong issue id is "Entity not found: Issue".
		var le *Error
		if errors.As(err, &le) && strings.HasPrefix(le.Message, "Entity not found") {
			return IssuesResult{}, notFound()
		}
	}
	return res, err
}

// searchTab is a search tab's issues: up to MaxSearchResults matches, or
// the one issue when the term is a whole identifier ("PMS-117"; none when
// there's no such issue).
func (c *Client) searchTab(ctx context.Context, term string) (IssuesResult, error) {
	term = strings.TrimSpace(term)
	if wholeIdentifier.MatchString(term) {
		res, err := c.Issues(ctx, model.Source{Kind: model.SourceIssue, ID: strings.ToUpper(term)})
		if errors.Is(err, ErrNotFound) {
			return IssuesResult{}, nil
		}
		return res, err
	}
	body, err := c.post(ctx, searchTabQuery, map[string]any{"id": term, "after": nil}, anyFailure)
	if err != nil {
		return IssuesResult{}, err
	}
	p, err := decodePage(model.Source{Kind: model.SourceSearch}, body)
	if err != nil {
		return IssuesResult{}, err
	}
	return IssuesResult{Issues: p.issues, Capped: p.nextCursor != ""}, nil
}

// bookmarked is the issues in the bookmarks file at path, in the file's
// order (newest first), done and canceled ones included. The file is read
// on every fetch, so a refresh picks up edits made by hand. A bookmark
// Linear doesn't find (deleted, or no access) is left out.
func (c *Client) bookmarked(ctx context.Context, path string) (IssuesResult, error) {
	ids, err := bookmarks.Load(path)
	if err != nil {
		return IssuesResult{}, err
	}
	if len(ids) == 0 {
		return IssuesResult{}, nil
	}
	var res IssuesResult
	cursor := ""
	for {
		body, err := c.post(ctx, bookmarksQuery, map[string]any{"ids": ids, "after": orNull(cursor)}, anyFailure)
		if err != nil {
			return IssuesResult{}, err
		}
		p, err := decodePage(model.Source{Kind: model.SourceBookmarks}, body)
		if err != nil {
			return IssuesResult{}, err
		}
		res.Issues = append(res.Issues, p.issues...)
		cursor = p.nextCursor
		if cursor == "" {
			break
		}
		if len(res.Issues) >= MaxIssues {
			res.Issues = res.Issues[:MaxIssues]
			res.Capped = true
			break
		}
	}
	// File order. An issue under an identifier the file doesn't have (it
	// moved team since, and Linear still knew the old one) goes last.
	rank := func(issue model.Issue) int {
		if i := slices.Index(ids, issue.Identifier); i >= 0 {
			return i
		}
		return len(ids)
	}
	slices.SortStableFunc(res.Issues, func(a, b model.Issue) int { return rank(a) - rank(b) })
	return res, nil
}

func (c *Client) allPages(ctx context.Context, source model.Source) (IssuesResult, error) {
	var query string
	var id any // JSON null for My Issues
	switch source.Kind {
	case model.SourceMyIssues:
		query = myIssuesQuery
	case model.SourceView:
		query, id = viewQuery, source.ID
	case model.SourceProject:
		query, id = projectQuery, source.ID
	case model.SourceIssue:
		query, id = issueQuery, source.ID
	default:
		return IssuesResult{}, fmt.Errorf("linear: unknown source kind %d", source.Kind)
	}
	var res IssuesResult
	cursor := ""
	for first := true; ; first = false {
		body, err := c.post(ctx, query, map[string]any{"id": id, "after": orNull(cursor)}, anyFailure)
		if err != nil {
			return IssuesResult{}, err
		}
		p, err := decodePage(source, body)
		if err != nil {
			return IssuesResult{}, err
		}
		if first {
			res.Name = p.name
		}
		res.Issues = append(res.Issues, p.issues...)
		cursor = p.nextCursor
		if cursor == "" {
			return res, nil
		}
		if len(res.Issues) >= MaxIssues {
			res.Issues = res.Issues[:MaxIssues]
			res.Capped = true
			return res, nil
		}
	}
}

// Activity is every change and comment on one issue (by uuid or
// identifier). The app keeps the kinds of change config asks for.
func (c *Client) Activity(ctx context.Context, issueID string) (model.Activity, error) {
	body, err := c.post(ctx, activityQuery, map[string]any{"id": issueID}, anyFailure)
	if err != nil {
		return model.Activity{}, err
	}
	return decodeActivity(body)
}

// success decodes a mutation's `{ <field>: { success } }` answer, and
// turns success: false into an error.
func success(body []byte, field string) error {
	var data map[string]struct {
		Success bool `json:"success"`
	}
	if err := decode(body, &data); err != nil {
		return err
	}
	if !data[field].Success {
		return refused()
	}
	return nil
}

// React adds your emoji (Linear's name for it, "+1") to a comment.
func (c *Client) React(ctx context.Context, commentID, emojiName string) error {
	body, err := c.post(ctx, reactMutation, map[string]any{"commentId": commentID, "emoji": emojiName}, unsentOnly)
	if err != nil {
		return err
	}
	return success(body, "reactionCreate")
}

// Unreact takes back one of your reactions.
func (c *Client) Unreact(ctx context.Context, reactionID string) error {
	body, err := c.post(ctx, unreactMutation, map[string]any{"id": reactionID}, unsentOnly)
	if err != nil {
		return err
	}
	return success(body, "reactionDelete")
}

// Comment posts a comment on an issue, or a reply in the thread parentID
// starts ("" for a new thread). Only retried when the first try never
// left: a retry after Linear may have got it would post it twice.
func (c *Client) Comment(ctx context.Context, issueID, body, parentID string) error {
	res, err := c.post(ctx, commentMutation, map[string]any{
		"issueId":  issueID,
		"body":     body,
		"parentId": orNull(parentID),
	}, unsentOnly)
	if err != nil {
		return err
	}
	return success(res, "commentCreate")
}

// SearchIssues finds issues for a reference being typed: the one issue
// when term is a whole identifier ("PMS-117"), else up to 8 whose words
// match. An identifier that doesn't exist finds nothing, not an error.
func (c *Client) SearchIssues(ctx context.Context, term string) ([]model.IssueRef, error) {
	if wholeIdentifier.MatchString(term) {
		body, err := c.post(ctx, refQuery, map[string]any{"id": term}, anyFailure)
		if err != nil {
			return nil, err
		}
		var data struct {
			Issue *refNode `json:"issue"`
		}
		if err := decode(body, &data); err != nil {
			var le *Error
			if errors.As(err, &le) && strings.HasPrefix(le.Message, "Entity not found") {
				return nil, nil
			}
			return nil, err
		}
		if data.Issue == nil {
			return nil, nil
		}
		return []model.IssueRef{data.Issue.ref()}, nil
	}
	body, err := c.post(ctx, searchQuery, map[string]any{"term": term}, anyFailure)
	if err != nil {
		return nil, err
	}
	var data struct {
		SearchIssues struct {
			Nodes []refNode `json:"nodes"`
		} `json:"searchIssues"`
	}
	if err := decode(body, &data); err != nil {
		return nil, err
	}
	out := make([]model.IssueRef, len(data.SearchIssues.Nodes))
	for i, n := range data.SearchIssues.Nodes {
		out[i] = n.ref()
	}
	return out, nil
}

// wholeIdentifier is an issue identifier, like "PMS-117".
var wholeIdentifier = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9]*-[0-9]+$`)

// TeamChoices is a team's states, active members and labels (team by id:
// the labels filter matches ids only), and everyone else in the workspace
// to search.
func (c *Client) TeamChoices(ctx context.Context, teamID string) (model.TeamChoices, error) {
	first, err := c.post(ctx, choicesQuery, map[string]any{"id": teamID, "after": nil}, anyFailure)
	if err != nil {
		return model.TeamChoices{}, err
	}
	p, err := decodeChoices(first)
	if err != nil {
		return model.TeamChoices{}, err
	}
	choices := p.choices
	all := slices.Clone(choices.Others)
	for cursor := p.nextUsers; cursor != "" && len(all) < maxUsers; {
		body, err := c.post(ctx, usersQuery, map[string]any{"after": cursor}, anyFailure)
		if err != nil {
			return model.TeamChoices{}, err
		}
		more, next, err := decodeUsers(body)
		if err != nil {
			return model.TeamChoices{}, err
		}
		all = append(all, more...)
		cursor = next
	}
	choices.Others = finishOthers(choices, all)

	var labels []model.Label
	after := ""
	for {
		body, err := c.post(ctx, labelsQuery, map[string]any{"id": teamID, "after": orNull(after)}, anyFailure)
		if err != nil {
			return model.TeamChoices{}, err
		}
		more, next, err := decodeLabels(body)
		if err != nil {
			return model.TeamChoices{}, err
		}
		labels = append(labels, more...)
		after = next
		if after == "" || len(labels) >= maxUsers {
			break
		}
	}
	choices.Labels = labels
	return choices, nil
}

// Teams lists every team, by key. Fails rather than leave some out: a
// missing team could make a name match the wrong one.
func (c *Client) Teams(ctx context.Context) ([]model.Team, error) {
	body, err := c.post(ctx, teamsQuery, nil, anyFailure)
	if err != nil {
		return nil, err
	}
	var data struct {
		Teams struct {
			PageInfo pageInfo `json:"pageInfo"`
			Nodes    []struct {
				ID   string `json:"id"`
				Key  string `json:"key"`
				Name string `json:"name"`
			} `json:"nodes"`
		} `json:"teams"`
	}
	if err := decode(body, &data); err != nil {
		return nil, err
	}
	if data.Teams.PageInfo.HasNextPage {
		return nil, apiError("more than 250 teams; mash can't list them all")
	}
	out := make([]model.Team, len(data.Teams.Nodes))
	for i, n := range data.Teams.Nodes {
		out[i] = model.Team{ID: n.ID, Key: n.Key, Name: n.Name}
	}
	slices.SortStableFunc(out, func(a, b model.Team) int { return strings.Compare(a.Key, b.Key) })
	return out, nil
}

// IssueNow is the issue's team, status, assignee, priority, labels, cycle
// and milestone now, with the milestones of its project.
func (c *Client) IssueNow(ctx context.Context, issueID string) (model.IssueNow, error) {
	body, err := c.post(ctx, issueNowQuery, map[string]any{"id": issueID}, anyFailure)
	if err != nil {
		return model.IssueNow{}, err
	}
	return decodeIssueNow(body)
}

// changesInput is Linear's IssueUpdateInput for ch, sent at now: only the
// fields that change. `assigneeId`, `cycleId` and `projectMilestoneId` are
// written as null to unassign and to leave the cycle or the milestone,
// since Linear reads an absent field as "leave it".
//
// An SLA is set with slaStartedAt and slaBreachesAt, and removed by
// writing both as null. Linear's schema doesn't list either field (its own
// apps use them); the API takes them all the same.
func changesInput(ch model.Changes, now time.Time) map[string]any {
	in := map[string]any{}
	if ch.TeamID != nil {
		in["teamId"] = *ch.TeamID
	}
	if ch.StateID != nil {
		in["stateId"] = *ch.StateID
	}
	if a := ch.Assignee; a != nil {
		if a.Clear {
			in["assigneeId"] = nil
		} else {
			in["assigneeId"] = a.ID
		}
	}
	if ch.Priority != nil {
		in["priority"] = *ch.Priority
	}
	if s := ch.SLA; s != nil {
		if s.Clear {
			in["slaStartedAt"], in["slaBreachesAt"] = nil, nil
		} else {
			in["slaStartedAt"] = linearTime(now)
			in["slaBreachesAt"] = linearTime(now.Add(s.For))
		}
	}
	if id := ch.MilestoneID; id != nil {
		if *id == "" {
			in["projectMilestoneId"] = nil
		} else {
			in["projectMilestoneId"] = *id
		}
	}
	if len(ch.AddLabelIDs) > 0 {
		in["addedLabelIds"] = ch.AddLabelIDs
	}
	if len(ch.RemoveLabelIDs) > 0 {
		in["removedLabelIds"] = ch.RemoveLabelIDs
	}
	if ch.ClearCycle {
		in["cycleId"] = nil
	}
	return in
}

// linearTime is t as Linear writes a time: UTC, to the millisecond.
func linearTime(t time.Time) string {
	return t.UTC().Format("2006-01-02T15:04:05.000Z")
}

// Updated is what an update left the issue as. Every field is "" when
// Linear accepted the update but didn't say.
type Updated struct {
	Identifier string
	URL        string
	Branch     string
	Team       string
	Status     string
}

// Apply makes every change in ch in one request. Only retried when the
// first try never left.
func (c *Client) Apply(ctx context.Context, issueID string, ch model.Changes) (Updated, error) {
	body, err := c.post(ctx, applyMutation, map[string]any{"id": issueID, "input": changesInput(ch, time.Now())}, unsentOnly)
	if err != nil {
		return Updated{}, err
	}
	var data struct {
		IssueUpdate struct {
			Success bool `json:"success"`
			Issue   *struct {
				Identifier string `json:"identifier"`
				URL        string `json:"url"`
				BranchName string `json:"branchName"`
				Team       struct {
					Key string `json:"key"`
				} `json:"team"`
				State struct {
					Name string `json:"name"`
				} `json:"state"`
			} `json:"issue"`
		} `json:"issueUpdate"`
	}
	if err := decode(body, &data); err != nil {
		return Updated{}, err
	}
	if !data.IssueUpdate.Success {
		return Updated{}, refused()
	}
	// Accepted, so it happened: what it left isn't known.
	issue := data.IssueUpdate.Issue
	if issue == nil {
		return Updated{}, nil
	}
	return Updated{
		Identifier: issue.Identifier,
		URL:        issue.URL,
		Branch:     issue.BranchName,
		Team:       issue.Team.Key,
		Status:     issue.State.Name,
	}, nil
}

// Assign gives the issue to a person, or to nobody when assigneeID is "".
func (c *Client) Assign(ctx context.Context, issueID, assigneeID string) error {
	body, err := c.post(ctx, assignMutation, map[string]any{"id": issueID, "assigneeId": orNull(assigneeID)}, unsentOnly)
	if err != nil {
		return err
	}
	return success(body, "issueUpdate")
}

// MarkDuplicate links the issue to originalID as its duplicate, as Linear's
// "Mark as duplicate of" does. Its status is set on its own (Move, Apply).
func (c *Client) MarkDuplicate(ctx context.Context, issueID, originalID string) error {
	body, err := c.post(ctx, duplicateMutation, map[string]any{"id": issueID, "original": originalID}, unsentOnly)
	if err != nil {
		return err
	}
	return success(body, "issueRelationCreate")
}

// Move puts the issue in another workflow state.
func (c *Client) Move(ctx context.Context, issueID, stateID string) error {
	body, err := c.post(ctx, moveMutation, map[string]any{"id": issueID, "stateId": stateID}, unsentOnly)
	if err != nil {
		return err
	}
	return success(body, "issueUpdate")
}

package linear

import (
	"bytes"
	"cmp"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"

	"github.com/upsertco/mash/internal/colors"
	"github.com/upsertco/mash/internal/model"
)

// Decoding is split from the HTTP calls so it can be tested against
// captured responses.

// ---------------------------------------------------------------- response shapes

// response is every GraphQL response: `data` on success, `errors` on
// failure (sometimes both).
type response struct {
	Data   json.RawMessage `json:"data"`
	Errors []struct {
		Message string `json:"message"`
	} `json:"errors"`
}

type pageInfo struct {
	HasNextPage bool    `json:"hasNextPage"`
	EndCursor   *string `json:"endCursor"`
}

// next is the cursor for the page after this one, or "" when it's the last.
func (p pageInfo) next() string {
	if p.HasNextPage && p.EndCursor != nil {
		return *p.EndCursor
	}
	return ""
}

type idOnly struct {
	ID string `json:"id"`
}

type stateNode struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Type  string `json:"type"`
	Color string `json:"color"`
}

type issueNode struct {
	ID            string  `json:"id"`
	Identifier    string  `json:"identifier"`
	Title         string  `json:"title"`
	URL           string  `json:"url"`
	BranchName    string  `json:"branchName"`
	Priority      float64 `json:"priority"`
	Description   string  `json:"description"`
	SLABreachesAt string  `json:"slaBreachesAt"`
	UpdatedAt     string  `json:"updatedAt"`
	CreatedAt     string  `json:"createdAt"`
	Assignee      *struct {
		ID          string `json:"id"`
		DisplayName string `json:"displayName"`
	} `json:"assignee"`
	State stateNode `json:"state"`
	Team  struct {
		ID  string `json:"id"`
		Key string `json:"key"`
		// Only promptQuery asks for it.
		Name string `json:"name"`
	} `json:"team"`
	// Only promptQuery asks for more than the name.
	Project          *projectNode   `json:"project"`
	ProjectMilestone *milestoneNode `json:"projectMilestone"`
	Cycle            *struct {
		Number float64 `json:"number"`
		Name   *string `json:"name"`
	} `json:"cycle"`
}

type connection struct {
	PageInfo pageInfo    `json:"pageInfo"`
	Nodes    []issueNode `json:"nodes"`
}

type namedConnection struct {
	Name   string     `json:"name"`
	Issues connection `json:"issues"`
}

type named struct {
	Name *string `json:"name"`
}

// nameOr is the name, or fallback when there's none.
func (n *named) nameOr(fallback string) string {
	if n.Name != nil {
		return *n.Name
	}
	return fallback
}

type person struct {
	ID          string `json:"id"`
	DisplayName string `json:"displayName"`
	// An agent or integration acting as a user.
	App bool `json:"app"`
}

type commentNode struct {
	ID           string  `json:"id"`
	Body         string  `json:"body"`
	CreatedAt    string  `json:"createdAt"`
	Parent       *idOnly `json:"parent"`
	User         *person `json:"user"`
	BotActor     *named  `json:"botActor"`
	ExternalUser *named  `json:"externalUser"`
	Reactions    []struct {
		ID    string  `json:"id"`
		Emoji string  `json:"emoji"`
		User  *idOnly `json:"user"`
	} `json:"reactions"`
}

type userNode struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	DisplayName string `json:"displayName"`
	App         bool   `json:"app"`
}

type users struct {
	PageInfo pageInfo   `json:"pageInfo"`
	Nodes    []userNode `json:"nodes"`
}

type labelNode struct {
	ID      string  `json:"id"`
	Name    string  `json:"name"`
	IsGroup bool    `json:"isGroup"`
	Team    *idOnly `json:"team"`
	Parent  *idOnly `json:"parent"`
}

// ---------------------------------------------------------------- decoding

// decode unwraps a GraphQL response into data: Linear's first error
// message when it sent errors, else the data.
func decode(body []byte, data any) error {
	var resp response
	if err := json.Unmarshal(body, &resp); err != nil {
		return badResponse("unexpected response from Linear")
	}
	if len(resp.Errors) > 0 {
		return apiError(resp.Errors[0].Message)
	}
	if len(resp.Data) == 0 || bytes.Equal(resp.Data, []byte("null")) {
		return badResponse("Linear returned no data")
	}
	if err := json.Unmarshal(resp.Data, data); err != nil {
		return badResponse("unexpected response from Linear")
	}
	return nil
}

// firstErrorMessage is Linear's first GraphQL error message in body, or ""
// when it has none.
func firstErrorMessage(body []byte) string {
	var resp response
	if json.Unmarshal(body, &resp) != nil || len(resp.Errors) == 0 {
		return ""
	}
	return resp.Errors[0].Message
}

func decodeFavorites(body []byte) ([]model.Favorite, error) {
	var data struct {
		Favorites struct {
			Nodes []struct {
				Type       string  `json:"type"`
				SortOrder  float64 `json:"sortOrder"`
				CustomView *struct {
					ID        string `json:"id"`
					SlugID    string `json:"slugId"`
					Name      string `json:"name"`
					ModelName string `json:"modelName"`
				} `json:"customView"`
				Project *struct {
					ID     string `json:"id"`
					SlugID string `json:"slugId"`
					Name   string `json:"name"`
				} `json:"project"`
			} `json:"nodes"`
		} `json:"favorites"`
	}
	if err := decode(body, &data); err != nil {
		return nil, err
	}
	out := make([]model.Favorite, len(data.Favorites.Nodes))
	for i, n := range data.Favorites.Nodes {
		f := model.Favorite{Kind: model.FavoriteUnsupported, SortOrder: n.SortOrder}
		if v := n.CustomView; v != nil {
			// A view can list issues or projects; only issue views are shown.
			if v.ModelName == "Issue" {
				f = model.Favorite{Kind: model.FavoriteIssueView, ID: v.ID, Slug: v.SlugID, Name: v.Name, SortOrder: n.SortOrder}
			}
		} else if p := n.Project; p != nil {
			f = model.Favorite{Kind: model.FavoriteProject, ID: p.ID, Slug: p.SlugID, Name: p.Name, SortOrder: n.SortOrder}
		}
		out[i] = f
	}
	return out, nil
}

// page is one page of issues, plus the source's display name when it has
// one ("" for My Issues and a single issue).
type page struct {
	name       string
	issues     []model.Issue
	nextCursor string
}

func decodePage(source model.Source, body []byte) (page, error) {
	var name string
	var conn connection
	switch source.Kind {
	case model.SourceIssue:
		// A single issue reads like a page with one node and nothing after it.
		var data struct {
			Issue *issueNode `json:"issue"`
		}
		if err := decode(body, &data); err != nil {
			return page{}, err
		}
		if data.Issue == nil {
			return page{}, notFound()
		}
		conn.Nodes = []issueNode{*data.Issue}
	case model.SourceSearch:
		var data struct {
			SearchIssues connection `json:"searchIssues"`
		}
		if err := decode(body, &data); err != nil {
			return page{}, err
		}
		conn = data.SearchIssues
	case model.SourceBookmarks:
		var data struct {
			Issues connection `json:"issues"`
		}
		if err := decode(body, &data); err != nil {
			return page{}, err
		}
		conn = data.Issues
	case model.SourceMyIssues:
		var data struct {
			Viewer struct {
				AssignedIssues connection `json:"assignedIssues"`
			} `json:"viewer"`
		}
		if err := decode(body, &data); err != nil {
			return page{}, err
		}
		conn = data.Viewer.AssignedIssues
	case model.SourceView:
		var data struct {
			CustomView *namedConnection `json:"customView"`
		}
		if err := decode(body, &data); err != nil {
			return page{}, err
		}
		if data.CustomView == nil {
			return page{}, notFound()
		}
		name, conn = data.CustomView.Name, data.CustomView.Issues
	case model.SourceProject:
		var data struct {
			Project *namedConnection `json:"project"`
		}
		if err := decode(body, &data); err != nil {
			return page{}, err
		}
		if data.Project == nil {
			return page{}, notFound()
		}
		name, conn = data.Project.Name, data.Project.Issues
	default:
		return page{}, fmt.Errorf("linear: unknown source kind %d", source.Kind)
	}

	issues := make([]model.Issue, len(conn.Nodes))
	for i, n := range conn.Nodes {
		issues[i] = n.toIssue()
	}
	return page{name: name, issues: issues, nextCursor: conn.PageInfo.next()}, nil
}

// toIssue is the node as mash keeps an issue.
func (n issueNode) toIssue() model.Issue {
	issue := model.Issue{
		UUID:          n.ID,
		Identifier:    n.Identifier,
		Title:         n.Title,
		URL:           n.URL,
		Branch:        n.BranchName,
		Team:          n.Team.Key,
		Status:        n.State.Name,
		StateType:     model.ParseStateType(n.State.Type),
		StateColor:    colors.ParseHex(n.State.Color),
		Priority:      priority(n.Priority),
		Description:   n.Description,
		SLABreachesAt: n.SLABreachesAt,
		UpdatedAt:     n.UpdatedAt,
		CreatedAt:     n.CreatedAt,
		TeamID:        n.Team.ID,
		StateID:       n.State.ID,
	}
	if n.Project != nil {
		issue.Project = n.Project.Name
	}
	if c := n.Cycle; c != nil {
		if c.Name != nil {
			issue.Cycle = *c.Name
		} else {
			issue.Cycle = fmt.Sprintf("Cycle %d", uint32(c.Number))
		}
	}
	if a := n.Assignee; a != nil {
		issue.Assignee, issue.AssigneeID = a.DisplayName, a.ID
	}
	if m := n.ProjectMilestone; m != nil {
		issue.Milestone = &model.Milestone{Name: m.Name, Order: m.SortOrder}
	}
	return issue
}

// priority is Linear's 0-4 scale, which it sends as a float.
func priority(p float64) uint8 {
	return uint8(math.Max(0, math.Min(4, p)))
}

// choicesPage is a team's choices, plus the first page of the workspace's
// people in Others (not yet sorted or rid of team members; see
// finishOthers).
type choicesPage struct {
	choices   model.TeamChoices
	nextUsers string
}

func decodeChoices(body []byte) (choicesPage, error) {
	var data struct {
		Viewer idOnly `json:"viewer"`
		Users  users  `json:"users"`
		Team   *struct {
			States struct {
				Nodes []struct {
					ID       string  `json:"id"`
					Name     string  `json:"name"`
					Type     string  `json:"type"`
					Color    string  `json:"color"`
					Position float64 `json:"position"`
				} `json:"nodes"`
			} `json:"states"`
			Members struct {
				Nodes []struct {
					ID          string `json:"id"`
					Name        string `json:"name"`
					DisplayName string `json:"displayName"`
					Active      *bool  `json:"active"`
					App         bool   `json:"app"`
				} `json:"nodes"`
			} `json:"members"`
		} `json:"team"`
	}
	if err := decode(body, &data); err != nil {
		return choicesPage{}, err
	}
	team := data.Team
	if team == nil {
		return choicesPage{}, notFound()
	}

	states := make([]model.State, len(team.States.Nodes))
	for i, n := range team.States.Nodes {
		states[i] = model.State{
			ID:       n.ID,
			Name:     n.Name,
			Type:     model.ParseStateType(n.Type),
			Color:    colors.ParseHex(n.Color),
			Position: n.Position,
		}
	}
	slices.SortStableFunc(states, compareStates)

	var people []model.Person
	for _, m := range team.Members.Nodes {
		// A member Linear doesn't mark either way counts as active.
		if m.Active != nil && !*m.Active {
			continue
		}
		people = append(people, model.Person{ID: m.ID, Name: fullName(m.Name, m.DisplayName), DisplayName: m.DisplayName, App: m.App})
	}
	slices.SortStableFunc(people, comparePeople)
	return choicesPage{
		choices: model.TeamChoices{
			ViewerID: data.Viewer.ID,
			States:   states,
			People:   people,
			Others:   persons(data.Users.Nodes),
		},
		nextUsers: data.Users.PageInfo.next(),
	}, nil
}

func labelsOf(nodes []labelNode) []model.Label {
	out := make([]model.Label, len(nodes))
	for i, n := range nodes {
		l := model.Label{ID: n.ID, Name: n.Name, IsGroup: n.IsGroup}
		if n.Team != nil {
			l.TeamID = n.Team.ID
		}
		if n.Parent != nil {
			l.ParentID = n.Parent.ID
		}
		out[i] = l
	}
	return out
}

// decodeLabels reads a page of the labels a team can use: its own and the
// workspace's. next is "" on the last page.
func decodeLabels(body []byte) (labels []model.Label, next string, err error) {
	var data struct {
		IssueLabels struct {
			PageInfo pageInfo    `json:"pageInfo"`
			Nodes    []labelNode `json:"nodes"`
		} `json:"issueLabels"`
	}
	if err := decode(body, &data); err != nil {
		return nil, "", err
	}
	return labelsOf(data.IssueLabels.Nodes), data.IssueLabels.PageInfo.next(), nil
}

// decodeIssueNow reads the issue as it is now, from issueNowQuery.
func decodeIssueNow(body []byte) (model.IssueNow, error) {
	var data struct {
		Issue *struct {
			Team struct {
				ID  string `json:"id"`
				Key string `json:"key"`
			} `json:"team"`
			State struct {
				ID   string `json:"id"`
				Name string `json:"name"`
				Type string `json:"type"`
			} `json:"state"`
			Assignee *idOnly `json:"assignee"`
			Priority float64 `json:"priority"`
			// null (no SLA) decodes as "".
			SLABreachesAt string `json:"slaBreachesAt"`
			Labels        struct {
				Nodes []labelNode `json:"nodes"`
			} `json:"labels"`
			Cycle   *idOnly `json:"cycle"`
			Project *struct {
				Name       string `json:"name"`
				Milestones struct {
					Nodes []milestoneNode `json:"nodes"`
				} `json:"projectMilestones"`
			} `json:"project"`
			ProjectMilestone *idOnly `json:"projectMilestone"`
		} `json:"issue"`
	}
	if err := decode(body, &data); err != nil {
		return model.IssueNow{}, err
	}
	issue := data.Issue
	if issue == nil {
		return model.IssueNow{}, notFound()
	}
	now := model.IssueNow{
		TeamID:    issue.Team.ID,
		TeamKey:   issue.Team.Key,
		StateID:   issue.State.ID,
		StateName: issue.State.Name,
		StateType: model.ParseStateType(issue.State.Type),
		Priority:  priority(issue.Priority),
		Current:   model.IssueLabels{Labels: labelsOf(issue.Labels.Nodes)},

		SLABreachesAt: issue.SLABreachesAt,
	}
	if issue.Assignee != nil {
		now.AssigneeID = issue.Assignee.ID
	}
	if issue.Cycle != nil {
		now.Current.CycleID = issue.Cycle.ID
	}
	if p := issue.Project; p != nil {
		now.Project = p.Name
		// Linear doesn't promise an order; the project's own is sortOrder.
		nodes := p.Milestones.Nodes
		slices.SortStableFunc(nodes, func(a, b milestoneNode) int { return cmp.Compare(a.SortOrder, b.SortOrder) })
		for _, n := range nodes {
			now.Milestones = append(now.Milestones, model.MilestoneChoice{ID: n.ID, Name: n.Name})
		}
	}
	if issue.ProjectMilestone != nil {
		now.MilestoneID = issue.ProjectMilestone.ID
	}
	return now, nil
}

// decodeUsers reads one more page of the workspace's people.
func decodeUsers(body []byte) (people []model.Person, next string, err error) {
	var data struct {
		Users users `json:"users"`
	}
	if err := decode(body, &data); err != nil {
		return nil, "", err
	}
	return persons(data.Users.Nodes), data.Users.PageInfo.next(), nil
}

func persons(nodes []userNode) []model.Person {
	out := make([]model.Person, len(nodes))
	for i, n := range nodes {
		out[i] = model.Person{ID: n.ID, Name: fullName(n.Name, n.DisplayName), DisplayName: n.DisplayName, App: n.App}
	}
	return out
}

// fullName is the person's name, or their short one when they have none.
func fullName(name, displayName string) string {
	if name != "" {
		return name
	}
	return displayName
}

// finishOthers is everyone in all who isn't on the team (or you), by name.
func finishOthers(c model.TeamChoices, all []model.Person) []model.Person {
	var out []model.Person
	for _, p := range all {
		if p.ID == c.ViewerID {
			continue
		}
		onTeam := slices.ContainsFunc(c.People, func(m model.Person) bool { return m.ID == p.ID })
		if !onTeam {
			out = append(out, p)
		}
	}
	slices.SortStableFunc(out, comparePeople)
	return out
}

// stateRank orders state types the way Linear lists them: triage first.
func stateRank(t model.StateType) int {
	switch t {
	case model.StateTriage:
		return 0
	case model.StateBacklog:
		return 1
	case model.StateUnstarted:
		return 2
	case model.StateStarted:
		return 3
	case model.StateCompleted:
		return 4
	case model.StateCanceled:
		return 5
	case model.StateDuplicate:
		return 6
	}
	return 7
}

// compareStates orders by type, then position within it.
func compareStates(a, b model.State) int {
	if ra, rb := stateRank(a.Type), stateRank(b.Type); ra != rb {
		return ra - rb
	}
	switch {
	case a.Position < b.Position:
		return -1
	case a.Position > b.Position:
		return 1
	}
	return 0
}

// comparePeople orders by name, ignoring ASCII case.
func comparePeople(a, b model.Person) int {
	return compareIgnoreCase(a.Name, b.Name)
}

// compareIgnoreCase compares byte by byte with ASCII letters lowered;
// other bytes compare by value, with no Unicode case folding.
func compareIgnoreCase(a, b string) int {
	for i := 0; i < len(a) && i < len(b); i++ {
		x, y := lowerASCII(a[i]), lowerASCII(b[i])
		if x != y {
			return int(x) - int(y)
		}
	}
	return len(a) - len(b)
}

func lowerASCII(c byte) byte {
	if 'A' <= c && c <= 'Z' {
		return c + ('a' - 'A')
	}
	return c
}

func decodeActivity(body []byte) (model.Activity, error) {
	var data struct {
		Viewer idOnly `json:"viewer"`
		Issue  *struct {
			CreatedAt string  `json:"createdAt"`
			Creator   *person `json:"creator"`
			BotActor  *named  `json:"botActor"`
			History   struct {
				Nodes []historyNode `json:"nodes"`
			} `json:"history"`
			Comments struct {
				Nodes []commentNode `json:"nodes"`
			} `json:"comments"`
		} `json:"issue"`
	}
	if err := decode(body, &data); err != nil {
		return model.Activity{}, err
	}
	issue := data.Issue
	if issue == nil {
		return model.Activity{}, notFound()
	}
	comments := issue.Comments.Nodes

	// Top level: changes and comments that start a thread.
	var top []model.Entry
	if issue.CreatedAt != "" {
		top = append(top, createdEntry(issue.CreatedAt, issue.Creator, issue.BotActor))
	}
	for _, h := range issue.History.Nodes {
		top = append(top, h.entries()...)
	}
	for _, c := range comments {
		if _, ok := threadRoot(comments, c); !ok {
			top = append(top, commentEntry(c, false))
		}
	}
	slices.SortStableFunc(top, compareAt)

	// Each thread's replies, oldest first, right after the comment they answer.
	var out []model.Entry
	for _, entry := range top {
		out = append(out, entry)
		if entry.Comment == nil {
			continue
		}
		var replies []model.Entry
		for _, c := range comments {
			if root, ok := threadRoot(comments, c); ok && root == entry.Comment.ID {
				replies = append(replies, commentEntry(c, true))
			}
		}
		slices.SortStableFunc(replies, compareAt)
		out = append(out, replies...)
	}
	return model.Activity{ViewerID: data.Viewer.ID, Entries: out}, nil
}

// threadRoot is the id of the comment that started c's thread; ok is false
// when c starts one itself (or answers a comment we didn't fetch).
func threadRoot(all []commentNode, c commentNode) (root string, ok bool) {
	cur := c
	// Linear threads are one level deep; the bound only guards against loops.
	for range 8 {
		if cur.Parent == nil {
			break
		}
		parentID := cur.Parent.ID
		i := slices.IndexFunc(all, func(p commentNode) bool { return p.ID == parentID })
		if i < 0 {
			break
		}
		cur = all[i]
		root, ok = cur.ID, true
	}
	return root, ok
}

func commentEntry(c commentNode, reply bool) model.Entry {
	reactions := make([]model.Reaction, len(c.Reactions))
	for i, r := range c.Reactions {
		reactions[i] = model.Reaction{ID: r.ID, Emoji: r.Emoji}
		if r.User != nil {
			reactions[i].UserID = r.User.ID
		}
	}
	actor, authorID := "someone", ""
	switch {
	case c.User != nil:
		actor = c.User.DisplayName
		if !c.User.App {
			authorID = c.User.ID
		}
	case c.BotActor != nil:
		actor = c.BotActor.nameOr("integration")
	case c.ExternalUser != nil:
		actor = c.ExternalUser.nameOr("someone")
	}
	return model.Entry{
		At:    c.CreatedAt,
		Actor: actor,
		Comment: &model.Comment{
			ID:        c.ID,
			AuthorID:  authorID,
			Body:      c.Body,
			Reply:     reply,
			Reactions: reactions,
		},
	}
}

// compareAt orders entries oldest first. ISO-8601 UTC strings in one
// format sort in time order.
func compareAt(a, b model.Entry) int { return strings.Compare(a.At, b.At) }

// IssueRef is the issue identifier in arg, upper-cased: `pms-123`,
// `PMS-123`, or a Linear URL like
// `https://linear.app/acme/issue/PMS-123/some-title`. ok is false when arg
// is neither.
func IssueRef(arg string) (id string, ok bool) {
	ref := arg
	if _, after, found := strings.Cut(arg, "/issue/"); found {
		ref = after
		if end := strings.IndexAny(ref, "/?#"); end >= 0 {
			ref = ref[:end]
		}
	}
	// TEAM-123: a team key of letters and digits starting with a letter,
	// a dash, then the number.
	team, number, found := strings.Cut(ref, "-")
	if !found || team == "" || !isAlpha(team[0]) || number == "" {
		return "", false
	}
	for i := range len(team) {
		if !isAlpha(team[i]) && !isDigit(team[i]) {
			return "", false
		}
	}
	for i := range len(number) {
		if !isDigit(number[i]) {
			return "", false
		}
	}
	return strings.ToUpper(ref), true
}

func isAlpha(c byte) bool { l := lowerASCII(c); return 'a' <= l && l <= 'z' }

func isDigit(c byte) bool { return '0' <= c && c <= '9' }

// refNode is an issue as a search or reference finds it.
type refNode struct {
	Identifier string     `json:"identifier"`
	Title      string     `json:"title"`
	State      *stateNode `json:"state"`
}

func (n refNode) ref() model.IssueRef {
	r := model.IssueRef{Identifier: n.Identifier, Title: n.Title, StateType: model.StateUnknown}
	if n.State != nil {
		r.StateType = model.ParseStateType(n.State.Type)
		r.StateColor = colors.ParseHex(n.State.Color)
	}
	return r
}

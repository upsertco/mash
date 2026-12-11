package linear

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/upsertco/mash/internal/model"
)

// fakeLinear answers every request with the next of its replies (repeating
// the last), and keeps what was sent.
type fakeLinear struct {
	*httptest.Server
	mu       sync.Mutex
	replies  []string
	requests []sentRequest
}

type sentRequest struct {
	Auth          string
	HasAuth       bool
	Query         string
	Variables     map[string]any
	RawVariables  json.RawMessage
	Body          string
	ContentLength int64
}

func newFake(t *testing.T, replies ...string) *fakeLinear {
	t.Helper()
	f := &fakeLinear{replies: replies}
	f.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var payload struct {
			Query     string          `json:"query"`
			Variables json.RawMessage `json:"variables"`
		}
		_ = json.Unmarshal(body, &payload)
		var vars map[string]any
		_ = json.Unmarshal(payload.Variables, &vars)
		_, hasAuth := r.Header["Authorization"]
		f.mu.Lock()
		f.requests = append(f.requests, sentRequest{
			Auth: r.Header.Get("Authorization"), HasAuth: hasAuth,
			Query: payload.Query, Variables: vars, RawVariables: payload.Variables, Body: string(body),
		})
		i := min(len(f.requests), len(f.replies)) - 1
		reply := f.replies[i]
		f.mu.Unlock()
		_, _ = io.WriteString(w, reply)
	}))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeLinear) client() *Client {
	c := New("lin_api_test")
	c.url = f.URL + "/graphql"
	return c
}

func (f *fakeLinear) sent(t *testing.T, i int) sentRequest {
	t.Helper()
	f.mu.Lock()
	defer f.mu.Unlock()
	if i >= len(f.requests) {
		t.Fatalf("only %d requests sent", len(f.requests))
	}
	return f.requests[i]
}

func (f *fakeLinear) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.requests)
}

func TestAReplyIsPostedToItsThread(t *testing.T) {
	f := newFake(t, `{"data":{"commentCreate":{"success":true}}}`)
	if err := f.client().Comment(context.Background(), "issue-1", "Checked:\n\n- room 321", "c1"); err != nil {
		t.Fatal(err)
	}
	sent := f.sent(t, 0)
	if !strings.Contains(sent.Query, "commentCreate") {
		t.Errorf("query = %q", sent.Query)
	}
	want := map[string]any{"issueId": "issue-1", "body": "Checked:\n\n- room 321", "parentId": "c1"}
	if !reflect.DeepEqual(sent.Variables, want) {
		t.Errorf("variables = %v, want %v", sent.Variables, want)
	}
}

func TestACommentLinearRefusesIsAnError(t *testing.T) {
	f := newFake(t, `{"data":{"commentCreate":{"success":false}}}`)
	err := f.client().Comment(context.Background(), "issue-1", "hi", "")
	wantKind(t, err, ErrAPI)
	if err.Error() != "Linear didn't accept it" {
		t.Errorf("message = %q", err.Error())
	}
	// A new comment sends no parent.
	if !strings.Contains(f.sent(t, 0).Body, `"parentId":null`) {
		t.Errorf("body = %s", f.sent(t, 0).Body)
	}
}

const updatedReply = `{"data":{"issueUpdate":{"success":true,"issue":{"identifier":"PMS-9","url":"https://linear.app/x/issue/PMS-9","branchName":"me/pms-9-thing","team":{"key":"PMS"},"state":{"name":"Done"}}}}}`

func ptr[T any](v T) *T { return &v }

// expectInput checks that request was an issueUpdate of issue-1 with
// exactly the input in want (JSON).
func expectInput(t *testing.T, sent sentRequest, want string) {
	t.Helper()
	if !strings.Contains(sent.Query, "issueUpdate") {
		t.Errorf("query = %q", sent.Query)
	}
	if sent.Variables["id"] != "issue-1" {
		t.Errorf("id = %v", sent.Variables["id"])
	}
	var w any
	if err := json.Unmarshal([]byte(want), &w); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(sent.Variables["input"], w) {
		t.Errorf("input = %v, want %v", sent.Variables["input"], w)
	}
}

func TestApplySendsOnlyWhatChanges(t *testing.T) {
	f := newFake(t, updatedReply)
	done, err := f.client().Apply(context.Background(), "issue-1", model.Changes{
		TeamID: ptr("t2"), AddLabelIDs: []string{"l1"}, ClearCycle: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	expectInput(t, f.sent(t, 0), `{"teamId":"t2","addedLabelIds":["l1"],"cycleId":null}`)
	want := Updated{Identifier: "PMS-9", URL: "https://linear.app/x/issue/PMS-9", Branch: "me/pms-9-thing", Team: "PMS", Status: "Done"}
	if done != want {
		t.Errorf("updated = %+v, want %+v", done, want)
	}
}

func TestApplyUnassignsWithAnExplicitNull(t *testing.T) {
	f := newFake(t, updatedReply)
	// Clear wins over an id.
	if _, err := f.client().Apply(context.Background(), "issue-1", model.Changes{Assignee: &model.AssigneeChange{ID: "u1", Clear: true}}); err != nil {
		t.Fatal(err)
	}
	expectInput(t, f.sent(t, 0), `{"assigneeId":null}`)
}

func TestARefusedUpdateIsAnError(t *testing.T) {
	f := newFake(t, `{"data":{"issueUpdate":{"success":false,"issue":null}}}`)
	_, err := f.client().Apply(context.Background(), "issue-1", model.Changes{StateID: ptr("s1")})
	wantKind(t, err, ErrAPI)
}

func TestApplySendsEveryKindOfChangeUnderLinearsNames(t *testing.T) {
	f := newFake(t, updatedReply)
	_, err := f.client().Apply(context.Background(), "issue-1", model.Changes{
		TeamID:         ptr("t2"),
		StateID:        ptr("s2"),
		Assignee:       &model.AssigneeChange{ID: "u2"},
		Priority:       ptr[uint8](1),
		ClearCycle:     true,
		AddLabelIDs:    []string{"l1", "l2"},
		RemoveLabelIDs: []string{"l3"},
	})
	if err != nil {
		t.Fatal(err)
	}
	expectInput(t, f.sent(t, 0), `{"teamId":"t2","stateId":"s2","assigneeId":"u2","priority":1,"cycleId":null,
 "addedLabelIds":["l1","l2"],"removedLabelIds":["l3"]}`)
}

func TestAnSLAIsSetFromWhenItIsSentAndRemovedWithNulls(t *testing.T) {
	// Sent from a clock that isn't UTC: Linear gets UTC, to the millisecond.
	now := time.Date(2026, 11, 6, 8, 2, 9, 878_400_000, time.FixedZone("EST", -5*60*60))
	set := changesInput(model.Changes{SLA: &model.SLAChange{For: 24 * time.Hour}}, now)
	want := map[string]any{"slaStartedAt": "2026-11-06T13:02:09.878Z", "slaBreachesAt": "2026-11-07T13:02:09.878Z"}
	if !reflect.DeepEqual(set, want) {
		t.Errorf("set = %v, want %v", set, want)
	}

	// Removing writes both as null: left out, Linear would keep them.
	cleared := changesInput(model.Changes{SLA: &model.SLAChange{Clear: true}}, now)
	if want := map[string]any{"slaStartedAt": nil, "slaBreachesAt": nil}; !reflect.DeepEqual(cleared, want) {
		t.Errorf("cleared = %v, want %v", cleared, want)
	}

	// Anything else leaves the SLA alone.
	if in := changesInput(model.Changes{Priority: ptr[uint8](2)}, now); !reflect.DeepEqual(in, map[string]any{"priority": uint8(2)}) {
		t.Errorf("priority only = %v", in)
	}
}

func TestAMilestoneIsSetByIDAndRemovedWithNull(t *testing.T) {
	now := time.Date(2026, 11, 6, 8, 0, 0, 0, time.UTC)
	set := changesInput(model.Changes{MilestoneID: ptr("m-beta")}, now)
	if want := map[string]any{"projectMilestoneId": "m-beta"}; !reflect.DeepEqual(set, want) {
		t.Errorf("set = %v, want %v", set, want)
	}

	// Removing writes null: left out, Linear would keep the milestone.
	removed := changesInput(model.Changes{MilestoneID: ptr("")}, now)
	if want := map[string]any{"projectMilestoneId": nil}; !reflect.DeepEqual(removed, want) {
		t.Errorf("removed = %v, want %v", removed, want)
	}

	// Anything else leaves the milestone alone.
	if in := changesInput(model.Changes{Priority: ptr[uint8](2)}, now); !reflect.DeepEqual(in, map[string]any{"priority": uint8(2)}) {
		t.Errorf("priority only = %v", in)
	}
}

func TestApplySendsAnSLACountedFromNow(t *testing.T) {
	f := newFake(t, updatedReply)
	before := time.Now()
	if _, err := f.client().Apply(context.Background(), "issue-1", model.Changes{SLA: &model.SLAChange{For: 2 * time.Hour}}); err != nil {
		t.Fatal(err)
	}
	input, _ := f.sent(t, 0).Variables["input"].(map[string]any)
	started, err1 := time.Parse(time.RFC3339, fmt.Sprint(input["slaStartedAt"]))
	breaches, err2 := time.Parse(time.RFC3339, fmt.Sprint(input["slaBreachesAt"]))
	if err1 != nil || err2 != nil || len(input) != 2 {
		t.Fatalf("input = %v", input)
	}
	if breaches.Sub(started) != 2*time.Hour || started.Before(before.Add(-time.Second)) || started.After(time.Now().Add(time.Second)) {
		t.Errorf("started %v, breaches %v", started, breaches)
	}

	f = newFake(t, updatedReply)
	if _, err := f.client().Apply(context.Background(), "issue-1", model.Changes{SLA: &model.SLAChange{Clear: true}}); err != nil {
		t.Fatal(err)
	}
	expectInput(t, f.sent(t, 0), `{"slaStartedAt":null,"slaBreachesAt":null}`)
}

func TestAnUpdateLinearAcceptsWithoutTheIssueStillCounts(t *testing.T) {
	f := newFake(t, `{"data":{"issueUpdate":{"success":true,"issue":null}}}`)
	done, err := f.client().Apply(context.Background(), "issue-1", model.Changes{StateID: ptr("s1")})
	if err != nil {
		t.Fatal(err)
	}
	// Applied, but what it left the issue as isn't known.
	if done != (Updated{}) {
		t.Errorf("updated = %+v, want all empty", done)
	}
}

func TestUnassigningSendsAssigneeIDAsNull(t *testing.T) {
	// Linear only clears the assignee when the variable is there and null.
	f := newFake(t, `{"data":{"issueUpdate":{"success":true}}}`)
	if err := f.client().Assign(context.Background(), "i", ""); err != nil {
		t.Fatal(err)
	}
	if got := string(f.sent(t, 0).RawVariables); got != `{"assigneeId":null,"id":"i"}` {
		t.Errorf("variables = %s", got)
	}
}

func TestMoveSendsTheState(t *testing.T) {
	f := newFake(t, `{"data":{"issueUpdate":{"success":false}}}`)
	err := f.client().Move(context.Background(), "i", "s1")
	wantKind(t, err, ErrAPI)
	if got := f.sent(t, 0).Variables; !reflect.DeepEqual(got, map[string]any{"id": "i", "stateId": "s1"}) {
		t.Errorf("variables = %v", got)
	}
}

func TestReactions(t *testing.T) {
	f := newFake(t, `{"data":{"reactionCreate":{"success":true}}}`, `{"data":{"reactionDelete":{"success":true}}}`)
	c := f.client()
	if err := c.React(context.Background(), "c1", "+1"); err != nil {
		t.Fatal(err)
	}
	if err := c.Unreact(context.Background(), "x1"); err != nil {
		t.Fatal(err)
	}
	if got := f.sent(t, 0).Variables; !reflect.DeepEqual(got, map[string]any{"commentId": "c1", "emoji": "+1"}) {
		t.Errorf("react variables = %v", got)
	}
	if got := f.sent(t, 1).Variables; !reflect.DeepEqual(got, map[string]any{"id": "x1"}) {
		t.Errorf("unreact variables = %v", got)
	}
}

func TestTheTeamsListSendsItsVariablesAsAnObject(t *testing.T) {
	f := newFake(t, `{"data":{"teams":{"pageInfo":{"hasNextPage":false},"nodes":[{"id":"t2","key":"PMS","name":"PMS"},{"id":"t1","key":"INT","name":"Integrations"}]}}}`)
	teams, err := f.client().Teams(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	want := []model.Team{{ID: "t1", Key: "INT", Name: "Integrations"}, {ID: "t2", Key: "PMS", Name: "PMS"}}
	if !reflect.DeepEqual(teams, want) {
		t.Errorf("teams = %+v", teams)
	}
	// Linear refuses `"variables":[]`; it must be an object.
	if got := string(f.sent(t, 0).RawVariables); got != "{}" {
		t.Errorf("variables = %s, want {}", got)
	}
}

func TestFavoritesSendItsVariablesAsAnObject(t *testing.T) {
	f := newFake(t, `{"data":{"favorites":{"nodes":[]}}}`)
	if _, err := f.client().Favorites(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := string(f.sent(t, 0).RawVariables); got != "{}" {
		t.Errorf("variables = %s, want {}", got)
	}
}

func TestTheTeamsListFailsRatherThanLeaveTeamsOut(t *testing.T) {
	f := newFake(t, `{"data":{"teams":{"pageInfo":{"hasNextPage":true},"nodes":[{"id":"t1","key":"INT","name":"Integrations"}]}}}`)
	_, err := f.client().Teams(context.Background())
	wantKind(t, err, ErrAPI)
	if err.Error() != "more than 250 teams; mash can't list them all" {
		t.Errorf("message = %q", err.Error())
	}
}

// issuesPage is a page of n issues numbered from start, with a next page
// when more is set.
func issuesPage(wrap string, start, n int, more bool) string {
	var nodes []string
	for i := range n {
		nodes = append(nodes, fmt.Sprintf(`{"id":"u%d","identifier":"PMS-%d","state":{"name":"Todo","type":"unstarted"},"team":{"key":"PMS"}}`, start+i, start+i))
	}
	conn := fmt.Sprintf(`{"pageInfo":{"hasNextPage":%v,"endCursor":"after-%d"},"nodes":[%s]}`, more, start+n, strings.Join(nodes, ","))
	return fmt.Sprintf(wrap, conn)
}

func TestIssuesPagesUntilTheLastOne(t *testing.T) {
	wrap := `{"data":{"customView":{"name":"Triage","issues":%s}}}`
	f := newFake(t, issuesPage(wrap, 0, 100, true), issuesPage(wrap, 100, 20, false))
	res, err := f.client().Issues(context.Background(), model.Source{Kind: model.SourceView, ID: "v1"})
	if err != nil {
		t.Fatal(err)
	}
	if res.Name != "Triage" || len(res.Issues) != 120 || res.Capped {
		t.Errorf("result = %q, %d issues, capped %v", res.Name, len(res.Issues), res.Capped)
	}
	if got := f.sent(t, 0).Variables; !reflect.DeepEqual(got, map[string]any{"id": "v1", "after": nil}) {
		t.Errorf("first variables = %v", got)
	}
	if got := f.sent(t, 1).Variables["after"]; got != "after-100" {
		t.Errorf("second page after = %v", got)
	}
}

func TestIssuesStopAtTheCap(t *testing.T) {
	wrap := `{"data":{"viewer":{"assignedIssues":%s}}}`
	f := newFake(t, issuesPage(wrap, 0, 100, true), issuesPage(wrap, 100, 100, true), issuesPage(wrap, 200, 100, true), issuesPage(wrap, 300, 100, true))
	res, err := f.client().Issues(context.Background(), model.Source{Kind: model.SourceMyIssues})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Issues) != MaxIssues || !res.Capped || res.Name != "" {
		t.Errorf("result = %q, %d issues, capped %v", res.Name, len(res.Issues), res.Capped)
	}
	if n := f.count(); n != 3 {
		t.Errorf("sent %d requests, want 3", n)
	}
	if got := f.sent(t, 0).Variables; !reflect.DeepEqual(got, map[string]any{"id": nil, "after": nil}) {
		t.Errorf("first variables = %v", got)
	}
}

func TestAWrongIssueIDIsNotFound(t *testing.T) {
	f := newFake(t, `{"errors":[{"message":"Entity not found: Issue"}],"data":null}`)
	_, err := f.client().Issues(context.Background(), model.Source{Kind: model.SourceIssue, ID: "PMS-0"})
	wantKind(t, err, ErrNotFound)
	if err.Error() != "not found (check the id, or whether you can access it)" {
		t.Errorf("message = %q", err.Error())
	}
}

func TestTeamChoicesPagesPeopleAndLabels(t *testing.T) {
	f := newFake(t,
		`{"data":{"viewer":{"id":"u-me"},
 "users":{"pageInfo":{"hasNextPage":true,"endCursor":"u1"},"nodes":[{"id":"u-me","name":"Me","displayName":"me"},{"id":"u-b","name":"Bo","displayName":"bo"}]},
 "team":{"states":{"nodes":[{"id":"s1","name":"Todo","type":"unstarted"}]},
  "members":{"nodes":[{"id":"u-me","name":"Me","displayName":"me","active":true}]}}}}`,
		`{"data":{"users":{"pageInfo":{"hasNextPage":false},"nodes":[{"id":"u-a","name":"Al","displayName":"al"}]}}}`,
		`{"data":{"issueLabels":{"pageInfo":{"hasNextPage":true,"endCursor":"l1"},"nodes":[{"id":"l-a","name":"Bug"}]}}}`,
		`{"data":{"issueLabels":{"pageInfo":{"hasNextPage":false},"nodes":[{"id":"l-b","name":"Chore"}]}}}`,
	)
	c, err := f.client().TeamChoices(context.Background(), "team-1")
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Others) != 2 || c.Others[0].Name != "Al" || c.Others[1].Name != "Bo" {
		t.Errorf("others = %+v", c.Others)
	}
	if len(c.Labels) != 2 || c.Labels[1].ID != "l-b" {
		t.Errorf("labels = %+v", c.Labels)
	}
	if got := f.sent(t, 0).Variables; !reflect.DeepEqual(got, map[string]any{"id": "team-1", "after": nil}) {
		t.Errorf("choices variables = %v", got)
	}
	if got := f.sent(t, 1).Variables; !reflect.DeepEqual(got, map[string]any{"after": "u1"}) {
		t.Errorf("users variables = %v", got)
	}
	if got := f.sent(t, 2).Variables; !reflect.DeepEqual(got, map[string]any{"id": "team-1", "after": nil}) {
		t.Errorf("first labels variables = %v", got)
	}
	if got := f.sent(t, 3).Variables; !reflect.DeepEqual(got, map[string]any{"id": "team-1", "after": "l1"}) {
		t.Errorf("second labels variables = %v", got)
	}
}

func TestActivityAndIssueNowGoByID(t *testing.T) {
	f := newFake(t,
		`{"data":{"viewer":{"id":"me"},"issue":{"history":{"nodes":[]},"comments":{"nodes":[]}}}}`,
		`{"data":{"issue":{"team":{"id":"t","key":"T"},"state":{"id":"s","name":"Todo","type":"unstarted"},"labels":{"nodes":[]}}}}`,
	)
	c := f.client()
	a, err := c.Activity(context.Background(), "u1")
	if err != nil || a.ViewerID != "me" {
		t.Fatalf("activity = %+v, %v", a, err)
	}
	now, err := c.IssueNow(context.Background(), "u1")
	if err != nil || now.TeamKey != "T" {
		t.Fatalf("issue now = %+v, %v", now, err)
	}
	for i := range 2 {
		if got := f.sent(t, i).Variables; !reflect.DeepEqual(got, map[string]any{"id": "u1"}) {
			t.Errorf("request %d variables = %v", i, got)
		}
	}
}

func TestTheKeyGoesOnlyToLinear(t *testing.T) {
	f := newFake(t, `{"data":{"favorites":{"nodes":[]}}}`)
	c := f.client()
	if _, err := c.Favorites(context.Background()); err != nil {
		t.Fatal(err)
	}
	if f.sent(t, 0).HasAuth {
		t.Error("sent the key to a host that isn't Linear's")
	}

	u, _ := url.Parse(f.URL)
	c.trusted[u.Hostname()] = true
	if _, err := c.Favorites(context.Background()); err != nil {
		t.Fatal(err)
	}
	// Linear wants the raw key, not "Bearer <key>".
	if got := f.sent(t, 1).Auth; got != "lin_api_test" {
		t.Errorf("Authorization = %q", got)
	}
}

func TestAnHTTPErrorUsesLinearsMessage(t *testing.T) {
	for _, tt := range []struct{ body, want string }{
		{`{"errors":[{"message":"Rate limit exceeded"}]}`, "Rate limit exceeded"},
		{`oops`, "HTTP 400 from Linear"},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, tt.body)
		}))
		c := New("")
		c.url = srv.URL
		_, err := c.Favorites(context.Background())
		srv.Close()
		wantKind(t, err, ErrHTTPStatus)
		if err.Error() != tt.want {
			t.Errorf("message = %q, want %q", err.Error(), tt.want)
		}
	}
}

func TestDownload(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/img.png":
			_, _ = io.WriteString(w, "0123456789")
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	c := New("")
	ctx := context.Background()

	got, err := c.Download(ctx, srv.URL+"/img.png", 10)
	if err != nil || string(got) != "0123456789" {
		t.Fatalf("Download = %q, %v", got, err)
	}
	_, err = c.Download(ctx, srv.URL+"/img.png", 9)
	wantKind(t, err, ErrTooLarge)
	_, err = c.Download(ctx, srv.URL+"/missing", 10)
	wantKind(t, err, ErrHTTPStatus)
}

// dropFirst answers like Linear, except it hangs up on the first `drop`
// requests after reading them: the request got there, the answer didn't
// come back.
func dropFirst(t *testing.T, drop int32, reply string) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var seen atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		if seen.Add(1) <= drop {
			conn, _, err := w.(http.Hijacker).Hijack()
			if err == nil {
				conn.Close()
			}
			return
		}
		_, _ = io.WriteString(w, reply)
	}))
	t.Cleanup(srv.Close)
	return srv, &seen
}

func TestAReadIsTriedAgainAfterAFailure(t *testing.T) {
	srv, seen := dropFirst(t, 1, `{"data":{"favorites":{"nodes":[]}}}`)
	c := New("")
	c.url = srv.URL
	if _, err := c.Favorites(context.Background()); err != nil {
		t.Fatal(err)
	}
	if seen.Load() != 2 {
		t.Errorf("server saw %d requests, want 2", seen.Load())
	}
}

func TestAChangeThatGotThereIsNotSentTwice(t *testing.T) {
	srv, seen := dropFirst(t, 1, `{"data":{"commentCreate":{"success":true}}}`)
	c := New("")
	c.url = srv.URL
	err := c.Comment(context.Background(), "i", "hi", "")
	wantKind(t, err, ErrRequestFailed)
	if !strings.HasPrefix(err.Error(), "network error: ") || strings.Contains(err.Error(), srv.URL) {
		t.Errorf("message = %q", err.Error())
	}
	if seen.Load() != 1 {
		t.Errorf("server saw %d requests, want 1", seen.Load())
	}
}

func TestOnlyAFailedConnectCountsAsNeverSent(t *testing.T) {
	if !neverSent(&url.Error{Op: "Post", URL: "x", Err: &net.OpError{Op: "dial", Net: "tcp", Err: errors.New("connection refused")}}) {
		t.Error("a failed dial should count as never sent")
	}
	if neverSent(io.ErrUnexpectedEOF) {
		t.Error("a broken answer shouldn't count as never sent")
	}
}

func TestARetryAfterDeadConnectionsDoesNotPickUpAnotherDeadOne(t *testing.T) {
	// Idle connections in the pool that the server has since closed, like
	// after the laptop sleeps.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		_, _ = io.WriteString(w, `{"data":{"favorites":{"nodes":[]}}}`)
	}))
	defer srv.Close()
	c := New("")
	c.url = srv.URL
	ctx := context.Background()
	for range 20 {
		var wg sync.WaitGroup
		for range 3 {
			wg.Go(func() {
				if _, err := c.Favorites(ctx); err != nil {
					t.Error(err)
				}
			})
		}
		wg.Wait()
		srv.CloseClientConnections()
		if _, err := c.Favorites(ctx); err != nil {
			t.Fatalf("after the server dropped idle connections: %v", err)
		}
	}
}

func TestErrorsAreUserFacingText(t *testing.T) {
	err := error(&Error{Kind: ErrAPI})
	if err.Error() != ErrAPI.Error() {
		t.Errorf("empty message = %q", err.Error())
	}
	var le *Error
	if !errors.As(networkError(io.EOF), &le) || !errors.Is(le, io.EOF) || le.Error() != "network error: EOF" {
		t.Errorf("networkError = %v", le)
	}
}

func TestSearchIssuesByWordsOrIdentifier(t *testing.T) {
	f := newFake(t,
		`{"data":{"searchIssues":{"nodes":[{"identifier":"PMS-2","title":"Webhook","state":{"name":"Todo","type":"unstarted","color":"#e2e2e2"}}]}}}`,
		`{"data":{"issue":{"identifier":"PMS-117","title":"One","state":null}}}`,
		`{"errors":[{"message":"Entity not found: Issue"}],"data":null}`,
	)
	ctx := context.Background()
	got, err := f.client().SearchIssues(ctx, "webhook")
	if err != nil || len(got) != 1 || got[0].Identifier != "PMS-2" || got[0].StateType != model.StateUnstarted || got[0].StateColor == nil {
		t.Fatalf("words: %+v, %v", got, err)
	}
	if !strings.Contains(f.sent(t, 0).Query, "searchIssues") {
		t.Errorf("query = %q", f.sent(t, 0).Query)
	}
	got, err = f.client().SearchIssues(ctx, "PMS-117")
	if err != nil || len(got) != 1 || got[0].Title != "One" || got[0].StateType != model.StateUnknown {
		t.Fatalf("identifier: %+v, %v", got, err)
	}
	if v := f.sent(t, 1).Variables; v["id"] != "PMS-117" {
		t.Errorf("variables = %v", v)
	}
	got, err = f.client().SearchIssues(ctx, "PMS-999")
	if err != nil || len(got) != 0 {
		t.Fatalf("missing: %+v, %v", got, err)
	}
}

func TestASearchTabFindsMatchesOrTheIssueNamed(t *testing.T) {
	f := newFake(t,
		`{"data":{"searchIssues":{"pageInfo":{"hasNextPage":true,"endCursor":"x"},"nodes":[`+node("PMS-2")+`]}}}`,
		`{"data":{"issue":`+node("PMS-117")+`}}`,
		`{"errors":[{"message":"Entity not found: Issue"}],"data":null}`,
	)
	ctx := context.Background()
	res, err := f.client().Issues(ctx, model.Source{Kind: model.SourceSearch, ID: "arrivals report"})
	if err != nil || len(res.Issues) != 1 || res.Issues[0].Identifier != "PMS-2" || !res.Capped {
		t.Fatalf("words: %+v, %v", res, err)
	}
	if q := f.sent(t, 0).Query; !strings.Contains(q, "searchIssues(term: $id, first: 50") {
		t.Errorf("query = %q", q)
	}
	res, err = f.client().Issues(ctx, model.Source{Kind: model.SourceSearch, ID: " pms-117 "})
	if err != nil || len(res.Issues) != 1 || res.Issues[0].Identifier != "PMS-117" {
		t.Fatalf("identifier: %+v, %v", res, err)
	}
	if v := f.sent(t, 1).Variables; v["id"] != "PMS-117" {
		t.Errorf("variables = %v", v)
	}
	res, err = f.client().Issues(ctx, model.Source{Kind: model.SourceSearch, ID: "PMS-999"})
	if err != nil || len(res.Issues) != 0 {
		t.Fatalf("missing: %+v, %v", res, err)
	}
}

func TestBookmarksAreFetchedByIdentifierInFileOrder(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bookmarks")
	if err := os.WriteFile(path, []byte("# mine\nPMS-3\npms-1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	f := newFake(t, `{"data":{"issues":{"pageInfo":{"hasNextPage":false},"nodes":[`+node("PMS-1")+`,`+node("PMS-3")+`]}}}`)
	res, err := f.client().Issues(context.Background(), model.Source{Kind: model.SourceBookmarks, ID: path})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Issues) != 2 || res.Issues[0].Identifier != "PMS-3" || res.Issues[1].Identifier != "PMS-1" {
		t.Errorf("issues = %+v", res.Issues)
	}
	sent := f.sent(t, 0)
	if !strings.Contains(sent.Query, "issues(filter: { id: { in: $ids } }") {
		t.Errorf("query = %q", sent.Query)
	}
	if got := sent.Variables["ids"]; !reflect.DeepEqual(got, []any{"PMS-3", "PMS-1"}) {
		t.Errorf("ids = %v", got)
	}
}

func TestNoBookmarksAsksLinearNothing(t *testing.T) {
	f := newFake(t, `{}`)
	res, err := f.client().Issues(context.Background(), model.Source{Kind: model.SourceBookmarks, ID: filepath.Join(t.TempDir(), "none")})
	if err != nil || len(res.Issues) != 0 || f.count() != 0 {
		t.Errorf("got %+v, %v after %d requests", res, err, f.count())
	}
}

// node is an issue node as Linear sends it, with just enough to decode.
func node(identifier string) string {
	return `{"id":"u-` + identifier + `","identifier":"` + identifier + `","state":{"name":"Todo","type":"unstarted"},"team":{"key":"PMS"}}`
}

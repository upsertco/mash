package linear

import "strconv"

// The query strings are tested against the live API and known to pass
// Linear's validation and query-complexity limit; change them with care.

// nodeFields is everything we read from one issue.
const nodeFields = `id identifier title url branchName priority description
slaBreachesAt updatedAt createdAt
assignee { id displayName }
state { id name type color }
team { id key }
project { name }
projectMilestone { name sortOrder }
cycle { number name }`

// issueFields is one page of an issue connection.
const issueFields = "pageInfo { hasNextPage endCursor } nodes {" + nodeFields + "}"

const openStates = `filter: { state: { type: { nin: ["completed", "canceled", "duplicate"] } } }`

const favoritesQuery = `query {
  favorites(first: 100) {
    nodes {
      type sortOrder
      customView { id slugId name modelName }
      project { id slugId name }
    }
  }
}`

var pageSizeText = strconv.Itoa(pageSize)

var myIssuesQuery = "query($after: String) { viewer { assignedIssues(first: " + pageSizeText +
	", after: $after, orderBy: updatedAt, " + openStates + ") {" + issueFields + "} } }"

var viewQuery = "query($id: String!, $after: String) { customView(id: $id) { name issues(first: " +
	pageSizeText + ", after: $after) {" + issueFields + "} } }"

var projectQuery = "query($id: String!, $after: String) { project(id: $id) { name issues(first: " +
	pageSizeText + ", after: $after, " + openStates + ") {" + issueFields + "} } }"

// MaxSearchResults is how many issues a search tab shows, best match
// first.
const MaxSearchResults = 50

// searchTabQuery is a workspace search: issues whose title or description
// match the words, done and canceled ones included.
var searchTabQuery = "query($id: String!, $after: String) { searchIssues(term: $id, first: " +
	strconv.Itoa(MaxSearchResults) + ", after: $after) {" + issueFields + "} }"

// bookmarksQuery is the issues named in ids. The id filter takes
// identifiers (`PMS-123`) as well as uuids.
var bookmarksQuery = "query($ids: [ID!], $after: String) { issues(filter: { id: { in: $ids } }, first: " +
	pageSizeText + ", after: $after) {" + issueFields + "} }"

// issueQuery: `issue(id:)` takes the uuid or the identifier (`PMS-123`).
const issueQuery = "query($id: String!) { issue(id: $id) {" + nodeFields + "} }"

// promptFields is what a template needs from an issue: the issue now,
// with its labels, relations both ways, sub-issues, attachments,
// comments, and its project and milestone in full. nodeFields' `team { id
// key }`, `project { name }` and `projectMilestone { name sortOrder }`
// merge with the fields asked for here. See promptBatch for the cost.
const promptFields = nodeFields + `
  team { name }
  project {
    id slugId url status { name type } health progress startDate targetDate
    lead { name } teams(first: 20) { nodes { key } }
    projectMilestones(first: 50) { nodes { name sortOrder targetDate progress status } }
  }
  projectMilestone { targetDate progress status }
  labels(first: 50) { nodes { name parent { name } } }
  relations(first: 50) { nodes { type relatedIssue { identifier title state { name } } } }
  inverseRelations(first: 50) { nodes { type issue { identifier title state { name } } } }
  children(first: 50) { nodes { identifier title state { name } } }
  attachments(first: 50) { nodes { title subtitle url sourceType createdAt } }
  comments(first: 100) { nodes {
    id body createdAt parent { id }
    user { name } botActor { name } externalUser { name }
  } }`

// promptQuery is promptFields for one issue (uuid or identifier).
const promptQuery = "query($id: String!) { issue(id: $id) {" + promptFields + "} }"

// promptsQuery is promptFields for up to promptBatch issues at once.
var promptsQuery = "query($ids: [ID!]) { issues(first: " + strconv.Itoa(promptBatch) +
	", filter: { id: { in: $ids } }) { nodes {" + promptFields + "} } }"

// activityQuery is the changes and comments on one issue. Each history
// entry can hold several changes at once (a team move also changes the
// state). Config picks which kinds the activity shows; this asks for all
// of them, which costs Linear about 2,800 complexity points.
const activityQuery = `query($id: String!) {
  viewer { id }
  issue(id: $id) {
    createdAt creator { displayName } botActor { name }
    history(first: 100) { nodes {
      createdAt actor { displayName } botActor { name }
      fromState { name type color } toState { name type color }
      addedLabels { name } removedLabels { name }
      fromAssignee { displayName } toAssignee { displayName }
      fromPriority toPriority fromEstimate toEstimate fromDueDate toDueDate
      fromTeam { key } toTeam { key }
      fromProject { name } toProject { name }
      fromProjectMilestone { name } toProjectMilestone { name }
      fromCycle { number name } toCycle { number name }
      fromParent { identifier } toParent { identifier }
      fromTitle toTitle updatedDescription
      relationChanges { identifier type }
      attachment { title }
      fromSlaBreachesAt toSlaBreachesAt
      archived trashed autoClosed autoArchived
    } }
    comments(first: 100) { nodes {
      id body createdAt parent { id }
      user { id displayName app } botActor { name } externalUser { name }
      reactions { id emoji user { id } }
    } }
  }
}`

const reactMutation = `mutation($commentId: String!, $emoji: String!) {
  reactionCreate(input: { commentId: $commentId, emoji: $emoji }) { success }
}`

const unreactMutation = "mutation($id: String!) { reactionDelete(id: $id) { success } }"

const commentMutation = `mutation($issueId: String!, $body: String!, $parentId: String) {
  commentCreate(input: { issueId: $issueId, body: $body, parentId: $parentId }) { success }
}`

// usersFields is the workspace's people, a page at a time.
const usersFields = "users(first: 250, after: $after, filter: { active: { eq: true } }) " +
	"{ pageInfo { hasNextPage endCursor } nodes { id name displayName app } }"

// choicesQuery is what the assign and status pickers offer for one team,
// with the first page of everyone else (more come from usersQuery).
const choicesQuery = `query($id: String!, $after: String) {
  viewer { id }
  team(id: $id) {
    states(first: 100) { nodes { id name type color position } }
    members(first: 250) { nodes { id name displayName active app } }
  }` + "  " + usersFields + "\n}"

const usersQuery = "query($after: String) {" + usersFields + "}"

// maxUsers: past this many people (or labels), stop asking for more. A few
// hundred is typical.
const maxUsers = 2000

// assignMutation: a null `$assigneeId` unassigns.
const assignMutation = `mutation($id: String!, $assigneeId: String) {
  issueUpdate(id: $id, input: { assigneeId: $assigneeId }) { success }
}`

const moveMutation = `mutation($id: String!, $stateId: String!) {
  issueUpdate(id: $id, input: { stateId: $stateId }) { success }
}`

// duplicateMutation links an issue to the one it duplicates.
const duplicateMutation = `mutation($id: String!, $original: String!) {
  issueRelationCreate(input: { issueId: $id, relatedIssueId: $original, type: duplicate }) { success }
}`

const labelFields = "nodes { id name isGroup team { id } parent { id } }"

// labelsQuery is a team's labels plus the workspace's (those with no team).
// Its own request, so the choices query stays under Linear's complexity
// limit.
const labelsQuery = `query($id: ID, $after: String) {
  issueLabels(first: 250, after: $after, filter: { or: [ { team: { id: { eq: $id } } }, { team: { null: true } } ] }) {
    pageInfo { hasNextPage endCursor }` + "    " + labelFields + "\n  }\n}"

const teamsQuery = "query { teams(first: 250) { pageInfo { hasNextPage } nodes { id key name } } }"

// issueNowQuery is what a run needs of the issue as it is now. An issue has
// far fewer than 250 labels, so one page is all of them. A project's
// milestones are what the milestone picker offers; one with more than 50
// shows its first 50.
const issueNowQuery = `query($id: String!) {
  issue(id: $id) {
    team { id key }
    state { id name type }
    assignee { id }
    priority slaBreachesAt` + "\n    labels(first: 250) { " + labelFields + " }\n    cycle { id }" + `
    project { name projectMilestones(first: 50) { nodes { id name sortOrder } } }
    projectMilestone { id }
  }
}`

const applyMutation = `mutation($id: String!, $input: IssueUpdateInput!) {
  issueUpdate(id: $id, input: $input) {
    success
    issue { identifier url branchName team { key } state { name } }
  }
}`

// searchQuery finds issues by words in their title or description.
const searchQuery = `query($term: String!) {
  searchIssues(term: $term, first: 8) { nodes { identifier title state { name type color } } }
}`

// refQuery is one issue by identifier, for a reference typed in full.
const refQuery = "query($id: String!) { issue(id: $id) { identifier title state { name type color } } }"

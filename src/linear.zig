//! Talking to Linear's GraphQL API.
//!
//! Each query is a hand-written string with a matching Zig struct that
//! `std.json` parses the response into. Decoding is split from the HTTP call
//! so it can be tested against captured responses.

const std = @import("std");
const model = @import("model.zig");
const tabs = @import("tabs.zig");
const colors = @import("colors.zig");
const Issue = model.Issue;

pub const host = "api.linear.app";
/// Where Linear stores images and attachments; needs the API key too.
pub const uploads_host = "uploads.linear.app";
pub const endpoint = "https://" ++ host ++ "/graphql";

/// Issues per tab. Linear pages at most 250 per request, but smaller pages
/// keep each request under Linear's query-complexity limit.
pub const max_issues = 250;
const page_size = 100;

// ---------------------------------------------------------------- queries

/// Everything we read from one issue.
const node_fields =
    \\id identifier title url branchName priority description
    \\slaBreachesAt updatedAt createdAt
    \\assignee { id displayName }
    \\state { id name type color }
    \\team { id key }
    \\project { name }
    \\projectMilestone { name sortOrder }
    \\cycle { number name }
;

/// One page of an issue connection.
const issue_fields = "pageInfo { hasNextPage endCursor } nodes {" ++ node_fields ++ "}";

const open_states = "filter: { state: { type: { nin: [\"completed\", \"canceled\", \"duplicate\"] } } }";

const favorites_query =
    \\query {
    \\  favorites(first: 100) {
    \\    nodes {
    \\      type sortOrder
    \\      customView { id name modelName }
    \\      project { id name }
    \\    }
    \\  }
    \\}
;

const my_issues_query =
    "query($after: String) { viewer { assignedIssues(first: " ++ std.fmt.comptimePrint("{d}", .{page_size}) ++
    ", after: $after, orderBy: updatedAt, " ++ open_states ++ ") {" ++ issue_fields ++ "} } }";

const view_query =
    "query($id: String!, $after: String) { customView(id: $id) { name issues(first: " ++
    std.fmt.comptimePrint("{d}", .{page_size}) ++ ", after: $after) {" ++ issue_fields ++ "} } }";

const project_query =
    "query($id: String!, $after: String) { project(id: $id) { name issues(first: " ++
    std.fmt.comptimePrint("{d}", .{page_size}) ++ ", after: $after, " ++ open_states ++ ") {" ++ issue_fields ++ "} } }";

/// `issue(id:)` takes the uuid or the identifier (`PMS-123`).
const issue_query = "query($id: String!) { issue(id: $id) {" ++ node_fields ++ "} }";

/// Status changes and comments on one issue. History holds every kind of
/// change; only the ones with a state on both sides are status changes.
const activity_query =
    \\query($id: String!) {
    \\  viewer { id }
    \\  issue(id: $id) {
    \\    history(first: 100) { nodes {
    \\      createdAt actor { displayName } botActor { name }
    \\      fromState { name type color } toState { name type color }
    \\    } }
    \\    comments(first: 100) { nodes {
    \\      id body createdAt parent { id }
    \\      user { displayName } botActor { name } externalUser { name }
    \\      reactions { id emoji user { id } }
    \\    } }
    \\  }
    \\}
;

const react_mutation =
    \\mutation($commentId: String!, $emoji: String!) {
    \\  reactionCreate(input: { commentId: $commentId, emoji: $emoji }) { success }
    \\}
;

const unreact_mutation = "mutation($id: String!) { reactionDelete(id: $id) { success } }";

const comment_mutation =
    \\mutation($issueId: String!, $body: String!, $parentId: String) {
    \\  commentCreate(input: { issueId: $issueId, body: $body, parentId: $parentId }) { success }
    \\}
;

/// The workspace's people, a page at a time.
const users_fields = "users(first: 250, after: $after, filter: { active: { eq: true } }) " ++
    "{ pageInfo { hasNextPage endCursor } nodes { id name displayName } }";

/// What the assign and status pickers offer for one team, with the first
/// page of everyone else (more come from `users_query`).
const choices_query =
    \\query($id: String!, $after: String) {
    \\  viewer { id }
    \\  team(id: $id) {
    \\    states(first: 100) { nodes { id name type color position } }
    \\    members(first: 250) { nodes { id name displayName active } }
    \\  }
++ "  " ++ users_fields ++ "\n}";

const users_query = "query($after: String) {" ++ users_fields ++ "}";

/// Past this many people, stop asking for more (a few hundred is typical).
const max_users = 2000;

/// A null `$assigneeId` unassigns.
const assign_mutation =
    \\mutation($id: String!, $assigneeId: String) {
    \\  issueUpdate(id: $id, input: { assigneeId: $assigneeId }) { success }
    \\}
;

const move_mutation =
    \\mutation($id: String!, $stateId: String!) {
    \\  issueUpdate(id: $id, input: { stateId: $stateId }) { success }
    \\}
;

const label_fields = "nodes { id name isGroup team { id } parent { id } }";

/// A team's labels plus the workspace's (those with no team). Its own
/// request, so the choices query stays under Linear's complexity limit.
const labels_query =
    \\query($id: ID, $after: String) {
    \\  issueLabels(first: 250, after: $after, filter: { or: [ { team: { id: { eq: $id } } }, { team: { null: true } } ] }) {
    \\    pageInfo { hasNextPage endCursor }
++ "    " ++ label_fields ++ "\n  }\n}";

const teams_query = "query { teams(first: 250) { pageInfo { hasNextPage } nodes { id key name } } }";

/// What a run needs of the issue as it is now. An issue has far fewer
/// than 250 labels, so one page is all of them.
const issue_now_query =
    \\query($id: String!) {
    \\  issue(id: $id) {
    \\    team { id key }
    \\    state { id name type }
    \\    assignee { id }
    \\    priority
++ "\n    labels(first: 250) { " ++ label_fields ++ " }\n    cycle { id }\n  }\n}";

const apply_mutation =
    \\mutation($id: String!, $input: IssueUpdateInput!) {
    \\  issueUpdate(id: $id, input: $input) {
    \\    success
    \\    issue { identifier url branchName team { key } state { name } }
    \\  }
    \\}
;

// ---------------------------------------------------------------- response shapes

/// Every GraphQL response: `data` on success, `errors` on failure (sometimes both).
fn Response(comptime Data: type) type {
    return struct {
        data: ?Data = null,
        errors: ?[]const struct { message: []const u8 } = null,
    };
}

const PageInfo = struct { hasNextPage: bool, endCursor: ?[]const u8 = null };

const IssueNode = struct {
    id: []const u8,
    identifier: []const u8,
    title: []const u8,
    url: []const u8,
    branchName: []const u8,
    priority: f64 = 0,
    description: ?[]const u8 = null,
    slaBreachesAt: ?[]const u8 = null,
    updatedAt: []const u8 = "",
    createdAt: []const u8 = "",
    assignee: ?struct { id: []const u8 = "", displayName: []const u8 } = null,
    state: State,
    team: struct { id: []const u8 = "", key: []const u8 },
    project: ?struct { name: []const u8 } = null,
    projectMilestone: ?struct { name: []const u8, sortOrder: f64 } = null,
    cycle: ?struct { number: f64, name: ?[]const u8 = null } = null,
};

const Connection = struct { pageInfo: PageInfo, nodes: []const IssueNode };

const FavoritesData = struct {
    favorites: struct {
        nodes: []const struct {
            type: []const u8,
            sortOrder: f64,
            customView: ?struct { id: []const u8, name: []const u8, modelName: []const u8 } = null,
            project: ?struct { id: []const u8, name: []const u8 } = null,
        },
    },
};

const MyIssuesData = struct { viewer: struct { assignedIssues: Connection } };
const ViewData = struct { customView: ?struct { name: []const u8, issues: Connection } = null };
const ProjectData = struct { project: ?struct { name: []const u8, issues: Connection } = null };
const IssueData = struct { issue: ?IssueNode = null };

const Named = struct { name: ?[]const u8 = null };
const Person = struct { displayName: []const u8 };
const State = struct { id: []const u8 = "", name: []const u8, type: []const u8, color: ?[]const u8 = null };

const HistoryNode = struct {
    createdAt: []const u8,
    actor: ?Person = null,
    botActor: ?Named = null,
    fromState: ?State = null,
    toState: ?State = null,
};

const CommentNode = struct {
    id: []const u8,
    body: []const u8 = "",
    createdAt: []const u8,
    parent: ?struct { id: []const u8 } = null,
    user: ?Person = null,
    botActor: ?Named = null,
    externalUser: ?Named = null,
    reactions: []const struct { id: []const u8, emoji: []const u8, user: ?struct { id: []const u8 } = null } = &.{},
};

const UserNode = struct { id: []const u8, name: []const u8 = "", displayName: []const u8 };
const Users = struct { pageInfo: PageInfo, nodes: []const UserNode };

const ChoicesData = struct {
    viewer: struct { id: []const u8 },
    users: Users = .{ .pageInfo = .{ .hasNextPage = false }, .nodes = &.{} },
    team: ?struct {
        states: struct { nodes: []const struct {
            id: []const u8,
            name: []const u8,
            type: []const u8,
            color: ?[]const u8 = null,
            position: f64 = 0,
        } },
        members: struct { nodes: []const struct {
            id: []const u8,
            name: []const u8 = "",
            displayName: []const u8,
            active: bool = true,
        } },
    } = null,
};

const ActivityData = struct {
    viewer: struct { id: []const u8 },
    issue: ?struct {
        history: struct { nodes: []const HistoryNode },
        comments: struct { nodes: []const CommentNode },
    } = null,
};

const LabelNode = struct {
    id: []const u8,
    name: []const u8,
    isGroup: bool = false,
    team: ?struct { id: []const u8 } = null,
    parent: ?struct { id: []const u8 } = null,
};

// ---------------------------------------------------------------- decoding

pub const DecodeError = error{ ApiError, NotFound, BadResponse, OutOfMemory };

/// When decoding fails because Linear returned GraphQL errors, the first
/// message is stored here (allocated in the arena passed to decode).
pub const Diagnostic = struct { message: []const u8 = "" };

fn decode(comptime Data: type, arena: std.mem.Allocator, body: []const u8, diag: *Diagnostic) DecodeError!Data {
    // `Leaky` = allocations aren't tracked individually; fine because
    // everything lives in `arena` and is freed together.
    const resp = std.json.parseFromSliceLeaky(Response(Data), arena, body, .{
        .ignore_unknown_fields = true,
        .allocate = .alloc_always,
    }) catch |err| switch (err) {
        error.OutOfMemory => return error.OutOfMemory,
        else => {
            diag.message = "unexpected response from Linear";
            return error.BadResponse;
        },
    };
    if (resp.errors) |errs| if (errs.len > 0) {
        diag.message = errs[0].message;
        return error.ApiError;
    };
    return resp.data orelse {
        diag.message = "Linear returned no data";
        return error.BadResponse;
    };
}

pub fn decodeFavorites(arena: std.mem.Allocator, body: []const u8, diag: *Diagnostic) DecodeError![]tabs.Favorite {
    const data = try decode(FavoritesData, arena, body, diag);
    const out = try arena.alloc(tabs.Favorite, data.favorites.nodes.len);
    for (data.favorites.nodes, out) |n, *f| {
        f.* = .{ .kind = .unsupported, .id = "", .name = "", .sort_order = n.sortOrder };
        if (n.customView) |v| {
            // A view can list issues or projects; v1 only shows issue views.
            if (std.mem.eql(u8, v.modelName, "Issue")) f.* = .{ .kind = .issue_view, .id = v.id, .name = v.name, .sort_order = n.sortOrder };
        } else if (n.project) |p| {
            f.* = .{ .kind = .project, .id = p.id, .name = p.name, .sort_order = n.sortOrder };
        }
    }
    return out;
}

/// One page of issues, plus the source's display name when it has one.
pub const Page = struct {
    name: ?[]const u8,
    issues: []Issue,
    next_cursor: ?[]const u8,
};

pub fn decodePage(arena: std.mem.Allocator, source: model.Source, body: []const u8, diag: *Diagnostic) DecodeError!Page {
    var name: ?[]const u8 = null;
    const conn: Connection = switch (source) {
        // A single issue reads like a page with one node and nothing after it.
        .issue => blk: {
            const node = (try decode(IssueData, arena, body, diag)).issue orelse return notFound(diag);
            const one = try arena.alloc(IssueNode, 1);
            one[0] = node;
            break :blk .{ .pageInfo = .{ .hasNextPage = false }, .nodes = one };
        },
        .my_issues => (try decode(MyIssuesData, arena, body, diag)).viewer.assignedIssues,
        .view => blk: {
            const v = (try decode(ViewData, arena, body, diag)).customView orelse return notFound(diag);
            name = v.name;
            break :blk v.issues;
        },
        .project => blk: {
            const p = (try decode(ProjectData, arena, body, diag)).project orelse return notFound(diag);
            name = p.name;
            break :blk p.issues;
        },
    };

    const issues = try arena.alloc(Issue, conn.nodes.len);
    for (conn.nodes, issues) |n, *issue| {
        issue.* = .{
            .uuid = n.id,
            .identifier = n.identifier,
            .title = n.title,
            .url = n.url,
            .branch = n.branchName,
            .team = n.team.key,
            .project = if (n.project) |p| p.name else "",
            .cycle = if (n.cycle) |c|
                c.name orelse try std.fmt.allocPrint(arena, "Cycle {d}", .{@as(u32, @intFromFloat(c.number))})
            else
                "",
            .status = n.state.name,
            .state_type = .parse(n.state.type),
            .state_color = colors.parseHex(n.state.color),
            .priority = @intFromFloat(std.math.clamp(n.priority, 0, 4)),
            .description = n.description orelse "",
            .sla_breaches_at = n.slaBreachesAt orelse "",
            .updated_at = n.updatedAt,
            .created_at = n.createdAt,
            .assignee = if (n.assignee) |a| a.displayName else "",
            .milestone = if (n.projectMilestone) |m| .{ .name = m.name, .order = m.sortOrder } else null,
            .team_id = n.team.id,
            .state_id = n.state.id,
            .assignee_id = if (n.assignee) |a| a.id else "",
        };
    }
    return .{
        .name = name,
        .issues = issues,
        .next_cursor = if (conn.pageInfo.hasNextPage) conn.pageInfo.endCursor else null,
    };
}

/// A team's choices, plus the first page of the workspace's people: in
/// `others` (not yet sorted or rid of team members; see `finishOthers`).
pub const ChoicesPage = struct { choices: model.TeamChoices, next_users: ?[]const u8 };

pub fn decodeChoices(arena: std.mem.Allocator, body: []const u8, diag: *Diagnostic) DecodeError!ChoicesPage {
    const data = try decode(ChoicesData, arena, body, diag);
    const team = data.team orelse return notFound(diag);

    const states = try arena.alloc(model.TeamChoices.State, team.states.nodes.len);
    for (team.states.nodes, states) |n, *s| s.* = .{
        .id = n.id,
        .name = n.name,
        .type = .parse(n.type),
        .color = colors.parseHex(n.color),
        .position = n.position,
    };
    std.mem.sort(model.TeamChoices.State, states, {}, stateBefore);

    var people: std.ArrayList(model.TeamChoices.Person) = .empty;
    for (team.members.nodes) |m| {
        if (!m.active) continue;
        try people.append(arena, .{
            .id = m.id,
            .name = if (m.name.len > 0) m.name else m.displayName,
            .display_name = m.displayName,
        });
    }
    std.mem.sort(model.TeamChoices.Person, people.items, {}, personBefore);
    return .{
        .choices = .{
            .viewer_id = data.viewer.id,
            .states = states,
            .people = people.items,
            .others = try persons(arena, data.users.nodes),
        },
        .next_users = nextCursor(data.users.pageInfo),
    };
}

fn labelsOf(arena: std.mem.Allocator, nodes: []const LabelNode) ![]model.Label {
    const out = try arena.alloc(model.Label, nodes.len);
    for (nodes, out) |n, *l| l.* = .{
        .id = n.id,
        .name = n.name,
        .team_id = if (n.team) |t| t.id else null,
        .is_group = n.isGroup,
        .parent_id = if (n.parent) |p| p.id else null,
    };
    return out;
}

/// The labels a team can use: its own and the workspace's.
pub fn decodeLabels(arena: std.mem.Allocator, body: []const u8, diag: *Diagnostic) DecodeError!struct { labels: []model.Label, next: ?[]const u8 } {
    const data = try decode(struct { issueLabels: struct { pageInfo: PageInfo, nodes: []const LabelNode } }, arena, body, diag);
    return .{ .labels = try labelsOf(arena, data.issueLabels.nodes), .next = nextCursor(data.issueLabels.pageInfo) };
}

/// The issue as it is now, from `issue_now_query`.
pub fn decodeIssueNow(arena: std.mem.Allocator, body: []const u8, diag: *Diagnostic) DecodeError!model.IssueNow {
    const data = try decode(struct { issue: ?struct {
        team: struct { id: []const u8, key: []const u8 },
        state: struct { id: []const u8, name: []const u8, type: []const u8 },
        assignee: ?struct { id: []const u8 } = null,
        priority: f64 = 0,
        labels: struct { nodes: []const LabelNode },
        cycle: ?struct { id: []const u8 } = null,
    } = null }, arena, body, diag);
    const issue = data.issue orelse return notFound(diag);
    return .{
        .team_id = issue.team.id,
        .team_key = issue.team.key,
        .state_id = issue.state.id,
        .state_name = issue.state.name,
        .state_type = model.StateType.parse(issue.state.type),
        .assignee_id = if (issue.assignee) |a| a.id else "",
        .priority = @intFromFloat(std.math.clamp(issue.priority, 0, 4)),
        .current = .{
            .labels = try labelsOf(arena, issue.labels.nodes),
            .cycle_id = if (issue.cycle) |c| c.id else null,
        },
    };
}

/// One more page of the workspace's people.
pub fn decodeUsers(arena: std.mem.Allocator, body: []const u8, diag: *Diagnostic) DecodeError!struct { people: []model.TeamChoices.Person, next: ?[]const u8 } {
    const data = try decode(struct { users: Users }, arena, body, diag);
    return .{ .people = try persons(arena, data.users.nodes), .next = nextCursor(data.users.pageInfo) };
}

fn persons(arena: std.mem.Allocator, nodes: []const UserNode) ![]model.TeamChoices.Person {
    const out = try arena.alloc(model.TeamChoices.Person, nodes.len);
    for (nodes, out) |n, *p| p.* = .{
        .id = n.id,
        .name = if (n.name.len > 0) n.name else n.displayName,
        .display_name = n.displayName,
    };
    return out;
}

fn nextCursor(p: PageInfo) ?[]const u8 {
    return if (p.hasNextPage) p.endCursor else null;
}

/// Everyone in `all` who isn't on the team (or you), by name.
pub fn finishOthers(arena: std.mem.Allocator, c: model.TeamChoices, all: []const model.TeamChoices.Person) ![]model.TeamChoices.Person {
    var out: std.ArrayList(model.TeamChoices.Person) = .empty;
    for (all) |p| {
        if (std.mem.eql(u8, p.id, c.viewer_id)) continue;
        const on_team = for (c.people) |m| {
            if (std.mem.eql(u8, m.id, p.id)) break true;
        } else false;
        if (!on_team) try out.append(arena, p);
    }
    std.mem.sort(model.TeamChoices.Person, out.items, {}, personBefore);
    return out.items;
}

fn stateBefore(_: void, a: model.TeamChoices.State, b: model.TeamChoices.State) bool {
    if (a.type != b.type) return @intFromEnum(a.type) < @intFromEnum(b.type);
    return a.position < b.position;
}

fn personBefore(_: void, a: model.TeamChoices.Person, b: model.TeamChoices.Person) bool {
    return std.ascii.lessThanIgnoreCase(a.name, b.name);
}

pub fn decodeActivity(arena: std.mem.Allocator, body: []const u8, diag: *Diagnostic) DecodeError!model.Activity {
    const data = try decode(ActivityData, arena, body, diag);
    const issue = data.issue orelse return notFound(diag);
    const comments = issue.comments.nodes;

    // Top level: status changes and comments that start a thread.
    var top: std.ArrayList(model.Entry) = .empty;
    for (issue.history.nodes) |h| {
        const from = h.fromState orelse continue;
        const to = h.toState orelse continue;
        try top.append(arena, .{
            .at = h.createdAt,
            .actor = if (h.actor) |a| a.displayName else if (h.botActor) |b| b.name orelse "Linear" else "Linear",
            .what = .{ .status = .{
                .from = from.name,
                .from_type = .parse(from.type),
                .from_color = colors.parseHex(from.color),
                .to = to.name,
                .to_type = .parse(to.type),
                .to_color = colors.parseHex(to.color),
            } },
        });
    }
    for (comments) |c| {
        if (threadRoot(comments, c) == null) try top.append(arena, try commentEntry(arena, c, false));
    }
    std.mem.sort(model.Entry, top.items, {}, earlier);

    // Each thread's replies, oldest first, right after the comment they answer.
    var out: std.ArrayList(model.Entry) = .empty;
    var replies: std.ArrayList(model.Entry) = .empty;
    for (top.items) |entry| {
        try out.append(arena, entry);
        if (entry.what != .comment) continue;
        replies.clearRetainingCapacity();
        for (comments) |c| {
            const root = threadRoot(comments, c) orelse continue;
            if (std.mem.eql(u8, root, entry.what.comment.id)) try replies.append(arena, try commentEntry(arena, c, true));
        }
        std.mem.sort(model.Entry, replies.items, {}, earlier);
        try out.appendSlice(arena, replies.items);
    }
    return .{ .viewer_id = data.viewer.id, .entries = out.items };
}

/// The id of the comment that started `c`'s thread, or null when `c` starts
/// one itself (or answers a comment we didn't fetch).
fn threadRoot(all: []const CommentNode, c: CommentNode) ?[]const u8 {
    var cur = c;
    var root: ?[]const u8 = null;
    // Linear threads are one level deep; the bound only guards against loops.
    for (0..8) |_| {
        const parent_id = (cur.parent orelse break).id;
        cur = for (all) |p| {
            if (std.mem.eql(u8, p.id, parent_id)) break p;
        } else break;
        root = cur.id;
    }
    return root;
}

fn commentEntry(arena: std.mem.Allocator, c: CommentNode, reply: bool) !model.Entry {
    const reactions = try arena.alloc(model.Reaction, c.reactions.len);
    for (c.reactions, reactions) |r, *out| out.* = .{
        .id = r.id,
        .emoji = r.emoji,
        .user_id = if (r.user) |u| u.id else "",
    };
    const actor = if (c.user) |u| u.displayName else if (c.botActor) |b| b.name orelse "integration" else if (c.externalUser) |e| e.name orelse "someone" else "someone";
    return .{ .at = c.createdAt, .actor = actor, .what = .{ .comment = .{
        .id = c.id,
        .body = c.body,
        .reply = reply,
        .reactions = reactions,
    } } };
}

fn earlier(_: void, a: model.Entry, b: model.Entry) bool {
    // ISO-8601 UTC strings in one format sort in time order.
    return std.mem.order(u8, a.at, b.at) == .lt;
}

fn firstErrorMessage(arena: std.mem.Allocator, body: []const u8) ?[]const u8 {
    const resp = std.json.parseFromSliceLeaky(Response(struct {}), arena, body, .{
        .ignore_unknown_fields = true,
    }) catch return null;
    const errs = resp.errors orelse return null;
    return if (errs.len > 0) errs[0].message else null;
}

fn notFound(diag: *Diagnostic) error{NotFound} {
    diag.message = "not found (check the id, or whether you can access it)";
    return error.NotFound;
}

// ---------------------------------------------------------------- HTTP

pub const Client = struct {
    http: std.http.Client,
    api_key: []const u8,
    /// IPv4 address per host, looked up on first use. See `ipv4For`.
    /// Keys and values are owned by `http.allocator`.
    ipv4_cache: std.StringHashMapUnmanaged([]const u8) = .empty,
    ipv4_lock: std.Io.Mutex = .init,
    /// Where queries go. Only tests point it elsewhere.
    url: []const u8 = endpoint,

    pub fn init(gpa: std.mem.Allocator, io: std.Io, api_key: []const u8) Client {
        return .{ .http = .{ .allocator = gpa, .io = io }, .api_key = api_key };
    }

    pub fn deinit(self: *Client) void {
        var it = self.ipv4_cache.iterator();
        while (it.next()) |e| {
            self.http.allocator.free(e.key_ptr.*);
            self.http.allocator.free(e.value_ptr.*);
        }
        self.ipv4_cache.deinit(self.http.allocator);
        self.http.deinit();
    }

    /// Load the system CA certificates. Call once, before any requests.
    ///
    /// We open TLS connections ourselves (see `connection`), which needs the
    /// certificates loaded first. std's `request` would normally do this
    /// lazily, but only after it has connected.
    pub fn prepare(self: *Client) void {
        const io = self.http.io;
        const now = std.Io.Clock.real.now(io);
        self.http.ca_bundle.rescan(self.http.allocator, io, now) catch return;
        self.http.now = now;
    }

    /// An IPv4 address for `name`, or null to let std connect normally.
    ///
    /// Why: std's connect races every address a name resolves to, then
    /// cancels the losers. On networks where IPv6 is silently dropped, the
    /// losing IPv6 connect can't be interrupted and blocks for the OS TCP
    /// timeout (~75s), stalling the request. Connecting to an IPv4 address
    /// directly avoids the race. Safe to call from several threads.
    fn ipv4For(self: *Client, name: []const u8) ?[]const u8 {
        const io = self.http.io;
        const gpa = self.http.allocator;
        {
            self.ipv4_lock.lock(io) catch return null;
            defer self.ipv4_lock.unlock(io);
            if (self.ipv4_cache.get(name)) |ip| return ip;
        }

        var results: [16]std.Io.net.HostName.LookupResult = undefined;
        var queue: std.Io.Queue(std.Io.net.HostName.LookupResult) = .init(&results);
        std.Io.net.HostName.lookup(.{ .bytes = name }, io, &queue, .{ .port = 443, .family = .ip4 }) catch return null;
        const ip = while (queue.getOne(io)) |r| switch (r) {
            .address => |addr| {
                const b = addr.ip4.bytes;
                break std.fmt.allocPrint(gpa, "{d}.{d}.{d}.{d}", .{ b[0], b[1], b[2], b[3] }) catch return null;
            },
            .canonical_name => {},
        } else |_| return null;

        self.ipv4_lock.lock(io) catch {
            gpa.free(ip);
            return null;
        };
        defer self.ipv4_lock.unlock(io);
        // Another thread may have filled it in meanwhile; keep the first.
        if (self.ipv4_cache.get(name)) |existing| {
            gpa.free(ip);
            return existing;
        }
        const key = gpa.dupe(u8, name) catch {
            gpa.free(ip);
            return null;
        };
        self.ipv4_cache.put(gpa, key, ip) catch {
            gpa.free(key);
            gpa.free(ip);
            return null;
        };
        return ip;
    }

    /// A pooled connection if one is free, else a new TLS connection to the
    /// host's IPv4 address that still verifies the certificate for `name`.
    fn connection(self: *Client, name: []const u8) !?*std.http.Client.Connection {
        const ip = self.ipv4For(name) orelse return null; // let std connect normally
        return try self.http.connectTcpOptions(.{
            .host = .{ .bytes = ip },
            .port = 443,
            .protocol = .tls,
            // TLS and the connection pool use this name, not the IP.
            .proxied_host = .{ .bytes = name },
            .proxied_port = 443,
        });
    }

    /// Send one request and stream the response body into `out`. The API key
    /// is only ever sent to Linear's own hosts.
    fn send(self: *Client, url: []const u8, payload: ?[]const u8, out: *std.Io.Writer) !std.http.Status {
        const uri = try std.Uri.parse(url);
        var name_buf: [std.Io.net.HostName.max_len]u8 = undefined;
        const name = (try std.Io.net.HostName.fromUri(uri, &name_buf)).bytes;
        const trusted = std.mem.eql(u8, name, host) or std.mem.eql(u8, name, uploads_host);

        var req = try self.http.request(if (payload != null) .POST else .GET, uri, .{
            .connection = if (std.mem.eql(u8, uri.scheme, "https")) try self.connection(name) else null,
            .redirect_behavior = .unhandled,
            .headers = .{
                .content_type = if (payload != null) .{ .override = "application/json" } else .default,
                // Linear wants the raw personal key here, not "Bearer <key>".
                .authorization = if (trusted) .{ .override = self.api_key } else .omit,
                // Ask for an uncompressed body so there's nothing to inflate.
                .accept_encoding = .omit,
            },
        });
        defer req.deinit();
        // If anything below fails, don't hand the connection back to the pool.
        // std only drops a connection that failed partway through a response,
        // so one that broke while sending (Linear closed it while it sat
        // idle) would be reused by the next request, and fail it too.
        errdefer if (req.connection) |c| {
            c.closing = true;
        };

        if (payload) |p| {
            req.transfer_encoding = .{ .content_length = p.len };
            var body = try req.sendBodyUnflushed(&.{});
            try body.writer.writeAll(p);
            try body.end();
            try req.connection.?.flush();
        } else {
            try req.sendBodiless();
        }

        var response = try req.receiveHead(&.{});
        var transfer_buf: [64]u8 = undefined;
        var decompress: std.http.Decompress = undefined;
        const reader = response.readerDecompressing(&transfer_buf, &decompress, &.{});
        _ = reader.streamRemaining(out) catch |err| switch (err) {
            error.ReadFailed => return response.bodyErr().?,
            // `out` is memory; keep WriteFailed meaning "couldn't send".
            error.WriteFailed => return error.OutOfMemory,
        };
        return response.head.status;
    }

    pub const Error = DecodeError || error{ RequestFailed, HttpStatus };

    /// When a request that failed may go again. Reads are always safe to
    /// repeat; a change (a reaction) only when it never left, or it could
    /// happen twice.
    const Retry = enum { any_failure, unsent_only };

    /// POST a query and return the raw response body (allocated in `arena`).
    /// `variables` is any struct; its fields become the GraphQL variables.
    fn post(self: *Client, arena: std.mem.Allocator, query: []const u8, variables: anytype, retry: Retry, diag: *Diagnostic) Error![]const u8 {
        const payload = try std.json.Stringify.valueAlloc(arena, .{
            .query = query,
            .variables = variables,
        }, .{});

        var body: std.Io.Writer.Allocating = .init(arena);
        const status = self.send(self.url, payload, &body.writer) catch |first| again: {
            // Usually a connection that died while it sat in the pool. `send`
            // has dropped it; drop the other idle ones too, so the second try
            // gets a fresh one.
            self.dropIdle();
            const ok_to_retry = switch (retry) {
                .any_failure => true,
                .unsent_only => first == error.WriteFailed,
            };
            if (!ok_to_retry) return networkError(arena, first, diag);
            body.clearRetainingCapacity();
            break :again self.send(self.url, payload, &body.writer) catch |err| return networkError(arena, err, diag);
        };
        if (status != .ok) {
            // Linear usually explains a 4xx with a GraphQL error message.
            diag.message = firstErrorMessage(arena, body.written()) orelse
                try std.fmt.allocPrint(arena, "HTTP {d} from Linear", .{@intFromEnum(status)});
            return error.HttpStatus;
        }
        return body.written();
    }

    /// Close every idle connection in the pool. When one has died, the
    /// others have usually been idle at least as long (the pool hands out
    /// the newest first), and after a sleep or a network change they're all
    /// dead. Connections in use by other requests are left alone.
    fn dropIdle(self: *Client) void {
        const pool = &self.http.connection_pool;
        const size = pool.free_size;
        pool.resize(self.http.io, 0) catch return;
        pool.resize(self.http.io, size) catch {};
    }

    fn networkError(arena: std.mem.Allocator, err: anyerror, diag: *Diagnostic) error{RequestFailed} {
        diag.message = std.fmt.allocPrint(arena, "network error: {s}", .{@errorName(err)}) catch "network error";
        return error.RequestFailed;
    }

    /// GET `url` (an image in a description) into `arena`.
    pub fn download(self: *Client, arena: std.mem.Allocator, url: []const u8, limit: usize) ![]const u8 {
        var body: std.Io.Writer.Allocating = .init(arena);
        const status = try self.send(url, null, &body.writer);
        if (status != .ok) return error.HttpStatus;
        if (body.written().len > limit) return error.TooLarge;
        return body.written();
    }

    pub fn favorites(self: *Client, arena: std.mem.Allocator, diag: *Diagnostic) Error![]tabs.Favorite {
        // `struct {}{}`, not `.{}`: an empty `.{}` is a tuple, which JSON
        // writes as `[]`, and Linear wants an object.
        const body = try self.post(arena, favorites_query, struct {}{}, .any_failure, diag);
        return decodeFavorites(arena, body, diag);
    }

    pub const Issues = struct {
        name: ?[]const u8,
        issues: []Issue,
        /// More issues exist than `max_issues`.
        capped: bool,
    };

    /// Fetch every page for `source`, up to `max_issues`.
    pub fn issues(self: *Client, arena: std.mem.Allocator, source: model.Source, diag: *Diagnostic) Error!Issues {
        return self.allPages(arena, source, diag) catch |err| {
            // Linear's own wording for a wrong issue id is "Entity not found: Issue".
            if (source == .issue and std.mem.startsWith(u8, diag.message, "Entity not found")) return notFound(diag);
            return err;
        };
    }

    /// Status changes and comments on one issue (by uuid or identifier).
    pub fn activity(self: *Client, arena: std.mem.Allocator, issue_id: []const u8, diag: *Diagnostic) Error!model.Activity {
        const body = try self.post(arena, activity_query, .{ .id = issue_id }, .any_failure, diag);
        return decodeActivity(arena, body, diag);
    }

    /// Add your `emoji` (Linear's name for it, "+1") to a comment.
    pub fn react(self: *Client, arena: std.mem.Allocator, comment_id: []const u8, emoji_name: []const u8, diag: *Diagnostic) Error!void {
        const body = try self.post(arena, react_mutation, .{ .commentId = comment_id, .emoji = emoji_name }, .unsent_only, diag);
        const data = try decode(struct { reactionCreate: struct { success: bool } }, arena, body, diag);
        if (!data.reactionCreate.success) return refused(diag);
    }

    /// Take back one of your reactions.
    pub fn unreact(self: *Client, arena: std.mem.Allocator, reaction_id: []const u8, diag: *Diagnostic) Error!void {
        const body = try self.post(arena, unreact_mutation, .{ .id = reaction_id }, .unsent_only, diag);
        const data = try decode(struct { reactionDelete: struct { success: bool } }, arena, body, diag);
        if (!data.reactionDelete.success) return refused(diag);
    }

    /// Post a comment on an issue, or a reply in the thread `parent_id`
    /// starts. Only retried when the first try never left: a retry after
    /// Linear may have got it would post it twice.
    pub fn comment(self: *Client, arena: std.mem.Allocator, issue_id: []const u8, body: []const u8, parent_id: ?[]const u8, diag: *Diagnostic) Error!void {
        const res = try self.post(arena, comment_mutation, .{ .issueId = issue_id, .body = body, .parentId = parent_id }, .unsent_only, diag);
        const data = try decode(struct { commentCreate: struct { success: bool } }, arena, res, diag);
        if (!data.commentCreate.success) return refused(diag);
    }

    /// A team's states and active members (team by id: the labels filter
    /// matches ids only), and everyone else in the workspace to search.
    pub fn teamChoices(self: *Client, arena: std.mem.Allocator, team_id: []const u8, diag: *Diagnostic) Error!model.TeamChoices {
        const first = try self.post(arena, choices_query, .{ .id = team_id, .after = @as(?[]const u8, null) }, .any_failure, diag);
        const page = try decodeChoices(arena, first, diag);
        var choices = page.choices;
        var all: std.ArrayList(model.TeamChoices.Person) = .empty;
        try all.appendSlice(arena, choices.others);
        var cursor = page.next_users;
        while (cursor) |after| {
            if (all.items.len >= max_users) break;
            const body = try self.post(arena, users_query, .{ .after = after }, .any_failure, diag);
            const more = try decodeUsers(arena, body, diag);
            try all.appendSlice(arena, more.people);
            cursor = more.next;
        }
        choices.others = try finishOthers(arena, choices, all.items);
        var labels: std.ArrayList(model.Label) = .empty;
        var after: ?[]const u8 = null;
        while (true) {
            const body = try self.post(arena, labels_query, .{ .id = team_id, .after = after }, .any_failure, diag);
            const more = try decodeLabels(arena, body, diag);
            try labels.appendSlice(arena, more.labels);
            after = more.next orelse break;
            if (labels.items.len >= max_users) break;
        }
        choices.labels = labels.items;
        return choices;
    }

    /// Every team, by key. Fails rather than leave some out: a missing
    /// team could make a name match the wrong one.
    pub fn teams(self: *Client, arena: std.mem.Allocator, diag: *Diagnostic) Error![]model.Team {
        // `struct {}{}`, not `.{}`: an empty `.{}` serializes as `[]`.
        const body = try self.post(arena, teams_query, struct {}{}, .any_failure, diag);
        const data = try decode(struct { teams: struct { pageInfo: PageInfo, nodes: []const model.Team } }, arena, body, diag);
        if (data.teams.pageInfo.hasNextPage) {
            diag.message = "more than 250 teams; ltui can't list them all";
            return error.ApiError;
        }
        const out = try arena.dupe(model.Team, data.teams.nodes);
        std.mem.sort(model.Team, out, {}, teamBefore);
        return out;
    }

    fn teamBefore(_: void, a: model.Team, b: model.Team) bool {
        return std.mem.lessThan(u8, a.key, b.key);
    }

    /// The issue's team, status, assignee, priority, labels and cycle now.
    pub fn issueNow(self: *Client, arena: std.mem.Allocator, issue_id: []const u8, diag: *Diagnostic) Error!model.IssueNow {
        const body = try self.post(arena, issue_now_query, .{ .id = issue_id }, .any_failure, diag);
        return decodeIssueNow(arena, body, diag);
    }

    /// Everything to change on an issue, sent as one update. What isn't set
    /// stays as it is.
    pub const Changes = struct {
        team_id: ?[]const u8 = null,
        state_id: ?[]const u8 = null,
        assignee: ?union(enum) { set: []const u8, clear } = null,
        priority: ?u8 = null,
        clear_cycle: bool = false,
        add_label_ids: []const []const u8 = &.{},
        remove_label_ids: []const []const u8 = &.{},

        /// Only the fields that change; `assigneeId` and `cycleId` are
        /// written as null to unassign and to leave the cycle, since Linear
        /// reads an absent field as "leave it".
        pub fn jsonStringify(self: Changes, jw: anytype) !void {
            try jw.beginObject();
            if (self.team_id) |v| {
                try jw.objectField("teamId");
                try jw.write(v);
            }
            if (self.state_id) |v| {
                try jw.objectField("stateId");
                try jw.write(v);
            }
            if (self.assignee) |a| {
                try jw.objectField("assigneeId");
                switch (a) {
                    .set => |id| try jw.write(id),
                    .clear => try jw.write(null),
                }
            }
            if (self.priority) |v| {
                try jw.objectField("priority");
                try jw.write(v);
            }
            if (self.add_label_ids.len > 0) {
                try jw.objectField("addedLabelIds");
                try jw.write(self.add_label_ids);
            }
            if (self.remove_label_ids.len > 0) {
                try jw.objectField("removedLabelIds");
                try jw.write(self.remove_label_ids);
            }
            if (self.clear_cycle) {
                try jw.objectField("cycleId");
                try jw.write(null);
            }
            try jw.endObject();
        }
    };

    /// What an update left the issue as. Every field is "" when Linear
    /// accepted the update but didn't say.
    pub const Updated = struct {
        identifier: []const u8 = "",
        url: []const u8 = "",
        branch: []const u8 = "",
        team: []const u8 = "",
        status: []const u8 = "",
    };

    /// Apply `changes` in one request. Only retried when the first try
    /// never left.
    pub fn apply(self: *Client, arena: std.mem.Allocator, issue_id: []const u8, changes: Changes, diag: *Diagnostic) Error!Updated {
        const body = try self.post(arena, apply_mutation, .{ .id = issue_id, .input = changes }, .unsent_only, diag);
        const data = try decode(struct { issueUpdate: struct {
            success: bool,
            issue: ?struct {
                identifier: []const u8,
                url: []const u8,
                branchName: []const u8,
                team: struct { key: []const u8 },
                state: struct { name: []const u8 },
            } = null,
        } }, arena, body, diag);
        if (!data.issueUpdate.success) return refused(diag);
        // Accepted, so it happened: what it left isn't known.
        const issue = data.issueUpdate.issue orelse return .{};
        return .{
            .identifier = issue.identifier,
            .url = issue.url,
            .branch = issue.branchName,
            .team = issue.team.key,
            .status = issue.state.name,
        };
    }

    /// One change to an issue: who it's assigned to (null: nobody), or
    /// its workflow state.
    pub const Change = union(enum) { assignee: ?[]const u8, state: []const u8 };

    pub fn update(self: *Client, arena: std.mem.Allocator, issue_id: []const u8, change: Change, diag: *Diagnostic) Error!void {
        const body = switch (change) {
            .assignee => |user| try self.post(arena, assign_mutation, .{ .id = issue_id, .assigneeId = user }, .unsent_only, diag),
            .state => |state| try self.post(arena, move_mutation, .{ .id = issue_id, .stateId = state }, .unsent_only, diag),
        };
        const data = try decode(struct { issueUpdate: struct { success: bool } }, arena, body, diag);
        if (!data.issueUpdate.success) return refused(diag);
    }

    fn refused(diag: *Diagnostic) error{ApiError} {
        diag.message = "Linear didn't accept it";
        return error.ApiError;
    }

    fn allPages(self: *Client, arena: std.mem.Allocator, source: model.Source, diag: *Diagnostic) Error!Issues {
        const query, const id: ?[]const u8 = switch (source) {
            .my_issues => .{ my_issues_query, null },
            .view => |v| .{ view_query, v },
            .project => |p| .{ project_query, p },
            .issue => |i| .{ issue_query, i },
        };
        var all: std.ArrayList(Issue) = .empty;
        var name: ?[]const u8 = null;
        var cursor: ?[]const u8 = null;
        while (true) {
            const body = try self.post(arena, query, .{ .id = id, .after = cursor }, .any_failure, diag);
            const page = try decodePage(arena, source, body, diag);
            name = name orelse page.name;
            try all.appendSlice(arena, page.issues);
            cursor = page.next_cursor;
            if (cursor == null) break;
            if (all.items.len >= max_issues) {
                all.shrinkRetainingCapacity(max_issues);
                return .{ .name = name, .issues = all.items, .capped = true };
            }
        }
        return .{ .name = name, .issues = all.items, .capped = false };
    }
};

/// The issue identifier in `arg`, upper-cased: `pms-123`, `PMS-123`, or a
/// Linear URL like `https://linear.app/acme/issue/PMS-123/some-title`.
/// null when `arg` is neither.
pub fn issueRef(arena: std.mem.Allocator, arg: []const u8) !?[]const u8 {
    var ref = arg;
    if (std.mem.indexOf(u8, arg, "/issue/")) |i| {
        ref = arg[i + "/issue/".len ..];
        if (std.mem.indexOfAny(u8, ref, "/?#")) |end| ref = ref[0..end];
    }
    // TEAM-123: a team key of letters and digits starting with a letter,
    // a dash, then the number.
    const dash = std.mem.indexOfScalar(u8, ref, '-') orelse return null;
    const team = ref[0..dash];
    const number = ref[dash + 1 ..];
    if (team.len == 0 or !std.ascii.isAlphabetic(team[0])) return null;
    for (team) |c| if (!std.ascii.isAlphanumeric(c)) return null;
    if (number.len == 0) return null;
    for (number) |c| if (!std.ascii.isDigit(c)) return null;
    return try std.ascii.allocUpperString(arena, ref);
}

// ---------------------------------------------------------------- tests

test issueRef {
    var arena: std.heap.ArenaAllocator = .init(testing.allocator);
    defer arena.deinit();
    const a = arena.allocator();
    try testing.expectEqualStrings("PMS-123", (try issueRef(a, "PMS-123")).?);
    try testing.expectEqualStrings("PMS-123", (try issueRef(a, "pms-123")).?);
    try testing.expectEqualStrings("PMS-11574", (try issueRef(a, "https://linear.app/acme/issue/PMS-11574/innsist-load-fields")).?);
    try testing.expectEqualStrings("PMS-11574", (try issueRef(a, "https://linear.app/acme/issue/PMS-11574")).?);
    try testing.expectEqualStrings("A1B-7", (try issueRef(a, "a1b-7")).?);
    for ([_][]const u8{ "--list", "PMS", "PMS-", "-123", "PMS-12a", "1PMS-2", "https://linear.app/acme/project/x" }) |bad| {
        try testing.expectEqual(@as(?[]const u8, null), try issueRef(a, bad));
    }
}

test "decodePage reads a single issue, or says it wasn't found" {
    var arena: std.heap.ArenaAllocator = .init(testing.allocator);
    defer arena.deinit();
    var diag: Diagnostic = .{};
    const page = try decodePage(arena.allocator(), .{ .issue = "PMS-1" },
        \\{"data":{"issue":{"id":"u1","identifier":"PMS-1","title":"One","url":"u","branchName":"b",
        \\ "state":{"name":"Todo","type":"unstarted"},"team":{"key":"PMS"}}}}
    , &diag);
    try testing.expectEqual(@as(usize, 1), page.issues.len);
    try testing.expectEqualStrings("PMS-1", page.issues[0].identifier);
    try testing.expectEqual(@as(?[]const u8, null), page.next_cursor);

    try testing.expectError(error.NotFound, decodePage(arena.allocator(), .{ .issue = "PMS-1" },
        \\{"data":{"issue":null}}
    , &diag));
}

const testing = std.testing;

test "decodeActivity: status changes and threads, oldest first, replies under their comment" {
    var arena: std.heap.ArenaAllocator = .init(testing.allocator);
    defer arena.deinit();
    var diag: Diagnostic = .{};
    const a = try decodeActivity(arena.allocator(),
        \\{"data":{"viewer":{"id":"me"},"issue":{
        \\ "history":{"nodes":[
        \\  {"createdAt":"2026-11-03T00:00:00Z","botActor":{"name":"GitHub"},
        \\   "fromState":{"name":"In Progress","type":"started"},"toState":{"name":"In Review","type":"started","color":"#0f783c"}},
        \\  {"createdAt":"2026-11-02T12:00:00Z","actor":{"displayName":"drew"},"fromState":null,"toState":null},
        \\  {"createdAt":"2026-11-01T00:00:00Z","actor":{"displayName":"drew"},
        \\   "fromState":{"name":"Todo","type":"unstarted"},"toState":{"name":"In Progress","type":"started"}}
        \\ ]},
        \\ "comments":{"nodes":[
        \\  {"id":"r2","body":"second reply","createdAt":"2026-11-04T00:00:00Z","parent":{"id":"c1"},"user":{"displayName":"ann"}},
        \\  {"id":"c2","body":"later","createdAt":"2026-11-03T12:00:00Z","parent":null,"botActor":{"name":"Slack"}},
        \\  {"id":"r1","body":"first reply","createdAt":"2026-11-02T06:00:00Z","parent":{"id":"c1"},"user":{"displayName":"bob"}},
        \\  {"id":"c1","body":"hello","createdAt":"2026-11-02T00:00:00Z","parent":null,"user":{"displayName":"drew"},
        \\   "reactions":[{"id":"x1","emoji":"+1","user":{"id":"me"}}]}
        \\ ]}}}}
    , &diag);
    try testing.expectEqualStrings("me", a.viewer_id);
    const want = [_][]const u8{ "status", "c1", "r1", "r2", "status", "c2" };
    try testing.expectEqual(want.len, a.entries.len);
    for (want, a.entries) |w, e| switch (e.what) {
        .status => try testing.expectEqualStrings("status", w),
        .comment => |c| try testing.expectEqualStrings(w, c.id),
    };
    try testing.expectEqualStrings("drew", a.entries[0].actor);
    try testing.expectEqualStrings("GitHub", a.entries[4].actor);
    try testing.expectEqualStrings("Slack", a.entries[5].actor);
    try testing.expect(a.entries[2].what.comment.reply);
    try testing.expect(!a.entries[1].what.comment.reply);
    const moved = a.entries[4].what.status;
    try testing.expectEqual(@as(?[3]u8, null), moved.from_color);
    try testing.expectEqual(@as(?[3]u8, .{ 0x0f, 0x78, 0x3c }), moved.to_color);

    try testing.expectEqual(@as(usize, 4), a.commentCount());
    const c1 = a.comment(0).?;
    try testing.expectEqualStrings("x1", c1.reactionBy("me", "+1").?.id);
    try testing.expectEqual(@as(?model.Reaction, null), c1.reactionBy("me", "tada"));
    try testing.expectEqualStrings("c2", a.comment(3).?.id);
    try testing.expectEqual(@as(?model.Comment, null), a.comment(4));

    try testing.expectError(error.NotFound, decodeActivity(arena.allocator(),
        \\{"data":{"viewer":{"id":"me"},"issue":null}}
    , &diag));
}

test "decodeFavorites keeps issue views and projects, marks the rest unsupported" {
    var arena: std.heap.ArenaAllocator = .init(testing.allocator);
    defer arena.deinit();
    var diag: Diagnostic = .{};
    const favs = try decodeFavorites(arena.allocator(),
        \\{"data":{"favorites":{"nodes":[
        \\ {"type":"project","sortOrder":-2,"customView":null,"project":{"id":"p1","name":"Room Queue"}},
        \\ {"type":"customView","sortOrder":-1,"customView":{"id":"v1","name":"My Projects","modelName":"Project"},"project":null},
        \\ {"type":"customView","sortOrder":0,"customView":{"id":"v2","name":"Triage","modelName":"Issue"},"project":null},
        \\ {"type":"label","sortOrder":1,"customView":null,"project":null}
        \\]}}}
    , &diag);
    try testing.expectEqual(@as(usize, 4), favs.len);
    try testing.expectEqual(tabs.Favorite.Kind.project, favs[0].kind);
    try testing.expectEqual(tabs.Favorite.Kind.unsupported, favs[1].kind);
    try testing.expectEqual(tabs.Favorite.Kind.issue_view, favs[2].kind);
    try testing.expectEqualStrings("Triage", favs[2].name);
    try testing.expectEqual(tabs.Favorite.Kind.unsupported, favs[3].kind);
}

const view_page_fixture =
    \\{"data":{"customView":{"name":"Unblocked Triage","issues":{
    \\ "pageInfo":{"hasNextPage":true,"endCursor":"c1"},
    \\ "nodes":[
    \\  {"id":"u1","identifier":"PMS-11582","title":"Stop card transfers","url":"https://linear.app/x/issue/PMS-11582",
    \\   "branchName":"drew/pms-11582-stop","priority":3,"description":"#### Hotel\nSomewhere",
    \\   "state":{"name":"Triage","type":"triage"},"team":{"key":"PMS"},"project":null,"cycle":null},
    \\  {"id":"u2","identifier":"PMS-11581","title":"Room number missing","url":"https://linear.app/x/issue/PMS-11581",
    \\   "branchName":"drew/pms-11581-room","priority":0,"description":null,
    \\   "state":{"id":"s-prog","name":"In Progress","type":"started","color":"#f2c94c"},"team":{"id":"t-pms","key":"PMS"},
    \\   "project":{"name":"RMS"},"cycle":{"number":48,"name":null},"extraField":"ignored",
    \\   "slaBreachesAt":"2026-11-06T13:02:09.878Z","updatedAt":"2026-11-02T10:00:00.000Z",
    \\   "createdAt":"2026-10-30T08:00:00.000Z","assignee":{"id":"u-drew","displayName":"drew"},
    \\   "projectMilestone":{"name":"QA / Testing","sortOrder":1941}}
    \\ ]}}}}
;

test "decodePage flattens issue nodes" {
    var arena: std.heap.ArenaAllocator = .init(testing.allocator);
    defer arena.deinit();
    var diag: Diagnostic = .{};
    const page = try decodePage(arena.allocator(), .{ .view = "v" }, view_page_fixture, &diag);
    try testing.expectEqualStrings("Unblocked Triage", page.name.?);
    try testing.expectEqualStrings("c1", page.next_cursor.?);
    try testing.expectEqual(@as(usize, 2), page.issues.len);

    const a = page.issues[0];
    try testing.expectEqualStrings("PMS-11582", a.identifier);
    try testing.expectEqualStrings("drew/pms-11582-stop", a.branch);
    try testing.expectEqual(model.StateType.triage, a.state_type);
    try testing.expectEqual(@as(u8, 3), a.priority);
    try testing.expectEqualStrings("", a.project);

    const b = page.issues[1];
    try testing.expectEqualStrings("RMS", b.project);
    try testing.expectEqualStrings("Cycle 48", b.cycle);
    try testing.expectEqualStrings("", b.description);
    try testing.expectEqualStrings("2026-11-06T13:02:09.878Z", b.sla_breaches_at);
    try testing.expectEqualStrings("QA / Testing", b.milestone.?.name);
    try testing.expectEqual(@as(f64, 1941), b.milestone.?.order);
    try testing.expectEqualStrings("", a.sla_breaches_at);
    try testing.expectEqualStrings("2026-10-30T08:00:00.000Z", b.created_at);
    try testing.expectEqualStrings("drew", b.assignee);
    try testing.expectEqualStrings("", a.assignee);
    try testing.expectEqual(@as(?model.Milestone, null), a.milestone);
    try testing.expectEqual(@as(?[3]u8, null), a.state_color);
    try testing.expectEqual(@as(?[3]u8, .{ 0xf2, 0xc9, 0x4c }), b.state_color);
    try testing.expectEqualStrings("t-pms", b.team_id);
    try testing.expectEqualStrings("s-prog", b.state_id);
    try testing.expectEqualStrings("u-drew", b.assignee_id);
    try testing.expectEqualStrings("", a.assignee_id);
}

test "decodeChoices orders states like Linear and keeps active people by name" {
    var arena: std.heap.ArenaAllocator = .init(testing.allocator);
    defer arena.deinit();
    var diag: Diagnostic = .{};
    const page = try decodeChoices(arena.allocator(),
        \\{"data":{"viewer":{"id":"u-me"},
        \\ "users":{"pageInfo":{"hasNextPage":true,"endCursor":"c9"},"nodes":[
        \\  {"id":"u-z","name":"zed Last","displayName":"zed"},
        \\  {"id":"u-me","name":"Andrew Example","displayName":"drew"},
        \\  {"id":"u-out","name":"Bea Outside","displayName":"bea"},
        \\  {"id":"u-out2","name":"","displayName":"al"}]},
        \\ "team":{
        \\ "states":{"nodes":[
        \\  {"id":"s3","name":"In Review","type":"started","color":"#0f783c","position":1002},
        \\  {"id":"s1","name":"Triage","type":"triage","color":"#FC7840","position":0},
        \\  {"id":"s2","name":"In Progress","type":"started","color":"#f2c94c","position":2},
        \\  {"id":"s4","name":"Done","type":"completed","position":3}]},
        \\ "members":{"nodes":[
        \\  {"id":"u-z","name":"zed Last","displayName":"zed","active":true},
        \\  {"id":"u-gone","name":"Former Person","displayName":"former","active":false},
        \\  {"id":"u-me","name":"Andrew Example","displayName":"drew","active":true}]}
        \\}}}
    , &diag);
    const c = page.choices;
    try testing.expectEqualStrings("c9", page.next_users.?);
    try testing.expectEqualStrings("u-me", c.viewer_id);
    try testing.expectEqual(@as(usize, 4), c.states.len);
    try testing.expectEqualStrings("Triage", c.states[0].name);
    try testing.expectEqualStrings("In Progress", c.states[1].name);
    try testing.expectEqualStrings("In Review", c.states[2].name);
    try testing.expectEqualStrings("Done", c.states[3].name);
    try testing.expectEqual(@as(?[3]u8, null), c.states[3].color);
    try testing.expectEqual(@as(usize, 2), c.people.len);
    try testing.expectEqualStrings("Andrew Example", c.people[0].name);
    try testing.expectEqualStrings("zed", c.people[1].display_name);

    // Search also covers the rest of the workspace: not you, not your team.
    const others = try finishOthers(arena.allocator(), c, c.others);
    try testing.expectEqual(@as(usize, 2), others.len);
    try testing.expectEqualStrings("al", others[0].name); // no full name: the short one
    try testing.expectEqualStrings("Bea Outside", others[1].name);

    const more = try decodeUsers(arena.allocator(),
        \\{"data":{"users":{"pageInfo":{"hasNextPage":false,"endCursor":"c10"},"nodes":[{"id":"u-q","name":"Q","displayName":"q"}]}}}
    , &diag);
    try testing.expectEqual(@as(?[]const u8, null), more.next);
    try testing.expectEqualStrings("u-q", more.people[0].id);

    try testing.expectError(error.NotFound, decodeChoices(arena.allocator(),
        \\{"data":{"viewer":{"id":"u-me"},"team":null}}
    , &diag));
}

test "unassigning sends assigneeId as null, not leaves it out" {
    // Linear only clears the assignee when the variable is there and null.
    const json = try std.json.Stringify.valueAlloc(testing.allocator, .{ .id = "i", .assigneeId = @as(?[]const u8, null) }, .{});
    defer testing.allocator.free(json);
    try testing.expectEqualStrings("{\"id\":\"i\",\"assigneeId\":null}", json);
}

test "decodePage reports GraphQL errors and missing views" {
    var arena: std.heap.ArenaAllocator = .init(testing.allocator);
    defer arena.deinit();
    var diag: Diagnostic = .{};
    try testing.expectError(error.ApiError, decodePage(arena.allocator(), .my_issues,
        \\{"errors":[{"message":"Authentication required"}],"data":null}
    , &diag));
    try testing.expectEqualStrings("Authentication required", diag.message);

    try testing.expectError(error.NotFound, decodePage(arena.allocator(), .{ .project = "p" },
        \\{"data":{"project":null}}
    , &diag));
}


/// Answers one request on `server` with an empty GraphQL result.
fn answerOnce(server: *std.Io.net.Server) void {
    const io = testing.io;
    const stream = server.accept(io) catch return;
    defer stream.close(io);
    var in_buf: [4096]u8 = undefined;
    var out_buf: [4096]u8 = undefined;
    var in = stream.reader(io, &in_buf);
    var out = stream.writer(io, &out_buf);
    var http_server = std.http.Server.init(&in.interface, &out.interface);
    var req = http_server.receiveHead() catch return;
    req.respond("{\"data\":{}}", .{ .keep_alive = false }) catch return;
}

test "a retry after a dead connection doesn't pick up another dead one" {
    const io = testing.io;
    var address = std.Io.net.IpAddress{ .ip4 = .loopback(0) };
    var server = try address.listen(io, .{});
    defer server.deinit(io);
    const port = server.socket.address.getPort();

    var client = Client.init(testing.allocator, io, "");
    defer client.deinit();
    client.url = try std.fmt.allocPrint(testing.allocator, "http://127.0.0.1:{d}/graphql", .{port});
    defer testing.allocator.free(client.url);

    // Two idle connections in the pool that the server has since closed,
    // like after the laptop sleeps.
    const local = try std.Io.net.HostName.init("127.0.0.1");
    var conns: [2]*std.http.Client.Connection = undefined;
    for (&conns) |*c| {
        c.* = try client.http.connectTcp(local, port, .plain);
        const peer = try server.accept(io);
        peer.close(io);
    }
    for (conns) |c| client.http.connection_pool.release(c, io);

    const thread = try std.Thread.spawn(.{}, answerOnce, .{&server});
    var arena: std.heap.ArenaAllocator = .init(testing.allocator);
    defer arena.deinit();
    var diag: Diagnostic = .{};
    const result = client.post(arena.allocator(), "{ viewer { id } }", struct {}{}, .any_failure, &diag);
    if (result) |_| {} else |_| {
        std.debug.print("post failed: {s}\n", .{diag.message});
        // The server is still waiting for a connection; give it one so the
        // test fails instead of hanging.
        const a = std.Io.net.IpAddress{ .ip4 = .loopback(port) };
        if (a.connect(io, .{ .mode = .stream })) |s| s.close(io) else |_| {}
    }
    thread.join();
    try testing.expectEqualStrings("{\"data\":{}}", try result);
}

/// A one-request fake Linear: saves the request body and answers with `reply`.
const FakeLinear = struct {
    server: std.Io.net.Server,
    reply: []const u8,
    request: std.ArrayList(u8) = .empty,

    fn serve(self: *FakeLinear) void {
        const io = testing.io;
        const stream = self.server.accept(io) catch return;
        defer stream.close(io);
        var in_buf: [4096]u8 = undefined;
        var out_buf: [4096]u8 = undefined;
        var in = stream.reader(io, &in_buf);
        var out = stream.writer(io, &out_buf);
        var http_server = std.http.Server.init(&in.interface, &out.interface);
        var req = http_server.receiveHead() catch return;
        var body_buf: [4096]u8 = undefined;
        const r = req.readerExpectNone(&body_buf);
        const body = r.allocRemaining(testing.allocator, .limited(64 * 1024)) catch return;
        defer testing.allocator.free(body);
        self.request.appendSlice(testing.allocator, body) catch return;
        req.respond(self.reply, .{ .keep_alive = false }) catch return;
    }
};

test "a reply is posted to its thread" {
    const io = testing.io;
    var address = std.Io.net.IpAddress{ .ip4 = .loopback(0) };
    var fake: FakeLinear = .{ .server = try address.listen(io, .{}), .reply = "{\"data\":{\"commentCreate\":{\"success\":true}}}" };
    defer fake.server.deinit(io);
    defer fake.request.deinit(testing.allocator);

    var client = Client.init(testing.allocator, io, "");
    defer client.deinit();
    client.url = try std.fmt.allocPrint(testing.allocator, "http://127.0.0.1:{d}/graphql", .{fake.server.socket.address.getPort()});
    defer testing.allocator.free(client.url);

    const thread = try std.Thread.spawn(.{}, FakeLinear.serve, .{&fake});
    var arena: std.heap.ArenaAllocator = .init(testing.allocator);
    defer arena.deinit();
    var diag: Diagnostic = .{};
    const result = client.comment(arena.allocator(), "issue-1", "Checked:\n\n- room 321", "c1", &diag);
    thread.join();
    try result;

    const sent = try std.json.parseFromSliceLeaky(struct {
        query: []const u8,
        variables: struct { issueId: []const u8, body: []const u8, parentId: ?[]const u8 },
    }, arena.allocator(), fake.request.items, .{});
    try testing.expect(std.mem.indexOf(u8, sent.query, "commentCreate") != null);
    try testing.expectEqualStrings("issue-1", sent.variables.issueId);
    try testing.expectEqualStrings("Checked:\n\n- room 321", sent.variables.body);
    try testing.expectEqualStrings("c1", sent.variables.parentId.?);
}

test "a comment Linear refuses is an error" {
    const io = testing.io;
    var address = std.Io.net.IpAddress{ .ip4 = .loopback(0) };
    var fake: FakeLinear = .{ .server = try address.listen(io, .{}), .reply = "{\"data\":{\"commentCreate\":{\"success\":false}}}" };
    defer fake.server.deinit(io);
    defer fake.request.deinit(testing.allocator);

    var client = Client.init(testing.allocator, io, "");
    defer client.deinit();
    client.url = try std.fmt.allocPrint(testing.allocator, "http://127.0.0.1:{d}/graphql", .{fake.server.socket.address.getPort()});
    defer testing.allocator.free(client.url);

    const thread = try std.Thread.spawn(.{}, FakeLinear.serve, .{&fake});
    var arena: std.heap.ArenaAllocator = .init(testing.allocator);
    defer arena.deinit();
    var diag: Diagnostic = .{};
    const result = client.comment(arena.allocator(), "issue-1", "hi", null, &diag);
    thread.join();
    try testing.expectError(error.ApiError, result);
    // A new comment sends no parent.
    try testing.expect(std.mem.indexOf(u8, fake.request.items, "\"parentId\":null") != null);
}

test "labels decode with groups and teams" {
    var arena: std.heap.ArenaAllocator = .init(testing.allocator);
    defer arena.deinit();
    var diag: Diagnostic = .{};
    const page = try decodeLabels(arena.allocator(),
        \\{"data":{"issueLabels":{"pageInfo":{"hasNextPage":true,"endCursor":"c2"},"nodes":[
        \\{"id":"g1","name":"Blocked","isGroup":true,"team":null,"parent":null},
        \\{"id":"c1","name":"Blocked: Other","isGroup":false,"team":null,"parent":{"id":"g1"}},
        \\{"id":"t1","name":"Bug","isGroup":false,"team":{"id":"team-1"},"parent":null}
        \\]}}}
    , &diag);
    try testing.expectEqualStrings("c2", page.next.?);
    const labels = page.labels;
    try testing.expectEqual(3, labels.len);
    try testing.expect(labels[0].is_group);
    try testing.expectEqual(null, labels[0].team_id);
    try testing.expectEqualStrings("Blocked: Other", labels[1].name);
    try testing.expectEqualStrings("g1", labels[1].parent_id.?);
    try testing.expect(!labels[1].is_group);
    try testing.expectEqualStrings("team-1", labels[2].team_id.?);
    try testing.expectEqual(null, labels[2].parent_id);
}

test "labels page on until the last one" {
    var arena: std.heap.ArenaAllocator = .init(testing.allocator);
    defer arena.deinit();
    var diag: Diagnostic = .{};
    const last = try decodeLabels(arena.allocator(),
        \\{"data":{"issueLabels":{"pageInfo":{"hasNextPage":false,"endCursor":"c9"},"nodes":[]}}}
    , &diag);
    try testing.expectEqual(null, last.next);
    try testing.expectEqual(0, last.labels.len);
}

/// Run `apply` against a fake Linear that answers `reply`; the request body
/// is left in `fake.request`.
fn applyAgainstFake(fake: *FakeLinear, arena: std.mem.Allocator, changes: Client.Changes) !Client.Updated {
    const io = testing.io;
    var client = Client.init(testing.allocator, io, "");
    defer client.deinit();
    client.url = try std.fmt.allocPrint(testing.allocator, "http://127.0.0.1:{d}/graphql", .{fake.server.socket.address.getPort()});
    defer testing.allocator.free(client.url);
    const thread = try std.Thread.spawn(.{}, FakeLinear.serve, .{fake});
    var diag: Diagnostic = .{};
    const result = client.apply(arena, "issue-1", changes, &diag);
    thread.join();
    return result;
}

const updated_reply =
    \\{"data":{"issueUpdate":{"success":true,"issue":{"identifier":"PMS-9","url":"https://linear.app/x/issue/PMS-9","branchName":"me/pms-9-thing","team":{"key":"PMS"},"state":{"name":"Done"}}}}}
;

fn expectInput(arena: std.mem.Allocator, request: []const u8, expected: []const u8) !void {
    const sent = try std.json.parseFromSliceLeaky(struct {
        query: []const u8,
        variables: struct { id: []const u8, input: std.json.Value },
    }, arena, request, .{});
    try testing.expect(std.mem.indexOf(u8, sent.query, "issueUpdate") != null);
    try testing.expectEqualStrings("issue-1", sent.variables.id);
    const want = try std.json.parseFromSliceLeaky(std.json.Value, arena, expected, .{});
    try testing.expect(jsonEqual(want, sent.variables.input));
}

fn jsonEqual(a: std.json.Value, b: std.json.Value) bool {
    if (std.meta.activeTag(a) != std.meta.activeTag(b)) return false;
    return switch (a) {
        .null => true,
        .bool => |x| x == b.bool,
        .integer => |x| x == b.integer,
        .float => |x| x == b.float,
        .number_string => |s| std.mem.eql(u8, s, b.number_string),
        .string => |s| std.mem.eql(u8, s, b.string),
        .array => |xs| blk: {
            if (xs.items.len != b.array.items.len) break :blk false;
            for (xs.items, b.array.items) |x, y| if (!jsonEqual(x, y)) break :blk false;
            break :blk true;
        },
        .object => |o| blk: {
            if (o.count() != b.object.count()) break :blk false;
            var it = o.iterator();
            while (it.next()) |e| {
                const other = b.object.get(e.key_ptr.*) orelse break :blk false;
                if (!jsonEqual(e.value_ptr.*, other)) break :blk false;
            }
            break :blk true;
        },
    };
}

test "apply sends only what changes" {
    const io = testing.io;
    var address = std.Io.net.IpAddress{ .ip4 = .loopback(0) };
    var fake: FakeLinear = .{ .server = try address.listen(io, .{}), .reply = updated_reply };
    defer fake.server.deinit(io);
    defer fake.request.deinit(testing.allocator);
    var arena: std.heap.ArenaAllocator = .init(testing.allocator);
    defer arena.deinit();

    const done = try applyAgainstFake(&fake, arena.allocator(), .{ .team_id = "t2", .add_label_ids = &.{"l1"}, .clear_cycle = true });
    try expectInput(arena.allocator(), fake.request.items, "{\"teamId\":\"t2\",\"addedLabelIds\":[\"l1\"],\"cycleId\":null}");
    try testing.expectEqualStrings("PMS-9", done.identifier);
    try testing.expectEqualStrings("https://linear.app/x/issue/PMS-9", done.url);
    try testing.expectEqualStrings("me/pms-9-thing", done.branch);
    try testing.expectEqualStrings("PMS", done.team);
    try testing.expectEqualStrings("Done", done.status);
}

test "apply unassigns with an explicit null" {
    const io = testing.io;
    var address = std.Io.net.IpAddress{ .ip4 = .loopback(0) };
    var fake: FakeLinear = .{ .server = try address.listen(io, .{}), .reply = updated_reply };
    defer fake.server.deinit(io);
    defer fake.request.deinit(testing.allocator);
    var arena: std.heap.ArenaAllocator = .init(testing.allocator);
    defer arena.deinit();

    _ = try applyAgainstFake(&fake, arena.allocator(), .{ .assignee = .clear });
    try expectInput(arena.allocator(), fake.request.items, "{\"assigneeId\":null}");
}

test "a refused update is an error" {
    const io = testing.io;
    var address = std.Io.net.IpAddress{ .ip4 = .loopback(0) };
    var fake: FakeLinear = .{ .server = try address.listen(io, .{}), .reply = "{\"data\":{\"issueUpdate\":{\"success\":false,\"issue\":null}}}" };
    defer fake.server.deinit(io);
    defer fake.request.deinit(testing.allocator);
    var arena: std.heap.ArenaAllocator = .init(testing.allocator);
    defer arena.deinit();

    try testing.expectError(error.ApiError, applyAgainstFake(&fake, arena.allocator(), .{ .state_id = "s1" }));
}

test "the teams list sends its variables as an object" {
    const io = testing.io;
    var address = std.Io.net.IpAddress{ .ip4 = .loopback(0) };
    var fake: FakeLinear = .{ .server = try address.listen(io, .{}), .reply = "{\"data\":{\"teams\":{\"pageInfo\":{\"hasNextPage\":false},\"nodes\":[{\"id\":\"t1\",\"key\":\"INT\",\"name\":\"Integrations\"}]}}}" };
    defer fake.server.deinit(io);
    defer fake.request.deinit(testing.allocator);

    var client = Client.init(testing.allocator, io, "");
    defer client.deinit();
    client.url = try std.fmt.allocPrint(testing.allocator, "http://127.0.0.1:{d}/graphql", .{fake.server.socket.address.getPort()});
    defer testing.allocator.free(client.url);

    const thread = try std.Thread.spawn(.{}, FakeLinear.serve, .{&fake});
    var arena: std.heap.ArenaAllocator = .init(testing.allocator);
    defer arena.deinit();
    var diag: Diagnostic = .{};
    const result = client.teams(arena.allocator(), &diag);
    thread.join();
    const teams = try result;

    try testing.expectEqual(1, teams.len);
    try testing.expectEqualStrings("INT", teams[0].key);
    // Linear refuses `"variables":[]`; it must be an object.
    const sent = try std.json.parseFromSliceLeaky(std.json.Value, arena.allocator(), fake.request.items, .{});
    try testing.expect(sent.object.get("variables").? == .object);
}

test "the teams list fails rather than leave teams out" {
    const io = testing.io;
    var address = std.Io.net.IpAddress{ .ip4 = .loopback(0) };
    var fake: FakeLinear = .{ .server = try address.listen(io, .{}), .reply = "{\"data\":{\"teams\":{\"pageInfo\":{\"hasNextPage\":true},\"nodes\":[{\"id\":\"t1\",\"key\":\"INT\",\"name\":\"Integrations\"}]}}}" };
    defer fake.server.deinit(io);
    defer fake.request.deinit(testing.allocator);

    var client = Client.init(testing.allocator, io, "");
    defer client.deinit();
    client.url = try std.fmt.allocPrint(testing.allocator, "http://127.0.0.1:{d}/graphql", .{fake.server.socket.address.getPort()});
    defer testing.allocator.free(client.url);

    const thread = try std.Thread.spawn(.{}, FakeLinear.serve, .{&fake});
    var arena: std.heap.ArenaAllocator = .init(testing.allocator);
    defer arena.deinit();
    var diag: Diagnostic = .{};
    const result = client.teams(arena.allocator(), &diag);
    thread.join();
    try testing.expectError(error.ApiError, result);
    try testing.expectEqualStrings("more than 250 teams; ltui can't list them all", diag.message);
}

test "apply sends every kind of change under Linear's names" {
    const io = testing.io;
    var address = std.Io.net.IpAddress{ .ip4 = .loopback(0) };
    var fake: FakeLinear = .{ .server = try address.listen(io, .{}), .reply = updated_reply };
    defer fake.server.deinit(io);
    defer fake.request.deinit(testing.allocator);
    var arena: std.heap.ArenaAllocator = .init(testing.allocator);
    defer arena.deinit();

    _ = try applyAgainstFake(&fake, arena.allocator(), .{
        .team_id = "t2",
        .state_id = "s2",
        .assignee = .{ .set = "u2" },
        .priority = 1,
        .clear_cycle = true,
        .add_label_ids = &.{ "l1", "l2" },
        .remove_label_ids = &.{"l3"},
    });
    try expectInput(arena.allocator(), fake.request.items,
        \\{"teamId":"t2","stateId":"s2","assigneeId":"u2","priority":1,"cycleId":null,
        \\ "addedLabelIds":["l1","l2"],"removedLabelIds":["l3"]}
    );
}

test "jsonEqual compares numbers and booleans" {
    var arena: std.heap.ArenaAllocator = .init(testing.allocator);
    defer arena.deinit();
    const a = arena.allocator();
    try testing.expect(jsonEqual(try parseJson(a, "{\"p\":1,\"b\":true,\"f\":1.5}"), try parseJson(a, "{\"f\":1.5,\"b\":true,\"p\":1}")));
    try testing.expect(!jsonEqual(try parseJson(a, "{\"p\":1}"), try parseJson(a, "{\"p\":2}")));
    try testing.expect(!jsonEqual(try parseJson(a, "{\"p\":1}"), try parseJson(a, "{\"p\":\"1\"}")));
    try testing.expect(!jsonEqual(try parseJson(a, "true"), try parseJson(a, "false")));
    try testing.expect(!jsonEqual(try parseJson(a, "1.5"), try parseJson(a, "2.5")));
}

fn parseJson(arena: std.mem.Allocator, s: []const u8) !std.json.Value {
    return std.json.parseFromSliceLeaky(std.json.Value, arena, s, .{});
}

test "an update Linear accepts without the issue still counts" {
    const io = testing.io;
    var address = std.Io.net.IpAddress{ .ip4 = .loopback(0) };
    var fake: FakeLinear = .{ .server = try address.listen(io, .{}), .reply = "{\"data\":{\"issueUpdate\":{\"success\":true,\"issue\":null}}}" };
    defer fake.server.deinit(io);
    defer fake.request.deinit(testing.allocator);
    var arena: std.heap.ArenaAllocator = .init(testing.allocator);
    defer arena.deinit();

    const done = try applyAgainstFake(&fake, arena.allocator(), .{ .state_id = "s1" });
    // Applied, but what it left the issue as isn't known.
    try testing.expectEqualStrings("", done.identifier);
    try testing.expectEqualStrings("", done.url);
    try testing.expectEqualStrings("", done.branch);
    try testing.expectEqualStrings("", done.team);
    try testing.expectEqualStrings("", done.status);
}

test "the issue as it is now decodes every field a run needs" {
    var arena: std.heap.ArenaAllocator = .init(testing.allocator);
    defer arena.deinit();
    var diag: Diagnostic = .{};
    const now = try decodeIssueNow(arena.allocator(),
        \\{"data":{"issue":{
        \\ "team":{"id":"team-int","key":"INT"},
        \\ "state":{"id":"st-1","name":"Blocked INT","type":"started"},
        \\ "assignee":{"id":"u-ada"},
        \\ "priority":3,
        \\ "labels":{"nodes":[{"id":"l1","name":"Bug","isGroup":false,"team":{"id":"team-int"},"parent":null}]},
        \\ "cycle":{"id":"cy2"}
        \\}}}
    , &diag);
    try testing.expectEqualStrings("team-int", now.team_id);
    try testing.expectEqualStrings("INT", now.team_key);
    try testing.expectEqualStrings("st-1", now.state_id);
    try testing.expectEqualStrings("Blocked INT", now.state_name);
    try testing.expectEqual(model.StateType.started, now.state_type);
    try testing.expectEqualStrings("u-ada", now.assignee_id);
    try testing.expectEqual(@as(u8, 3), now.priority);
    try testing.expectEqual(1, now.current.labels.len);
    try testing.expectEqualStrings("team-int", now.current.labels[0].team_id.?);
    try testing.expectEqualStrings("cy2", now.current.cycle_id.?);

    // Unassigned, no cycle.
    const bare = try decodeIssueNow(arena.allocator(),
        \\{"data":{"issue":{"team":{"id":"t","key":"T"},"state":{"id":"s","name":"Todo","type":"unstarted"},
        \\ "assignee":null,"priority":0,"labels":{"nodes":[]},"cycle":null}}}
    , &diag);
    try testing.expectEqualStrings("", bare.assignee_id);
    try testing.expectEqual(null, bare.current.cycle_id);

    try testing.expectError(error.NotFound, decodeIssueNow(arena.allocator(),
        \\{"data":{"issue":null}}
    , &diag));
}

test "the issue query asks for at most a page of labels, explicitly" {
    try testing.expect(std.mem.indexOf(u8, issue_now_query, "labels(first: 250)") != null);
}

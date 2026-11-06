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
    \\assignee { displayName }
    \\state { name type color }
    \\team { key }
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
    assignee: ?struct { displayName: []const u8 } = null,
    state: State,
    team: struct { key: []const u8 },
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
const State = struct { name: []const u8, type: []const u8, color: ?[]const u8 = null };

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

const ActivityData = struct {
    viewer: struct { id: []const u8 },
    issue: ?struct {
        history: struct { nodes: []const HistoryNode },
        comments: struct { nodes: []const CommentNode },
    } = null,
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
        };
    }
    return .{
        .name = name,
        .issues = issues,
        .next_cursor = if (conn.pageInfo.hasNextPage) conn.pageInfo.endCursor else null,
    };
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
        const status = self.send(endpoint, payload, &body.writer) catch |first| again: {
            // Usually a connection Linear closed while it sat in the pool;
            // `send` has dropped it, so a second try gets a fresh one.
            const ok_to_retry = switch (retry) {
                .any_failure => true,
                .unsent_only => first == error.WriteFailed,
            };
            if (!ok_to_retry) return networkError(arena, first, diag);
            body.clearRetainingCapacity();
            break :again self.send(endpoint, payload, &body.writer) catch |err| return networkError(arena, err, diag);
        };
        if (status != .ok) {
            // Linear usually explains a 4xx with a GraphQL error message.
            diag.message = firstErrorMessage(arena, body.written()) orelse
                try std.fmt.allocPrint(arena, "HTTP {d} from Linear", .{@intFromEnum(status)});
            return error.HttpStatus;
        }
        return body.written();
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
    \\   "state":{"name":"In Progress","type":"started","color":"#f2c94c"},"team":{"key":"PMS"},
    \\   "project":{"name":"RMS"},"cycle":{"number":48,"name":null},"extraField":"ignored",
    \\   "slaBreachesAt":"2026-11-06T13:02:09.878Z","updatedAt":"2026-11-02T10:00:00.000Z",
    \\   "createdAt":"2026-10-30T08:00:00.000Z","assignee":{"displayName":"drew"},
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

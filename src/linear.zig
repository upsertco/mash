//! Talking to Linear's GraphQL API.
//!
//! Each query is a hand-written string with a matching Zig struct that
//! `std.json` parses the response into. Decoding is split from the HTTP call
//! so it can be tested against captured responses.

const std = @import("std");
const model = @import("model.zig");
const tabs = @import("tabs.zig");
const Issue = model.Issue;

pub const host = "api.linear.app";
pub const endpoint = "https://" ++ host ++ "/graphql";

/// Issues per tab. Linear pages at most 250 per request, but smaller pages
/// keep each request under Linear's query-complexity limit.
pub const max_issues = 250;
const page_size = 100;

// ---------------------------------------------------------------- queries

const issue_fields =
    \\pageInfo { hasNextPage endCursor }
    \\nodes {
    \\  id identifier title url branchName priority description
    \\  slaBreachesAt updatedAt
    \\  state { name type }
    \\  team { key }
    \\  project { name }
    \\  projectMilestone { name sortOrder }
    \\  cycle { number name }
    \\}
;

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
    state: struct { name: []const u8, type: []const u8 },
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
            .priority = @intFromFloat(std.math.clamp(n.priority, 0, 4)),
            .description = n.description orelse "",
            .sla_breaches_at = n.slaBreachesAt orelse "",
            .updated_at = n.updatedAt,
            .milestone = if (n.projectMilestone) |m| .{ .name = m.name, .order = m.sortOrder } else null,
        };
    }
    return .{
        .name = name,
        .issues = issues,
        .next_cursor = if (conn.pageInfo.hasNextPage) conn.pageInfo.endCursor else null,
    };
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
    /// An IPv4 address for api.linear.app, filled in by `resolve`. See there.
    ipv4: ?[]const u8 = null,
    ipv4_buf: [16]u8 = undefined,

    pub fn init(gpa: std.mem.Allocator, io: std.Io, api_key: []const u8) Client {
        return .{ .http = .{ .allocator = gpa, .io = io }, .api_key = api_key };
    }

    pub fn deinit(self: *Client) void {
        self.http.deinit();
    }

    /// Look up an IPv4 address for Linear. Call once, before any requests.
    ///
    /// Why: std's connect races every address the name resolves to, then
    /// cancels the losers. On networks where IPv6 is silently dropped, the
    /// losing IPv6 connect can't be interrupted and blocks for the OS TCP
    /// timeout (~75s), stalling the request. Connecting to an IPv4 address
    /// directly avoids the race. If the lookup fails we fall back to std's
    /// normal behavior.
    pub fn resolve(self: *Client) void {
        // We open TLS connections ourselves (see `connection`), which needs
        // the system CA certificates loaded first. `request` would normally
        // do this lazily, but only after it has connected.
        const io = self.http.io;
        const now = std.Io.Clock.real.now(io);
        self.http.ca_bundle.rescan(self.http.allocator, io, now) catch return;
        self.http.now = now;

        var results: [16]std.Io.net.HostName.LookupResult = undefined;
        var queue: std.Io.Queue(std.Io.net.HostName.LookupResult) = .init(&results);
        std.Io.net.HostName.lookup(.{ .bytes = host }, self.http.io, &queue, .{ .port = 443, .family = .ip4 }) catch return;
        while (queue.getOne(self.http.io)) |r| switch (r) {
            .address => |addr| {
                const b = addr.ip4.bytes;
                self.ipv4 = std.fmt.bufPrint(&self.ipv4_buf, "{d}.{d}.{d}.{d}", .{ b[0], b[1], b[2], b[3] }) catch return;
                return;
            },
            .canonical_name => {},
        } else |_| {}
    }

    /// A pooled connection if one is free, else a new TLS connection to the
    /// IPv4 address that still verifies the certificate for `host`.
    fn connection(self: *Client) !?*std.http.Client.Connection {
        const ip = self.ipv4 orelse return null; // let std connect normally
        return try self.http.connectTcpOptions(.{
            .host = .{ .bytes = ip },
            .port = 443,
            .protocol = .tls,
            // TLS and the connection pool use this name, not the IP.
            .proxied_host = .{ .bytes = host },
            .proxied_port = 443,
        });
    }

    /// Send one POST and stream the response body into `out`.
    fn send(self: *Client, payload: []const u8, out: *std.Io.Writer) !std.http.Status {
        var req = try self.http.request(.POST, try std.Uri.parse(endpoint), .{
            .connection = try self.connection(),
            .redirect_behavior = .unhandled,
            .headers = .{
                .content_type = .{ .override = "application/json" },
                // Linear wants the raw personal key here, not "Bearer <key>".
                .authorization = .{ .override = self.api_key },
                // Ask for an uncompressed body so there's nothing to inflate.
                .accept_encoding = .omit,
            },
        });
        defer req.deinit();

        req.transfer_encoding = .{ .content_length = payload.len };
        var body = try req.sendBodyUnflushed(&.{});
        try body.writer.writeAll(payload);
        try body.end();
        try req.connection.?.flush();

        var response = try req.receiveHead(&.{});
        var transfer_buf: [64]u8 = undefined;
        var decompress: std.http.Decompress = undefined;
        const reader = response.readerDecompressing(&transfer_buf, &decompress, &.{});
        _ = reader.streamRemaining(out) catch |err| switch (err) {
            error.ReadFailed => return response.bodyErr().?,
            else => |e| return e,
        };
        return response.head.status;
    }

    pub const Error = DecodeError || error{ RequestFailed, HttpStatus };

    /// POST a query and return the raw response body (allocated in `arena`).
    fn post(self: *Client, arena: std.mem.Allocator, query: []const u8, id: ?[]const u8, after: ?[]const u8, diag: *Diagnostic) Error![]const u8 {
        const payload = try std.json.Stringify.valueAlloc(arena, .{
            .query = query,
            .variables = .{ .id = id, .after = after },
        }, .{});

        var body: std.Io.Writer.Allocating = .init(arena);
        const status = self.send(payload, &body.writer) catch |err| {
            diag.message = try std.fmt.allocPrint(arena, "network error: {s}", .{@errorName(err)});
            return error.RequestFailed;
        };
        if (status != .ok) {
            // Linear usually explains a 4xx with a GraphQL error message.
            diag.message = firstErrorMessage(arena, body.written()) orelse
                try std.fmt.allocPrint(arena, "HTTP {d} from Linear", .{@intFromEnum(status)});
            return error.HttpStatus;
        }
        return body.written();
    }

    pub fn favorites(self: *Client, arena: std.mem.Allocator, diag: *Diagnostic) Error![]tabs.Favorite {
        const body = try self.post(arena, favorites_query, null, null, diag);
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
        const query, const id: ?[]const u8 = switch (source) {
            .my_issues => .{ my_issues_query, null },
            .view => |v| .{ view_query, v },
            .project => |p| .{ project_query, p },
        };
        var all: std.ArrayList(Issue) = .empty;
        var name: ?[]const u8 = null;
        var cursor: ?[]const u8 = null;
        while (true) {
            const body = try self.post(arena, query, id, cursor, diag);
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

// ---------------------------------------------------------------- tests

const testing = std.testing;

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
    \\   "state":{"name":"In Progress","type":"started"},"team":{"key":"PMS"},
    \\   "project":{"name":"RMS"},"cycle":{"number":48,"name":null},"extraField":"ignored",
    \\   "slaBreachesAt":"2026-11-06T13:02:09.878Z","updatedAt":"2026-11-02T10:00:00.000Z",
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
    try testing.expectEqual(@as(?model.Milestone, null), a.milestone);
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

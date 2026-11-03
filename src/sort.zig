//! Ordering a tab's issues, and grouping them under milestone headers.
//! Pure: takes issues in, gives display rows out.

const std = @import("std");
const model = @import("model.zig");
const Issue = model.Issue;
const SortBy = model.SortBy;

/// One line of the list: an issue, or a group header above some issues.
pub const Row = union(enum) {
    /// Index into the tab's issues.
    issue: usize,
    header: Header,
};

pub const Header = struct {
    /// Project of the issues under this header ("" if none).
    project: []const u8,
    /// null means the "No milestone" group.
    milestone: ?[]const u8,
    count: usize,
};

/// Fill `rows` with `matching` (indices into `issues`) ordered by `by`.
/// `.milestone` also inserts a header row before each group.
pub fn arrange(
    gpa: std.mem.Allocator,
    rows: *std.ArrayList(Row),
    issues: []const Issue,
    matching: []const usize,
    by: SortBy,
) !void {
    rows.clearRetainingCapacity();
    const order = try gpa.dupe(usize, matching);
    defer gpa.free(order);

    // std.mem.sort is stable, so equal items keep Linear's order.
    const ctx: Context = .{ .issues = issues };
    switch (by) {
        .linear => {},
        .sla => std.mem.sort(usize, order, ctx, Context.bySla),
        .milestone => std.mem.sort(usize, order, ctx, Context.byMilestone),
        .priority => std.mem.sort(usize, order, ctx, Context.byPriority),
        .updated => std.mem.sort(usize, order, ctx, Context.byUpdated),
    }

    if (by != .milestone) {
        try rows.ensureTotalCapacity(gpa, order.len);
        for (order) |i| rows.appendAssumeCapacity(.{ .issue = i });
        return;
    }

    var start: usize = 0;
    while (start < order.len) {
        // Find where this group ends, so the header can show its size.
        var end = start + 1;
        while (end < order.len and sameGroup(issues[order[start]], issues[order[end]])) end += 1;
        const first = issues[order[start]];
        try rows.append(gpa, .{ .header = .{
            .project = first.project,
            .milestone = if (first.milestone) |m| m.name else null,
            .count = end - start,
        } });
        for (order[start..end]) |i| try rows.append(gpa, .{ .issue = i });
        start = end;
    }
}

const Context = struct {
    issues: []const Issue,

    /// Urgent (1) first, None (0) last.
    fn priorityRank(p: u8) u8 {
        return if (p == 0) 5 else p;
    }

    fn byPriority(ctx: Context, a: usize, b: usize) bool {
        return priorityRank(ctx.issues[a].priority) < priorityRank(ctx.issues[b].priority);
    }

    /// Soonest breach first (already-breached times are earliest, so they
    /// lead); no SLA last.
    fn bySla(ctx: Context, a: usize, b: usize) bool {
        const x = ctx.issues[a].sla_breaches_at;
        const y = ctx.issues[b].sla_breaches_at;
        if (x.len == 0) return false;
        if (y.len == 0) return true;
        return std.mem.order(u8, x, y) == .lt;
    }

    fn byUpdated(ctx: Context, a: usize, b: usize) bool {
        return std.mem.order(u8, ctx.issues[a].updated_at, ctx.issues[b].updated_at) == .gt;
    }

    /// Groups: milestones by project then milestone order, "No milestone"
    /// last. Inside a group: priority.
    fn byMilestone(ctx: Context, a: usize, b: usize) bool {
        const x = ctx.issues[a];
        const y = ctx.issues[b];
        if (!sameGroup(x, y)) {
            const mx = x.milestone orelse return false;
            const my = y.milestone orelse return true;
            switch (std.mem.order(u8, x.project, y.project)) {
                .lt => return true,
                .gt => return false,
                .eq => {},
            }
            if (mx.order != my.order) return mx.order < my.order;
            return std.mem.order(u8, mx.name, my.name) == .lt;
        }
        return ctx.byPriority(a, b);
    }
};

fn sameGroup(a: Issue, b: Issue) bool {
    const ma = a.milestone orelse return b.milestone == null;
    const mb = b.milestone orelse return false;
    return std.mem.eql(u8, a.project, b.project) and
        std.mem.eql(u8, ma.name, mb.name) and ma.order == mb.order;
}

// ---------------------------------------------------------------- SLA display

/// Seconds since the Unix epoch for "YYYY-MM-DDTHH:MM:SS..." (UTC), or null
/// if it doesn't look like that.
pub fn parseIso(s: []const u8) ?i64 {
    if (s.len < 19 or s[4] != '-' or s[7] != '-' or s[10] != 'T') return null;
    const num = struct {
        fn f(t: []const u8) ?i64 {
            return std.fmt.parseInt(i64, t, 10) catch null;
        }
    }.f;
    const y = num(s[0..4]) orelse return null;
    const mo = num(s[5..7]) orelse return null;
    const d = num(s[8..10]) orelse return null;
    const h = num(s[11..13]) orelse return null;
    const mi = num(s[14..16]) orelse return null;
    const sec = num(s[17..19]) orelse return null;
    return daysFromCivil(y, mo, d) * 86400 + h * 3600 + mi * 60 + sec;
}

/// Days since 1970-01-01 for a proleptic Gregorian date. (Howard Hinnant's
/// well-known algorithm: shift the year to start in March so the leap day
/// lands at the end.)
fn daysFromCivil(y_in: i64, m: i64, d: i64) i64 {
    const y = if (m <= 2) y_in - 1 else y_in;
    const era = @divFloor(y, 400);
    const yoe = y - era * 400;
    const mp = @mod(m + 9, 12);
    const doy = @divFloor(153 * mp + 2, 5) + d - 1;
    const doe = yoe * 365 + @divFloor(yoe, 4) - @divFloor(yoe, 100) + doy;
    return era * 146097 + doe - 719468;
}

pub const SlaText = struct {
    text: []const u8,
    /// Breached, or under 24h left.
    urgent: bool,
};

/// "2d 4h", "5h 12m", "breached 3h ago" for an SLA time vs `now` (epoch s).
pub fn slaText(buf: []u8, breaches_at: []const u8, now: i64) ?SlaText {
    const at = parseIso(breaches_at) orelse return null;
    const left = at - now;
    const abs: u64 = @abs(left);
    const days = abs / 86400;
    const hours = (abs % 86400) / 3600;
    const mins = (abs % 3600) / 60;
    const span = if (days > 0)
        std.fmt.bufPrint(buf[32..], "{d}d {d}h", .{ days, hours })
    else if (hours > 0)
        std.fmt.bufPrint(buf[32..], "{d}h {d}m", .{ hours, mins })
    else
        std.fmt.bufPrint(buf[32..], "{d}m", .{mins});
    const s = span catch return null;
    const text = if (left < 0)
        std.fmt.bufPrint(buf[0..32], "breached {s} ago", .{s})
    else
        std.fmt.bufPrint(buf[0..32], "{s} left", .{s});
    return .{ .text = text catch return null, .urgent = left < 86400 };
}

// ---------------------------------------------------------------- tests

const testing = std.testing;

fn issue(id: []const u8, opts: struct {
    priority: u8 = 0,
    sla: []const u8 = "",
    updated: []const u8 = "",
    project: []const u8 = "",
    milestone: ?model.Milestone = null,
}) Issue {
    return .{
        .uuid = id,
        .identifier = id,
        .title = "",
        .url = "",
        .branch = "",
        .team = "",
        .status = "",
        .state_type = .unstarted,
        .priority = opts.priority,
        .sla_breaches_at = opts.sla,
        .updated_at = opts.updated,
        .project = opts.project,
        .milestone = opts.milestone,
    };
}

fn ids(rows: []const Row, issues: []const Issue) ![]const u8 {
    var out: std.Io.Writer.Allocating = .init(testing.allocator);
    for (rows, 0..) |r, n| {
        if (n > 0) try out.writer.writeByte(' ');
        switch (r) {
            .issue => |i| try out.writer.writeAll(issues[i].identifier),
            .header => |h| try out.writer.print("[{s}:{d}]", .{ h.milestone orelse "none", h.count }),
        }
    }
    return out.toOwnedSlice();
}

fn expectOrder(expected: []const u8, issues: []const Issue, by: SortBy) !void {
    var rows: std.ArrayList(Row) = .empty;
    defer rows.deinit(testing.allocator);
    var all: [16]usize = undefined;
    for (0..issues.len) |i| all[i] = i;
    try arrange(testing.allocator, &rows, issues, all[0..issues.len], by);
    const got = try ids(rows.items, issues);
    defer testing.allocator.free(got);
    try testing.expectEqualStrings(expected, got);
}

test "sla: soonest first, breached at top, none last, ties stable" {
    const list = [_]Issue{
        issue("A", .{}),
        issue("B", .{ .sla = "2026-11-06T13:00:00.000Z" }),
        issue("C", .{ .sla = "2026-11-01T09:00:00.000Z" }), // already past
        issue("D", .{ .sla = "2026-11-04T08:00:00.000Z" }),
        issue("E", .{}),
    };
    try expectOrder("C D B A E", &list, .sla);
}

test "priority: urgent first, none last" {
    const list = [_]Issue{
        issue("A", .{ .priority = 0 }),
        issue("B", .{ .priority = 3 }),
        issue("C", .{ .priority = 1 }),
        issue("D", .{ .priority = 4 }),
        issue("E", .{ .priority = 3 }),
    };
    try expectOrder("C B E D A", &list, .priority);
}

test "updated: newest first; linear keeps input order" {
    const list = [_]Issue{
        issue("A", .{ .updated = "2026-10-01T00:00:00Z" }),
        issue("B", .{ .updated = "2026-11-02T00:00:00Z" }),
        issue("C", .{ .updated = "2026-10-15T00:00:00Z" }),
    };
    try expectOrder("B C A", &list, .updated);
    try expectOrder("A B C", &list, .linear);
}

test "milestone: grouped in milestone order with headers, none last, priority inside" {
    const impl: model.Milestone = .{ .name = "Implementation", .order = 1015 };
    const design: model.Milestone = .{ .name = "Design", .order = -65 };
    const list = [_]Issue{
        issue("A", .{ .project = "P", .milestone = impl, .priority = 4 }),
        issue("B", .{ .project = "P" }),
        issue("C", .{ .project = "P", .milestone = design }),
        issue("D", .{ .project = "P", .milestone = impl, .priority = 1 }),
        issue("E", .{ .project = "P", .priority = 2 }),
    };
    try expectOrder("[Design:1] C [Implementation:2] D A [none:2] E B", &list, .milestone);
}

test "milestone: same-named milestones in different projects stay separate" {
    const m: model.Milestone = .{ .name = "QA", .order = 1 };
    const list = [_]Issue{
        issue("A", .{ .project = "Zeta", .milestone = m }),
        issue("B", .{ .project = "Alpha", .milestone = m }),
    };
    try expectOrder("[QA:1] B [QA:1] A", &list, .milestone);
}

test "arrange respects the filtered subset" {
    const list = [_]Issue{ issue("A", .{ .priority = 2 }), issue("B", .{ .priority = 1 }), issue("C", .{ .priority = 1 }) };
    var rows: std.ArrayList(Row) = .empty;
    defer rows.deinit(testing.allocator);
    try arrange(testing.allocator, &rows, &list, &.{ 0, 2 }, .priority);
    try testing.expectEqual(@as(usize, 2), rows.items.len);
    try testing.expectEqual(@as(usize, 2), rows.items[0].issue);
}

test parseIso {
    try testing.expectEqual(@as(?i64, 0), parseIso("1970-01-01T00:00:00Z"));
    try testing.expectEqual(@as(?i64, 1793970129), parseIso("2026-11-06T13:02:09.878Z"));
    try testing.expectEqual(@as(?i64, null), parseIso("soon"));
}

test slaText {
    var buf: [64]u8 = undefined;
    const at = "2026-11-06T13:00:00.000Z";
    const t = parseIso(at).?;
    const far = slaText(&buf, at, t - (2 * 86400 + 4 * 3600 + 59)).?;
    try testing.expectEqualStrings("2d 4h left", far.text);
    try testing.expect(!far.urgent);
    const near = slaText(&buf, at, t - (5 * 3600 + 12 * 60)).?;
    try testing.expectEqualStrings("5h 12m left", near.text);
    try testing.expect(near.urgent);
    const past = slaText(&buf, at, t + 3 * 3600).?;
    try testing.expectEqualStrings("breached 3h 0m ago", past.text);
    try testing.expect(past.urgent);
}

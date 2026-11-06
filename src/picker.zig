//! The assign (`a`) and status (`S`) pickers: what they list, narrowed by
//! what you've typed. No drawing or keys here.

const std = @import("std");
const model = @import("model.zig");
const filter = @import("filter.zig");

pub const Kind = enum { assignee, status };

pub const Option = struct {
    /// What picking it sets: a user or state id. null means unassign.
    id: ?[]const u8,
    label: []const u8,
    /// Shown dimmed after the label, and matched too ("drew" after "Me").
    detail: []const u8 = "",
    /// What the issue has now.
    current: bool = false,
    /// For a status: drawn in its color.
    state_type: model.StateType = .unknown,
    color: ?[3]u8 = null,
};

/// What the picker lists for an issue whose assignee or state is
/// `current_id` ("" for unassigned), keeping those that match `query`.
/// Assigning lists you first, then nobody, then your team; a search adds
/// the rest of the workspace after them.
pub fn options(arena: std.mem.Allocator, kind: Kind, choices: model.TeamChoices, current_id: []const u8, query: []const u8) ![]Option {
    var all: std.ArrayList(Option) = .empty;
    switch (kind) {
        .status => for (choices.states) |s| try all.append(arena, .{
            .id = s.id,
            .label = s.name,
            .current = std.mem.eql(u8, s.id, current_id),
            .state_type = s.type,
            .color = s.color,
        }),
        .assignee => {
            const me = for (choices.people) |p| {
                if (std.mem.eql(u8, p.id, choices.viewer_id)) break p.name;
            } else for (choices.others) |p| {
                if (std.mem.eql(u8, p.id, choices.viewer_id)) break p.name;
            } else "";
            try all.append(arena, .{
                .id = choices.viewer_id,
                .label = "Me",
                .detail = me,
                .current = std.mem.eql(u8, choices.viewer_id, current_id),
            });
            try all.append(arena, .{ .id = null, .label = "Unassigned", .current = current_id.len == 0 });
            for (choices.people) |p| try addPerson(arena, &all, p, choices.viewer_id, current_id);
        },
    }

    const q = std.mem.trim(u8, query, " ");
    if (q.len == 0) return all.items;
    // Searching: everyone else in the workspace too, after your team.
    if (kind == .assignee) for (choices.others) |p| try addPerson(arena, &all, p, choices.viewer_id, current_id);
    var kept: usize = 0;
    for (all.items) |o| {
        if (filter.containsIgnoreCase(o.label, q) or filter.containsIgnoreCase(o.detail, q)) {
            all.items[kept] = o;
            kept += 1;
        }
    }
    return all.items[0..kept];
}

fn addPerson(arena: std.mem.Allocator, all: *std.ArrayList(Option), p: model.TeamChoices.Person, viewer_id: []const u8, current_id: []const u8) !void {
    if (std.mem.eql(u8, p.id, viewer_id)) return; // already there as "Me"
    try all.append(arena, .{
        .id = p.id,
        .label = p.name,
        // Only worth showing when it isn't just the name again.
        .detail = if (std.ascii.eqlIgnoreCase(p.display_name, p.name)) "" else p.display_name,
        .current = std.mem.eql(u8, p.id, current_id),
    });
}

/// Where the cursor starts: on "Me" when assigning (the usual case), on
/// the current state when changing status (so the next one is a key away).
pub fn start(kind: Kind, opts: []const Option) usize {
    if (kind == .assignee) return 0;
    for (opts, 0..) |o, i| if (o.current) return i;
    return 0;
}

const testing = std.testing;

const sample: model.TeamChoices = .{
    .viewer_id = "u-me",
    .states = &.{
        .{ .id = "s-triage", .name = "Triage", .type = .triage },
        .{ .id = "s-todo", .name = "Todo", .type = .unstarted },
        .{ .id = "s-prog", .name = "In Progress", .type = .started },
        .{ .id = "s-review", .name = "In Review", .type = .started },
    },
    .people = &.{
        .{ .id = "u-ada", .name = "Ada Lovelace", .display_name = "ada" },
        .{ .id = "u-me", .name = "Drew Example", .display_name = "drew" },
        .{ .id = "u-gh", .name = "Grace Hopper", .display_name = "Grace Hopper" },
    },
    .others = &.{
        .{ .id = "u-ab", .name = "Adlai Brown", .display_name = "adlai" },
    },
};

test "assigning lists me, then nobody, then everyone else" {
    var arena: std.heap.ArenaAllocator = .init(testing.allocator);
    defer arena.deinit();
    const opts = try options(arena.allocator(), .assignee, sample, "u-ada", "");
    try testing.expectEqual(@as(usize, 4), opts.len);
    try testing.expectEqualStrings("Me", opts[0].label);
    try testing.expectEqualStrings("Drew Example", opts[0].detail);
    try testing.expectEqualStrings("u-me", opts[0].id.?);
    try testing.expectEqualStrings("Unassigned", opts[1].label);
    try testing.expectEqual(@as(?[]const u8, null), opts[1].id);
    try testing.expectEqualStrings("Ada Lovelace", opts[2].label);
    try testing.expectEqualStrings("ada", opts[2].detail);
    try testing.expect(opts[2].current);
    // A display name that's just the name again isn't repeated.
    try testing.expectEqualStrings("", opts[3].detail);
    try testing.expectEqual(@as(usize, 0), start(.assignee, opts));
}

test "typing narrows by name or short name" {
    var arena: std.heap.ArenaAllocator = .init(testing.allocator);
    defer arena.deinit();
    const a = arena.allocator();
    const by_short = try options(a, .assignee, sample, "", "ADA");
    try testing.expectEqual(@as(usize, 1), by_short.len);
    try testing.expectEqualStrings("u-ada", by_short[0].id.?);
    // Searching reaches past the team, with the team's matches first.
    const ad = try options(a, .assignee, sample, "", "ad");
    try testing.expectEqual(@as(usize, 2), ad.len);
    try testing.expectEqualStrings("u-ada", ad[0].id.?);
    try testing.expectEqualStrings("u-ab", ad[1].id.?);
    // You can find yourself by your own name, not just "me".
    const me = try options(a, .assignee, sample, "", "drew");
    try testing.expectEqual(@as(usize, 1), me.len);
    try testing.expectEqualStrings("Me", me[0].label);
    try testing.expectEqual(@as(usize, 0), (try options(a, .assignee, sample, "", "zzz")).len);
}

test "unassigned is current when nobody has it" {
    var arena: std.heap.ArenaAllocator = .init(testing.allocator);
    defer arena.deinit();
    const opts = try options(arena.allocator(), .assignee, sample, "", "");
    try testing.expect(!opts[0].current);
    try testing.expect(opts[1].current);
}

test "status starts on the current state" {
    var arena: std.heap.ArenaAllocator = .init(testing.allocator);
    defer arena.deinit();
    const a = arena.allocator();
    const opts = try options(a, .status, sample, "s-prog", "");
    try testing.expectEqual(@as(usize, 4), opts.len);
    try testing.expectEqual(@as(usize, 2), start(.status, opts));
    try testing.expectEqual(model.StateType.started, opts[2].state_type);
    const narrowed = try options(a, .status, sample, "s-prog", "in ");
    try testing.expectEqual(@as(usize, 2), narrowed.len);
    try testing.expectEqualStrings("In Progress", narrowed[0].label);
}

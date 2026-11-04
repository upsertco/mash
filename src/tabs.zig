//! Building the tab list from Linear favorites plus config.

const std = @import("std");
const model = @import("model.zig");
const config = @import("config.zig");

/// A favorite from the Linear sidebar, reduced to what tabs need.
pub const Favorite = struct {
    kind: Kind,
    id: []const u8,
    name: []const u8,
    sort_order: f64,

    pub const Kind = enum { issue_view, project, unsupported };
};

pub const TabSpec = struct {
    label: []const u8,
    source: model.Source,
    /// True when the label came from config and must not be replaced by the
    /// name Linear returns.
    fixed_label: bool = false,
    /// How the tab is sorted when it opens.
    sort: model.SortBy = .linear,
    /// Columns in the list, left to right.
    columns: []const model.Column = &model.default_columns,

    fn id(self: TabSpec) []const u8 {
        return switch (self.source) {
            .my_issues => "my_issues",
            .view, .project, .issue => |v| v,
        };
    }

    fn matchesName(self: TabSpec, name: []const u8) bool {
        return std.ascii.eqlIgnoreCase(self.label, name) or std.mem.eql(u8, self.id(), name);
    }
};

fn lessBySortOrder(_: void, a: Favorite, b: Favorite) bool {
    return a.sort_order < b.sort_order;
}

/// Order: My Issues, favorites (sidebar order), config tabs; then `hide` is
/// applied, then names in `order` are pulled to the front.
pub fn build(arena: std.mem.Allocator, file: config.File, favorites: []const Favorite) ![]TabSpec {
    var list: std.ArrayList(TabSpec) = .empty;

    if (file.show_my_issues) try list.append(arena, .{ .label = "My Issues", .source = .my_issues });

    const sorted = try arena.dupe(Favorite, favorites);
    std.mem.sort(Favorite, sorted, {}, lessBySortOrder);
    for (sorted) |f| switch (f.kind) {
        .issue_view => try list.append(arena, .{ .label = f.name, .source = .{ .view = f.id } }),
        .project => try list.append(arena, .{ .label = f.name, .source = .{ .project = f.id } }),
        .unsupported => {},
    };

    for (file.tabs) |t| {
        const source: model.Source = if (t.view) |v|
            .{ .view = config.extractId(v) }
        else
            .{ .project = config.extractId(t.project.?) };
        const id_or_slug = t.view orelse t.project.?;
        try list.append(arena, .{
            // Until it loads we only know the id; the app swaps in Linear's name.
            .label = t.label orelse config.extractId(id_or_slug),
            .source = source,
            .fixed_label = t.label != null,
        });
    }

    // Hide. Iterate backwards so removing doesn't skip an element.
    var i = list.items.len;
    while (i > 0) {
        i -= 1;
        for (file.hide) |name| {
            if (list.items[i].matchesName(name)) {
                _ = list.orderedRemove(i);
                break;
            }
        }
    }

    // Reorder: each listed name moves to position `front`, in order.
    var front: usize = 0;
    for (file.order) |name| {
        for (list.items[front..], front..) |tab, idx| {
            if (tab.matchesName(name)) {
                _ = list.orderedRemove(idx);
                try list.insert(arena, front, tab);
                front += 1;
                break;
            }
        }
    }

    // Starting sort: projects group by milestone unless config says otherwise.
    for (list.items) |*tab| {
        tab.sort = if (tab.source == .project) .milestone else .linear;
        for (file.sort) |rule| {
            if (tab.matchesName(rule.tab)) tab.sort = rule.by;
        }
    }

    // Columns: "*" rules first, then rules naming the tab, so those win.
    for (list.items) |*tab| {
        for (file.columns) |rule| {
            if (std.mem.eql(u8, rule.tab, "*")) tab.columns = rule.show;
        }
        for (file.columns) |rule| {
            if (tab.matchesName(rule.tab)) tab.columns = rule.show;
        }
    }

    return list.items;
}

// ---------------------------------------------------------------- tests

const testing = std.testing;

const favs = [_]Favorite{
    .{ .kind = .issue_view, .id = "v2", .name = "Unblocked Triage", .sort_order = -2052 },
    .{ .kind = .project, .id = "p1", .name = "Room Queue", .sort_order = -21968 },
    .{ .kind = .unsupported, .id = "l1", .name = "Eng Triage", .sort_order = -3947 },
    .{ .kind = .issue_view, .id = "v1", .name = "Blocked Triage", .sort_order = -3035 },
};

fn labels(tabs: []const TabSpec) ![]const u8 {
    var out: std.Io.Writer.Allocating = .init(testing.allocator);
    for (tabs, 0..) |t, i| {
        if (i > 0) try out.writer.writeAll(" | ");
        try out.writer.writeAll(t.label);
    }
    return out.toOwnedSlice();
}

fn expectLabels(expected: []const u8, tabs: []const TabSpec) !void {
    const got = try labels(tabs);
    defer testing.allocator.free(got);
    try testing.expectEqualStrings(expected, got);
}

test "default: My Issues then favorites in sidebar order, unsupported skipped" {
    var arena: std.heap.ArenaAllocator = .init(testing.allocator);
    defer arena.deinit();
    const tabs = try build(arena.allocator(), .{}, &favs);
    try expectLabels("My Issues | Room Queue | Blocked Triage | Unblocked Triage", tabs);
    try testing.expectEqualStrings("p1", tabs[1].source.project);
}

test "config tabs, hide and order" {
    var arena: std.heap.ArenaAllocator = .init(testing.allocator);
    defer arena.deinit();
    const file: config.File = .{
        .tabs = &.{
            .{ .view = "https://linear.app/acme/view/bugs-abc123", .label = "Bugs" },
            .{ .project = "proj9" },
        },
        .hide = &.{"blocked triage"},
        .order = &.{ "Bugs", "Unblocked Triage" },
    };
    const tabs = try build(arena.allocator(), file, &favs);
    try expectLabels("Bugs | Unblocked Triage | My Issues | Room Queue | proj9", tabs);
    try testing.expectEqualStrings("abc123", tabs[0].source.view);
    try testing.expect(tabs[0].fixed_label);
    try testing.expect(!tabs[4].fixed_label);
}

test "starting sort: projects by milestone, others Linear order, config overrides" {
    var arena: std.heap.ArenaAllocator = .init(testing.allocator);
    defer arena.deinit();
    const file: config.File = .{ .sort = &.{
        .{ .tab = "unblocked triage", .by = .sla },
        .{ .tab = "my issues", .by = .priority },
    } };
    const tabs = try build(arena.allocator(), file, &favs);
    // My Issues | Room Queue | Blocked Triage | Unblocked Triage
    try testing.expectEqual(model.SortBy.priority, tabs[0].sort);
    try testing.expectEqual(model.SortBy.milestone, tabs[1].sort);
    try testing.expectEqual(model.SortBy.linear, tabs[2].sort);
    try testing.expectEqual(model.SortBy.sla, tabs[3].sort);
}

test "columns: default, star rule for all tabs, a named tab wins in any order" {
    var arena: std.heap.ArenaAllocator = .init(testing.allocator);
    defer arena.deinit();
    const plain = try build(arena.allocator(), .{}, &favs);
    try testing.expectEqualSlices(model.Column, &model.default_columns, plain[0].columns);

    const file: config.File = .{ .columns = &.{
        .{ .tab = "unblocked triage", .show = &.{ .id, .title, .sla, .age } },
        .{ .tab = "*", .show = &.{ .id, .title } },
    } };
    const tabs = try build(arena.allocator(), file, &favs);
    // My Issues | Room Queue | Blocked Triage | Unblocked Triage
    try testing.expectEqualSlices(model.Column, &.{ .id, .title }, tabs[0].columns);
    try testing.expectEqualSlices(model.Column, &.{ .id, .title, .sla, .age }, tabs[3].columns);
}

test "My Issues can be turned off" {
    var arena: std.heap.ArenaAllocator = .init(testing.allocator);
    defer arena.deinit();
    const tabs = try build(arena.allocator(), .{ .show_my_issues = false }, favs[0..1]);
    try expectLabels("Unblocked Triage", tabs);
}

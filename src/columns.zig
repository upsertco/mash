//! List columns: their headers, compact time text, and how they share the
//! width of the list. No drawing here; ui.zig does that.

const std = @import("std");
const model = @import("model.zig");
const sort = @import("sort.zig");
const Column = model.Column;

/// Columns start after the selection marker and sit `gap` apart.
pub const margin: u16 = 2;
pub const gap: u16 = 2;
/// The title never shrinks below this; other columns are dropped first.
pub const min_title: u16 = 24;

pub fn header(c: Column) []const u8 {
    return switch (c) {
        .id => "ID",
        .title => "Title",
        .status => "Status",
        .priority => "Pri",
        .sla => "SLA",
        .age => "Age",
        .updated => "Updated",
        .project => "Project",
        .milestone => "Milestone",
        .team => "Team",
        .cycle => "Cycle",
        .assignee => "Assignee",
    };
}

/// The widest a column gets, however long its contents. Text past this is
/// cut off. (Title has no cap: it takes the leftover width.)
pub fn maxWidth(c: Column) u16 {
    return switch (c) {
        .id => 14,
        .status, .assignee => 16,
        .project => 24,
        .milestone => 20,
        .cycle => 14,
        .team => 8,
        .priority => 3,
        .sla => 13, // "breached 11mo"
        .age, .updated => 4,
        .title => std.math.maxInt(u16),
    };
}

// ---------------------------------------------------------------- time text

/// Big enough for anything below.
pub const TimeBuf = [24]u8;

/// One coarse unit: "45m", "5h", "3d", "2w", "4mo", "1y".
fn coarse(buf: []u8, secs: u64) []const u8 {
    const mins = secs / 60;
    const hours = secs / 3600;
    const days = secs / 86400;
    const r = if (secs < 3600)
        std.fmt.bufPrint(buf, "{d}m", .{mins})
    else if (secs < 86400)
        std.fmt.bufPrint(buf, "{d}h", .{hours})
    else if (days < 14)
        std.fmt.bufPrint(buf, "{d}d", .{days})
    else if (days < 60)
        std.fmt.bufPrint(buf, "{d}w", .{days / 7})
    else if (days < 365)
        std.fmt.bufPrint(buf, "{d}mo", .{days / 30})
    else
        std.fmt.bufPrint(buf, "{d}y", .{days / 365});
    return r catch "";
}

/// How long ago `iso` was, in one unit ("3d"). "" if it doesn't parse.
pub fn ago(buf: *TimeBuf, iso: []const u8, now: i64) []const u8 {
    const t = sort.parseIso(iso) orelse return "";
    return coarse(buf, @intCast(@max(0, now - t)));
}

pub const Sla = struct {
    text: []const u8,
    state: enum { ok, soon, breached },
};

/// Short SLA text for a list cell: "2d 4h", "3h 12m", "45m", or
/// "breached 5h" once it's past. null when there's no SLA.
pub fn sla(buf: *TimeBuf, breaches_at: []const u8, now: i64) ?Sla {
    const at = sort.parseIso(breaches_at) orelse return null;
    const left = at - now;
    if (left < 0) {
        var unit: [8]u8 = undefined;
        const text = std.fmt.bufPrint(buf, "breached {s}", .{coarse(&unit, @intCast(-left))}) catch return null;
        return .{ .text = text, .state = .breached };
    }
    const secs: u64 = @intCast(left);
    const days = secs / 86400;
    const hours = (secs % 86400) / 3600;
    const mins = (secs % 3600) / 60;
    const text = (if (days > 0)
        std.fmt.bufPrint(buf, "{d}d {d}h", .{ days, hours })
    else if (hours > 0)
        std.fmt.bufPrint(buf, "{d}h {d}m", .{ hours, mins })
    else
        std.fmt.bufPrint(buf, "{d}m", .{mins})) catch return null;
    return .{ .text = text, .state = if (left < 86400) .soon else .ok };
}

// ---------------------------------------------------------------- layout

pub const Placed = struct {
    column: Column,
    /// Offset from the left edge of the list.
    col: u16,
    width: u16,
};

/// Position `columns` across `total` cells. `natural[i]` is how wide
/// column i wants to be (ignored for the title, which takes what's left).
/// If they don't fit, columns are dropped from the right, but never the
/// ID or the title. Returns the slice of `out` that was filled.
pub fn layout(out: []Placed, columns: []const Column, natural: []const u16, total: u16) []Placed {
    std.debug.assert(columns.len == natural.len and out.len >= columns.len);
    var keep: [std.enums.values(Column).len]bool = @splat(true);
    const n = @min(columns.len, keep.len);

    // Width everything but the title needs, with the title at its minimum.
    const needed = struct {
        fn f(cols: []const Column, nat: []const u16, k: []const bool) u32 {
            var sum: u32 = margin;
            var count: u32 = 0;
            for (cols, nat, k) |c, w, kept| {
                if (!kept) continue;
                sum += if (c == .title) min_title else w;
                count += 1;
            }
            return sum + gap * (count -| 1);
        }
    }.f;

    while (needed(columns[0..n], natural[0..n], keep[0..n]) > total) {
        // Drop the rightmost column we're allowed to.
        var i = n;
        const dropped = while (i > 0) {
            i -= 1;
            if (keep[i] and columns[i] != .id and columns[i] != .title) {
                keep[i] = false;
                break true;
            }
        } else false;
        if (!dropped) break; // only ID and title left; they get clipped
    }

    const spare = total -| @as(u16, @intCast(@min(needed(columns[0..n], natural[0..n], keep[0..n]), total)));
    var col: u16 = margin;
    var len: usize = 0;
    for (columns[0..n], natural[0..n], keep[0..n]) |c, w, kept| {
        if (!kept) continue;
        const width = if (c == .title) min_title + spare else w;
        out[len] = .{ .column = c, .col = col, .width = width };
        len += 1;
        col +|= width +| gap;
    }
    return out[0..len];
}

// ---------------------------------------------------------------- tests

const testing = std.testing;

/// 2026-11-04T12:00:00Z
const test_now: i64 = 1793793600;

test "ago picks one coarse unit" {
    var buf: TimeBuf = undefined;
    try testing.expectEqualStrings("45m", ago(&buf, "2026-11-04T11:15:00.000Z", test_now));
    try testing.expectEqualStrings("5h", ago(&buf, "2026-11-04T07:00:00.000Z", test_now));
    try testing.expectEqualStrings("3d", ago(&buf, "2026-11-01T10:00:00.000Z", test_now));
    try testing.expectEqualStrings("3w", ago(&buf, "2026-10-12T12:00:00.000Z", test_now));
    try testing.expectEqualStrings("4mo", ago(&buf, "2026-07-01T12:00:00.000Z", test_now));
    try testing.expectEqualStrings("2y", ago(&buf, "2024-10-01T12:00:00.000Z", test_now));
    try testing.expectEqualStrings("", ago(&buf, "", test_now));
    // A clock slightly behind Linear's shouldn't go negative.
    try testing.expectEqualStrings("0m", ago(&buf, "2026-11-04T12:00:30.000Z", test_now));
}

test "sla: time left, soon, breached, none" {
    var buf: TimeBuf = undefined;
    const ok = sla(&buf, "2026-11-06T16:00:00.000Z", test_now).?;
    try testing.expectEqualStrings("2d 4h", ok.text);
    try testing.expect(ok.state == .ok);

    const soon = sla(&buf, "2026-11-04T15:12:00.000Z", test_now).?;
    try testing.expectEqualStrings("3h 12m", soon.text);
    try testing.expect(soon.state == .soon);

    const late = sla(&buf, "2026-11-04T07:00:00.000Z", test_now).?;
    try testing.expectEqualStrings("breached 5h", late.text);
    try testing.expect(late.state == .breached);

    try testing.expect(sla(&buf, "", test_now) == null);
}

test "layout: title takes the leftover width" {
    var out: [8]Placed = undefined;
    const placed = layout(&out, &.{ .id, .title, .status, .priority }, &.{ 8, 0, 13, 3 }, 80);
    try testing.expectEqual(@as(usize, 4), placed.len);
    try testing.expectEqual(Placed{ .column = .id, .col = 2, .width = 8 }, placed[0]);
    try testing.expectEqual(Placed{ .column = .title, .col = 12, .width = 48 }, placed[1]);
    try testing.expectEqual(Placed{ .column = .status, .col = 62, .width = 13 }, placed[2]);
    try testing.expectEqual(Placed{ .column = .priority, .col = 77, .width = 3 }, placed[3]);
}

test "layout: too narrow drops columns from the right, never id or title" {
    var out: [8]Placed = undefined;
    // margin 2 + id 8 + title 24 + sla 11 + status 13 + gaps 6 = 64 > 55;
    // without status it's 49, which fits.
    const placed = layout(&out, &.{ .id, .title, .sla, .status }, &.{ 8, 0, 11, 13 }, 55);
    try testing.expectEqual(@as(usize, 3), placed.len);
    try testing.expectEqual(Column.sla, placed[2].column);

    const tiny = layout(&out, &.{ .title, .id, .age }, &.{ 0, 8, 3 }, 10);
    try testing.expectEqual(@as(usize, 2), tiny.len);
    try testing.expectEqual(Column.title, tiny[0].column);
    try testing.expectEqual(Column.id, tiny[1].column);
}

test "layout: without a title, columns keep their natural widths" {
    var out: [8]Placed = undefined;
    const placed = layout(&out, &.{ .id, .age }, &.{ 8, 3 }, 80);
    try testing.expectEqual(Placed{ .column = .age, .col = 12, .width = 3 }, placed[1]);
}

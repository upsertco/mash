//! Fuzzy matching for the action menu's search, like fzf: the letters you
//! type must appear in order, not necessarily side by side ("blk" finds
//! "blocked"). Matches at the start of a word and runs of letters in a row
//! rank higher, so "cb" prefers "copy-branch" to "comment-body".

const std = @import("std");

/// How well `query` matches `text`, ignoring case; higher is better. null
/// when it doesn't match. An empty query matches everything with 0.
pub fn score(query: []const u8, text: []const u8) ?i32 {
    var total: i32 = 0;
    var at: usize = 0; // next position in `text` to look from
    var last: ?usize = null; // where the previous letter matched
    for (query) |q| {
        const want = std.ascii.toLower(q);
        const i = while (at < text.len) : (at += 1) {
            if (std.ascii.toLower(text[at]) == want) break at;
        } else return null;
        total += 1;
        if (i == 0) {
            total += start_bonus;
        } else if (isSeparator(text[i - 1])) {
            total += word_bonus;
        }
        const from = if (last) |l| l + 1 else 0;
        if (last != null and i == from) {
            total += run_bonus;
        } else {
            total -= @intCast(i - from); // letters skipped over
        }
        last = i;
        at = i + 1;
    }
    return total;
}

const start_bonus = 10;
const word_bonus = 8;
const run_bonus = 6;

fn isSeparator(c: u8) bool {
    return switch (c) {
        ' ', '-', '_', '/', '.', ',', ':' => true,
        else => false,
    };
}

/// Indexes of `texts` that match `query`, best first; equal scores keep
/// their order. `texts` and the result come from the caller.
pub fn rank(arena: std.mem.Allocator, query: []const u8, texts: []const []const u8) ![]usize {
    const Hit = struct { index: usize, score: i32 };
    var hits: std.ArrayList(Hit) = .empty;
    for (texts, 0..) |t, i| {
        if (score(query, t)) |s| try hits.append(arena, .{ .index = i, .score = s });
    }
    // Insertion sort is stable, and the lists here are a few dozen long.
    std.sort.insertion(Hit, hits.items, {}, struct {
        fn better(_: void, a: Hit, b: Hit) bool {
            return a.score > b.score;
        }
    }.better);
    const out = try arena.alloc(usize, hits.items.len);
    for (hits.items, out) |h, *o| o.* = h.index;
    return out;
}

const testing = std.testing;

test "letters in order match, ignoring case and gaps" {
    try testing.expect(score("blk", "blocked") != null);
    try testing.expect(score("BLK", "blocked") != null);
    try testing.expect(score("cpb", "copy-branch") != null);
    try testing.expect(score("kbl", "blocked") == null);
    try testing.expect(score("blk", "assign") == null);
    try testing.expect(score("blocked!", "blocked") == null);
    try testing.expectEqual(@as(?i32, 0), score("", "anything"));
}

test "word starts and runs of letters rank higher" {
    // "st": status has it at the start and in a row; misrouted scatters it.
    try testing.expect(score("st", "status").? > score("st", "misrouted").?);
    // "cb": c and b both start words in copy-branch.
    try testing.expect(score("cb", "copy-branch").? > score("cb", "comment-body-x").?);
    // A run of letters beats the same letters spread out.
    try testing.expect(score("rep", "reply").? > score("rep", "react-pick").?);
}

test "rank puts the best first and keeps order on ties" {
    const texts = [_][]const u8{ "assign", "misrouted", "status", "copy-id", "copy-branch" };
    var arena: std.heap.ArenaAllocator = .init(testing.allocator);
    defer arena.deinit();
    const a = arena.allocator();

    try testing.expectEqualSlices(usize, &.{ 2, 1 }, try rank(a, "st", &texts));
    // Same score: config order.
    try testing.expectEqualSlices(usize, &.{ 3, 4 }, try rank(a, "copy", &texts));
    try testing.expectEqualSlices(usize, &.{ 0, 1, 2, 3, 4 }, try rank(a, "", &texts));
    try testing.expectEqualSlices(usize, &.{}, try rank(a, "zzz", &texts));
}

//! Writing a comment in your editor: the file ltui hands it, and what gets
//! posted from the file that comes back. Pure, so it can be tested.
//!
//! The file is your draft (empty the first time), a blank line, then a note
//! in an HTML comment saying what you're writing and, for a reply, quoting
//! the comment you're answering. Everything from the note's first line down
//! is cut before posting.

const std = @import("std");

/// The start of ltui's note. A line starting with this, and everything
/// after it, is never posted.
pub const marker = "<!-- ltui:";

/// The comment a reply answers, quoted in the note.
pub const ReplyTo = struct {
    author: []const u8,
    /// "1d ago", or "" when unknown.
    ago: []const u8,
    body: []const u8,
};

pub const Note = struct {
    identifier: []const u8,
    title: []const u8,
    reply_to: ?ReplyTo = null,
};

/// The file to edit: `draft` (what you wrote last time, or ""), then the note.
pub fn template(arena: std.mem.Allocator, draft: []const u8, note: Note) ![]const u8 {
    var out: std.Io.Writer.Allocating = .init(arena);
    const w = &out.writer;
    try w.writeAll(draft);
    try w.print("\n\n{s} everything from this line down is removed before posting.\n", .{marker});
    if (note.reply_to) |r| {
        try w.print("Reply on {s} \"", .{note.identifier});
        try writeSafe(w, note.title);
        try w.writeAll("\"\nto ");
        try writeSafe(w, r.author);
        if (r.ago.len > 0) try w.print(", {s}", .{r.ago});
        try w.writeAll(":\n\n");
        var lines = std.mem.splitScalar(u8, std.mem.trimEnd(u8, r.body, " \t\r\n"), '\n');
        while (lines.next()) |line| {
            const l = std.mem.trimEnd(u8, line, " \t\r");
            try w.writeAll(if (l.len > 0) "> " else ">");
            try writeSafe(w, l);
            try w.writeByte('\n');
        }
        try w.writeAll("\nSave an empty reply to cancel. -->\n");
    } else {
        try w.print("Comment on {s} \"", .{note.identifier});
        try writeSafe(w, note.title);
        try w.writeAll("\"\n\nSave an empty comment to cancel. -->\n");
    }
    return out.written();
}

/// `s` with every "-->" written as "-- >", so it can't end the note early.
fn writeSafe(w: *std.Io.Writer, s: []const u8) !void {
    var rest = s;
    while (std.mem.indexOf(u8, rest, "-->")) |i| {
        try w.writeAll(rest[0..i]);
        try w.writeAll("-- >");
        rest = rest[i + 3 ..];
    }
    try w.writeAll(rest);
}

/// What to post from the edited file: everything above the note, without
/// blank lines at the start or whitespace at the end. "" means don't post.
pub fn extract(text: []const u8) []const u8 {
    var end = text.len;
    var line: usize = 0;
    while (line < text.len) {
        if (std.mem.startsWith(u8, text[line..], marker)) {
            end = line;
            break;
        }
        line = (std.mem.indexOfScalarPos(u8, text, line, '\n') orelse break) + 1;
    }
    const body = std.mem.trimEnd(u8, text[0..end], " \t\r\n");
    // Drop leading blank lines, but keep the first line's indentation.
    var start: usize = 0;
    for (body, 0..) |c, i| switch (c) {
        '\n' => start = i + 1,
        ' ', '\t', '\r' => {},
        else => break,
    };
    return body[start..];
}

const testing = std.testing;

test "a new comment starts empty, with the note under it" {
    var arena: std.heap.ArenaAllocator = .init(testing.allocator);
    defer arena.deinit();
    const t = try template(arena.allocator(), "", .{ .identifier = "PMS-1", .title = "Rooms not syncing" });
    try testing.expectEqualStrings(
        \\
        \\
        \\<!-- ltui: everything from this line down is removed before posting.
        \\Comment on PMS-1 "Rooms not syncing"
        \\
        \\Save an empty comment to cancel. -->
        \\
    , t);
    try testing.expectEqualStrings("", extract(t));
}

test "a reply quotes the comment it answers, and can't be cut short by -->" {
    var arena: std.heap.ArenaAllocator = .init(testing.allocator);
    defer arena.deinit();
    const t = try template(arena.allocator(), "", .{
        .identifier = "PMS-1",
        .title = "Rooms not syncing",
        .reply_to = .{ .author = "ann", .ago = "1d ago", .body = "First line\n\nsee a --> b\n" },
    });
    try testing.expectEqualStrings(
        \\
        \\
        \\<!-- ltui: everything from this line down is removed before posting.
        \\Reply on PMS-1 "Rooms not syncing"
        \\to ann, 1d ago:
        \\
        \\> First line
        \\>
        \\> see a -- > b
        \\
        \\Save an empty reply to cancel. -->
        \\
    , t);
    // Only the last line closes the HTML comment.
    try testing.expectEqual(@as(usize, 1), std.mem.count(u8, t, "-->"));
}

test "what you wrote comes back without the note, and a draft survives a round trip" {
    var arena: std.heap.ArenaAllocator = .init(testing.allocator);
    defer arena.deinit();
    const draft = "Checked in Opera:\n\n  - room 321\n  - room 402";
    const t = try template(arena.allocator(), draft, .{ .identifier = "PMS-1", .title = "x" });
    try testing.expectEqualStrings(draft, extract(t));
    // Typed above the note with blank lines around it.
    try testing.expectEqualStrings("Hello\n\nworld", extract("\n\nHello\n\nworld\n\n\n" ++ marker ++ " note\nmore -->\n"));
}

test "without the note, the whole file is the comment; a marker mid-line doesn't count" {
    try testing.expectEqualStrings("just text", extract("just text\n"));
    try testing.expectEqualStrings("see " ++ marker ++ " here", extract("see " ++ marker ++ " here\n"));
    try testing.expectEqualStrings("", extract("  \n\t\n"));
}

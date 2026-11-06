//! The `/` filter: one case-insensitive text match against what a row shows.

const std = @import("std");
const Issue = @import("model.zig").Issue;

pub fn matches(issue: Issue, query: []const u8) bool {
    const q = std.mem.trim(u8, query, " ");
    if (q.len == 0) return true;
    const haystacks = [_][]const u8{ issue.identifier, issue.title, issue.status, issue.project };
    for (haystacks) |h| {
        if (containsIgnoreCase(h, q)) return true;
    }
    return false;
}

pub fn containsIgnoreCase(haystack: []const u8, needle: []const u8) bool {
    if (needle.len > haystack.len) return false;
    for (0..haystack.len - needle.len + 1) |i| {
        if (std.ascii.startsWithIgnoreCase(haystack[i..], needle)) return true;
    }
    return false;
}

test matches {
    const issue: Issue = .{
        .uuid = "u",
        .identifier = "PMS-10042",
        .title = "UDF mapping for OHIP",
        .url = "",
        .branch = "",
        .team = "PMS",
        .project = "OHIP Migration",
        .status = "In Progress",
        .state_type = .started,
    };
    try std.testing.expect(matches(issue, ""));
    try std.testing.expect(matches(issue, "pms-100"));
    try std.testing.expect(matches(issue, "udf"));
    try std.testing.expect(matches(issue, "in prog"));
    try std.testing.expect(matches(issue, "migration"));
    try std.testing.expect(!matches(issue, "mews"));
}

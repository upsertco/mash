//! Turning an action's command template plus an issue into something to run.
//! Running it lives in app.zig; this file is pure so it can be tested.

const std = @import("std");
const model = @import("model.zig");
const Issue = model.Issue;

pub const Action = struct {
    name: []const u8,
    /// A single character, e.g. "w".
    key: []const u8,
    command: []const u8,
};

/// Placeholder names usable as `{{name}}`, paired with the env var each one
/// is also exported as.
pub const fields = [_]struct { name: []const u8, env: []const u8 }{
    .{ .name = "id", .env = "LINEAR_ISSUE_ID" },
    .{ .name = "uuid", .env = "LINEAR_ISSUE_UUID" },
    .{ .name = "title", .env = "LINEAR_ISSUE_TITLE" },
    .{ .name = "branch", .env = "LINEAR_ISSUE_BRANCH" },
    .{ .name = "url", .env = "LINEAR_ISSUE_URL" },
    .{ .name = "team", .env = "LINEAR_ISSUE_TEAM" },
    .{ .name = "project", .env = "LINEAR_ISSUE_PROJECT" },
    .{ .name = "status", .env = "LINEAR_ISSUE_STATUS" },
};

pub fn fieldValue(issue: Issue, name: []const u8) ?[]const u8 {
    const map = .{
        .{ "id", "identifier" },
        .{ "uuid", "uuid" },
        .{ "title", "title" },
        .{ "branch", "branch" },
        .{ "url", "url" },
        .{ "team", "team" },
        .{ "project", "project" },
        .{ "status", "status" },
    };
    // `inline for` unrolls at compile time, so `@field` can use each entry's
    // field name as a compile-time-known string.
    inline for (map) |pair| {
        if (std.mem.eql(u8, name, pair[0])) return @field(issue, pair[1]);
    }
    return null;
}

/// Wrap `s` in single quotes for /bin/sh. Inside single quotes nothing is
/// special except `'` itself, which becomes `'\''` (close, escaped quote, reopen).
pub fn shellQuote(writer: *std.Io.Writer, s: []const u8) std.Io.Writer.Error!void {
    try writer.writeByte('\'');
    for (s) |c| {
        if (c == '\'') try writer.writeAll("'\\''") else try writer.writeByte(c);
    }
    try writer.writeByte('\'');
}

pub const RenderError = error{ UnknownPlaceholder, UnclosedPlaceholder } || std.Io.Writer.Error;

/// Write `template` to `writer` with each `{{name}}` replaced by the issue's
/// shell-quoted value.
pub fn render(writer: *std.Io.Writer, template: []const u8, issue: Issue) RenderError!void {
    var rest = template;
    while (std.mem.indexOf(u8, rest, "{{")) |start| {
        try writer.writeAll(rest[0..start]);
        const after = rest[start + 2 ..];
        const end = std.mem.indexOf(u8, after, "}}") orelse return error.UnclosedPlaceholder;
        const name = std.mem.trim(u8, after[0..end], " ");
        const value = fieldValue(issue, name) orelse return error.UnknownPlaceholder;
        try shellQuote(writer, value);
        rest = after[end + 2 ..];
    }
    try writer.writeAll(rest);
}

/// Render into a freshly allocated string owned by the caller.
pub fn renderAlloc(gpa: std.mem.Allocator, template: []const u8, issue: Issue) (RenderError || error{OutOfMemory})![]u8 {
    var out: std.Io.Writer.Allocating = .init(gpa);
    errdefer out.deinit();
    render(&out.writer, template, issue) catch |err| switch (err) {
        error.WriteFailed => return error.OutOfMemory,
        else => |e| return e,
    };
    return out.toOwnedSlice();
}

/// Check a template without an issue: returns the first bad placeholder name,
/// "{{" if one is never closed, or null when the template is fine.
pub fn findBadPlaceholder(template: []const u8) ?[]const u8 {
    var rest = template;
    while (std.mem.indexOf(u8, rest, "{{")) |start| {
        const after = rest[start + 2 ..];
        const end = std.mem.indexOf(u8, after, "}}") orelse return "{{";
        const name = std.mem.trim(u8, after[0..end], " ");
        const known = for (fields) |f| {
            if (std.mem.eql(u8, f.name, name)) break true;
        } else false;
        if (!known) return name;
        rest = after[end + 2 ..];
    }
    return null;
}

/// Add LINEAR_ISSUE_* variables for `issue` to `env`.
pub fn putIssueEnv(env: *std.process.Environ.Map, issue: Issue) !void {
    for (fields) |f| {
        try env.put(f.env, fieldValue(issue, f.name).?);
    }
}

// ---------------------------------------------------------------- tests

const testing = std.testing;

const sample: Issue = .{
    .uuid = "u-1",
    .identifier = "PMS-1",
    .title = "Don't break $HOME `now`",
    .url = "https://linear.app/x/issue/PMS-1",
    .branch = "drew/pms-1-fix",
    .team = "PMS",
    .status = "In Progress",
    .state_type = .started,
};

test "render substitutes and shell-quotes placeholders" {
    const out = try renderAlloc(testing.allocator, "git switch {{branch}} && echo {{ title }}", sample);
    defer testing.allocator.free(out);
    try testing.expectEqualStrings(
        "git switch 'drew/pms-1-fix' && echo 'Don'\\''t break $HOME `now`'",
        out,
    );
}

test "render passes through text with no placeholders" {
    const out = try renderAlloc(testing.allocator, "echo hi", sample);
    defer testing.allocator.free(out);
    try testing.expectEqualStrings("echo hi", out);
}

test "render rejects unknown and unclosed placeholders" {
    try testing.expectError(error.UnknownPlaceholder, renderAlloc(testing.allocator, "{{nope}}", sample));
    try testing.expectError(error.UnclosedPlaceholder, renderAlloc(testing.allocator, "echo {{id", sample));
}

test "findBadPlaceholder" {
    try testing.expectEqual(@as(?[]const u8, null), findBadPlaceholder("open {{url}} {{id}}"));
    try testing.expectEqualStrings("nope", findBadPlaceholder("{{id}} {{nope}}").?);
    try testing.expectEqualStrings("{{", findBadPlaceholder("echo {{id").?);
}

test "putIssueEnv exports every field" {
    var env: std.process.Environ.Map = .init(testing.allocator);
    defer env.deinit();
    try putIssueEnv(&env, sample);
    try testing.expectEqualStrings("PMS-1", env.get("LINEAR_ISSUE_ID").?);
    try testing.expectEqualStrings("drew/pms-1-fix", env.get("LINEAR_ISSUE_BRANCH").?);
    try testing.expectEqualStrings("", env.get("LINEAR_ISSUE_PROJECT").?);
}

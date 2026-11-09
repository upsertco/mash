//! Turning an action's command template plus an issue into something to run.
//! Running it lives in app.zig; this file is pure so it can be tested.

const std = @import("std");
const model = @import("model.zig");
const Issue = model.Issue;

/// A field the user is asked to pick when the action runs.
pub const Ask = enum { status, team, labels, assignee };

pub const Priority = enum { none, urgent, high, medium, low };

/// Linear's numeric priority for `p`.
pub fn linearValue(p: Priority) u8 {
    return switch (p) {
        .none => 0,
        .urgent => 1,
        .high => 2,
        .medium => 3,
        .low => 4,
    };
}

/// One thing an action does: change the issue in Linear, or run a command.
pub const Step = union(enum) {
    status: []const u8,
    team: []const u8,
    add_labels: []const []const u8,
    remove_labels: []const []const u8,
    /// "me" or a person's name.
    assign: []const u8,
    unassign,
    priority: Priority,
    /// A command template, rendered like `Action.command`.
    run: []const u8,
    ask: Ask,

    /// Whether this step changes the issue in Linear (everything but `run`).
    fn isLinear(self: Step) bool {
        return self != .run;
    }
};

pub const Action = struct {
    /// What the action is called, in the menu and in keybindings:
    /// lowercase words joined by dashes ("copy-branch").
    slug: []const u8,
    steps: []const Step = &.{},
    /// Legacy form: the same as a single `.{ .run = command }` step.
    command: []const u8 = "",
    /// null means ask for confirmation exactly when a step changes Linear.
    confirm: ?bool = null,

    /// The steps to run: `steps`, or the legacy command as one `run` step.
    /// `buf` holds that step and must outlive the returned slice.
    pub fn allSteps(self: Action, buf: *[1]Step) []const Step {
        if (self.steps.len > 0) return self.steps;
        if (self.command.len == 0) return buf[0..0];
        buf[0] = .{ .run = self.command };
        return buf[0..1];
    }

    pub fn hasLinearStep(self: Action) bool {
        for (self.steps) |s| if (s.isLinear()) return true;
        return false;
    }

    pub fn confirms(self: Action) bool {
        return self.confirm orelse self.hasLinearStep();
    }
};

/// One-line summary of `steps` for the action menu, allocated in `arena`.
pub fn describe(arena: std.mem.Allocator, steps: []const Step) ![]const u8 {
    var out: std.Io.Writer.Allocating = .init(arena);
    for (steps, 0..) |s, i| {
        if (i > 0) try out.writer.writeAll(", ");
        switch (s) {
            .status => |v| try out.writer.print("→ {s}", .{v}),
            .team => |v| try out.writer.print("team → {s}", .{v}),
            .assign => |v| try out.writer.print("assign → {s}", .{v}),
            .add_labels => |ls| try writeLabels(&out.writer, "+ ", ls),
            .remove_labels => |ls| try writeLabels(&out.writer, "− ", ls),
            .unassign => try out.writer.writeAll("unassign"),
            .priority => |p| try out.writer.print("priority {s}", .{@tagName(p)}),
            .run => |c| try out.writer.writeAll(c),
            .ask => |a| try out.writer.print("{s}…", .{@tagName(a)}),
        }
    }
    return out.toOwnedSlice();
}

fn writeLabels(w: *std.Io.Writer, sign: []const u8, labels: []const []const u8) !void {
    for (labels, 0..) |l, i| {
        if (i > 0) try w.writeAll(", ");
        try w.print("{s}{s}", .{ sign, l });
    }
}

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

test "a legacy command is one run step" {
    var buf: [1]Step = undefined;
    const a: Action = .{ .slug = "t", .command = "echo {{id}}" };
    const steps = a.allSteps(&buf);
    try testing.expectEqual(@as(usize, 1), steps.len);
    try testing.expectEqualStrings("echo {{id}}", steps[0].run);
    try testing.expect(!a.hasLinearStep());
    try testing.expect(!a.confirms());
}

test "confirm follows Linear steps unless set" {
    const steps = [_]Step{.{ .status = "Blocked" }};
    const a: Action = .{ .slug = "t", .steps = &steps };
    try testing.expect(a.confirms());
    const b: Action = .{ .slug = "t", .steps = &steps, .confirm = false };
    try testing.expect(!b.confirms());
}

test "describe names each step" {
    var arena: std.heap.ArenaAllocator = .init(testing.allocator);
    defer arena.deinit();
    const a = arena.allocator();
    try testing.expectEqualStrings("team…, + Misrouted", try describe(a, &.{
        .{ .ask = .team }, .{ .add_labels = &.{"Misrouted"} },
    }));
    try testing.expectEqualStrings("→ Blocked, + Blocked: Other", try describe(a, &.{
        .{ .status = "Blocked" }, .{ .add_labels = &.{"Blocked: Other"} },
    }));
    // A team move and a status read differently.
    try testing.expectEqualStrings("team → INT, → Triage", try describe(a, &.{
        .{ .team = "INT" }, .{ .status = "Triage" },
    }));
    try testing.expectEqualStrings("assign → me", try describe(a, &.{.{ .assign = "me" }}));
    try testing.expectEqualStrings("assign → Ada Lovelace", try describe(a, &.{.{ .assign = "Ada Lovelace" }}));
    try testing.expectEqualStrings("rex do start_triage", try describe(a, &.{.{ .run = "rex do start_triage" }}));
    try testing.expectEqualStrings("unassign", try describe(a, &.{.unassign}));
    try testing.expectEqualStrings("priority high", try describe(a, &.{.{ .priority = .high }}));
    try testing.expectEqualStrings("− Bug", try describe(a, &.{.{ .remove_labels = &.{"Bug"} }}));
}

test "priority maps to Linear's numbers" {
    try testing.expectEqual(@as(u8, 0), linearValue(.none));
    try testing.expectEqual(@as(u8, 4), linearValue(.low));
}

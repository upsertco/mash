//! Loading and validating ~/.config/linear-tui/config.zon.

const std = @import("std");
const Action = @import("action.zig").Action;
const action = @import("action.zig");
const SortBy = @import("model.zig").SortBy;
const Column = @import("model.zig").Column;
const emoji = @import("emoji.zig");
const keys = @import("keys.zig");

/// The shape of config.zon. Every field has a default, so an empty `.{}`
/// (or no file at all) is a valid config.
pub const File = struct {
    /// Show the "My Issues" tab first.
    show_my_issues: bool = true,
    /// Your own actions. They are added to the built-in ones; giving one a
    /// default action's slug replaces that action.
    actions: []const ActionEntry = &.{},
    /// Slugs of default actions to turn off ("open", "copy-id", "copy-branch").
    disable_defaults: []const []const u8 = &.{},
    /// Keys that run an action straight from the list, added to the default
    /// ones. A key that is already bound replaces that binding.
    keybindings: []const keys.Binding = &.{},
    /// Keys whose default binding to drop.
    unbind: []const []const u8 = &.{},
    /// Extra tabs that aren't Linear favorites.
    tabs: []const TabEntry = &.{},
    /// Tab names (or ids) to put first, in this order. Unlisted tabs follow.
    order: []const []const u8 = &.{},
    /// Tab names (or ids) to hide.
    hide: []const []const u8 = &.{},
    /// Starting sort for particular tabs. Project tabs otherwise start
    /// grouped by milestone; everything else in Linear's order.
    sort: []const SortRule = &.{},
    /// Which columns particular tabs show, left to right. A rule for tab
    /// "*" sets the default for every tab; a rule naming a tab wins over it.
    columns: []const ColumnRule = &.{},
    /// Seconds between background refreshes of the tab you're looking at.
    /// Switching tabs or pressing `r` refreshes now and restarts the wait.
    /// 0 turns background refresh off.
    refresh_seconds: u32 = 120,
    /// Open the preview pane when ltui starts. Off by default; `p` opens
    /// and closes it either way.
    show_preview: bool = false,
    /// The emoji offered when you react to a comment (`e`), in order; up to
    /// nine, picked with 1-9. A name ("+1", "tada") or the emoji itself.
    reactions: []const []const u8 = &emoji.defaults,
};

pub const SortRule = struct {
    /// Tab name or id.
    tab: []const u8,
    /// .linear, .sla, .milestone, .priority or .updated
    by: SortBy,
};

pub const ColumnRule = struct {
    /// Tab name or id, or "*" for every tab.
    tab: []const u8,
    /// e.g. .{ .id, .title, .sla, .age, .status, .priority }
    show: []const Column,
};

pub const TabEntry = struct {
    /// A custom view id, slug, or URL.
    view: ?[]const u8 = null,
    /// A project id, slug, or URL.
    project: ?[]const u8 = null,
    /// Label to show instead of the view/project name.
    label: ?[]const u8 = null,
};

pub const Config = struct {
    file: File,
    /// Built-in and user actions merged; user actions first.
    actions: []const Action,
    /// The global keybindings: the defaults with `File.unbind` and
    /// `File.keybindings` applied.
    bindings: []const Bound,
    /// `File.reactions`, as Linear's names plus how they look.
    reactions: []const emoji.Emoji,
};

/// A global key bound to the name of an action.
pub const Bound = struct { key: keys.Key, action: []const u8 };

/// The slugs of the actions ltui implements itself. They can't be
/// redefined, but they can be bound to keys or unbound.
pub const builtin_actions = [_][]const u8{ "assign", "status", "comment", "reply", "react" };

/// Actions you get unless you replace them (same slug) or turn them off.
pub const default_actions = [_]Action{
    .{ .slug = "open", .command = "open {{url}}" },
    .{ .slug = "copy-id", .command = "printf %s {{id}} | pbcopy" },
    .{ .slug = "copy-branch", .command = "printf %s {{branch}} | pbcopy" },
};

/// An action as written in config.zon. `.name` and `.key` are from before
/// slugs; they're only here so config can say what to write instead.
pub const ActionEntry = struct {
    slug: []const u8 = "",
    steps: []const action.Step = &.{},
    command: []const u8 = "",
    confirm: ?bool = null,
    name: ?[]const u8 = null,
    key: ?[]const u8 = null,

    fn toAction(self: ActionEntry) Action {
        return .{ .slug = self.slug, .steps = self.steps, .command = self.command, .confirm = self.confirm };
    }
};

/// Shorter waits risk Linear's API rate limit.
pub const min_refresh_seconds = 15;

/// One per number key.
pub const max_reactions = 9;

pub const Result = union(enum) {
    ok: Config,
    /// A human-readable message describing what's wrong.
    err: []const u8,
};

/// Parse and validate config source. All memory (including the error
/// message) comes from `arena`.
pub fn parse(arena: std.mem.Allocator, gpa: std.mem.Allocator, source: [:0]const u8, path: []const u8) error{OutOfMemory}!Result {
    var diag: std.zon.parse.Diagnostics = undefined;
    const file = std.zon.parse.fromSlice(File, .{
        .gpa = gpa,
        .arena = arena,
        .source = source,
        .diagnostics = &diag,
    }) catch |err| switch (err) {
        error.OutOfMemory => return error.OutOfMemory,
        error.ParseZon => return .{ .err = try std.fmt.allocPrint(arena, "{f}", .{diag.fmt(path)}) },
    };
    return validate(arena, file);
}

fn fail(arena: std.mem.Allocator, comptime fmt: []const u8, args: anytype) error{OutOfMemory}!Result {
    return .{ .err = try std.fmt.allocPrint(arena, fmt, args) };
}

fn isDisabled(file: File, name: []const u8) bool {
    for (file.disable_defaults) |d| if (std.mem.eql(u8, d, name)) return true;
    return false;
}

/// Why `a` is not a valid action, or null. Messages name the action.
fn checkAction(arena: std.mem.Allocator, a: ActionEntry) error{OutOfMemory}!?Result {
    // From before slugs: say what to write now.
    if (a.name != null or a.key != null) {
        const was = a.name orelse a.slug;
        return try fail(arena, "action \"{s}\": actions no longer have .name or .key; write .slug = \"{s}\" and bind a key in .keybindings", .{ was, was });
    }
    if (!isSlug(a.slug))
        return try fail(arena, "action slug \"{s}\": use lowercase letters, digits and dashes, like \"copy-branch\"", .{a.slug});
    for (builtin_actions) |b| if (std.mem.eql(u8, b, a.slug))
        return try fail(arena, "action \"{s}\": that's a built-in action; pick another slug", .{a.slug});
    if (a.steps.len == 0 and a.command.len == 0)
        return try fail(arena, "action \"{s}\" needs .steps or .command", .{a.slug});
    if (a.steps.len > 0 and a.command.len > 0)
        return try fail(arena, "action \"{s}\": use .steps or .command, not both", .{a.slug});
    if (try checkTemplate(arena, a.slug, a.command)) |r| return r;
    for (a.steps) |step| switch (step) {
        .run => |c| if (try checkTemplate(arena, a.slug, c)) |r| return r,
        .status, .team, .assign => |v| if (std.mem.trim(u8, v, " \t").len == 0)
            return try fail(arena, "action \"{s}\": .{s} has an empty name", .{ a.slug, @tagName(step) }),
        .add_labels, .remove_labels => |ls| {
            if (ls.len == 0)
                return try fail(arena, "action \"{s}\": .{s} needs at least one label", .{ a.slug, @tagName(step) });
            for (ls) |l| if (std.mem.trim(u8, l, " \t").len == 0)
                return try fail(arena, "action \"{s}\": .{s} has an empty name", .{ a.slug, @tagName(step) });
        },
        .unassign, .priority, .ask => {},
    };
    return null;
}

/// Lowercase letters, digits and dashes, starting with a letter or digit.
fn isSlug(s: []const u8) bool {
    if (s.len == 0 or s[0] == '-') return false;
    for (s) |c| switch (c) {
        'a'...'z', '0'...'9', '-' => {},
        else => return false,
    };
    return true;
}

fn checkTemplate(arena: std.mem.Allocator, name: []const u8, template: []const u8) error{OutOfMemory}!?Result {
    const bad = action.findBadPlaceholder(template) orelse return null;
    if (std.mem.eql(u8, bad, "{{"))
        return try fail(arena, "action \"{s}\": a \"{{{{\" is never closed with \"}}}}\"", .{name});
    return try fail(arena, "action \"{s}\": unknown placeholder {{{{{s}}}}}", .{ name, bad });
}

fn validate(arena: std.mem.Allocator, file: File) error{OutOfMemory}!Result {
    for (file.actions, 0..) |a, i| {
        if (try checkAction(arena, a)) |r| return r;
        for (file.actions[0..i]) |prev| {
            if (std.mem.eql(u8, prev.slug, a.slug))
                return fail(arena, "two actions have the slug \"{s}\"", .{a.slug});
        }
    }
    for (file.disable_defaults) |slug| {
        const known = for (default_actions) |d| {
            if (std.mem.eql(u8, d.slug, slug)) break true;
        } else false;
        if (!known) return fail(arena, "disable_defaults: no default action \"{s}\"", .{slug});
    }
    for (file.tabs) |t| {
        if ((t.view == null) == (t.project == null))
            return fail(arena, "tabs: each entry needs exactly one of .view or .project", .{});
    }
    for (file.columns) |rule| {
        if (rule.show.len == 0)
            return fail(arena, "columns for \"{s}\": .show needs at least one column", .{rule.tab});
        for (rule.show, 0..) |c, i| {
            if (std.mem.indexOfScalar(Column, rule.show[0..i], c) != null)
                return fail(arena, "columns for \"{s}\": .{s} is listed twice", .{ rule.tab, @tagName(c) });
        }
    }
    if (file.reactions.len > max_reactions)
        return fail(arena, "reactions: at most {d} (one per number key), got {d}", .{ max_reactions, file.reactions.len });
    const reactions = try arena.alloc(emoji.Emoji, file.reactions.len);
    for (file.reactions, reactions, 0..) |s, *out, i| {
        out.* = emoji.fromConfig(s) orelse
            return fail(arena, "reactions: don't know \"{s}\"; use a name like \"+1\" or \"tada\", or the emoji itself", .{s});
        for (reactions[0..i]) |prev| {
            if (std.mem.eql(u8, prev.name, out.name))
                return fail(arena, "reactions: {s} is listed twice", .{out.glyph});
        }
    }
    if (file.refresh_seconds != 0 and file.refresh_seconds < min_refresh_seconds)
        return fail(arena, "refresh_seconds: use 0 (off) or at least {d}, got {d}", .{ min_refresh_seconds, file.refresh_seconds });

    // Merge: user actions, then defaults that aren't disabled or replaced
    // by a user action with the same slug.
    var merged: std.ArrayList(Action) = .empty;
    for (file.actions) |a| try merged.append(arena, a.toAction());
    for (default_actions) |d| {
        const replaced = for (file.actions) |a| {
            if (std.mem.eql(u8, a.slug, d.slug)) break true;
        } else false;
        if (!isDisabled(file, d.slug) and !replaced) try merged.append(arena, d);
    }

    const bindings = switch (try mergeBindings(arena, file, merged.items)) {
        .ok => |b| b,
        .err => |msg| return .{ .err = msg },
    };
    return .{ .ok = .{ .file = file, .actions = merged.items, .bindings = bindings, .reactions = reactions } };
}

const BindingsResult = union(enum) { ok: []const Bound, err: []const u8 };

fn isAction(actions: []const Action, slug: []const u8) bool {
    for (actions) |a| if (std.mem.eql(u8, a.slug, slug)) return true;
    for (builtin_actions) |b| if (std.mem.eql(u8, b, slug)) return true;
    return false;
}

fn indexOfKey(bound: []const Bound, k: keys.Key) ?usize {
    for (bound, 0..) |b, i| if (std.meta.eql(b.key, k)) return i;
    return null;
}

/// The default bindings minus `unbind`, plus `keybindings`, which win over
/// a default on the same key.
fn mergeBindings(arena: std.mem.Allocator, file: File, actions: []const Action) error{OutOfMemory}!BindingsResult {
    var out: std.ArrayList(Bound) = .empty;
    for (keys.default_bindings) |d| {
        try out.append(arena, .{ .key = keys.parse(d.key).?, .action = d.action });
    }
    for (file.unbind) |name| {
        const at = if (keys.parse(name)) |k| indexOfKey(out.items, k) else null;
        const i = at orelse
            return .{ .err = try std.fmt.allocPrint(arena, "unbind: \"{s}\" has no default binding", .{name}) };
        _ = out.orderedRemove(i);
    }
    var n_defaults = out.items.len;
    for (file.keybindings, 0..) |kb, i| {
        const k = keys.parse(kb.key) orelse
            return .{ .err = try std.fmt.allocPrint(arena, "keybinding \"{s}\": not a key (use one character, or ctrl+ and one letter)", .{kb.key}) };
        if (keys.isFixed(k))
            return .{ .err = try std.fmt.allocPrint(arena, "keybinding \"{s}\": {s} is one of ltui's own keys", .{ kb.key, kb.key }) };
        if (!isAction(actions, kb.action))
            return .{ .err = try std.fmt.allocPrint(arena, "keybinding \"{s}\": no action \"{s}\"", .{ kb.key, kb.action }) };
        for (file.keybindings[0..i]) |prev| {
            if (keys.parse(prev.key)) |pk| if (std.meta.eql(pk, k))
                return .{ .err = try std.fmt.allocPrint(arena, "two keybindings for \"{s}\"", .{kb.key}) };
        }
        if (indexOfKey(out.items[0..n_defaults], k)) |at| {
            _ = out.orderedRemove(at);
            n_defaults -= 1;
        }
        try out.append(arena, .{ .key = k, .action = kb.action });
    }
    return .{ .ok = out.items };
}

/// `$XDG_CONFIG_HOME/linear-tui/config.zon`, falling back to `~/.config/...`.
pub fn defaultPath(arena: std.mem.Allocator, env: *const std.process.Environ.Map) error{ OutOfMemory, NoHome }![]const u8 {
    if (env.get("XDG_CONFIG_HOME")) |x| if (x.len > 0)
        return std.fs.path.join(arena, &.{ x, "linear-tui", "config.zon" });
    const home = env.get("HOME") orelse return error.NoHome;
    return std.fs.path.join(arena, &.{ home, ".config", "linear-tui", "config.zon" });
}

/// Read and parse the config at `path`. A missing file gives the defaults.
pub fn load(arena: std.mem.Allocator, gpa: std.mem.Allocator, io: std.Io, path: []const u8) !Result {
    const source = std.Io.Dir.cwd().readFileAllocOptions(io, path, arena, .limited(1 << 20), .of(u8), 0) catch |err| switch (err) {
        error.FileNotFound => return parse(arena, gpa, ".{}", path),
        else => return err,
    };
    return parse(arena, gpa, source, path);
}

/// Accept a bare id/slug or a Linear URL and return the id/slug part.
/// e.g. ".../view/unblocked-triage-694d0489ca85" -> "694d0489ca85".
pub fn extractId(s: []const u8) []const u8 {
    if (std.mem.indexOf(u8, s, "linear.app/") == null) return s;
    var it = std.mem.splitScalar(u8, s, '/');
    while (it.next()) |seg| {
        if (std.mem.eql(u8, seg, "view") or std.mem.eql(u8, seg, "project")) {
            const name_and_slug = it.next() orelse return s;
            const dash = std.mem.lastIndexOfScalar(u8, name_and_slug, '-') orelse return name_and_slug;
            return name_and_slug[dash + 1 ..];
        }
    }
    return s;
}

// ---------------------------------------------------------------- tests

const testing = std.testing;

fn parseTest(arena: *std.heap.ArenaAllocator, src: [:0]const u8) !Result {
    return parse(arena.allocator(), testing.allocator, src, "config.zon");
}

test "empty config gives built-in actions" {
    var arena: std.heap.ArenaAllocator = .init(testing.allocator);
    defer arena.deinit();
    const cfg = (try parseTest(&arena, ".{}")).ok;
    try testing.expect(cfg.file.show_my_issues);
    try testing.expectEqual(@as(usize, 3), cfg.actions.len);
}

fn expectErr(arena: *std.heap.ArenaAllocator, src: [:0]const u8, want: []const u8) !void {
    const r = try parseTest(arena, src);
    if (r == .ok) return error.TestExpectedError;
    if (std.mem.indexOf(u8, r.err, want) == null) {
        std.debug.print("wanted \"{s}\" in: {s}\n", .{ want, r.err });
        return error.TestUnexpectedResult;
    }
}

test "steps parse; a legacy command still works" {
    var arena: std.heap.ArenaAllocator = .init(testing.allocator);
    defer arena.deinit();
    const cfg = (try parseTest(&arena,
        \\.{ .actions = .{
        \\    .{ .slug = "misrouted", .steps = .{ .{ .ask = .team }, .{ .add_labels = .{"Misrouted"} } } },
        \\    .{ .slug = "legacy", .command = "true" },
        \\} }
    )).ok;
    try testing.expectEqual(@as(usize, 5), cfg.actions.len);
    try testing.expectEqual(@as(usize, 2), cfg.actions[0].steps.len);
}

test "an action needs steps or a command, not both" {
    var arena: std.heap.ArenaAllocator = .init(testing.allocator);
    defer arena.deinit();
    try expectErr(&arena, ".{ .actions = .{ .{ .slug = \"x\" } } }", "action \"x\" needs .steps or .command");
    try expectErr(&arena, ".{ .actions = .{ .{ .slug = \"x\", .command = \"true\", .steps = .{.unassign} } } }", "action \"x\": use .steps or .command, not both");
}

test "default actions are replaced by slug" {
    var arena: std.heap.ArenaAllocator = .init(testing.allocator);
    defer arena.deinit();
    const cfg = (try parseTest(&arena, ".{ .actions = .{ .{ .slug = \"open\", .command = \"open -a Safari {{url}}\" } } }")).ok;
    try testing.expectEqual(@as(usize, 3), cfg.actions.len);
    try testing.expectEqualStrings("open -a Safari {{url}}", cfg.actions[0].command);
    // Any other slug is just another action.
    const more = (try parseTest(&arena, ".{ .actions = .{ .{ .slug = \"browser\", .command = \"true\" } } }")).ok;
    try testing.expectEqual(@as(usize, 4), more.actions.len);
}

test "user actions merge with built-ins; disable works" {
    var arena: std.heap.ArenaAllocator = .init(testing.allocator);
    defer arena.deinit();
    const cfg = (try parseTest(&arena,
        \\.{
        \\    // comments are allowed
        \\    .actions = .{
        \\        .{ .slug = "worktree", .command = "wt switch --create {{branch}}" },
        \\    },
        \\    .disable_defaults = .{"copy-branch"},
        \\}
    )).ok;
    try testing.expectEqual(@as(usize, 3), cfg.actions.len);
    try testing.expectEqualStrings("worktree", cfg.actions[0].slug);
    try testing.expectEqualStrings("open", cfg.actions[1].slug);
    try testing.expectEqualStrings("copy-id", cfg.actions[2].slug);
}

test "slugs: built-in ones are taken, the shape is checked, each is used once" {
    var arena: std.heap.ArenaAllocator = .init(testing.allocator);
    defer arena.deinit();
    try expectErr(&arena, ".{ .actions = .{ .{ .slug = \"assign\", .command = \"true\" } } }", "action \"assign\": that's a built-in action; pick another slug");
    try expectErr(&arena, ".{ .actions = .{ .{ .slug = \"Copy Branch\", .command = \"true\" } } }", "action slug \"Copy Branch\": use lowercase letters, digits and dashes");
    try expectErr(&arena, ".{ .actions = .{ .{ .slug = \"-x\", .command = \"true\" } } }", "action slug \"-x\"");
    try expectErr(&arena, ".{ .actions = .{ .{ .command = \"true\" } } }", "action slug \"\"");
    try expectErr(&arena,
        \\.{ .actions = .{
        \\    .{ .slug = "x", .command = "true" },
        \\    .{ .slug = "x", .command = "false" },
        \\} }
    , "two actions have the slug \"x\"");
    const ok = (try parseTest(&arena, ".{ .actions = .{ .{ .slug = \"start-2\", .command = \"true\" } } }")).ok;
    try testing.expectEqualStrings("start-2", ok.actions[0].slug);
}

test "actions written with .name and .key say what to write now" {
    var arena: std.heap.ArenaAllocator = .init(testing.allocator);
    defer arena.deinit();
    try expectErr(&arena, ".{ .actions = .{ .{ .name = \"triage\", .key = \"t\", .command = \"true\" } } }", "action \"triage\": actions no longer have .name or .key; write .slug = \"triage\" and bind a key in .keybindings");
    try expectErr(&arena, ".{ .actions = .{ .{ .slug = \"triage\", .key = \"t\", .command = \"true\" } } }", "actions no longer have .name or .key");
}

test "bad placeholders, tabs and disabled defaults are rejected" {
    var arena: std.heap.ArenaAllocator = .init(testing.allocator);
    defer arena.deinit();
    try expectErr(&arena, ".{ .actions = .{ .{ .slug = \"a\", .command = \"echo {{nope}}\" } } }", "unknown placeholder {{nope}}");
    try expectErr(&arena, ".{ .tabs = .{ .{ .label = \"x\" } } }", "exactly one of");
    try expectErr(&arena, ".{ .disable_defaults = .{\"nope\"} }", "no default action \"nope\"");
}

test "bad steps are caught" {
    var arena: std.heap.ArenaAllocator = .init(testing.allocator);
    defer arena.deinit();
    try expectErr(&arena, ".{ .actions = .{ .{ .slug = \"x\", .steps = .{.{ .run = \"echo {{nope}}\" }} } } }", "unknown placeholder {{nope}}");
    try expectErr(&arena, ".{ .actions = .{ .{ .slug = \"x\", .steps = .{.{ .add_labels = .{} }} } } }", "add_labels needs at least one label");
    try expectErr(&arena, ".{ .actions = .{ .{ .slug = \"x\", .steps = .{.{ .status = \" \" }} } } }", "empty name");
}

test "keybindings add to the defaults; same key replaces; unbind removes" {
    var arena: std.heap.ArenaAllocator = .init(testing.allocator);
    defer arena.deinit();
    const cfg = (try parseTest(&arena,
        \\.{
        \\    .actions = .{
        \\        .{ .slug = "triage", .steps = .{.unassign} },
        \\        .{ .slug = "blocked", .steps = .{.unassign} },
        \\    },
        \\    .keybindings = .{ .{ .key = "t", .action = "triage" }, .{ .key = "e", .action = "blocked" } },
        \\    .unbind = .{"c"},
        \\}
    )).ok;
    // Defaults a S R remain, then the new t and the replaced e: 5 in all.
    try testing.expectEqual(@as(usize, 5), cfg.bindings.len);
    try testing.expectEqualStrings("assign", cfg.bindings[0].action);
    try testing.expectEqualStrings("reply", cfg.bindings[2].action);
    try testing.expectEqualStrings("triage", cfg.bindings[3].action);
    try testing.expectEqualStrings("blocked", cfg.bindings[4].action);
    for (cfg.bindings) |b| try testing.expect(b.key.codepoint != 'c');

    const plain = (try parseTest(&arena, ".{}")).ok;
    try testing.expectEqual(@as(usize, 5), plain.bindings.len);
}

test "bad keybindings are caught" {
    var arena: std.heap.ArenaAllocator = .init(testing.allocator);
    defer arena.deinit();
    const defs = ".actions = .{ .{ .slug = \"triage\", .steps = .{.unassign} } }";
    try expectErr(&arena, ".{ " ++ defs ++ ", .keybindings = .{.{ .key = \"t\", .action = \"tirage\" }} }", "keybinding \"t\": no action \"tirage\"");
    try expectErr(&arena, ".{ " ++ defs ++ ", .keybindings = .{.{ .key = \"j\", .action = \"triage\" }} }", "keybinding \"j\": j is one of ltui's own keys");
    try expectErr(&arena, ".{ " ++ defs ++ ", .keybindings = .{.{ .key = \"ctrl+\", .action = \"triage\" }} }", "keybinding \"ctrl+\": not a key");
    try expectErr(&arena, ".{ " ++ defs ++ ", .keybindings = .{ .{ .key = \"t\", .action = \"triage\" }, .{ .key = \"t\", .action = \"triage\" } } }", "two keybindings for \"t\"");
    try expectErr(&arena, ".{ .unbind = .{\"x\"} }", "unbind: \"x\" has no default binding");
}

test "syntax error reports file and line" {
    var arena: std.heap.ArenaAllocator = .init(testing.allocator);
    defer arena.deinit();
    const r = try parseTest(&arena, ".{\n  .show_my_issues = maybe,\n}");
    try testing.expect(std.mem.startsWith(u8, r.err, "config.zon:2:"));
}

test "unknown field is an error, not silently ignored" {
    var arena: std.heap.ArenaAllocator = .init(testing.allocator);
    defer arena.deinit();
    const r = try parseTest(&arena, ".{ .acions = .{} }");
    try testing.expect(r == .err);
}

test "sort rules parse; an unknown sort is an error" {
    var arena: std.heap.ArenaAllocator = .init(testing.allocator);
    defer arena.deinit();
    const ok = (try parseTest(&arena, ".{ .sort = .{ .{ .tab = \"Unblocked Triage\", .by = .sla } } }")).ok;
    try testing.expectEqual(SortBy.sla, ok.file.sort[0].by);
    const bad = try parseTest(&arena, ".{ .sort = .{ .{ .tab = \"x\", .by = .soonest } } }");
    try testing.expect(bad == .err);
}

test "column rules parse; empty, repeated and unknown columns are errors" {
    var arena: std.heap.ArenaAllocator = .init(testing.allocator);
    defer arena.deinit();
    const ok = (try parseTest(&arena, ".{ .columns = .{ .{ .tab = \"Unblocked Triage\", .show = .{ .id, .title, .sla, .age } } } }")).ok;
    try testing.expectEqualSlices(Column, &.{ .id, .title, .sla, .age }, ok.file.columns[0].show);

    const empty = try parseTest(&arena, ".{ .columns = .{ .{ .tab = \"x\", .show = .{} } } }");
    try testing.expect(std.mem.indexOf(u8, empty.err, "at least one column") != null);
    const twice = try parseTest(&arena, ".{ .columns = .{ .{ .tab = \"x\", .show = .{ .sla, .id, .sla } } } }");
    try testing.expect(std.mem.indexOf(u8, twice.err, ".sla is listed twice") != null);
    const unknown = try parseTest(&arena, ".{ .columns = .{ .{ .tab = \"x\", .show = .{.colour} } } }");
    try testing.expect(unknown == .err);
}

test "show_preview: off by default, can start open" {
    var arena: std.heap.ArenaAllocator = .init(testing.allocator);
    defer arena.deinit();
    try testing.expect(!(try parseTest(&arena, ".{}")).ok.file.show_preview);
    try testing.expect((try parseTest(&arena, ".{ .show_preview = true }")).ok.file.show_preview);
}

test "reactions: defaults, names or emoji, and mistakes" {
    var arena: std.heap.ArenaAllocator = .init(testing.allocator);
    defer arena.deinit();
    const def = (try parseTest(&arena, ".{}")).ok.reactions;
    try testing.expectEqual(emoji.defaults.len, def.len);
    try testing.expectEqualStrings("👍", def[0].glyph);

    const mine = (try parseTest(&arena, ".{ .reactions = .{ \"🎉\", \"eyes\", \":fire:\" } }")).ok.reactions;
    try testing.expectEqualStrings("tada", mine[0].name);
    try testing.expectEqualStrings("eyes", mine[1].name);
    try testing.expectEqualStrings("🔥", mine[2].glyph);

    const none = (try parseTest(&arena, ".{ .reactions = .{} }")).ok.reactions;
    try testing.expectEqual(@as(usize, 0), none.len);

    const unknown = try parseTest(&arena, ".{ .reactions = .{\"blorp\"} }");
    try testing.expect(std.mem.indexOf(u8, unknown.err, "don't know \"blorp\"") != null);
    const twice = try parseTest(&arena, ".{ .reactions = .{ \"+1\", \"👍\" } }");
    try testing.expect(std.mem.indexOf(u8, twice.err, "listed twice") != null);
    const many = try parseTest(&arena, ".{ .reactions = .{ \"+1\", \"-1\", \"heart\", \"tada\", \"eyes\", \"rocket\", \"fire\", \"joy\", \"pray\", \"100\" } }");
    try testing.expect(std.mem.indexOf(u8, many.err, "at most 9") != null);
}

test "refresh_seconds: default, off, and too short" {
    var arena: std.heap.ArenaAllocator = .init(testing.allocator);
    defer arena.deinit();
    try testing.expectEqual(@as(u32, 120), (try parseTest(&arena, ".{}")).ok.file.refresh_seconds);
    try testing.expectEqual(@as(u32, 0), (try parseTest(&arena, ".{ .refresh_seconds = 0 }")).ok.file.refresh_seconds);
    const short = try parseTest(&arena, ".{ .refresh_seconds = 5 }");
    try testing.expect(std.mem.indexOf(u8, short.err, "at least 15") != null);
}

test extractId {
    try testing.expectEqualStrings("694d0489ca85", extractId("https://linear.app/acme/view/unblocked-triage-694d0489ca85"));
    try testing.expectEqualStrings("a1b2c3", extractId("https://linear.app/acme/project/ohip-migration-a1b2c3/overview"));
    try testing.expectEqualStrings("plain-id", extractId("plain-id"));
}

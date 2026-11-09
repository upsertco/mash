//! Plain data types shared across the app. Nothing here talks to the network
//! or the terminal.

const std = @import("std");

/// Linear's workflow-state `type`. State *names* are free-form per team, but
/// the type is a fixed vocabulary, so colors and filters key off this.
pub const StateType = enum {
    triage,
    backlog,
    unstarted,
    started,
    completed,
    canceled,
    duplicate,
    unknown,

    pub fn parse(s: []const u8) StateType {
        return std.meta.stringToEnum(StateType, s) orelse .unknown;
    }
};

/// One Linear issue, flattened for display. Every string is borrowed from the
/// arena of the tab that loaded it, so an `Issue` must not outlive its tab's
/// current data.
pub const Issue = struct {
    uuid: []const u8,
    identifier: []const u8,
    title: []const u8,
    url: []const u8,
    branch: []const u8,
    team: []const u8,
    project: []const u8 = "",
    cycle: []const u8 = "",
    status: []const u8,
    state_type: StateType,
    /// The state's color in Linear, when it has one.
    state_color: ?[3]u8 = null,
    /// 0 = none, 1 = urgent, 2 = high, 3 = medium, 4 = low (Linear's scale).
    priority: u8 = 0,
    description: []const u8 = "",
    /// When the SLA runs out, as Linear's ISO-8601 UTC string
    /// ("2026-11-06T13:02:09.878Z"); "" when there's no SLA. Strings in this
    /// one format sort in time order, so they're compared as text.
    sla_breaches_at: []const u8 = "",
    /// ISO-8601 UTC, like `sla_breaches_at`.
    updated_at: []const u8 = "",
    /// ISO-8601 UTC. How old the issue is.
    created_at: []const u8 = "",
    /// The assignee's display name; "" when unassigned.
    assignee: []const u8 = "",
    /// The project milestone, if the issue has one.
    milestone: ?Milestone = null,
    /// Linear's ids for the team, state and assignee, to change them with
    /// ("" for no assignee).
    team_id: []const u8 = "",
    state_id: []const u8 = "",
    assignee_id: []const u8 = "",
};

/// A team's workflow states and people: what the status and assign pickers
/// offer.
pub const TeamChoices = struct {
    /// You, so "Me" can go first.
    viewer_id: []const u8,
    /// In Linear's order: by type (triage first), then position.
    states: []const State,
    /// Active members, by name.
    people: []const Person,
    /// Everyone else active in the workspace, by name. Only offered once
    /// you search, so the list itself stays your team.
    others: []const Person = &.{},
    /// The team's labels plus the workspace's.
    labels: []const Label = &.{},

    pub const State = struct {
        id: []const u8,
        name: []const u8,
        type: StateType,
        color: ?[3]u8 = null,
        position: f64 = 0,
    };

    pub const Person = struct {
        id: []const u8,
        /// Full name ("Ada Lovelace").
        name: []const u8,
        /// The short name the list shows ("ada").
        display_name: []const u8,
    };
};

/// An issue label. Group labels hold others ("Blocked" holds
/// "Blocked: Other"); a child names its group in `parent_id`.
pub const Label = struct {
    id: []const u8,
    name: []const u8,
    /// null: a workspace label, usable on any team.
    team_id: ?[]const u8 = null,
    is_group: bool = false,
    parent_id: ?[]const u8 = null,
};

pub const Team = struct { id: []const u8, key: []const u8, name: []const u8 };

/// What an issue carries now: its labels and its cycle.
pub const IssueLabels = struct { labels: []const Label, cycle_id: ?[]const u8 };

/// An issue as Linear has it right now, fetched when an action starts: the
/// list it was picked from can be minutes old.
pub const IssueNow = struct {
    team_id: []const u8,
    team_key: []const u8,
    state_id: []const u8,
    state_name: []const u8,
    state_type: StateType,
    /// "" when unassigned.
    assignee_id: []const u8,
    priority: u8,
    current: IssueLabels,
};

/// What has happened on an issue: status changes and comments, oldest
/// first, with each comment's replies right after it.
pub const Activity = struct {
    /// Your Linear user id, to tell your reactions from everyone else's.
    viewer_id: []const u8,
    entries: []const Entry,

    pub fn commentCount(self: Activity) usize {
        var n: usize = 0;
        for (self.entries) |e| if (e.what == .comment) {
            n += 1;
        };
        return n;
    }

    /// The `n`th comment, counting from the top in display order.
    pub fn comment(self: Activity, n: usize) ?Comment {
        const e = self.commentEntry(n) orelse return null;
        return e.what.comment;
    }

    /// The entry holding the `n`th comment (for who wrote it and when).
    pub fn commentEntry(self: Activity, n: usize) ?Entry {
        var i: usize = 0;
        for (self.entries) |e| if (e.what == .comment) {
            if (i == n) return e;
            i += 1;
        };
        return null;
    }

    /// The comment that starts the `n`th comment's thread: itself, unless
    /// it's a reply. Replies come right after their thread's first comment.
    pub fn threadStart(self: Activity, n: usize) ?Comment {
        var start: ?Comment = null;
        var i: usize = 0;
        for (self.entries) |e| if (e.what == .comment) {
            if (!e.what.comment.reply) start = e.what.comment;
            if (i == n) return start;
            i += 1;
        };
        return null;
    }
};

pub const Entry = struct {
    /// ISO-8601 UTC.
    at: []const u8,
    /// Who: a person's display name, or an integration ("GitHub").
    actor: []const u8,
    what: union(enum) {
        status: struct {
            from: []const u8,
            from_type: StateType,
            from_color: ?[3]u8 = null,
            to: []const u8,
            to_type: StateType,
            to_color: ?[3]u8 = null,
        },
        comment: Comment,
    },
};

pub const Comment = struct {
    id: []const u8,
    /// Markdown.
    body: []const u8,
    /// Answers the comment above it in a thread (drawn indented).
    reply: bool = false,
    reactions: []const Reaction = &.{},

    /// Your reaction with this emoji, if you've made one.
    pub fn reactionBy(self: Comment, user_id: []const u8, emoji_name: []const u8) ?Reaction {
        for (self.reactions) |r| {
            if (std.mem.eql(u8, r.user_id, user_id) and std.mem.eql(u8, r.emoji, emoji_name)) return r;
        }
        return null;
    }
};

pub const Reaction = struct {
    id: []const u8,
    /// Linear's name for it ("+1"); emoji.zig turns it into a picture.
    emoji: []const u8,
    user_id: []const u8,
};

pub const Milestone = struct {
    name: []const u8,
    /// Position within its project (Linear's `sortOrder`, ascending).
    order: f64,
};

/// How a tab's list is ordered. `s` cycles through these in declaration order.
pub const SortBy = enum {
    /// Whatever order Linear returned.
    linear,
    sla,
    /// Grouped under a header row per milestone.
    milestone,
    priority,
    updated,

    pub fn next(self: SortBy) SortBy {
        const all = std.enums.values(SortBy);
        return all[(@intFromEnum(self) + 1) % all.len];
    }

    pub fn label(self: SortBy) []const u8 {
        return switch (self) {
            .linear => "Linear order",
            .sla => "SLA",
            .milestone => "milestone",
            .priority => "priority",
            .updated => "recently updated",
        };
    }
};

/// A column in the issue list. Config names them as enum literals
/// (`.sla`, `.age`, ...), so these names are part of the config format.
pub const Column = enum {
    id,
    /// Stretches to fill whatever width the other columns leave.
    title,
    status,
    priority,
    /// Time until the SLA runs out, or how long ago it did.
    sla,
    /// Time since the issue was created.
    age,
    /// Time since the issue last changed.
    updated,
    project,
    milestone,
    team,
    cycle,
    assignee,
};

/// What a tab shows when config doesn't say otherwise.
pub const default_columns = [_]Column{ .id, .status, .title, .priority };

/// Where a tab's issues come from.
pub const Source = union(enum) {
    my_issues,
    view: []const u8,
    project: []const u8,
    /// One issue, by identifier (`PMS-123`). From `ltui PMS-123`.
    issue: []const u8,
};

test "SortBy.next wraps around" {
    try std.testing.expectEqual(SortBy.sla, SortBy.linear.next());
    try std.testing.expectEqual(SortBy.linear, SortBy.updated.next());
}

test "StateType.parse falls back to unknown" {
    try std.testing.expectEqual(StateType.started, StateType.parse("started"));
    try std.testing.expectEqual(StateType.unknown, StateType.parse("something-new"));
}

test "a reply's thread starts at the comment above its run of replies" {
    const entries = [_]Entry{
        .{ .at = "1", .actor = "ann", .what = .{ .comment = .{ .id = "c1", .body = "first" } } },
        .{ .at = "2", .actor = "bob", .what = .{ .comment = .{ .id = "r1", .body = "re", .reply = true } } },
        .{ .at = "3", .actor = "ann", .what = .{ .status = .{ .from = "Todo", .from_type = .unstarted, .to = "Done", .to_type = .completed } } },
        .{ .at = "4", .actor = "cat", .what = .{ .comment = .{ .id = "c2", .body = "second" } } },
        .{ .at = "5", .actor = "dan", .what = .{ .comment = .{ .id = "r2", .body = "re", .reply = true } } },
        .{ .at = "6", .actor = "eve", .what = .{ .comment = .{ .id = "r3", .body = "re", .reply = true } } },
    };
    const a: Activity = .{ .viewer_id = "me", .entries = &entries };
    try std.testing.expectEqualStrings("c1", a.threadStart(0).?.id);
    try std.testing.expectEqualStrings("c1", a.threadStart(1).?.id);
    try std.testing.expectEqualStrings("c2", a.threadStart(2).?.id);
    try std.testing.expectEqualStrings("c2", a.threadStart(4).?.id);
    try std.testing.expectEqualStrings("eve", a.commentEntry(4).?.actor);
    try std.testing.expect(a.threadStart(5) == null);
}

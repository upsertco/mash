//! Working out what an action does to one ticket: its names matched to the
//! ticket's (or the new) team, a question when a name is unclear, and the
//! summary shown before anything is sent. Pure: the caller loads data, asks
//! the user and calls again.

const std = @import("std");
const action = @import("action.zig");
const model = @import("model.zig");
const linear = @import("linear.zig");
const picker = @import("picker.zig");
const filter = @import("filter.zig");

const Label = model.Label;
const State = model.TeamChoices.State;
const Person = model.TeamChoices.Person;

/// What the ticket is now.
pub const Ticket = struct {
    identifier: []const u8,
    team_id: []const u8,
    team_key: []const u8,
    state_id: []const u8,
    state_name: []const u8,
    state_type: model.StateType,
    /// "" when unassigned.
    assignee_id: []const u8,
    priority: u8,
    current: model.IssueLabels,
};

/// A team's statuses, people and labels, once loaded.
pub const TeamData = struct { team_id: []const u8, choices: model.TeamChoices };

pub const Input = struct {
    steps: []const action.Step,
    ticket: Ticket,
    /// null: not loaded yet.
    teams: ?[]const model.Team,
    team_data: []const TeamData,
    /// Per step index: the id picked for that step, null if not asked yet.
    answers: []const ?[]const u8,
};

/// A question for the user, about step `step`.
pub const Ask = struct { step: usize, title: []const u8, options: []const picker.Option };

pub const Result = union(enum) {
    /// Load the list of teams and call again.
    need_teams,
    /// Load this team's data and call again.
    need_team: []const u8,
    ask: Ask,
    ready: Plan,
    /// Stop before sending anything, saying why.
    fail: []const u8,
};

pub const Plan = struct {
    changes: linear.Client.Changes,
    summary: []const []const u8,
    /// Command templates to run after the update, in order.
    runs: []const []const u8,
    /// No Linear change and nothing to run.
    nothing_to_do: bool,
    /// A name matched by only part of it (starts with, or contains), so
    /// it may not be what the config meant: the summary is always shown.
    loose: bool = false,
};

/// What `in.steps` do to the ticket, or what's needed first. Steps are taken
/// in order, so a status or label after a team step comes from the new team.
pub fn resolve(arena: std.mem.Allocator, in: Input) !Result {
    var r: Resolver = .{
        .arena = arena,
        .in = in,
        .target = .{ .id = in.ticket.team_id, .key = in.ticket.team_key },
    };
    try r.labels.appendSlice(arena, in.ticket.current.labels);
    for (in.steps, 0..) |s, i| {
        if (try r.step(i, s)) |res| return res;
    }
    return r.finish();
}

/// Indexes of the names matching `want`, ignoring case and surrounding
/// spaces: every exact match if there is one, else names starting with it
/// followed by names containing it.
pub fn match(arena: std.mem.Allocator, names: []const []const u8, want: []const u8) ![]usize {
    const w = trim(want);
    var out: std.ArrayList(usize) = .empty;
    if (w.len == 0) return out.items;
    for (names, 0..) |n, i| if (std.ascii.eqlIgnoreCase(trim(n), w)) try out.append(arena, i);
    if (out.items.len > 0) return out.items;
    for (names, 0..) |n, i| if (std.ascii.startsWithIgnoreCase(trim(n), w)) try out.append(arena, i);
    for (names, 0..) |n, i| {
        const t = trim(n);
        if (!std.ascii.startsWithIgnoreCase(t, w) and filter.containsIgnoreCase(t, w)) try out.append(arena, i);
    }
    return out.items;
}

fn trim(s: []const u8) []const u8 {
    return std.mem.trim(u8, s, " ");
}

/// A summary line's place, filled in once every step is resolved, so a
/// later step can undo an earlier one without leaving a stale line.
const Item = union(enum) { team, status, assign, priority, add: Label, remove: Label };

const Assignee = union(enum) {
    set: struct { person: Person, me: bool },
    clear,
};

/// A label of the ticket's that an added label pushes out of its group.
const Replaced = struct { by: []const u8, old: Label };

const Resolver = struct {
    arena: std.mem.Allocator,
    in: Input,
    /// The team the ticket ends up in.
    target: struct { id: []const u8, key: []const u8 },
    state: ?State = null,
    assignee: ?Assignee = null,
    priority: ?action.Priority = null,
    /// The ticket's labels as the steps so far leave them.
    labels: std.ArrayList(Label) = .empty,
    replaced: std.ArrayList(Replaced) = .empty,
    items: std.ArrayList(Item) = .empty,
    runs: std.ArrayList([]const u8) = .empty,
    /// A name so far matched by only part of it.
    loose: bool = false,

    fn step(r: *Resolver, i: usize, s: action.Step) !?Result {
        switch (s) {
            .team => |name| return r.team(i, name),
            .status => |name| return r.status(i, name),
            .add_labels => |names| return r.addLabels(i, names),
            .remove_labels => |names| return r.removeLabels(names),
            .assign => |name| return r.assign(i, name),
            .unassign => {
                r.assignee = .clear;
                try r.note(.assign);
            },
            .priority => |p| {
                r.priority = p;
                try r.note(.priority);
            },
            .run => |template| try r.runs.append(r.arena, template),
            .ask => |a| return switch (a) {
                .team => r.team(i, null),
                .status => r.status(i, null),
                .labels => r.askLabel(i),
                .assignee => r.askAssignee(i),
            },
        }
        return null;
    }

    /// Move to the team named `name`, or the one picked when `name` is null.
    fn team(r: *Resolver, i: usize, name: ?[]const u8) !?Result {
        const all = r.in.teams orelse return .need_teams;
        var cands: std.ArrayList(model.Team) = .empty;
        if (name) |n| {
            for (all) |t| if (std.ascii.eqlIgnoreCase(t.key, trim(n))) {
                try cands.append(r.arena, t);
                break;
            };
            if (cands.items.len == 0) {
                const names = try r.arena.alloc([]const u8, all.len);
                for (all, names) |t, *out| out.* = t.name;
                for (try r.matchName(names, n)) |k| try cands.append(r.arena, all[k]);
            }
            if (cands.items.len == 0) return try r.fail("no team like \"{s}\"", .{n});
            if (cands.items.len == 1) return r.moveTo(cands.items[0]);
        } else {
            // Asking where to move it: anywhere but where it is.
            for (all) |t| if (!std.mem.eql(u8, t.id, r.in.ticket.team_id)) try cands.append(r.arena, t);
            if (cands.items.len == 0) return try r.fail("there's no other team to move to", .{});
        }
        const id = r.answer(i) orelse {
            const opts = try r.arena.alloc(picker.Option, cands.items.len);
            for (cands.items, opts) |t, *o| o.* = .{ .id = t.id, .label = t.name, .detail = t.key };
            const title = if (name) |n| try std.fmt.allocPrint(r.arena, "Which team is \"{s}\"?", .{n}) else "Move to which team?";
            return .{ .ask = .{ .step = i, .title = title, .options = opts } };
        };
        const t = pickById(model.Team, cands.items, id) orelse return try r.notOffered();
        return r.moveTo(t);
    }

    fn moveTo(r: *Resolver, t: model.Team) !?Result {
        if (std.mem.eql(u8, t.id, r.target.id)) return null;
        // Statuses and team labels belong to a team: one picked before the
        // move would be sent to the wrong team.
        if (r.state != null) return try r.fail("the status is set before the team changes; put the team step first", .{});
        for (r.labels.items) |l| if (l.team_id != null and !r.onTicket(l.id)) {
            return try r.fail("label \"{s}\" is added before the team changes; put the team step first", .{l.name});
        };
        r.target = .{ .id = t.id, .key = t.key };
        try r.note(.team);
        return null;
    }

    /// Set the status named `name`, or the one picked when `name` is null.
    fn status(r: *Resolver, i: usize, name: ?[]const u8) !?Result {
        const choices = r.data() orelse return .{ .need_team = r.target.id };
        var cands = choices.states;
        if (name) |n| {
            const names = try r.arena.alloc([]const u8, cands.len);
            for (cands, names) |s, *out| out.* = s.name;
            const found = try r.matchName(names, n);
            if (found.len == 0) return try r.fail("no status like \"{s}\" in {s}", .{ n, r.target.key });
            const picked = try r.arena.alloc(State, found.len);
            for (found, picked) |k, *out| out.* = cands[k];
            cands = picked;
            if (cands.len == 1) return r.setStatus(cands[0]);
        } else if (cands.len == 0) return try r.fail("{s} has no statuses", .{r.target.key});
        const id = r.answer(i) orelse {
            const opts = try r.arena.alloc(picker.Option, cands.len);
            for (cands, opts) |s, *o| o.* = .{
                .id = s.id,
                .label = s.name,
                .current = std.mem.eql(u8, s.id, r.in.ticket.state_id),
                .state_type = s.type,
                .color = s.color,
            };
            const title = if (name) |n| try std.fmt.allocPrint(r.arena, "Which status is \"{s}\"?", .{n}) else "Set status";
            return .{ .ask = .{ .step = i, .title = title, .options = opts } };
        };
        return r.setStatus(pickById(State, cands, id) orelse return try r.notOffered());
    }

    fn setStatus(r: *Resolver, s: State) !?Result {
        r.state = s;
        try r.note(.status);
        return null;
    }

    fn addLabels(r: *Resolver, i: usize, names: []const []const u8) !?Result {
        const choices = r.data() orelse return .{ .need_team = r.target.id };
        const usable = try r.usableLabels(choices);
        // Every name's candidates first: a step has one answer, so it may ask
        // about one name only.
        const per = try r.arena.alloc([]const Label, names.len);
        var unclear: ?usize = null;
        for (names, per, 0..) |n, *cands, k| {
            cands.* = try r.labelCandidates(usable, n);
            if (cands.len == 0) return try r.fail("no label like \"{s}\" in {s}", .{ n, r.target.key });
            if (cands.len > 1) {
                if (unclear) |u| return try r.fail("\"{s}\" and \"{s}\" each need a pick; give each its own step", .{ names[u], n });
                unclear = k;
            }
        }
        for (names, per) |n, cands| {
            const l = if (cands.len == 1) cands[0] else blk: {
                const id = r.answer(i) orelse return .{ .ask = .{
                    .step = i,
                    .title = try std.fmt.allocPrint(r.arena, "Which label is \"{s}\"?", .{n}),
                    .options = try r.labelOptions(cands),
                } };
                break :blk pickById(Label, cands, id) orelse return try r.notOffered();
            };
            try r.addLabel(l);
        }
        return null;
    }

    fn askLabel(r: *Resolver, i: usize) !?Result {
        const choices = r.data() orelse return .{ .need_team = r.target.id };
        var cands: std.ArrayList(Label) = .empty;
        for (try r.usableLabels(choices)) |l| if (!l.is_group) try cands.append(r.arena, l);
        if (cands.items.len == 0) return try r.fail("{s} has no labels", .{r.target.key});
        const id = r.answer(i) orelse return .{ .ask = .{
            .step = i,
            .title = "Add label",
            .options = try r.labelOptions(cands.items),
        } };
        try r.addLabel(pickById(Label, cands.items, id) orelse return try r.notOffered());
        return null;
    }

    /// The target team's labels and the workspace's, groups included.
    fn usableLabels(r: *Resolver, choices: model.TeamChoices) ![]const Label {
        var out: std.ArrayList(Label) = .empty;
        for (choices.labels) |l| {
            const ok = if (l.team_id) |t| std.mem.eql(u8, t, r.target.id) else true;
            if (ok) try out.append(r.arena, l);
        }
        return out.items;
    }

    /// Labels `name` could mean. A group can't go on a ticket, so a group
    /// stands for its children.
    fn labelCandidates(r: *Resolver, usable: []const Label, name: []const u8) ![]const Label {
        const names = try r.arena.alloc([]const u8, usable.len);
        for (usable, names) |l, *out| out.* = l.name;
        var out: std.ArrayList(Label) = .empty;
        for (try r.matchName(names, name)) |k| {
            const l = usable[k];
            if (!l.is_group) {
                try appendNew(r.arena, &out, l);
                continue;
            }
            for (usable) |c| if (!c.is_group and isChildOf(c, l.id)) try appendNew(r.arena, &out, c);
        }
        return out.items;
    }

    fn labelOptions(r: *Resolver, labels: []const Label) ![]const picker.Option {
        const opts = try r.arena.alloc(picker.Option, labels.len);
        for (labels, opts) |l, *o| o.* = .{ .id = l.id, .label = l.name, .current = r.onTicket(l.id) };
        return opts;
    }

    /// Put `l` on the ticket, pushing out any other label from its group
    /// (Linear allows one per group).
    fn addLabel(r: *Resolver, l: Label) !void {
        if (r.indexOf(l.id) != null) return;
        if (l.parent_id) |group| {
            var j: usize = 0;
            while (j < r.labels.items.len) {
                const x = r.labels.items[j];
                if (!isChildOf(x, group)) {
                    j += 1;
                    continue;
                }
                _ = r.labels.orderedRemove(j);
                if (r.onTicket(x.id)) {
                    try r.replaced.append(r.arena, .{ .by = l.id, .old = x });
                } else for (r.replaced.items) |*rep| {
                    // x was itself added by this action: what it replaced,
                    // l replaces now.
                    if (std.mem.eql(u8, rep.by, x.id)) rep.by = l.id;
                }
            }
        }
        try r.labels.append(r.arena, l);
        try r.items.append(r.arena, .{ .add = l });
    }

    /// Take the named labels off, if the ticket has them. A group's name
    /// takes off whichever of its children the ticket has. Names must match
    /// exactly: removing never guesses. A name no label has is a typo, and
    /// fails rather than doing nothing unnoticed.
    fn removeLabels(r: *Resolver, names: []const []const u8) !?Result {
        const choices = r.data() orelse return .{ .need_team = r.target.id };
        const usable = try r.usableLabels(choices);
        const has = r.in.ticket.current.labels;
        for (names) |n| {
            const w = trim(n);
            var known = false;
            for (has) |l| if (std.ascii.eqlIgnoreCase(trim(l.name), w)) {
                known = true;
                try r.drop(l);
            };
            for (usable) |g| if (std.ascii.eqlIgnoreCase(trim(g.name), w)) {
                known = true;
                if (g.is_group) for (has) |l| if (isChildOf(l, g.id)) try r.drop(l);
            };
            if (!known) return try r.fail("no label like \"{s}\" in {s}", .{ n, r.target.key });
        }
        return null;
    }

    fn drop(r: *Resolver, l: Label) !void {
        const j = r.indexOf(l.id) orelse return;
        _ = r.labels.orderedRemove(j);
        try r.items.append(r.arena, .{ .remove = l });
    }

    fn assign(r: *Resolver, i: usize, name: []const u8) !?Result {
        const choices = r.data() orelse return .{ .need_team = r.target.id };
        const everyone = try r.allPeople(choices);
        if (std.ascii.eqlIgnoreCase(trim(name), "me")) return r.setAssignee(viewer(choices, everyone));
        // Each person twice: by name, then by short name.
        const names = try r.arena.alloc([]const u8, everyone.len * 2);
        for (everyone, 0..) |p, k| {
            names[2 * k] = p.name;
            names[2 * k + 1] = p.display_name;
        }
        var cands: std.ArrayList(Person) = .empty;
        for (try r.matchName(names, name)) |k| try appendNew(r.arena, &cands, everyone[k / 2]);
        if (cands.items.len == 0) return try r.fail("no one like \"{s}\"", .{name});
        if (cands.items.len == 1) return r.setAssignee(cands.items[0]);
        const id = r.answer(i) orelse {
            const opts = try r.arena.alloc(picker.Option, cands.items.len);
            for (cands.items, opts) |p, *o| o.* = r.personOption(p);
            return .{ .ask = .{
                .step = i,
                .title = try std.fmt.allocPrint(r.arena, "Who is \"{s}\"?", .{name}),
                .options = opts,
            } };
        };
        return r.setAssignee(pickById(Person, cands.items, id) orelse return try r.notOffered());
    }

    /// Asking who: you, nobody (id ""), your team, then everyone else.
    fn askAssignee(r: *Resolver, i: usize) !?Result {
        const choices = r.data() orelse return .{ .need_team = r.target.id };
        const everyone = try r.allPeople(choices);
        const me = viewer(choices, everyone);
        const id = r.answer(i) orelse {
            var opts: std.ArrayList(picker.Option) = .empty;
            try opts.append(r.arena, .{
                .id = me.id,
                .label = "Me",
                .detail = me.name,
                .current = std.mem.eql(u8, me.id, r.in.ticket.assignee_id),
            });
            try opts.append(r.arena, .{ .id = "", .label = "Unassigned", .current = r.in.ticket.assignee_id.len == 0 });
            for (everyone) |p| if (!std.mem.eql(u8, p.id, me.id)) try opts.append(r.arena, r.personOption(p));
            return .{ .ask = .{ .step = i, .title = "Assign to", .options = opts.items } };
        };
        if (id.len == 0) {
            r.assignee = .clear;
            try r.note(.assign);
            return null;
        }
        if (std.mem.eql(u8, id, me.id)) return r.setAssignee(me);
        return r.setAssignee(pickById(Person, everyone, id) orelse return try r.notOffered());
    }

    fn setAssignee(r: *Resolver, p: Person) !?Result {
        const choices = r.data().?;
        r.assignee = .{ .set = .{ .person = p, .me = std.mem.eql(u8, p.id, choices.viewer_id) } };
        try r.note(.assign);
        return null;
    }

    /// The team's people, then the rest of the workspace.
    fn allPeople(r: *Resolver, choices: model.TeamChoices) ![]const Person {
        var out: std.ArrayList(Person) = .empty;
        for (choices.people) |p| try appendNew(r.arena, &out, p);
        for (choices.others) |p| try appendNew(r.arena, &out, p);
        return out.items;
    }

    fn personOption(r: *Resolver, p: Person) picker.Option {
        return .{
            .id = p.id,
            .label = p.name,
            .detail = if (std.ascii.eqlIgnoreCase(p.display_name, p.name)) "" else p.display_name,
            .current = std.mem.eql(u8, p.id, r.in.ticket.assignee_id),
        };
    }

    /// Everything resolved: what to send, and the summary.
    fn finish(r: *Resolver) !Result {
        const t = r.in.ticket;
        const moved = !std.mem.eql(u8, r.target.id, t.team_id);
        // With no status step, a move keeps the status as near as the new
        // team allows.
        var fallback: ?State = null;
        if (moved and r.state == null) {
            const choices = r.data() orelse return .{ .need_team = r.target.id };
            fallback = sameStatus(choices.states, t) orelse
                return .{ .fail = try std.fmt.allocPrint(r.arena, "{s} has no status like {s}", .{ r.target.key, t.state_name }) };
        }
        if (moved) {
            // The old team's labels can't come along.
            var j: usize = 0;
            while (j < r.labels.items.len) {
                if (r.isOldTeams(r.labels.items[j])) _ = r.labels.orderedRemove(j) else j += 1;
            }
        }

        var c: linear.Client.Changes = .{};
        if (moved) {
            c.team_id = r.target.id;
            c.clear_cycle = t.current.cycle_id != null;
        }
        if (r.state orelse fallback) |s| {
            if (!std.mem.eql(u8, s.id, t.state_id)) c.state_id = s.id;
        }
        if (r.assignee) |a| switch (a) {
            .set => |set| if (!std.mem.eql(u8, set.person.id, t.assignee_id)) {
                c.assignee = .{ .set = set.person.id };
            },
            .clear => if (t.assignee_id.len > 0) {
                c.assignee = .clear;
            },
        };
        if (r.priority) |p| {
            if (action.linearValue(p) != t.priority) c.priority = action.linearValue(p);
        }
        var adds: std.ArrayList([]const u8) = .empty;
        for (r.labels.items) |l| if (!r.onTicket(l.id)) try adds.append(r.arena, l.id);
        var removes: std.ArrayList([]const u8) = .empty;
        for (t.current.labels) |l| if (r.indexOf(l.id) == null) try removes.append(r.arena, l.id);
        c.add_label_ids = adds.items;
        c.remove_label_ids = removes.items;

        const summary = try r.summarize(c, fallback);
        const changes_anything = c.team_id != null or c.state_id != null or c.assignee != null or
            c.priority != null or c.clear_cycle or adds.items.len > 0 or removes.items.len > 0;
        return .{ .ready = .{
            .changes = c,
            .summary = summary,
            .runs = r.runs.items,
            .nothing_to_do = !changes_anything and r.runs.items.len == 0,
            .loose = r.loose,
        } };
    }

    /// One line per change actually sent, in step order, then the commands.
    fn summarize(r: *Resolver, c: linear.Client.Changes, fallback: ?State) ![]const []const u8 {
        const t = r.in.ticket;
        var lines: std.ArrayList([]const u8) = .empty;
        // Label ids already given a line.
        var told: std.ArrayList([]const u8) = .empty;
        const a = r.arena;
        for (r.items.items) |item| switch (item) {
            .team => if (c.team_id != null) {
                try lines.append(a, try std.fmt.allocPrint(a, "team → {s}", .{r.target.key}));
                if (fallback) |s| if (c.state_id != null) {
                    try lines.append(a, try std.fmt.allocPrint(a, "status → {s}", .{s.name}));
                };
                for (t.current.labels) |l| {
                    if (!r.isOldTeams(l) or !hasId(c.remove_label_ids, l.id) or hasId(told.items, l.id)) continue;
                    try told.append(a, l.id);
                    try lines.append(a, try std.fmt.allocPrint(a, "− label {s} ({s} only)", .{ l.name, t.team_key }));
                }
                if (c.clear_cycle) try lines.append(a, "cycle removed");
            },
            .status => if (c.state_id != null) {
                if (r.state) |s| try lines.append(a, try std.fmt.allocPrint(a, "status → {s}", .{s.name}));
            },
            .assign => if (c.assignee) |change| switch (change) {
                .set => {
                    const set = r.assignee.?.set;
                    try lines.append(a, if (set.me) "assign → you" else try std.fmt.allocPrint(a, "assign → {s}", .{set.person.name}));
                },
                .clear => try lines.append(a, "unassign"),
            },
            .priority => if (c.priority != null) {
                try lines.append(a, try std.fmt.allocPrint(a, "priority → {s}", .{priorityName(r.priority.?)}));
            },
            .add => |l| {
                if (!hasId(c.add_label_ids, l.id) or hasId(told.items, l.id)) continue;
                try told.append(a, l.id);
                const old = for (r.replaced.items) |rep| {
                    if (std.mem.eql(u8, rep.by, l.id) and hasId(c.remove_label_ids, rep.old.id) and !hasId(told.items, rep.old.id)) break rep.old;
                } else null;
                if (old) |o| {
                    try told.append(a, o.id);
                    try lines.append(a, try std.fmt.allocPrint(a, "{s} → {s}", .{ o.name, l.name }));
                } else try lines.append(a, try std.fmt.allocPrint(a, "+ label {s}", .{l.name}));
            },
            .remove => |l| {
                if (!hasId(c.remove_label_ids, l.id) or hasId(told.items, l.id)) continue;
                try told.append(a, l.id);
                try lines.append(a, try std.fmt.allocPrint(a, "− label {s}", .{l.name}));
            },
        };
        // Every label sent gets a line, even if no step above claimed it.
        for (r.labels.items) |l| if (hasId(c.add_label_ids, l.id) and !hasId(told.items, l.id)) {
            try lines.append(a, try std.fmt.allocPrint(a, "+ label {s}", .{l.name}));
        };
        for (t.current.labels) |l| if (hasId(c.remove_label_ids, l.id) and !hasId(told.items, l.id)) {
            try lines.append(a, try std.fmt.allocPrint(a, "− label {s}", .{l.name}));
        };
        for (r.runs.items) |template| {
            try lines.append(a, try std.fmt.allocPrint(a, "then run {s}", .{firstChars(template, 40)}));
        }
        return lines.items;
    }

    /// A summary place for `item`; team, status, assign and priority get one
    /// each, however many steps set them.
    fn note(r: *Resolver, item: Item) !void {
        for (r.items.items) |it| if (std.meta.activeTag(it) == std.meta.activeTag(item)) return;
        try r.items.append(r.arena, item);
    }

    /// `match`, noting when what it found isn't the whole name.
    fn matchName(r: *Resolver, names: []const []const u8, want: []const u8) ![]usize {
        const found = try match(r.arena, names, want);
        if (found.len > 0 and !std.ascii.eqlIgnoreCase(trim(names[found[0]]), trim(want))) r.loose = true;
        return found;
    }

    fn data(r: *Resolver) ?model.TeamChoices {
        for (r.in.team_data) |d| if (std.mem.eql(u8, d.team_id, r.target.id)) return d.choices;
        return null;
    }

    fn answer(r: *Resolver, i: usize) ?[]const u8 {
        return if (i < r.in.answers.len) r.in.answers[i] else null;
    }

    fn onTicket(r: *Resolver, id: []const u8) bool {
        for (r.in.ticket.current.labels) |l| if (std.mem.eql(u8, l.id, id)) return true;
        return false;
    }

    fn indexOf(r: *Resolver, id: []const u8) ?usize {
        for (r.labels.items, 0..) |l, j| if (std.mem.eql(u8, l.id, id)) return j;
        return null;
    }

    fn isOldTeams(r: *Resolver, l: Label) bool {
        const team_id = l.team_id orelse return false;
        return std.mem.eql(u8, team_id, r.in.ticket.team_id);
    }

    fn fail(r: *Resolver, comptime fmt: []const u8, args: anytype) !Result {
        return .{ .fail = try std.fmt.allocPrint(r.arena, fmt, args) };
    }

    /// An answer that isn't among the choices: refuse rather than send it.
    fn notOffered(r: *Resolver) !Result {
        return r.fail("that choice isn't offered any more", .{});
    }
};

/// The new team's status nearest `t`'s: the same name, else the first of
/// the same type.
fn sameStatus(states: []const State, t: Ticket) ?State {
    for (states) |s| if (std.ascii.eqlIgnoreCase(trim(s.name), trim(t.state_name))) return s;
    for (states) |s| if (s.type == t.state_type) return s;
    return null;
}

fn viewer(choices: model.TeamChoices, everyone: []const Person) Person {
    return pickById(Person, everyone, choices.viewer_id) orelse
        .{ .id = choices.viewer_id, .name = "", .display_name = "" };
}

fn pickById(comptime T: type, items: []const T, id: []const u8) ?T {
    for (items) |x| if (std.mem.eql(u8, x.id, id)) return x;
    return null;
}

fn appendNew(arena: std.mem.Allocator, list: anytype, x: anytype) !void {
    if (pickById(@TypeOf(x), list.items, x.id) == null) try list.append(arena, x);
}

fn isChildOf(l: Label, group_id: []const u8) bool {
    const p = l.parent_id orelse return false;
    return std.mem.eql(u8, p, group_id);
}

fn hasId(ids: []const []const u8, id: []const u8) bool {
    for (ids) |x| if (std.mem.eql(u8, x, id)) return true;
    return false;
}

fn priorityName(p: action.Priority) []const u8 {
    return switch (p) {
        .none => "none",
        .urgent => "Urgent",
        .high => "High",
        .medium => "Medium",
        .low => "Low",
    };
}

/// The first `n` characters of `s`, never splitting one.
fn firstChars(s: []const u8, n: usize) []const u8 {
    var count: usize = 0;
    for (s, 0..) |byte, i| {
        if (byte & 0xC0 == 0x80) continue; // inside a character
        if (count == n) return s[0..i];
        count += 1;
    }
    return s;
}

const testing = std.testing;

const teams = [_]model.Team{
    .{ .id = "pms", .key = "PMS", .name = "PMS Gateway" },
    .{ .id = "int", .key = "INT", .name = "Integrations" },
};

const misrouted: Label = .{ .id = "l-mis", .name = "Misrouted" };
const blocked: Label = .{ .id = "l-blocked", .name = "Blocked", .is_group = true };
const needs_product: Label = .{ .id = "l-np", .name = "Blocked: Needs Product", .parent_id = "l-blocked" };
const blocked_other: Label = .{ .id = "l-other", .name = "Blocked: Other", .parent_id = "l-blocked" };
const bug_pms: Label = .{ .id = "l-bug", .name = "Bug: PMS", .team_id = "pms" };
const bug_int: Label = .{ .id = "l-bug-int", .name = "Bug: INT", .team_id = "int" };

const people = [_]Person{
    .{ .id = "u-me", .name = "Drew Example", .display_name = "drew" },
    .{ .id = "u-ada", .name = "Ada Lovelace", .display_name = "ada" },
};
const others = [_]Person{
    .{ .id = "u-adam", .name = "Adam Smith", .display_name = "adam" },
};

const pms_data: TeamData = .{
    .team_id = "pms",
    .choices = .{
        .viewer_id = "u-me",
        .states = &.{
            .{ .id = "pms-triage", .name = "Triage", .type = .triage },
            .{ .id = "pms-todo", .name = "Todo", .type = .unstarted },
            .{ .id = "pms-prog", .name = "In Progress", .type = .started },
            .{ .id = "pms-blocked", .name = "Blocked In Progress", .type = .started },
            .{ .id = "pms-done", .name = "Done", .type = .completed },
        },
        .people = &people,
        .others = &others,
        // A stray label from another team, which must never be offered here.
        .labels = &.{ bug_pms, misrouted, blocked, needs_product, blocked_other, bug_int },
    },
};

const int_data: TeamData = .{ .team_id = "int", .choices = .{
    .viewer_id = "u-me",
    .states = &.{
        .{ .id = "int-triage", .name = "Triage", .type = .triage },
        .{ .id = "int-backlog", .name = "Backlog", .type = .backlog },
        .{ .id = "int-blocked", .name = "Blocked INT", .type = .started },
    },
    .people = &people,
    .others = &others,
    .labels = &.{ misrouted, blocked, needs_product, blocked_other, bug_int },
} };

/// PMS-1: in Triage, with `Bug: PMS` and `Blocked: Needs Product`, in cycle cy1.
const pms1: Ticket = .{
    .identifier = "PMS-1",
    .team_id = "pms",
    .team_key = "PMS",
    .state_id = "pms-triage",
    .state_name = "Triage",
    .state_type = .triage,
    .assignee_id = "",
    .priority = 2,
    .current = .{ .labels = &.{ bug_pms, needs_product }, .cycle_id = "cy1" },
};

/// Everything loaded, nothing answered.
fn loaded(steps: []const action.Step, ticket: Ticket) Input {
    return .{
        .steps = steps,
        .ticket = ticket,
        .teams = &teams,
        .team_data = &.{ pms_data, int_data },
        .answers = &.{},
    };
}

fn expectStrings(want: []const []const u8, got: []const []const u8) !void {
    for (want, 0..) |w, i| {
        if (i >= got.len) {
            std.debug.print("missing item {d}: \"{s}\"\n", .{ i, w });
            return error.TestExpectedEqual;
        }
        try testing.expectEqualStrings(w, got[i]);
    }
    try testing.expectEqual(want.len, got.len);
}

fn expectIds(want: []const []const u8, got: []const picker.Option) !void {
    try testing.expectEqual(want.len, got.len);
    for (want, got) |w, o| try testing.expectEqualStrings(w, o.id.?);
}

test "match: exact, else names that start with it, then names that contain it" {
    var arena: std.heap.ArenaAllocator = .init(testing.allocator);
    defer arena.deinit();
    const a = arena.allocator();
    const names = [_][]const u8{ "Blocked In Progress", "In Progress", " todo ", "Done", "In Review" };
    try testing.expectEqualSlices(usize, &.{2}, try match(a, &names, "TODO"));
    try testing.expectEqualSlices(usize, &.{1}, try match(a, &names, " in progress "));
    try testing.expectEqualSlices(usize, &.{ 1, 4, 0 }, try match(a, &names, "in"));
    try testing.expectEqualSlices(usize, &.{0}, try match(a, &names, "block"));
    try testing.expectEqualSlices(usize, &.{}, try match(a, &names, "shipped"));
    // Two exact matches: both, so the caller asks.
    const twice = [_][]const u8{ "Bug", "Bugs", "bug" };
    try testing.expectEqualSlices(usize, &.{ 0, 2 }, try match(a, &twice, "bug"));
}

test "misrouted asks for the team, then moves with everything explicit" {
    var arena: std.heap.ArenaAllocator = .init(testing.allocator);
    defer arena.deinit();
    const a = arena.allocator();
    const steps = [_]action.Step{ .{ .ask = .team }, .{ .add_labels = &.{"Misrouted"} } };

    var in: Input = .{ .steps = &steps, .ticket = pms1, .teams = null, .team_data = &.{}, .answers = &.{} };
    try testing.expect((try resolve(a, in)) == .need_teams);

    in.teams = &teams;
    const asked = (try resolve(a, in)).ask;
    try testing.expectEqual(@as(usize, 0), asked.step);
    try expectIds(&.{"int"}, asked.options);

    in.answers = &.{ "int", null };
    try testing.expectEqualStrings("int", (try resolve(a, in)).need_team);

    in.team_data = &.{int_data};
    const plan = (try resolve(a, in)).ready;
    const c = plan.changes;
    try testing.expectEqualStrings("int", c.team_id.?);
    try testing.expectEqualStrings("int-triage", c.state_id.?);
    try expectStrings(&.{"l-mis"}, c.add_label_ids);
    try expectStrings(&.{"l-bug"}, c.remove_label_ids);
    try testing.expect(c.clear_cycle);
    try testing.expect(c.assignee == null);
    try testing.expect(c.priority == null);
    try expectStrings(&.{ "team → INT", "status → Triage", "− label Bug: PMS (PMS only)", "cycle removed", "+ label Misrouted" }, plan.summary);
    try testing.expect(!plan.nothing_to_do);
}

test "blocked: loose status match and a group label replacement" {
    var arena: std.heap.ArenaAllocator = .init(testing.allocator);
    defer arena.deinit();
    const steps = [_]action.Step{ .{ .status = "Blocked" }, .{ .add_labels = &.{"Blocked: Other"} } };
    const plan = (try resolve(arena.allocator(), loaded(&steps, pms1))).ready;
    const c = plan.changes;
    try testing.expectEqualStrings("pms-blocked", c.state_id.?);
    try testing.expect(c.team_id == null);
    try testing.expect(!c.clear_cycle);
    try expectStrings(&.{"l-other"}, c.add_label_ids);
    try expectStrings(&.{"l-np"}, c.remove_label_ids);
    try expectStrings(&.{ "status → Blocked In Progress", "Blocked: Needs Product → Blocked: Other" }, plan.summary);
    // "Blocked" only starts "Blocked In Progress": loose, so the summary
    // shows whatever the action says.
    try testing.expect(plan.loose);
}

test "a plan is loose only when a name matched by more than its whole" {
    var arena: std.heap.ArenaAllocator = .init(testing.allocator);
    defer arena.deinit();
    const a = arena.allocator();
    const exact = [_]action.Step{ .{ .status = "blocked in progress" }, .{ .add_labels = &.{"Blocked: Other"} }, .{ .assign = "ada" } };
    try testing.expect(!(try resolve(a, loaded(&exact, pms1))).ready.loose);
    // A team by its key or its whole name is exact too.
    const by_key = [_]action.Step{.{ .team = "INT" }};
    try testing.expect(!(try resolve(a, loaded(&by_key, pms1))).ready.loose);
    const by_name = [_]action.Step{.{ .team = "integrations" }};
    try testing.expect(!(try resolve(a, loaded(&by_name, pms1))).ready.loose);

    const team = [_]action.Step{.{ .team = "integ" }};
    try testing.expect((try resolve(a, loaded(&team, pms1))).ready.loose);
    const label = [_]action.Step{.{ .add_labels = &.{"misrout"} }};
    try testing.expect((try resolve(a, loaded(&label, pms1))).ready.loose);
    const person = [_]action.Step{.{ .assign = "lovelace" }};
    try testing.expect((try resolve(a, loaded(&person, pms1))).ready.loose);
    // Picked from several loose matches: still loose.
    var in = loaded(&.{.{ .status = "In" }}, pms1);
    in.answers = &.{"pms-prog"};
    try testing.expect((try resolve(a, in)).ready.loose);
}

test "a group name asks among its children" {
    var arena: std.heap.ArenaAllocator = .init(testing.allocator);
    defer arena.deinit();
    const a = arena.allocator();
    const steps = [_]action.Step{.{ .add_labels = &.{"Blocked"} }};
    var in = loaded(&steps, pms1);
    const asked = (try resolve(a, in)).ask;
    try testing.expectEqual(@as(usize, 0), asked.step);
    try expectIds(&.{ "l-np", "l-other" }, asked.options);

    in.answers = &.{"l-other"};
    const plan = (try resolve(a, in)).ready;
    try expectStrings(&.{"Blocked: Needs Product → Blocked: Other"}, plan.summary);
}

test "several matches ask; none fails before anything is sent" {
    var arena: std.heap.ArenaAllocator = .init(testing.allocator);
    defer arena.deinit();
    const a = arena.allocator();
    const in_steps = [_]action.Step{.{ .status = "In" }};
    var in = loaded(&in_steps, pms1);
    const asked = (try resolve(a, in)).ask;
    try expectIds(&.{ "pms-prog", "pms-blocked" }, asked.options);
    in.answers = &.{"pms-prog"};
    try testing.expectEqualStrings("pms-prog", (try resolve(a, in)).ready.changes.state_id.?);
    // An answer that wasn't offered is refused, not sent.
    in.answers = &.{"pms-done"};
    try testing.expect((try resolve(a, in)) == .fail);

    const shipped = [_]action.Step{.{ .status = "Shipped" }};
    try testing.expectEqualStrings("no status like \"Shipped\" in PMS", (try resolve(a, loaded(&shipped, pms1))).fail);
}

test "no same-named status after a move falls back to the same type" {
    var arena: std.heap.ArenaAllocator = .init(testing.allocator);
    defer arena.deinit();
    const a = arena.allocator();
    const steps = [_]action.Step{.{ .team = "INT" }};

    var todo = pms1;
    todo.state_id = "pms-todo";
    todo.state_name = "Todo";
    todo.state_type = .unstarted;
    try testing.expectEqualStrings("INT has no status like Todo", (try resolve(a, loaded(&steps, todo))).fail);

    try testing.expectEqualStrings("int-triage", (try resolve(a, loaded(&steps, pms1))).ready.changes.state_id.?);

    // No "Blocked In Progress" in INT: its first started status instead.
    var started = pms1;
    started.state_id = "pms-blocked";
    started.state_name = "Blocked In Progress";
    started.state_type = .started;
    const plan = (try resolve(a, loaded(&steps, started))).ready;
    try testing.expectEqualStrings("int-blocked", plan.changes.state_id.?);
    try expectStrings(&.{ "team → INT", "status → Blocked INT", "− label Bug: PMS (PMS only)", "cycle removed" }, plan.summary);
}

test "a team move needs the new team's statuses even with nothing else to resolve" {
    var arena: std.heap.ArenaAllocator = .init(testing.allocator);
    defer arena.deinit();
    const steps = [_]action.Step{.{ .team = "integ" }};
    var in = loaded(&steps, pms1);
    in.team_data = &.{pms_data};
    try testing.expectEqualStrings("int", (try resolve(arena.allocator(), in)).need_team);
}

test "changes the ticket already has are left out" {
    var arena: std.heap.ArenaAllocator = .init(testing.allocator);
    defer arena.deinit();
    const a = arena.allocator();
    const steps = [_]action.Step{.{ .status = "Triage" }};
    const plan = (try resolve(a, loaded(&steps, pms1))).ready;
    try testing.expect(plan.nothing_to_do);
    try testing.expectEqual(@as(usize, 0), plan.summary.len);
    try testing.expect(plan.changes.state_id == null);

    const same = [_]action.Step{ .{ .team = "pms" }, .{ .priority = .high }, .{ .add_labels = &.{"Bug: PMS"} }, .unassign };
    const p2 = (try resolve(a, loaded(&same, pms1))).ready;
    try testing.expect(p2.nothing_to_do);
    try testing.expectEqual(@as(usize, 0), p2.summary.len);
}

test "remove_labels skips what isn't there; a group name removes its child" {
    var arena: std.heap.ArenaAllocator = .init(testing.allocator);
    defer arena.deinit();
    const a = arena.allocator();
    // A name no label has is a typo, not something to skip.
    const nope = [_]action.Step{.{ .remove_labels = &.{"Nope"} }};
    try testing.expectEqualStrings("no label like \"Nope\" in PMS", (try resolve(a, loaded(&nope, pms1))).fail);
    // A real label the ticket just doesn't have is skipped.
    const absent = [_]action.Step{.{ .remove_labels = &.{" misrouted "} }};
    try testing.expect((try resolve(a, loaded(&absent, pms1))).ready.nothing_to_do);

    const group = [_]action.Step{.{ .remove_labels = &.{"Blocked"} }};
    const plan = (try resolve(a, loaded(&group, pms1))).ready;
    try expectStrings(&.{"l-np"}, plan.changes.remove_label_ids);
    try expectStrings(&.{"− label Blocked: Needs Product"}, plan.summary);
}

test "assign me and priority" {
    var arena: std.heap.ArenaAllocator = .init(testing.allocator);
    defer arena.deinit();
    const a = arena.allocator();

    const me = [_]action.Step{.{ .assign = "me" }};
    const p1 = (try resolve(a, loaded(&me, pms1))).ready;
    try testing.expectEqualStrings("u-me", p1.changes.assignee.?.set);
    try expectStrings(&.{"assign → you"}, p1.summary);

    var assigned = pms1;
    assigned.assignee_id = "u-ada";
    const un = [_]action.Step{.unassign};
    const p2 = (try resolve(a, loaded(&un, assigned))).ready;
    try testing.expect(p2.changes.assignee.? == .clear);
    try expectStrings(&.{"unassign"}, p2.summary);

    const none = [_]action.Step{.{ .priority = .none }};
    const p3 = (try resolve(a, loaded(&none, pms1))).ready;
    try testing.expectEqual(@as(?u8, 0), p3.changes.priority);
    try expectStrings(&.{"priority → none"}, p3.summary);

    // Team members before the rest of the workspace; several ask.
    const ad = [_]action.Step{.{ .assign = "ad" }};
    var in = loaded(&ad, pms1);
    try expectIds(&.{ "u-ada", "u-adam" }, (try resolve(a, in)).ask.options);
    in.answers = &.{"u-adam"};
    try expectStrings(&.{"assign → Adam Smith"}, (try resolve(a, in)).ready.summary);

    // Asking offers nobody as "".
    const ask = [_]action.Step{.{ .ask = .assignee }};
    in = loaded(&ask, assigned);
    const opts = (try resolve(a, in)).ask.options;
    try testing.expectEqualStrings("u-me", opts[0].id.?);
    try testing.expectEqualStrings("", opts[1].id.?);
    in.answers = &.{""};
    try testing.expect((try resolve(a, in)).ready.changes.assignee.? == .clear);
}

test "run steps come back as templates after Linear changes" {
    var arena: std.heap.ArenaAllocator = .init(testing.allocator);
    defer arena.deinit();
    const a = arena.allocator();
    const steps = [_]action.Step{ .{ .run = "open {{url}}" }, .{ .status = "Done" } };
    const plan = (try resolve(a, loaded(&steps, pms1))).ready;
    try expectStrings(&.{"open {{url}}"}, plan.runs);
    try expectStrings(&.{ "status → Done", "then run open {{url}}" }, plan.summary);

    // Only commands: no Linear changes, but still something to do, and no
    // team data needed.
    const only = [_]action.Step{.{ .run = "rex do start_triage issue={{id}} title={{title}} and more" }};
    var in = loaded(&only, pms1);
    in.team_data = &.{};
    const p2 = (try resolve(a, in)).ready;
    try testing.expect(!p2.nothing_to_do);
    try expectStrings(&.{"then run rex do start_triage issue={{id}} title={"}, p2.summary);
}

test "statuses and labels after a move come from the new team" {
    var arena: std.heap.ArenaAllocator = .init(testing.allocator);
    defer arena.deinit();
    const a = arena.allocator();
    const steps = [_]action.Step{ .{ .team = "INT" }, .{ .status = "blocked" }, .{ .add_labels = &.{"Bug"} } };
    const plan = (try resolve(a, loaded(&steps, pms1))).ready;
    try testing.expectEqualStrings("int-blocked", plan.changes.state_id.?);
    try expectStrings(&.{"l-bug-int"}, plan.changes.add_label_ids);
    try expectStrings(&.{ "team → INT", "− label Bug: PMS (PMS only)", "cycle removed", "status → Blocked INT", "+ label Bug: INT" }, plan.summary);

    // Before the move, PMS's labels only: INT's stray label isn't offered.
    const bug = [_]action.Step{.{ .add_labels = &.{"Bug"} }};
    var other = pms1;
    other.current = .{ .labels = &.{}, .cycle_id = null };
    try expectStrings(&.{"l-bug"}, (try resolve(a, loaded(&bug, other))).ready.changes.add_label_ids);

    // A status picked before the move would belong to the old team.
    const late = [_]action.Step{ .{ .status = "Done" }, .{ .team = "INT" } };
    try testing.expect((try resolve(a, loaded(&late, pms1))) == .fail);
}

test "a team label added before the move fails; a workspace label doesn't" {
    var arena: std.heap.ArenaAllocator = .init(testing.allocator);
    defer arena.deinit();
    const a = arena.allocator();
    var bare = pms1;
    bare.current = .{ .labels = &.{}, .cycle_id = null };
    const team_label = [_]action.Step{ .{ .add_labels = &.{"Bug: PMS"} }, .{ .team = "INT" } };
    try testing.expect((try resolve(a, loaded(&team_label, bare))) == .fail);

    const workspace = [_]action.Step{ .{ .add_labels = &.{"Misrouted"} }, .{ .team = "INT" } };
    const plan = (try resolve(a, loaded(&workspace, bare))).ready;
    try expectStrings(&.{"l-mis"}, plan.changes.add_label_ids);
    try expectStrings(&.{ "+ label Misrouted", "team → INT", "status → Triage" }, plan.summary);
}

test "a step asks about one unclear label at most" {
    var arena: std.heap.ArenaAllocator = .init(testing.allocator);
    defer arena.deinit();
    const steps = [_]action.Step{.{ .add_labels = &.{ "Blocked", "Bl" } }};
    try testing.expect((try resolve(arena.allocator(), loaded(&steps, pms1))) == .fail);
}

test "asking for a label offers the team's and the workspace's, never a group" {
    var arena: std.heap.ArenaAllocator = .init(testing.allocator);
    defer arena.deinit();
    const a = arena.allocator();
    const steps = [_]action.Step{.{ .ask = .labels }};
    var in = loaded(&steps, pms1);
    const opts = (try resolve(a, in)).ask.options;
    try expectIds(&.{ "l-bug", "l-mis", "l-np", "l-other" }, opts);
    try testing.expect(opts[0].current);
    in.answers = &.{"l-mis"};
    try expectStrings(&.{"+ label Misrouted"}, (try resolve(a, in)).ready.summary);
}

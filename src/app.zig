//! App state and event handling. Drawing lives in ui.zig.
//!
//! Threading model: the main thread owns all of `App`. Network fetches and
//! actions run as background tasks in `group`; they only touch thread-safe
//! things (the HTTP client, the general-purpose allocator, the event queue)
//! and hand their results back by posting an `Event`.

const std = @import("std");
const vaxis = @import("vaxis");
const model = @import("model.zig");
const linear = @import("linear.zig");
const config = @import("config.zig");
const tabs = @import("tabs.zig");
const action = @import("action.zig");
const filter = @import("filter.zig");
const sort = @import("sort.zig");
const preview = @import("preview.zig");
const images = @import("images.zig");
const emoji = @import("emoji.zig");
const picker = @import("picker.zig");
const fuzzy = @import("fuzzy.zig");
const draft = @import("draft.zig");
const columns = @import("columns.zig");
const resolve = @import("resolve.zig");

pub const Event = union(enum) {
    key_press: vaxis.Key,
    mouse: vaxis.Mouse,
    winsize: vaxis.Winsize,
    fetched: *FetchResult,
    action_done: *ActionResult,
    image_done: *ImageResult,
    status_timeout: u32,
    /// The background refresh timer went off. Carries the timer's id so a
    /// timer that was replaced (tab switch, `r`) can be ignored.
    refresh_due: u32,
    /// The selection has settled on an issue; fetch its activity. Carries
    /// the wait's id, like `refresh_due`.
    activity_due: u32,
    activity_done: *ActivityResult,
    reacted: *ReactJob,
    choices_done: *ChoicesResult,
    updated: *UpdateJob,
    commented: *CommentJob,
    /// A run's issue as it is now (labels, cycle, team, status...),
    /// fetched before resolving its steps.
    labels_done: *LabelsResult,
    teams_done: *TeamsResult,
    /// A run is back from Linear and its commands; `Run.outcome` says how
    /// it went.
    action_applied: *Run,
};

/// An action with Linear steps, from the moment it starts until its result
/// is reported. It owns copies of everything it uses (in `arena`): a
/// refresh can free the tab's data at any point. Heap-allocated so the
/// arena stays put. The main thread owns it in `App.run`; once applying,
/// the background task does, until it comes back as `Event.action_applied`.
pub const Run = struct {
    arena: std.heap.ArenaAllocator,
    /// Tells this run's fetches from those of a run that was dropped.
    id: u32 = 0,
    /// A copy, with a legacy `.command` turned into its `.run` step.
    action: action.Action,
    ticket: resolve.Ticket,
    uuid: []const u8,
    /// The issue as it was when the run started, for `.run` templates.
    issue: model.Issue,
    /// Per step: the id picked when it asked; null until then.
    answers: []?[]const u8,
    plan: ?resolve.Plan = null,
    /// The issue's labels and cycle, once fetched (with the rest of
    /// `ticket`, fresh from Linear).
    current: ?model.IssueLabels = null,
    /// What it waits for before it can go on, if anything.
    waiting: ?Wait = null,
    /// The step the open picker answers.
    asking: usize = 0,
    /// When its summary, or a picker that appeared on its own (data
    /// arrived), opened, on the awake clock; null for a picker a key opened.
    /// See `guardsEnter` and `enterAccepted`.
    shown_at: ?i96 = null,
    /// The environment for its commands, made when it's applied.
    env: ?std.process.Environ.Map = null,
    /// Filled in by the background task.
    outcome: Outcome = .{},

    pub const Wait = union(enum) { labels, teams, team: []const u8 };

    pub const Outcome = struct {
        /// The update went to Linear and was accepted.
        updated: bool = false,
        /// Why the update failed; then no command ran.
        update_failed: ?[]const u8 = null,
        /// Why a command failed; the ones after it didn't run.
        run_failed: ?[]const u8 = null,
        /// The identifier after the update (a team move changes it).
        identifier: []const u8 = "",
    };

    fn destroy(self: *Run, gpa: std.mem.Allocator) void {
        self.arena.deinit();
        gpa.destroy(self);
    }
};

/// An issue as it is now (its labels and cycle, team, status, assignee and
/// priority) as fetched for run `run_id` (or why not).
pub const LabelsResult = struct {
    arena: std.heap.ArenaAllocator,
    run_id: u32,
    /// The issue's uuid, in `arena`.
    uuid: []const u8,
    outcome: union(enum) { ready: model.IssueNow, failed: []const u8 },

    fn destroy(self: *LabelsResult, gpa: std.mem.Allocator) void {
        self.arena.deinit();
        gpa.destroy(self);
    }
};

/// The workspace's teams as fetched (or why not).
pub const TeamsResult = struct {
    arena: std.heap.ArenaAllocator,
    outcome: union(enum) { ready: []model.Team, failed: []const u8 },

    fn destroy(self: *TeamsResult, gpa: std.mem.Allocator) void {
        self.arena.deinit();
        gpa.destroy(self);
    }
};

/// A team's states and people as fetched (or why they couldn't be).
pub const ChoicesResult = struct {
    arena: std.heap.ArenaAllocator,
    /// The team's id, in `arena`.
    team_id: []const u8,
    outcome: union(enum) { ready: model.TeamChoices, failed: []const u8 },

    fn destroy(self: *ChoicesResult, gpa: std.mem.Allocator) void {
        self.arena.deinit();
        gpa.destroy(self);
    }
};

const ChoicesSlot = struct {
    result: ?*ChoicesResult = null,
    loading: bool = false,
};

/// The open assign or status picker. Copies, since the tab's data can be
/// replaced by a refresh while it's open (all gpa-owned).
pub const Pick = struct {
    kind: picker.Kind,
    uuid: []u8,
    identifier: []u8,
    team_id: []u8,
    /// The assignee or state the issue has now ("" for unassigned).
    current_id: []u8,
    /// Index into the options as currently narrowed.
    choice: usize = 0,
    /// Put the cursor on its starting option once the choices are in.
    placed: bool = false,
    /// A run's question: these options (in the run's arena) instead of
    /// the team's choices, and picking one answers it.
    fixed: ?[]const picker.Option = null,
    for_run: bool = false,
    /// The question, for a run's picker (in the run's arena).
    title: []const u8 = "",

    fn destroy(self: Pick, gpa: std.mem.Allocator) void {
        gpa.free(self.uuid);
        gpa.free(self.identifier);
        gpa.free(self.team_id);
        gpa.free(self.current_id);
    }
};

/// Assigning an issue or changing its status. Goes to a background task
/// and comes back as `Event.updated`.
pub const UpdateJob = struct {
    uuid: []u8,
    /// The id to set (a user or state); null unassigns.
    value: ?[]u8,
    kind: picker.Kind,
    /// What to say when it worked, and what we were trying when it didn't.
    done: []u8,
    doing: []u8,
    failed: bool = false,
    /// Why it failed (gpa-owned when not empty).
    message: []const u8 = "",

    fn destroy(self: *UpdateJob, gpa: std.mem.Allocator) void {
        gpa.free(self.uuid);
        if (self.value) |v| gpa.free(v);
        gpa.free(self.done);
        gpa.free(self.doing);
        if (self.message.len > 0) gpa.free(self.message);
        gpa.destroy(self);
    }
};

/// A comment being written, from `c` or `R` until it's posted or put away.
/// Heap-allocated so its arena stays put.
pub const Compose = struct {
    arena: std.heap.ArenaAllocator,
    /// Which draft this is: the issue's uuid, or for a reply, the uuid, "/"
    /// and the id of the comment that starts the thread.
    key: []const u8,
    uuid: []const u8,
    updated_at: []const u8,
    /// What the editor's note says: the issue, and the comment answered.
    note: draft.Note,
    /// For a reply: the comment that starts the thread (Linear's threads
    /// are one level deep, so a reply to a reply goes there too).
    parent_id: ?[]const u8 = null,
    /// The temporary file the editor has open, while it does.
    path: []const u8 = "",

    fn destroy(self: *Compose, gpa: std.mem.Allocator) void {
        self.arena.deinit();
        gpa.destroy(self);
    }
};

/// Posting a comment. Goes to a background task and comes back as
/// `Event.commented`.
pub const CommentJob = struct {
    arena: std.heap.ArenaAllocator,
    /// The draft it came from, to drop once it's posted.
    key: []const u8,
    uuid: []const u8,
    updated_at: []const u8,
    identifier: []const u8,
    body: []const u8,
    parent_id: ?[]const u8,
    failed: bool = false,
    /// Why it failed, in `arena`.
    message: []const u8 = "",

    fn destroy(self: *CommentJob, gpa: std.mem.Allocator) void {
        self.arena.deinit();
        gpa.destroy(self);
    }
};

/// An issue's activity as fetched (or why it couldn't be).
pub const ActivityResult = struct {
    arena: std.heap.ArenaAllocator,
    /// The issue's uuid, in `arena`.
    uuid: []const u8,
    /// The issue's `updatedAt` when this was asked for, in `arena`. Once the
    /// issue has changed since, its activity is fetched again.
    updated_at: []const u8,
    outcome: union(enum) { ready: model.Activity, failed: []const u8 },

    fn destroy(self: *ActivityResult, gpa: std.mem.Allocator) void {
        self.arena.deinit();
        gpa.destroy(self);
    }
};

const ActivitySlot = struct {
    /// The latest answer. It stays on screen while a newer one loads.
    result: ?*ActivityResult = null,
    loading: bool = false,
};

/// Adding or taking back one reaction. Goes to a background task and comes
/// back as `Event.reacted`.
pub const ReactJob = struct {
    /// The issue's uuid and `updatedAt`, to fetch its activity again after.
    uuid: []u8,
    updated_at: []u8,
    /// The comment to react to, or the reaction to take back.
    target: []u8,
    /// From config, which outlives the job.
    emoji: emoji.Emoji,
    add: bool,
    /// Set by the task when Linear says no.
    failed: bool = false,
    /// Why it failed (gpa-owned when not empty).
    message: []const u8 = "",

    fn destroy(self: *ReactJob, gpa: std.mem.Allocator) void {
        gpa.free(self.uuid);
        gpa.free(self.updated_at);
        gpa.free(self.target);
        if (self.message.len > 0) gpa.free(self.message);
        gpa.destroy(self);
    }
};

/// A downloaded image, ready to send to the terminal (or why it failed).
pub const ImageResult = struct {
    /// Key into `App.images` (owned by the cache, not by this result).
    url: []const u8,
    /// gpa-owned; null when the download or decode failed.
    image: ?images.Encoded,

    fn destroy(self: *ImageResult, gpa: std.mem.Allocator) void {
        if (self.image) |img| gpa.free(img.base64);
        gpa.destroy(self);
    }
};

pub const Loop = vaxis.Loop(Event);

/// Produced by a fetch task; owned by the main thread once posted.
pub const FetchResult = struct {
    arena: std.heap.ArenaAllocator,
    kind: Kind,
    generation: u32,
    outcome: union(enum) {
        issues: linear.Client.Issues,
        favorites: []tabs.Favorite,
        failed: []const u8,
    },

    pub const Kind = union(enum) { favorites, tab: model.Source };

    fn destroy(self: *FetchResult, gpa: std.mem.Allocator) void {
        self.arena.deinit();
        gpa.destroy(self);
    }
};

/// One row of the action menu.
pub const MenuEntry = struct { slug: []const u8, description: []const u8, builtin: bool };

/// The action menu: the built-in actions, then config's in config order,
/// each described by its steps.
pub fn menuEntries(arena: std.mem.Allocator, cfg: config.Config) ![]MenuEntry {
    const n = config.builtin_actions.len;
    const out = try arena.alloc(MenuEntry, n + cfg.actions.len);
    for (config.builtin_actions, out[0..n]) |b, *e| e.* = .{ .slug = b, .description = "", .builtin = true };
    for (cfg.actions, out[n..]) |a, *e| {
        var buf: [1]action.Step = undefined;
        e.* = .{ .slug = a.slug, .description = try action.describe(arena, a.allSteps(&buf)), .builtin = false };
    }
    return out;
}

/// The menu as narrowed by what you've typed: everything in menu order
/// when nothing is typed, else the fuzzy matches, best first. A match in
/// the slug always ranks above one found only in the description.
pub fn searchMenu(arena: std.mem.Allocator, entries: []const MenuEntry, query: []const u8) ![]MenuEntry {
    const q = std.mem.trim(u8, query, " ");
    if (q.len == 0) return arena.dupe(MenuEntry, entries);
    const Hit = struct { entry: MenuEntry, score: i32 };
    var hits: std.ArrayList(Hit) = .empty;
    for (entries) |e| {
        const s = if (fuzzy.score(q, e.slug)) |s|
            s + slug_first
        else
            fuzzy.score(q, e.description) orelse continue;
        try hits.append(arena, .{ .entry = e, .score = s });
    }
    std.sort.insertion(Hit, hits.items, {}, struct {
        fn better(_: void, a: Hit, b: Hit) bool {
            return a.score > b.score;
        }
    }.better);
    const out = try arena.alloc(MenuEntry, hits.items.len);
    for (hits.items, out) |h, *o| o.* = h.entry;
    return out;
}

/// More than any description match can score, so slug matches come first.
const slug_first = 1000;

/// The action a global keybinding runs for `key`, if any.
pub fn boundAction(cfg: config.Config, key: vaxis.Key) ?[]const u8 {
    for (cfg.bindings) |b| if (b.key.matches(key)) return b.action;
    return null;
}

pub const ActionResult = struct {
    name: []const u8,
    ok: bool,
    /// gpa-owned.
    message: []u8,
};

pub const Tab = struct {
    spec: tabs.TabSpec,
    /// The name Linear returned for the view/project (gpa-owned).
    name: []u8 = &.{},
    state: enum { idle, loading, loaded, failed } = .idle,
    /// Bumped on every refresh so a slow, stale response can be ignored.
    generation: u32 = 0,
    data: ?*FetchResult = null,
    /// Index into `rows` of the selected row. Always an issue row when there
    /// are any; never a header.
    cursor: usize = 0,
    /// First visible row in the list (for scrolling).
    scroll: usize = 0,
    filter: std.ArrayList(u8) = .empty,
    sort_by: model.SortBy,
    /// What the list shows: issues that pass the filter, in sort order, with
    /// header rows when grouped.
    rows: std.ArrayList(sort.Row) = .empty,
    /// How many issues pass the filter (rows minus headers).
    match_count: usize = 0,

    pub fn label(self: *const Tab) []const u8 {
        return if (!self.spec.fixed_label and self.name.len > 0) self.name else self.spec.label;
    }

    pub fn issues(self: *const Tab) []const model.Issue {
        const d = self.data orelse return &.{};
        return switch (d.outcome) {
            .issues => |i| i.issues,
            else => &.{},
        };
    }

    pub fn capped(self: *const Tab) bool {
        const d = self.data orelse return false;
        return d.outcome == .issues and d.outcome.issues.capped;
    }

    pub fn errorMessage(self: *const Tab) []const u8 {
        const d = self.data orelse return "";
        return if (d.outcome == .failed) d.outcome.failed else "";
    }

    pub fn selected(self: *const Tab) ?model.Issue {
        if (self.cursor >= self.rows.items.len) return null;
        return switch (self.rows.items[self.cursor]) {
            .issue => |i| self.issues()[i],
            .header => null,
        };
    }

    fn selectedUuid(self: *const Tab) ?[]const u8 {
        return if (self.selected()) |s| s.uuid else null;
    }

    fn deinit(self: *Tab, gpa: std.mem.Allocator) void {
        if (self.data) |d| d.destroy(gpa);
        gpa.free(self.name);
        self.filter.deinit(gpa);
        self.rows.deinit(gpa);
    }

    /// Rebuild `rows` from the filter and sort. If `keep_uuid` is still
    /// listed, select it; otherwise select the first issue.
    fn rebuild(self: *Tab, gpa: std.mem.Allocator, keep_uuid: ?[]const u8) !void {
        var matching: std.ArrayList(usize) = .empty;
        defer matching.deinit(gpa);
        for (self.issues(), 0..) |issue, i| {
            if (filter.matches(issue, self.filter.items)) try matching.append(gpa, i);
        }
        self.match_count = matching.items.len;
        try sort.arrange(gpa, &self.rows, self.issues(), matching.items, self.sort_by);

        self.cursor = self.firstIssueRow() orelse 0;
        if (keep_uuid) |uuid| for (self.rows.items, 0..) |row, pos| {
            if (row == .issue and std.mem.eql(u8, self.issues()[row.issue].uuid, uuid)) {
                self.cursor = pos;
                break;
            }
        };
    }

    /// Like `rebuild`, but when `keep_uuid` is gone (say a refresh after
    /// moving it out of this tab), stay at row `near` rather than jumping
    /// to the top, so you can carry on down the list.
    fn rebuildNear(self: *Tab, gpa: std.mem.Allocator, keep_uuid: ?[]const u8, near: usize) !void {
        try self.rebuild(gpa, keep_uuid);
        const uuid = keep_uuid orelse return;
        if (self.selectedUuid()) |now| if (std.mem.eql(u8, now, uuid)) return;
        var pos = @min(near, self.rows.items.len);
        while (pos < self.rows.items.len) : (pos += 1) {
            if (self.rows.items[pos] == .issue) {
                self.cursor = pos;
                return;
            }
        }
        self.cursor = self.lastIssueRow() orelse 0;
    }

    fn firstIssueRow(self: *const Tab) ?usize {
        for (self.rows.items, 0..) |row, pos| if (row == .issue) return pos;
        return null;
    }

    fn lastIssueRow(self: *const Tab) ?usize {
        var pos = self.rows.items.len;
        while (pos > 0) {
            pos -= 1;
            if (self.rows.items[pos] == .issue) return pos;
        }
        return null;
    }

    /// Move the selection by `delta` issues, skipping header rows and
    /// stopping at either end.
    fn moveBy(self: *Tab, delta: isize) void {
        var remaining: usize = @abs(delta);
        var pos = self.cursor;
        while (remaining > 0) {
            const next = if (delta > 0) pos + 1 else if (pos == 0) break else pos - 1;
            if (next >= self.rows.items.len) break;
            pos = next;
            if (self.rows.items[pos] == .issue) {
                self.cursor = pos;
                remaining -= 1;
            }
        }
    }
};

pub const Status = struct {
    kind: enum { none, info, ok, err } = .none,
    text: std.ArrayList(u8) = .empty,
    id: u32 = 0,
};

pub const App = struct {
    gpa: std.mem.Allocator,
    /// Lives for the whole run: config, tab specs, copied favorites.
    arena: std.mem.Allocator,
    io: std.Io,
    env: *const std.process.Environ.Map,
    client: *linear.Client,
    loop: *Loop,
    cfg: config.Config,

    /// Background tasks (fetches, actions, timers).
    group: std.Io.Group = .init,
    tabs: std.ArrayList(Tab) = .empty,
    active: usize = 0,
    mode: enum { normal, filter, help, react, pick, reply, confirm, menu, summary } = .normal,
    input: vaxis.widgets.TextInput,
    /// Starts from config's `show_preview`; `p` toggles it.
    show_preview: bool = false,
    /// The preview fills the screen in place of the list. Enter opens it,
    /// esc goes back.
    fullscreen: bool = false,
    /// The issue given on the command line (`ltui PMS-123`), upper-cased.
    /// Set by main before `start`; it gets a tab of its own, after the rest.
    open_issue: ?[]const u8 = null,
    status: Status = .{},
    favorites_failed: bool = false,
    quit: bool = false,

    /// The running background refresh timer, if any. Kept as a `Future`
    /// (not in `group`) so it can be canceled on its own when it restarts.
    refresh_timer: ?std.Io.Future(void) = null,
    /// Bumped every time the timer restarts; see `Event.refresh_due`.
    refresh_id: u32 = 0,

    /// Rows the preview is scrolled down. Reset when the selection changes.
    preview_scroll: u16 = 0,
    /// The issue the preview last showed (gpa-owned copy of its uuid).
    preview_uuid: std.ArrayList(u8) = .empty,
    /// Where the preview was last drawn, for mouse-wheel hit testing and
    /// half-page scrolling. null when hidden.
    preview_area: ?struct { col: u16, height: u16 } = null,

    /// Activity per issue uuid (keys gpa-owned).
    activity: std.StringHashMapUnmanaged(ActivitySlot) = .empty,
    /// The issue whose activity we'll fetch once the selection stops moving
    /// (gpa-owned copies). See `activityFor`.
    activity_wait: ?struct { uuid: []u8, updated_at: []u8 } = null,
    /// Bumped every time the wait starts over; see `Event.activity_due`.
    activity_wait_id: u32 = 0,
    /// Where each comment of the previewed issue was last drawn.
    comment_rows: std.ArrayList(preview.CommentRows) = .empty,

    /// The react panel (`mode == .react`): the comment it reacts to,
    /// counting comments from the top, and the emoji under the cursor.
    react_target: usize = 0,
    react_choice: usize = 0,
    /// Scroll the picked comment into view on the next draw.
    react_follow: bool = false,
    /// A reaction is on its way to Linear.
    reacting: bool = false,

    /// The assign or status picker (`mode == .pick`). Typing goes to `input`.
    pick: ?Pick = null,
    /// Each team's states and people, by team id (keys gpa-owned). Fetched
    /// the first time a picker opens on one of its issues.
    choices: std.StringHashMapUnmanaged(ChoicesSlot) = .empty,
    /// An assignment or status change is on its way to Linear.
    updating: bool = false,

    /// The comment being written, if any. `mode == .confirm` while its box
    /// asks whether to post it.
    compose: ?*Compose = null,
    /// Comments written but not posted yet, by `Compose.key` (keys and
    /// text gpa-owned). Kept until posted or emptied, for this session.
    drafts: std.StringHashMapUnmanaged([]u8) = .empty,
    /// The editor should open for `compose`. Main does that between frames,
    /// since it owns the terminal, then calls `editorClosed`.
    editor_wanted: bool = false,
    /// A comment is on its way to Linear.
    commenting: bool = false,

    /// The action menu's highlighted row (`mode == .menu`).
    menu_choice: usize = 0,
    /// The action being worked out: loading, asking, or showing its summary
    /// (`mode == .summary`). Null once it's applying: the task has it then.
    run: ?*Run = null,
    /// Bumped for every run; see `Run.id`.
    run_id: u32 = 0,
    /// A run is on its way to Linear or running its commands. One at a time.
    applying: bool = false,
    /// The workspace's teams, once fetched (only a ready result is kept).
    all_teams: ?*TeamsResult = null,
    teams_loading: bool = false,

    /// Images by URL (keys are gpa-owned).
    images: preview.ImageCache = .empty,
    /// Set by main once the terminal says it supports kitty graphics.
    graphics: bool = false,
    /// For sending images to the terminal; set by main.
    vx: ?*vaxis.Vaxis = null,
    tty: ?*std.Io.Writer = null,

    pub fn init(
        gpa: std.mem.Allocator,
        arena: std.mem.Allocator,
        io: std.Io,
        env: *const std.process.Environ.Map,
        client: *linear.Client,
        loop: *Loop,
        cfg: config.Config,
    ) App {
        return .{
            .gpa = gpa,
            .arena = arena,
            .io = io,
            .env = env,
            .client = client,
            .loop = loop,
            .cfg = cfg,
            .input = .init(gpa),
            .show_preview = cfg.file.show_preview,
        };
    }

    /// Show the tabs we know about before favorites arrive, and start loading.
    pub fn start(self: *App) !void {
        const specs = try self.buildSpecs(&.{});
        for (specs) |spec| {
            try self.tabs.append(self.gpa, .{ .spec = spec, .sort_by = spec.sort });
            self.reload(self.tabs.items.len - 1);
        }
        // Opened with an issue: start on its tab, reading it full screen.
        if (self.open_issue != null) {
            self.active = self.tabs.items.len - 1;
            self.fullscreen = true;
        }
        self.spawn(fetchTask, .{ self, FetchResult.Kind.favorites, 0 });
        self.restartRefreshTimer();
    }

    /// The tabs from config and favorites, plus the command-line issue's tab.
    fn buildSpecs(self: *App, favs: []const tabs.Favorite) ![]tabs.TabSpec {
        const specs = try tabs.build(self.arena, self.cfg.file, favs);
        const id = self.open_issue orelse return specs;
        // `specs` is arena memory, so growing it by one just copies it.
        const all = try self.arena.alloc(tabs.TabSpec, specs.len + 1);
        @memcpy(all[0..specs.len], specs);
        all[specs.len] = .{ .label = id, .source = .{ .issue = id }, .fixed_label = true };
        return all;
    }

    pub fn deinit(self: *App) void {
        // Cancel running fetches/actions and wait for them to finish, then
        // free any results they posted that we never handled.
        self.stopRefreshTimer();
        self.group.cancel(self.io);
        while (self.loop.tryEvent() catch null) |ev| self.discard(ev);
        for (self.tabs.items) |*t| t.deinit(self.gpa);
        self.tabs.deinit(self.gpa);
        self.input.deinit();
        self.status.text.deinit(self.gpa);
        self.preview_uuid.deinit(self.gpa);
        self.comment_rows.deinit(self.gpa);
        self.clearActivityWait();
        var act = self.activity.iterator();
        while (act.next()) |e| {
            if (e.value_ptr.result) |r| r.destroy(self.gpa);
            self.gpa.free(e.key_ptr.*);
        }
        self.activity.deinit(self.gpa);
        if (self.pick) |p| p.destroy(self.gpa);
        if (self.run) |r| r.destroy(self.gpa);
        if (self.all_teams) |t| t.destroy(self.gpa);
        if (self.compose) |c| c.destroy(self.gpa);
        var drafts = self.drafts.iterator();
        while (drafts.next()) |e| {
            self.gpa.free(e.key_ptr.*);
            self.gpa.free(e.value_ptr.*);
        }
        self.drafts.deinit(self.gpa);
        var ch = self.choices.iterator();
        while (ch.next()) |e| {
            if (e.value_ptr.result) |r| r.destroy(self.gpa);
            self.gpa.free(e.key_ptr.*);
        }
        self.choices.deinit(self.gpa);

        var it = self.images.iterator();
        while (it.next()) |e| {
            // Free the terminal's copy too, or it keeps the pixels around.
            if (e.value_ptr.* == .ready) if (self.vx) |vx| if (self.tty) |tty|
                vx.freeImage(tty, e.value_ptr.ready.id);
            self.gpa.free(e.key_ptr.*);
        }
        self.images.deinit(self.gpa);
        if (self.tty) |tty| tty.flush() catch {};
    }

    fn discard(self: *App, ev: Event) void {
        switch (ev) {
            .fetched => |r| r.destroy(self.gpa),
            .action_done => |r| {
                self.gpa.free(r.message);
                self.gpa.destroy(r);
            },
            .image_done => |r| r.destroy(self.gpa),
            .activity_done => |r| r.destroy(self.gpa),
            .reacted => |r| r.destroy(self.gpa),
            .choices_done => |r| r.destroy(self.gpa),
            .updated => |r| r.destroy(self.gpa),
            .commented => |r| r.destroy(self.gpa),
            .labels_done => |r| r.destroy(self.gpa),
            .teams_done => |r| r.destroy(self.gpa),
            .action_applied => |r| r.destroy(self.gpa),
            else => {},
        }
    }

    // ------------------------------------------------------------ activity

    /// The previewed issue's activity, as far as we know it. Asks for it
    /// when we don't have it or the issue has changed since, after a short
    /// pause so moving through the list doesn't send a request per issue.
    pub fn activityFor(self: *App, issue: model.Issue) preview.ActivityView {
        const slot = self.activity.get(issue.uuid) orelse ActivitySlot{};
        const fresh = if (slot.result) |r| std.mem.eql(u8, r.updated_at, issue.updated_at) else false;
        if (slot.loading or fresh) {
            // Nothing to fetch for this one; drop a wait for one we moved past.
            if (self.activity_wait) |w| if (!std.mem.eql(u8, w.uuid, issue.uuid)) self.clearActivityWait();
        } else {
            self.waitForActivity(issue);
        }
        const r = slot.result orelse return .loading;
        return switch (r.outcome) {
            .ready => |*a| .{ .ready = a },
            .failed => |msg| .{ .failed = msg },
        };
    }

    pub fn readyActivity(self: *App, uuid: []const u8) ?*const model.Activity {
        const r = (self.activity.get(uuid) orelse return null).result orelse return null;
        return switch (r.outcome) {
            .ready => |*a| a,
            .failed => null,
        };
    }

    fn waitForActivity(self: *App, issue: model.Issue) void {
        if (self.activity_wait) |w| if (std.mem.eql(u8, w.uuid, issue.uuid)) return; // already waiting
        self.clearActivityWait();
        const uuid = self.gpa.dupe(u8, issue.uuid) catch return;
        const updated_at = self.gpa.dupe(u8, issue.updated_at) catch {
            self.gpa.free(uuid);
            return;
        };
        self.activity_wait = .{ .uuid = uuid, .updated_at = updated_at };
        self.activity_wait_id +%= 1;
        self.spawn(activityTimer, .{ self, self.activity_wait_id });
    }

    fn clearActivityWait(self: *App) void {
        const w = self.activity_wait orelse return;
        self.gpa.free(w.uuid);
        self.gpa.free(w.updated_at);
        self.activity_wait = null;
    }

    fn activityTimer(self: *App, id: u32) void {
        self.io.sleep(.fromMilliseconds(300), .awake) catch return;
        self.loop.postEvent(.{ .activity_due = id }) catch {};
    }

    fn onActivityDue(self: *App, id: u32) void {
        if (id != self.activity_wait_id) return; // the selection moved on
        const w = self.activity_wait orelse return;
        self.loadActivity(w.uuid, w.updated_at);
        self.clearActivityWait();
    }

    /// Fetch an issue's activity now, unless that's already happening.
    fn loadActivity(self: *App, uuid: []const u8, updated_at: []const u8) void {
        const gop = self.activity.getOrPut(self.gpa, uuid) catch return;
        if (!gop.found_existing) {
            gop.key_ptr.* = self.gpa.dupe(u8, uuid) catch {
                self.activity.removeByPtr(gop.key_ptr);
                return;
            };
            gop.value_ptr.* = .{};
        }
        const slot = gop.value_ptr;
        if (slot.loading) return;

        const res = self.gpa.create(ActivityResult) catch return;
        res.* = .{ .arena = .init(self.gpa), .uuid = "", .updated_at = "", .outcome = .{ .failed = "" } };
        const a = res.arena.allocator();
        res.uuid = a.dupe(u8, uuid) catch return res.destroy(self.gpa);
        res.updated_at = a.dupe(u8, updated_at) catch return res.destroy(self.gpa);
        self.group.concurrent(self.io, activityTask, .{ self, res }) catch return res.destroy(self.gpa);
        slot.loading = true;
    }

    fn activityTask(self: *App, res: *ActivityResult) void {
        var diag: linear.Diagnostic = .{};
        res.outcome = if (self.client.activity(res.arena.allocator(), res.uuid, &diag)) |a|
            .{ .ready = a }
        else |err|
            .{ .failed = failMessage(diag, err) };
        self.loop.postEvent(.{ .activity_done = res }) catch res.destroy(self.gpa);
    }

    fn onActivityDone(self: *App, res: *ActivityResult) void {
        const slot = self.activity.getPtr(res.uuid) orelse return res.destroy(self.gpa);
        slot.loading = false;
        if (res.outcome == .failed) if (slot.result) |old| if (old.outcome == .ready) {
            // Keep showing what we have. Marking it current stops it from
            // being asked for again on every redraw; `r` tries again.
            self.setStatus(.err, "couldn't refresh activity: {s}", .{res.outcome.failed});
            old.updated_at = old.arena.allocator().dupe(u8, res.updated_at) catch old.updated_at;
            return res.destroy(self.gpa);
        };
        if (slot.result) |old| old.destroy(self.gpa);
        slot.result = res;
    }

    // ------------------------------------------------------------ reactions

    /// `e`: open the react panel on the comment you're reading.
    fn startReact(self: *App) void {
        if (self.cfg.reactions.len == 0)
            return self.setStatus(.err, "no reactions set up (see .reactions in the config)", .{});
        const tab = self.activeTab() orelse return;
        const issue = tab.selected() orelse return self.setStatus(.err, "no issue selected", .{});
        // Comments live in the preview, so make sure there is one.
        if (self.preview_area == null) self.fullscreen = true;
        const a = self.readyActivity(issue.uuid) orelse
            return self.setStatus(.info, "activity is still loading; try again in a moment", .{});
        const n = a.commentCount();
        if (n == 0) return self.setStatus(.info, "no comments to react to", .{});

        self.react_target = self.commentOnScreen(issue.uuid, n);
        self.react_choice = 0;
        self.react_follow = true;
        self.mode = .react;
    }

    /// The comment you're most likely looking at: the last one that starts
    /// on screen, else the one you're partway through, else the newest.
    fn commentOnScreen(self: *App, uuid: []const u8, n: usize) usize {
        const rows = self.comment_rows.items;
        const area = self.preview_area orelse return n - 1;
        // Only trust positions drawn for this issue.
        if (rows.len != n or !std.mem.eql(u8, self.preview_uuid.items, uuid)) return n - 1;
        const top = self.preview_scroll;
        var i = n;
        while (i > 0) {
            i -= 1;
            // Starts on screen, or above it (so you're partway through it).
            if (rows[i].top < top + area.height) return i;
        }
        return n - 1;
    }

    fn onReactKey(self: *App, key: vaxis.Key) !void {
        const Key = vaxis.Key;
        const n = self.cfg.reactions.len;
        if (key.matches(Key.escape, .{}) or key.matches('q', .{}) or key.matches('e', .{})) {
            self.mode = .normal;
        } else if (key.matches('j', .{}) or key.matches(Key.down, .{})) {
            self.moveReactTarget(1);
        } else if (key.matches('k', .{}) or key.matches(Key.up, .{})) {
            self.moveReactTarget(-1);
        } else if (key.matches('h', .{}) or key.matches(Key.left, .{})) {
            self.react_choice = (self.react_choice + n - 1) % n;
        } else if (key.matches('l', .{}) or key.matches(Key.right, .{})) {
            self.react_choice = (self.react_choice + 1) % n;
        } else if (key.matches(Key.enter, .{}) or key.matches(Key.space, .{})) {
            try self.sendReaction(self.react_choice);
        } else if (digit(key)) |d| {
            if (d <= n) try self.sendReaction(d - 1);
        }
    }

    fn moveReactTarget(self: *App, delta: isize) void {
        const tab = self.activeTab() orelse return;
        const issue = tab.selected() orelse return;
        const a = self.readyActivity(issue.uuid) orelse return;
        const n = a.commentCount();
        if (n == 0) return;
        const next = std.math.clamp(@as(isize, @intCast(self.react_target)) + delta, 0, @as(isize, @intCast(n - 1)));
        self.react_target = @intCast(next);
        self.react_follow = true;
    }

    /// Add `cfg.reactions[choice]` to the picked comment, or take it back if
    /// it's already yours. Closes the panel.
    fn sendReaction(self: *App, choice: usize) !void {
        self.mode = .normal;
        if (self.reacting) return self.setStatus(.info, "still sending the last reaction", .{});
        const tab = self.activeTab() orelse return;
        const issue = tab.selected() orelse return;
        const res = (self.activity.get(issue.uuid) orelse return).result orelse return;
        if (res.outcome != .ready) return;
        const a = res.outcome.ready;
        const c = a.comment(self.react_target) orelse return;
        const e = self.cfg.reactions[choice];
        const mine = c.reactionBy(a.viewer_id, e.name);

        // Copies: the activity can be replaced while the task runs.
        const uuid = try self.gpa.dupe(u8, issue.uuid);
        errdefer self.gpa.free(uuid);
        const updated_at = try self.gpa.dupe(u8, res.updated_at);
        errdefer self.gpa.free(updated_at);
        const target = try self.gpa.dupe(u8, if (mine) |m| m.id else c.id);
        errdefer self.gpa.free(target);
        const job = try self.gpa.create(ReactJob);
        job.* = .{ .uuid = uuid, .updated_at = updated_at, .target = target, .emoji = e, .add = mine == null };

        self.setStatus(.info, "{s} {s}…", .{ if (job.add) "adding" else "taking back", e.glyph });
        self.group.concurrent(self.io, reactTask, .{ self, job }) catch {
            job.destroy(self.gpa);
            return self.setStatus(.err, "couldn't start sending the reaction", .{});
        };
        self.reacting = true;
    }

    fn reactTask(self: *App, job: *ReactJob) void {
        var arena: std.heap.ArenaAllocator = .init(self.gpa);
        defer arena.deinit();
        var diag: linear.Diagnostic = .{};
        const sent = if (job.add)
            self.client.react(arena.allocator(), job.target, job.emoji.name, &diag)
        else
            self.client.unreact(arena.allocator(), job.target, &diag);
        sent catch |err| {
            job.failed = true;
            job.message = self.gpa.dupe(u8, failMessage(diag, err)) catch "";
        };
        self.loop.postEvent(.{ .reacted = job }) catch job.destroy(self.gpa);
    }

    fn onReacted(self: *App, job: *ReactJob) void {
        defer job.destroy(self.gpa);
        self.reacting = false;
        if (job.failed) return self.setStatus(.err, "couldn't react: {s}", .{job.message});
        self.setStatus(.ok, "{s} {s}", .{ job.emoji.glyph, if (job.add) "added" else "taken back" });
        self.loadActivity(job.uuid, job.updated_at);
    }

    // ------------------------------------------------------------ assign and status

    /// `a` or `S`: open the picker on the selected issue.
    fn startPick(self: *App, kind: picker.Kind) !void {
        const tab = self.activeTab() orelse return;
        const issue = tab.selected() orelse return self.setStatus(.err, "no issue selected", .{});
        if (issue.team_id.len == 0) return self.setStatus(.err, "refresh first (r): this list is from before ltui knew teams", .{});
        if (self.pick) |p| p.destroy(self.gpa);
        self.pick = null;

        const uuid = try self.gpa.dupe(u8, issue.uuid);
        errdefer self.gpa.free(uuid);
        const identifier = try self.gpa.dupe(u8, issue.identifier);
        errdefer self.gpa.free(identifier);
        const team_id = try self.gpa.dupe(u8, issue.team_id);
        errdefer self.gpa.free(team_id);
        const current_id = try self.gpa.dupe(u8, if (kind == .assignee) issue.assignee_id else issue.state_id);
        self.pick = .{ .kind = kind, .uuid = uuid, .identifier = identifier, .team_id = team_id, .current_id = current_id };

        self.input.clearRetainingCapacity();
        self.mode = .pick;
        self.loadChoices(issue.team_id);
        self.placePick();
    }

    fn closePick(self: *App) void {
        if (self.pick) |p| p.destroy(self.gpa);
        self.pick = null;
        self.input.clearRetainingCapacity();
        self.mode = .normal;
    }

    /// What the open picker shows right now.
    pub const PickView = union(enum) {
        loading,
        failed: []const u8,
        /// `total` is how many there are before narrowing, so the box can
        /// keep its size while you type.
        ready: struct { options: []picker.Option, total: usize },
    };

    /// The open picker's options, narrowed by what's typed. Allocated in `arena`.
    pub fn pickView(self: *App, arena: std.mem.Allocator) PickView {
        const p = self.pick orelse return .loading;
        if (p.fixed) |fixed| {
            const query = std.mem.trim(u8, self.inputText(arena) catch return .loading, " ");
            var kept: std.ArrayList(picker.Option) = .empty;
            for (fixed) |o| {
                if (query.len == 0 or filter.containsIgnoreCase(o.label, query) or filter.containsIgnoreCase(o.detail, query))
                    kept.append(arena, o) catch return .loading;
            }
            return .{ .ready = .{ .options = kept.items, .total = fixed.len } };
        }
        const slot = self.choices.get(p.team_id) orelse return .loading;
        const r = slot.result orelse return .loading;
        const choices = switch (r.outcome) {
            .ready => |c| c,
            .failed => |msg| return .{ .failed = msg },
        };
        const query = self.inputText(arena) catch return .loading;
        const all = picker.options(arena, p.kind, choices, p.current_id, "") catch return .loading;
        const opts = if (query.len == 0) all else picker.options(arena, p.kind, choices, p.current_id, query) catch return .loading;
        return .{ .ready = .{ .options = opts, .total = all.len } };
    }

    pub fn inputText(self: *App, arena: std.mem.Allocator) ![]const u8 {
        return std.mem.concat(arena, u8, &.{ self.input.buf.firstHalf(), self.input.buf.secondHalf() });
    }

    /// Once the choices are in, start the cursor on "Me" or the current state.
    fn placePick(self: *App) void {
        // `|*p|`: a pointer into `self.pick`, so the changes stick.
        const p = if (self.pick) |*pp| pp else return;
        if (p.placed) return;
        var arena: std.heap.ArenaAllocator = .init(self.gpa);
        defer arena.deinit();
        switch (self.pickView(arena.allocator())) {
            .ready => |r| {
                p.choice = picker.start(p.kind, r.options);
                p.placed = true;
            },
            .loading, .failed => {},
        }
    }

    fn onPickKey(self: *App, key: vaxis.Key) !void {
        const Key = vaxis.Key;
        var arena: std.heap.ArenaAllocator = .init(self.gpa);
        defer arena.deinit();
        const p = if (self.pick) |*pp| pp else return self.closePick();
        const opts: []picker.Option = switch (self.pickView(arena.allocator())) {
            .ready => |r| r.options,
            .loading, .failed => &.{},
        };

        if (key.matches(Key.escape, .{})) {
            // Esc in a run's picker cancels the whole action.
            if (p.for_run) self.cancelRun() else self.closePick();
        } else if (key.matches(Key.enter, .{})) {
            if (p.choice >= opts.len) return;
            if (!p.for_run) return self.sendUpdate(opts[p.choice]);
            if (self.runEnterAccepted()) try self.answer(opts[p.choice]);
        } else if (key.matches(Key.down, .{}) or key.matches('n', .{ .ctrl = true }) or key.matches(Key.tab, .{})) {
            if (p.choice + 1 < opts.len) p.choice += 1;
        } else if (key.matches(Key.up, .{}) or key.matches('p', .{ .ctrl = true }) or key.matches(Key.tab, .{ .shift = true })) {
            p.choice -|= 1;
        } else {
            // Anything else edits what's typed; the list narrows and the
            // cursor goes back to the best match.
            try self.input.update(.{ .key_press = key });
            p.choice = 0;
            p.placed = true;
        }
    }

    /// Fetch a team's choices, unless we have them or they're on the way.
    /// A failed fetch is tried again the next time a picker opens.
    fn loadChoices(self: *App, team_id: []const u8) void {
        const gop = self.choices.getOrPut(self.gpa, team_id) catch return;
        if (!gop.found_existing) {
            gop.key_ptr.* = self.gpa.dupe(u8, team_id) catch {
                self.choices.removeByPtr(gop.key_ptr);
                return;
            };
            gop.value_ptr.* = .{};
        }
        const slot = gop.value_ptr;
        if (slot.loading) return;
        if (slot.result) |r| {
            if (r.outcome == .ready) return;
            r.destroy(self.gpa);
            slot.result = null;
        }

        const res = self.gpa.create(ChoicesResult) catch return;
        res.* = .{ .arena = .init(self.gpa), .team_id = "", .outcome = .{ .failed = "" } };
        res.team_id = res.arena.allocator().dupe(u8, team_id) catch return res.destroy(self.gpa);
        self.group.concurrent(self.io, choicesTask, .{ self, res }) catch return res.destroy(self.gpa);
        slot.loading = true;
    }

    fn choicesTask(self: *App, res: *ChoicesResult) void {
        var diag: linear.Diagnostic = .{};
        res.outcome = if (self.client.teamChoices(res.arena.allocator(), res.team_id, &diag)) |c|
            .{ .ready = c }
        else |err|
            .{ .failed = failMessage(diag, err) };
        self.loop.postEvent(.{ .choices_done = res }) catch res.destroy(self.gpa);
    }

    fn onChoicesDone(self: *App, res: *ChoicesResult) void {
        const slot = self.choices.getPtr(res.team_id) orelse return res.destroy(self.gpa);
        slot.loading = false;
        if (slot.result) |old| old.destroy(self.gpa);
        slot.result = res;
        self.placePick();
        // A run waiting on this team goes on, or stops if it can't.
        const run = self.run orelse return;
        const w = run.waiting orelse return;
        if (w != .team or !std.mem.eql(u8, w.team, res.team_id)) return;
        switch (res.outcome) {
            .ready => self.advance(.data),
            .failed => |msg| self.failRun("couldn't load the team's statuses and labels: {s}", .{msg}),
        }
    }

    /// Whether a team's choices are on their way.
    fn choicesLoading(self: *App, team_id: []const u8) bool {
        const slot = self.choices.get(team_id) orelse return false;
        return slot.loading;
    }

    /// Send the picked option to Linear and close the picker.
    fn sendUpdate(self: *App, opt: picker.Option) !void {
        const p = self.pick orelse return;
        defer self.closePick();
        if (opt.current) return self.setStatus(.info, "{s} is already {s}", .{
            p.identifier,
            if (p.kind == .status) opt.label else if (opt.id == null) "unassigned" else if (std.mem.eql(u8, opt.label, "Me")) "yours" else opt.label,
        });
        if (self.updating) return self.setStatus(.info, "still sending the last change", .{});

        const done = try switch (p.kind) {
            .status => std.fmt.allocPrint(self.gpa, "{s} → {s}", .{ p.identifier, opt.label }),
            .assignee => if (opt.id == null)
                std.fmt.allocPrint(self.gpa, "Unassigned {s}", .{p.identifier})
            else if (std.mem.eql(u8, opt.label, "Me"))
                std.fmt.allocPrint(self.gpa, "Assigned {s} to you", .{p.identifier})
            else
                std.fmt.allocPrint(self.gpa, "Assigned {s} to {s}", .{ p.identifier, opt.label }),
        };
        errdefer self.gpa.free(done);
        const doing = try switch (p.kind) {
            .status => std.fmt.allocPrint(self.gpa, "move {s}", .{p.identifier}),
            .assignee => std.fmt.allocPrint(self.gpa, "assign {s}", .{p.identifier}),
        };
        errdefer self.gpa.free(doing);
        const uuid = try self.gpa.dupe(u8, p.uuid);
        errdefer self.gpa.free(uuid);
        const value: ?[]u8 = if (opt.id) |id| try self.gpa.dupe(u8, id) else null;
        errdefer if (value) |v| self.gpa.free(v);
        const job = try self.gpa.create(UpdateJob);
        job.* = .{ .uuid = uuid, .value = value, .kind = p.kind, .done = done, .doing = doing };

        self.setStatus(.info, "{s}…", .{done});
        self.group.concurrent(self.io, updateTask, .{ self, job }) catch {
            job.destroy(self.gpa);
            return self.setStatus(.err, "couldn't start sending the change", .{});
        };
        self.updating = true;
    }

    fn updateTask(self: *App, job: *UpdateJob) void {
        var arena: std.heap.ArenaAllocator = .init(self.gpa);
        defer arena.deinit();
        var diag: linear.Diagnostic = .{};
        const change: linear.Client.Change = switch (job.kind) {
            .assignee => .{ .assignee = job.value },
            .status => .{ .state = job.value orelse "" },
        };
        self.client.update(arena.allocator(), job.uuid, change, &diag) catch |err| {
            job.failed = true;
            job.message = self.gpa.dupe(u8, failMessage(diag, err)) catch "";
        };
        self.loop.postEvent(.{ .updated = job }) catch job.destroy(self.gpa);
    }

    fn onUpdated(self: *App, job: *UpdateJob) void {
        defer job.destroy(self.gpa);
        self.updating = false;
        if (job.failed) return self.setStatus(.err, "couldn't {s}: {s}", .{ job.doing, job.message });
        self.setStatus(.ok, "{s}", .{job.done});
        // The issue may not belong in this tab any more, and its activity
        // has a new entry; a refresh shows both. Restarting it (rather than
        // waiting on one already running) makes sure it starts after the change.
        if (self.activeTab() != null) self.reload(self.active);
        self.restartRefreshTimer();
    }

    // ------------------------------------------------------------ actions
    //
    // A run goes: fetch the issue's labels → resolve its steps, loading
    // teams and team data as asked and opening a picker for each question
    // → the summary (unless the action doesn't confirm) → one update to
    // Linear in the background → its commands, filled in from the issue as
    // it is after the update → the footer says how it went.

    /// Space: open the action menu on the selected issue, with an empty
    /// search. Typing goes to `input`.
    fn openMenu(self: *App) void {
        const tab = self.activeTab() orelse return;
        if (tab.selected() == null) return self.setStatus(.err, "no issue selected", .{});
        self.cancelWaitingRun();
        self.input.clearRetainingCapacity();
        self.menu_choice = 0;
        self.mode = .menu;
    }

    /// The menu's entries as narrowed by the search, best first.
    pub fn menuView(self: *App, arena: std.mem.Allocator) ![]MenuEntry {
        const entries = try menuEntries(arena, self.cfg);
        return searchMenu(arena, entries, try self.inputText(arena));
    }

    fn onMenuKey(self: *App, key: vaxis.Key) !void {
        const Key = vaxis.Key;
        var arena: std.heap.ArenaAllocator = .init(self.gpa);
        defer arena.deinit();
        // Slugs point into config, so they outlive `arena`.
        const shown = try self.menuView(arena.allocator());
        if (key.matches(Key.escape, .{})) {
            self.mode = .normal;
        } else if (key.matches(Key.down, .{}) or key.matches('n', .{ .ctrl = true }) or key.matches(Key.tab, .{})) {
            if (self.menu_choice + 1 < shown.len) self.menu_choice += 1;
        } else if (key.matches(Key.up, .{}) or key.matches('p', .{ .ctrl = true }) or key.matches(Key.tab, .{ .shift = true })) {
            self.menu_choice -|= 1;
        } else if (key.matches(Key.enter, .{})) {
            if (self.menu_choice >= shown.len) return;
            self.mode = .normal;
            try self.startAction(shown[self.menu_choice].slug);
        } else {
            // Everything else edits the search; the best match is on top.
            try self.input.update(.{ .key_press = key });
            self.menu_choice = 0;
        }
    }

    /// Run the action named `name` on the selected issue, from the menu or
    /// a keybinding.
    fn startAction(self: *App, name: []const u8) !void {
        // A run still waiting for data gives way to what you asked for now,
        // saying so (the new action's own footer, if any, follows).
        self.cancelWaitingRun();
        self.dropRun();
        if (std.mem.eql(u8, name, "assign")) return self.startPick(.assignee);
        if (std.mem.eql(u8, name, "status")) return self.startPick(.status);
        if (std.mem.eql(u8, name, "comment")) return self.startComment();
        if (std.mem.eql(u8, name, "reply")) return self.startReply();
        if (std.mem.eql(u8, name, "react")) return self.startReact();
        for (self.cfg.actions) |a| if (std.mem.eql(u8, a.slug, name)) {
            // Only commands, and nothing to confirm: just run them.
            if (!a.hasLinearStep() and !a.confirms()) return self.runCommands(a);
            return self.beginRun(a);
        };
        self.setStatus(.err, "no action named \"{s}\"", .{name});
    }

    /// Start a run of `a` on the selected issue: copy what it needs, then
    /// fetch the issue's labels (when a step changes Linear) and go on.
    fn beginRun(self: *App, a: action.Action) !void {
        if (self.applying) return self.setStatus(.info, "still applying the last action", .{});
        const tab = self.activeTab() orelse return;
        const issue = tab.selected() orelse return self.setStatus(.err, "no issue selected", .{});
        const changes_linear = a.hasLinearStep();
        if (changes_linear and issue.team_id.len == 0)
            return self.setStatus(.err, "refresh first (r): this list is from before ltui knew teams", .{});

        const run = try self.gpa.create(Run);
        run.* = .{ .arena = .init(self.gpa), .action = undefined, .ticket = undefined, .uuid = "", .issue = undefined, .answers = &.{} };
        errdefer run.destroy(self.gpa);
        const ra = run.arena.allocator();
        run.action = try copyAction(ra, a);
        run.issue = try copyIssue(ra, issue);
        run.uuid = run.issue.uuid;
        run.ticket = ticketOf(run.issue);
        run.answers = try ra.alloc(?[]const u8, run.action.steps.len);
        @memset(run.answers, null);
        self.run_id +%= 1;
        run.id = self.run_id;
        if (changes_linear) {
            self.loadIssueLabels(run) catch {
                // Like a failed teams fetch: say so, and the app goes on.
                self.setStatus(.err, "{s}: couldn't start", .{a.slug});
                run.destroy(self.gpa);
                return;
            };
            run.waiting = .labels;
        } else {
            // Only commands: no step looks at the labels.
            run.current = .{ .labels = &.{}, .cycle_id = null };
            run.ticket.current = run.current.?;
        }
        self.dropRun(); // one run at a time (startAction has already dropped it)
        self.run = run;
        if (changes_linear) self.setStatus(.info, "{s}: loading…", .{a.slug}) else self.advance(.key);
    }

    fn loadIssueLabels(self: *App, run: *Run) !void {
        const res = try self.gpa.create(LabelsResult);
        res.* = .{ .arena = .init(self.gpa), .run_id = run.id, .uuid = "", .outcome = .{ .failed = "" } };
        errdefer res.destroy(self.gpa);
        res.uuid = try res.arena.allocator().dupe(u8, run.uuid);
        try self.group.concurrent(self.io, labelsTask, .{ self, res });
    }

    fn labelsTask(self: *App, res: *LabelsResult) void {
        var diag: linear.Diagnostic = .{};
        res.outcome = if (self.client.issueNow(res.arena.allocator(), res.uuid, &diag)) |l|
            .{ .ready = l }
        else |err|
            .{ .failed = failMessage(diag, err) };
        self.loop.postEvent(.{ .labels_done = res }) catch res.destroy(self.gpa);
    }

    fn onLabelsDone(self: *App, res: *LabelsResult) void {
        defer res.destroy(self.gpa);
        const run = self.run orelse return;
        if (run.id != res.run_id) return; // for a run that was dropped
        switch (res.outcome) {
            .failed => |msg| self.failRun("couldn't load {s}: {s}", .{ run.ticket.identifier, msg }),
            .ready => |fresh| {
                // The list the run started from can be minutes old: resolve
                // against the issue as Linear has it now.
                run.ticket = ticketNow(run.arena.allocator(), run.ticket.identifier, fresh) catch return self.failRun("out of memory", .{});
                run.current = run.ticket.current;
                self.advance(.data);
            },
        }
    }

    /// Fetch the list of teams, unless it's on its way.
    fn loadTeams(self: *App) !void {
        if (self.teams_loading) return;
        const res = try self.gpa.create(TeamsResult);
        res.* = .{ .arena = .init(self.gpa), .outcome = .{ .failed = "" } };
        errdefer res.destroy(self.gpa);
        try self.group.concurrent(self.io, teamsTask, .{ self, res });
        self.teams_loading = true;
    }

    fn teamsTask(self: *App, res: *TeamsResult) void {
        var diag: linear.Diagnostic = .{};
        res.outcome = if (self.client.teams(res.arena.allocator(), &diag)) |t|
            .{ .ready = t }
        else |err|
            .{ .failed = failMessage(diag, err) };
        self.loop.postEvent(.{ .teams_done = res }) catch res.destroy(self.gpa);
    }

    fn onTeamsDone(self: *App, res: *TeamsResult) void {
        self.teams_loading = false;
        const waiting = if (self.run) |r| (if (r.waiting) |w| w == .teams else false) else false;
        switch (res.outcome) {
            .failed => |msg| {
                // Not kept: the next run asks again.
                defer res.destroy(self.gpa);
                if (waiting) self.failRun("couldn't load teams: {s}", .{msg});
            },
            .ready => {
                if (self.all_teams) |old| old.destroy(self.gpa);
                self.all_teams = res;
                if (waiting) self.advance(.data);
            },
        }
    }

    fn teamList(self: *App) ?[]const model.Team {
        const t = self.all_teams orelse return null;
        return switch (t.outcome) {
            .ready => |list| list,
            .failed => null,
        };
    }

    /// Work out the run as far as the data allows, then wait, ask, stop,
    /// or show the summary. Called again whenever something it waits for
    /// arrives or a question is answered.
    /// `by`: a key press (an answer, or starting the run), or data that
    /// arrived on its own.
    fn advance(self: *App, by: Trigger) void {
        const run = self.run orelse return;
        // You've opened something else meanwhile (normally that already
        // cancelled it): its picker or summary must not take over keys
        // meant for that.
        if (self.mode != .normal) {
            self.setStatus(.info, "{s}: cancelled", .{run.action.slug});
            return self.dropRun();
        }
        self.tryAdvance(by) catch |err| self.failRun("{s}", .{@errorName(err)});
    }

    const Trigger = enum { key, data };

    /// Leaving the list for another mode (menu, filter, help) cancels a run
    /// still waiting for data, so it can't pop up over what you opened.
    fn cancelWaitingRun(self: *App) void {
        const run = self.run orelse return;
        if (run.waiting == null) return;
        self.setStatus(.info, "{s}: cancelled", .{run.action.slug});
        self.dropRun();
    }

    /// Whether Enter may answer the run's picker or confirm its summary
    /// yet; see `enterAccepted`.
    fn runEnterAccepted(self: *App) bool {
        const run = self.run orelse return true;
        return enterAccepted(run.shown_at, std.Io.Clock.awake.now(self.io).nanoseconds);
    }

    fn tryAdvance(self: *App, by: Trigger) !void {
        const run = self.run orelse return;
        if (run.current == null) {
            run.waiting = .labels;
            return;
        }
        const ra = run.arena.allocator();
        var scratch: std.heap.ArenaAllocator = .init(self.gpa);
        defer scratch.deinit();
        var data: std.ArrayList(resolve.TeamData) = .empty;
        var it = self.choices.iterator();
        while (it.next()) |e| if (e.value_ptr.result) |r| if (r.outcome == .ready) {
            try data.append(scratch.allocator(), .{ .team_id = e.key_ptr.*, .choices = r.outcome.ready });
        };
        // What resolve returns can point into the team data above, which
        // isn't the run's; everything kept is copied into the run's arena.
        const result = try resolve.resolve(ra, .{
            .steps = run.action.steps,
            .ticket = run.ticket,
            .teams = self.teamList(),
            .team_data = data.items,
            .answers = run.answers,
        });
        run.waiting = null;
        // A box that ignores Enter for a moment (see `guardsEnter`) counts
        // from now.
        const opened = std.Io.Clock.awake.now(self.io).nanoseconds;
        run.shown_at = null;
        switch (result) {
            .need_teams => {
                run.waiting = .teams;
                self.loadTeams() catch return self.failRun("couldn't start loading teams", .{});
                self.setStatus(.info, "{s}: loading…", .{run.action.slug});
            },
            .need_team => |id| {
                const team = try ra.dupe(u8, id);
                run.waiting = .{ .team = team };
                self.loadChoices(team);
                if (!self.choicesLoading(team)) return self.failRun("couldn't start loading the team's statuses and labels", .{});
                self.setStatus(.info, "{s}: loading…", .{run.action.slug});
            },
            .ask => |q| {
                if (guardsEnter(.picker, by)) run.shown_at = opened;
                try self.askRun(run, q);
            },
            .fail => |msg| self.failRun("{s}", .{msg}),
            .ready => |plan| {
                run.plan = try copyPlan(ra, plan);
                if (plan.nothing_to_do) {
                    self.setStatus(.info, "{s}: nothing to change", .{run.ticket.identifier});
                    return self.dropRun();
                }
                if (!showsSummary(run.action, plan)) return self.apply();
                if (self.status.kind == .info) self.status.kind = .none; // done loading
                if (guardsEnter(.summary, by)) run.shown_at = opened;
                self.mode = .summary;
            },
        }
    }

    /// Open the picker on a run's question.
    fn askRun(self: *App, run: *Run, q: resolve.Ask) !void {
        const ra = run.arena.allocator();
        const opts = try copyOptions(ra, q.options);
        const title = try ra.dupe(u8, q.title);
        // Status questions draw their options in the states' colors.
        const kind: picker.Kind = switch (run.action.steps[q.step]) {
            .status => .status,
            .ask => |k| if (k == .status) .status else .assignee,
            else => .assignee,
        };
        if (self.pick) |p| p.destroy(self.gpa);
        self.pick = null;
        const uuid = try self.gpa.dupe(u8, run.uuid);
        errdefer self.gpa.free(uuid);
        const identifier = try self.gpa.dupe(u8, run.ticket.identifier);
        errdefer self.gpa.free(identifier);
        const team_id = try self.gpa.dupe(u8, "");
        errdefer self.gpa.free(team_id);
        const current_id = try self.gpa.dupe(u8, "");
        self.pick = .{
            .kind = kind,
            .uuid = uuid,
            .identifier = identifier,
            .team_id = team_id,
            .current_id = current_id,
            .fixed = opts,
            .for_run = true,
            .title = title,
        };
        run.asking = q.step;
        self.input.clearRetainingCapacity();
        self.mode = .pick;
        self.placePick();
    }

    /// The run's open question is answered with `opt`; go on.
    fn answer(self: *App, opt: picker.Option) !void {
        const run = self.run orelse return self.closePick();
        // The unassigned option's id is "": unassign.
        run.answers[run.asking] = try run.arena.allocator().dupe(u8, opt.id orelse "");
        self.closePick();
        self.advance(.key);
    }

    fn onSummaryKey(self: *App, key: vaxis.Key) void {
        const Key = vaxis.Key;
        if (key.matches(Key.enter, .{})) {
            if (self.runEnterAccepted()) self.apply();
        } else if (key.matches(Key.escape, .{}) or key.matches('q', .{})) {
            self.cancelRun();
        }
    }

    /// Send the run's plan to Linear and run its commands, in the
    /// background. The task owns the run from here.
    fn apply(self: *App) void {
        const run = self.run orelse return;
        if (run.plan == null) return;
        if (self.applying) return self.setStatus(.info, "still applying the last action", .{});
        // Made here so the task never reads App's environment.
        run.env = self.env.clone(run.arena.allocator()) catch return self.failRun("out of memory", .{});
        if (self.mode == .summary) self.mode = .normal;
        self.run = null;
        if (hasChanges(run.plan.?.changes))
            self.setStatus(.info, "{s}: updating {s}…", .{ run.action.slug, run.ticket.identifier })
        else
            self.setStatus(.info, "running {s}…", .{run.action.slug});
        self.group.concurrent(self.io, applyTask, .{ self, run }) catch {
            self.setStatus(.err, "couldn't start {s}", .{run.action.slug});
            run.destroy(self.gpa);
            return;
        };
        self.applying = true;
    }

    fn applyTask(self: *App, run: *Run) void {
        self.applyRun(run);
        self.loop.postEvent(.{ .action_applied = run }) catch run.destroy(self.gpa);
    }

    /// The update (when there's anything to change), then the commands in
    /// order, stopping at the first failure. Runs on the task's thread and
    /// touches only the run.
    fn applyRun(self: *App, run: *Run) void {
        const ra = run.arena.allocator();
        const plan = run.plan.?;
        var issue = run.issue;
        if (hasChanges(plan.changes)) {
            var diag: linear.Diagnostic = .{};
            const u = self.client.apply(ra, run.uuid, plan.changes, &diag) catch |err| {
                run.outcome.update_failed = failMessage(diag, err);
                return;
            };
            run.outcome.updated = true;
            // The commands see the issue as it is now.
            issue = afterUpdate(issue, u);
        }
        run.outcome.identifier = issue.identifier;
        if (plan.runs.len == 0) return;
        const env = if (run.env) |*e| e else unreachable; // made by `apply`
        action.putIssueEnv(env, issue) catch {
            run.outcome.run_failed = "out of memory";
            return;
        };
        for (plan.runs) |template| {
            const command = action.renderAlloc(ra, template, issue) catch |err| {
                run.outcome.run_failed = if (err == error.OutOfMemory) "out of memory" else "bad command template";
                return;
            };
            if (runShell(self.io, ra, command, env)) |why| {
                run.outcome.run_failed = why;
                return;
            }
        }
    }

    fn onActionApplied(self: *App, run: *Run) void {
        defer run.destroy(self.gpa);
        self.applying = false;
        const name = run.action.slug;
        const o = run.outcome;
        if (o.update_failed) |msg|
            return self.setStatus(.err, "{s}: couldn't update {s}, nothing changed: {s}", .{ name, run.ticket.identifier, msg });
        if (o.updated) {
            // As after assign or status: the issue may not belong in this
            // tab any more, and its activity has a new entry.
            if (self.activeTab() != null) self.reload(self.active);
            self.restartRefreshTimer();
        }
        if (o.run_failed) |msg| {
            if (o.updated) return self.setStatus(.err, "✗ {s}: {s} was updated, but a command failed: {s}", .{ name, o.identifier, msg });
            return self.setStatus(.err, "✗ {s}: {s}", .{ name, msg });
        }
        if (!o.updated) return self.setStatus(.ok, "✓ {s}", .{name});
        const ra = run.arena.allocator();
        const what = std.mem.join(ra, " · ", run.plan.?.summary) catch "";
        if (std.mem.eql(u8, o.identifier, run.ticket.identifier))
            self.setStatus(.ok, "✓ {s}: {s}: {s}", .{ name, o.identifier, what })
        else
            self.setStatus(.ok, "✓ {s}: {s} (now {s}): {s}", .{ name, run.ticket.identifier, o.identifier, what });
    }

    /// Esc on a run's picker or summary: stop, having sent nothing.
    fn cancelRun(self: *App) void {
        const run = self.run orelse return self.closePick();
        self.setStatus(.info, "{s}: cancelled; nothing changed", .{run.action.slug});
        self.dropRun();
    }

    /// Stop the run with an error in the footer, prefixed with its name.
    fn failRun(self: *App, comptime fmt: []const u8, args: anytype) void {
        const run = self.run orelse return;
        // Formatted before the run (which may hold `args`) is freed.
        self.setStatus(.err, "{s}: " ++ fmt, .{run.action.slug} ++ args);
        self.dropRun();
    }

    /// Forget the run that isn't applying, with its picker or summary.
    fn dropRun(self: *App) void {
        const run = self.run orelse return;
        if (self.pick) |p| if (p.for_run) self.closePick();
        if (self.mode == .summary) self.mode = .normal;
        self.run = null;
        run.destroy(self.gpa);
    }

    // ------------------------------------------------------------ comments

    /// `c`: write a new comment on the selected issue.
    fn startComment(self: *App) !void {
        const tab = self.activeTab() orelse return;
        const issue = tab.selected() orelse return self.setStatus(.err, "no issue selected", .{});
        try self.beginCompose(issue, null);
    }

    /// `R`: pick a comment to reply to, starting with the one you're reading.
    fn startReply(self: *App) void {
        const tab = self.activeTab() orelse return;
        const issue = tab.selected() orelse return self.setStatus(.err, "no issue selected", .{});
        // Comments live in the preview, so make sure there is one.
        if (self.preview_area == null) self.fullscreen = true;
        const a = self.readyActivity(issue.uuid) orelse
            return self.setStatus(.info, "activity is still loading; try again in a moment", .{});
        const n = a.commentCount();
        if (n == 0) return self.setStatus(.info, "no comments to reply to; c writes a new one", .{});
        self.react_target = self.commentOnScreen(issue.uuid, n);
        self.react_follow = true;
        self.mode = .reply;
    }

    fn onReplyKey(self: *App, key: vaxis.Key) !void {
        const Key = vaxis.Key;
        if (key.matches(Key.escape, .{}) or key.matches('q', .{}) or key.matches('R', .{})) {
            self.mode = .normal;
        } else if (key.matches('j', .{}) or key.matches(Key.down, .{})) {
            self.moveReactTarget(1);
        } else if (key.matches('k', .{}) or key.matches(Key.up, .{})) {
            self.moveReactTarget(-1);
        } else if (key.matches(Key.enter, .{})) {
            self.mode = .normal;
            const tab = self.activeTab() orelse return;
            const issue = tab.selected() orelse return;
            try self.beginCompose(issue, self.react_target);
        }
    }

    /// Get ready to write on `issue`: a new comment, or a reply to its
    /// `reply_to`th comment. The editor opens next (see `editor_wanted`).
    fn beginCompose(self: *App, issue: model.Issue, reply_to: ?usize) !void {
        if (self.commenting) return self.setStatus(.info, "still posting the last comment", .{});
        // The comment answered, and the one that starts its thread.
        var answered: ?struct { model.Entry, model.Comment } = null;
        if (reply_to) |n| {
            const act = self.readyActivity(issue.uuid) orelse
                return self.setStatus(.info, "activity is still loading; try again in a moment", .{});
            const e = act.commentEntry(n) orelse return;
            answered = .{ e, act.threadStart(n) orelse return };
        }
        const c = try self.gpa.create(Compose);
        c.* = .{ .arena = .init(self.gpa), .key = "", .uuid = "", .updated_at = "", .note = .{ .identifier = "", .title = "" } };
        errdefer c.destroy(self.gpa);
        const a = c.arena.allocator();
        c.uuid = try a.dupe(u8, issue.uuid);
        c.updated_at = try a.dupe(u8, issue.updated_at);
        c.note = .{ .identifier = try a.dupe(u8, issue.identifier), .title = try a.dupe(u8, issue.title) };
        c.key = c.uuid;
        if (answered) |pair| {
            const e, const thread = pair;
            const buf = try a.create(columns.TimeBuf);
            const since = columns.ago(buf, e.at, self.now());
            c.note.reply_to = .{
                .author = try a.dupe(u8, e.actor),
                .ago = if (since.len > 0) try std.fmt.allocPrint(a, "{s} ago", .{since}) else "",
                .body = try a.dupe(u8, e.what.comment.body),
            };
            c.parent_id = try a.dupe(u8, thread.id);
            c.key = try std.fmt.allocPrint(a, "{s}/{s}", .{ c.uuid, thread.id });
        }
        self.closeCompose();
        self.compose = c;
        self.editor_wanted = true;
    }

    fn closeCompose(self: *App) void {
        if (self.compose) |c| c.destroy(self.gpa);
        self.compose = null;
        if (self.mode == .confirm) self.mode = .normal;
    }

    /// Seconds since the epoch.
    fn now(self: *App) i64 {
        return @intCast(@divFloor(std.Io.Clock.real.now(self.io).nanoseconds, std.time.ns_per_s));
    }

    /// Called by main just before it hands the terminal to the editor:
    /// writes the file to edit and returns the command that opens it. null
    /// (with the reason in the footer) when there's nothing to edit.
    pub fn editorStart(self: *App) ?[]const []const u8 {
        const c = self.compose orelse return null;
        return self.writeEditorFile(c) catch |err| {
            self.setStatus(.err, "couldn't write the comment to a file: {s}", .{@errorName(err)});
            self.closeCompose();
            return null;
        };
    }

    fn writeEditorFile(self: *App, c: *Compose) ![]const []const u8 {
        const a = c.arena.allocator();
        const text = try draft.template(a, self.drafts.get(c.key) orelse "", c.note);
        const dir = std.mem.trimEnd(u8, nonEmpty(self.env.get("TMPDIR")) orelse "/tmp", "/");
        const stamp = std.Io.Clock.real.now(self.io).nanoseconds;
        c.path = try std.fmt.allocPrint(a, "{s}/ltui-{s}-{d}.md", .{ dir, c.note.identifier, stamp });
        try std.Io.Dir.cwd().writeFile(self.io, .{ .sub_path = c.path, .data = text, .flags = .{ .exclusive = true } });
        // Through the shell, so an editor setting with arguments ("code -w") works.
        const editor = nonEmpty(self.env.get("VISUAL")) orelse nonEmpty(self.env.get("EDITOR")) orelse "vi";
        const script = try std.fmt.allocPrint(a, "{s} \"$1\"", .{editor});
        return try a.dupe([]const u8, &.{ "/bin/sh", "-c", script, "ltui", c.path });
    }

    /// Called by main once the editor has quit: `ran` is whether it exited
    /// cleanly, or why it couldn't start. Shows what you wrote to confirm,
    /// or drops it when it's empty.
    pub fn editorClosed(self: *App, ran: anyerror!bool) void {
        const c = self.compose orelse return;
        defer std.Io.Dir.cwd().deleteFile(self.io, c.path) catch {};
        const ok = ran catch |err| {
            self.setStatus(.err, "couldn't open your editor: {s}", .{@errorName(err)});
            return self.closeCompose();
        };
        // Like `:cq` in vim: quitting with an error leaves things as they were.
        if (!ok) {
            self.setStatus(.info, "the editor quit with an error, so nothing changed", .{});
            return self.closeCompose();
        }
        const text = std.Io.Dir.cwd().readFileAlloc(self.io, c.path, self.gpa, .limited(1024 * 1024)) catch |err| {
            self.setStatus(.err, "couldn't read the comment back: {s}", .{@errorName(err)});
            return self.closeCompose();
        };
        defer self.gpa.free(text);
        const body = draft.extract(text);
        if (body.len == 0) {
            self.dropDraft(c.key);
            self.setStatus(.info, "nothing written, so nothing posted", .{});
            return self.closeCompose();
        }
        self.saveDraft(c.key, body) catch {
            self.setStatus(.err, "out of memory keeping the comment", .{});
            return self.closeCompose();
        };
        self.mode = .confirm;
    }

    /// The text waiting to be posted, while its box is open.
    pub fn confirmText(self: *App) []const u8 {
        const c = self.compose orelse return "";
        return self.drafts.get(c.key) orelse "";
    }

    fn onConfirmKey(self: *App, key: vaxis.Key) !void {
        const Key = vaxis.Key;
        if (key.matches(Key.enter, .{})) {
            try self.postComment();
        } else if (key.matches('e', .{})) {
            self.mode = .normal;
            self.editor_wanted = true;
        } else if (key.matches(Key.escape, .{}) or key.matches('q', .{})) {
            const reply = if (self.compose) |c| c.parent_id != null else false;
            self.closeCompose();
            if (reply)
                self.setStatus(.info, "draft kept; R on that thread opens it again", .{})
            else
                self.setStatus(.info, "draft kept; c opens it again", .{});
        }
    }

    fn postComment(self: *App) !void {
        const c = self.compose orelse return;
        const body = self.drafts.get(c.key) orelse return self.closeCompose();
        const job = try self.gpa.create(CommentJob);
        job.* = .{ .arena = .init(self.gpa), .key = "", .uuid = "", .updated_at = "", .identifier = "", .body = "", .parent_id = null };
        errdefer job.destroy(self.gpa);
        const a = job.arena.allocator();
        job.key = try a.dupe(u8, c.key);
        job.uuid = try a.dupe(u8, c.uuid);
        job.updated_at = try a.dupe(u8, c.updated_at);
        job.identifier = try a.dupe(u8, c.note.identifier);
        job.body = try a.dupe(u8, body);
        if (c.parent_id) |p| job.parent_id = try a.dupe(u8, p);

        self.group.concurrent(self.io, commentTask, .{ self, job }) catch {
            job.destroy(self.gpa);
            return self.setStatus(.err, "couldn't start posting the comment; it's kept as a draft", .{});
        };
        self.commenting = true;
        self.closeCompose();
        self.setStatus(.info, "posting on {s}…", .{job.identifier});
    }

    fn commentTask(self: *App, job: *CommentJob) void {
        var arena: std.heap.ArenaAllocator = .init(self.gpa);
        defer arena.deinit();
        var diag: linear.Diagnostic = .{};
        self.client.comment(arena.allocator(), job.uuid, job.body, job.parent_id, &diag) catch |err| {
            job.failed = true;
            job.message = job.arena.allocator().dupe(u8, failMessage(diag, err)) catch "";
        };
        self.loop.postEvent(.{ .commented = job }) catch job.destroy(self.gpa);
    }

    fn onCommented(self: *App, job: *CommentJob) void {
        defer job.destroy(self.gpa);
        self.commenting = false;
        const reply = job.parent_id != null;
        if (job.failed) return self.setStatus(.err, "couldn't post on {s}: {s} (draft kept; {s} to try again)", .{
            job.identifier, job.message, if (reply) "R on that thread" else "c",
        });
        self.dropDraft(job.key);
        self.setStatus(.ok, "{s} on {s}", .{ if (reply) "Replied" else "Commented", job.identifier });
        self.loadActivity(job.uuid, job.updated_at);
    }

    fn saveDraft(self: *App, key: []const u8, text: []const u8) !void {
        const copy = try self.gpa.dupe(u8, text);
        errdefer self.gpa.free(copy);
        const gop = try self.drafts.getOrPut(self.gpa, key);
        if (gop.found_existing) {
            self.gpa.free(gop.value_ptr.*);
        } else {
            gop.key_ptr.* = self.gpa.dupe(u8, key) catch |err| {
                self.drafts.removeByPtr(gop.key_ptr);
                return err;
            };
        }
        gop.value_ptr.* = copy;
    }

    fn dropDraft(self: *App, key: []const u8) void {
        const kv = self.drafts.fetchRemove(key) orelse return;
        self.gpa.free(kv.key);
        self.gpa.free(kv.value);
    }

    // ------------------------------------------------------------ images

    /// Forget the images sent to the terminal. The terminal drops them when
    /// another program (the editor) has the screen; they're downloaded again
    /// when next shown.
    pub fn forgetImages(self: *App) void {
        var gone: std.ArrayList([]const u8) = .empty;
        defer gone.deinit(self.gpa);
        var it = self.images.iterator();
        while (it.next()) |e| switch (e.value_ptr.*) {
            .ready => |img| {
                if (self.vx) |vx| if (self.tty) |tty| vx.freeImage(tty, img.id);
                gone.append(self.gpa, e.key_ptr.*) catch return;
            },
            // Still downloading: the task holds the key, so keep it.
            .loading, .failed => {},
        };
        for (gone.items) |key| {
            _ = self.images.remove(key);
            self.gpa.free(key);
        }
    }

    /// Start downloading any of `urls` not already cached.
    pub fn fetchImages(self: *App, urls: []const []const u8) void {
        if (!self.graphics) return;
        for (urls) |url| {
            if (self.images.contains(url)) continue;
            const key = self.gpa.dupe(u8, url) catch return;
            self.images.put(self.gpa, key, .loading) catch {
                self.gpa.free(key);
                return;
            };
            self.spawn(imageTask, .{ self, key });
        }
    }

    fn imageTask(self: *App, url: []const u8) void {
        const res = self.gpa.create(ImageResult) catch return;
        res.* = .{ .url = url, .image = null };
        var arena: std.heap.ArenaAllocator = .init(self.gpa);
        defer arena.deinit();
        if (self.client.download(arena.allocator(), url, images.max_bytes)) |bytes| {
            res.image = images.encode(self.gpa, bytes) catch null;
        } else |_| {}
        self.loop.postEvent(.{ .image_done = res }) catch res.destroy(self.gpa);
    }

    fn onImage(self: *App, res: *ImageResult) void {
        defer res.destroy(self.gpa);
        const entry = self.images.getPtr(res.url) orelse return;
        entry.* = .failed;
        const img = res.image orelse return;
        const vx = self.vx orelse return;
        const tty = self.tty orelse return;
        entry.* = .{ .ready = vx.transmitPreEncodedImage(tty, img.base64, img.width, img.height, .png) catch return };
    }

    // ------------------------------------------------------------ preview scrolling

    fn scrollPreview(self: *App, delta: i32) void {
        const next = @as(i32, self.preview_scroll) + delta;
        // The real bound is clamped when drawing, once the content height is known.
        self.preview_scroll = @intCast(std.math.clamp(next, 0, preview.max_scroll));
    }

    fn onMouse(self: *App, m: vaxis.Mouse) void {
        const step: i32 = switch (m.button) {
            .wheel_up => -3,
            .wheel_down => 3,
            else => return,
        };
        const over_preview = if (self.preview_area) |a| m.col >= 0 and @as(u16, @intCast(m.col)) >= a.col else false;
        if (self.fullscreen or over_preview) {
            self.scrollPreview(step);
        } else if (self.activeTab()) |t| {
            t.moveBy(if (step > 0) 1 else -1);
        }
    }

    pub fn activeTab(self: *App) ?*Tab {
        if (self.active >= self.tabs.items.len) return null;
        return &self.tabs.items[self.active];
    }

    // ------------------------------------------------------------ background work

    /// Run `func(args)` on another thread. If that isn't possible, say so in
    /// the footer rather than crashing.
    fn spawn(self: *App, comptime func: anytype, args: std.meta.ArgsTuple(@TypeOf(func))) void {
        self.group.concurrent(self.io, func, args) catch {
            self.setStatus(.err, "couldn't start a background task", .{});
        };
    }

    fn reload(self: *App, index: usize) void {
        const tab = &self.tabs.items[index];
        tab.generation +%= 1;
        tab.state = .loading;
        self.spawn(fetchTask, .{ self, FetchResult.Kind{ .tab = tab.spec.source }, tab.generation });
    }

    fn fetchTask(self: *App, kind: FetchResult.Kind, generation: u32) void {
        const res = self.gpa.create(FetchResult) catch return;
        res.* = .{ .arena = .init(self.gpa), .kind = kind, .generation = generation, .outcome = undefined };
        const arena = res.arena.allocator();
        var diag: linear.Diagnostic = .{};
        res.outcome = switch (kind) {
            .favorites => if (self.client.favorites(arena, &diag)) |favs|
                .{ .favorites = favs }
            else |err|
                .{ .failed = failMessage(diag, err) },
            .tab => |source| if (self.client.issues(arena, source, &diag)) |list|
                .{ .issues = list }
            else |err|
                .{ .failed = failMessage(diag, err) },
        };
        self.loop.postEvent(.{ .fetched = res }) catch res.destroy(self.gpa);
    }

    fn failMessage(diag: linear.Diagnostic, err: anyerror) []const u8 {
        if (diag.message.len > 0) return diag.message;
        return @errorName(err);
    }

    /// An action made only of commands, rendered for one issue. Everything
    /// is in `arena`; the task frees it when done.
    const ActionJob = struct {
        arena: std.heap.ArenaAllocator,
        /// From config, which outlives the job.
        name: []const u8,
        commands: []const []const u8,
        env: std.process.Environ.Map,

        fn destroy(self: *ActionJob, gpa: std.mem.Allocator) void {
            self.arena.deinit();
            gpa.destroy(self);
        }
    };

    /// Run the job's commands in order, stopping at the first failure.
    fn actionTask(self: *App, job: *ActionJob) void {
        defer job.destroy(self.gpa);
        const res = self.gpa.create(ActionResult) catch return;
        res.* = .{ .name = job.name, .ok = true, .message = &.{} };
        for (job.commands) |command| {
            const why = runShell(self.io, job.arena.allocator(), command, &job.env) orelse continue;
            res.ok = false;
            res.message = self.gpa.dupe(u8, why) catch &.{};
            break;
        }
        self.loop.postEvent(.{ .action_done = res }) catch {
            self.gpa.free(res.message);
            self.gpa.destroy(res);
        };
    }

    /// Run `command` with /bin/sh. Null when it succeeds, else why it
    /// didn't (in `arena`).
    fn runShell(io: std.Io, arena: std.mem.Allocator, command: []const u8, env: *const std.process.Environ.Map) ?[]const u8 {
        const run = std.process.run(arena, io, .{
            .argv = &.{ "/bin/sh", "-c", command },
            .environ_map = env,
            .stdout_limit = .limited(64 * 1024),
            .stderr_limit = .limited(64 * 1024),
        }) catch |err| return std.fmt.allocPrint(arena, "couldn't run: {s}", .{@errorName(err)}) catch "couldn't run";
        if (run.term.success()) return null;
        if (lastLine(run.stderr) orelse lastLine(run.stdout)) |line| return line;
        return switch (run.term) {
            .exited => |code| std.fmt.allocPrint(arena, "exited with code {d}", .{code}) catch "failed",
            else => "killed by a signal",
        };
    }

    /// Refresh the active tab (and the activity of the issue you're
    /// reading) now, and start the timer over.
    fn refreshActive(self: *App) void {
        if (self.activeTab()) |t| {
            // Already on its way; don't start a second fetch.
            if (t.state != .loading) self.reload(self.active);
            if (self.preview_area != null) if (t.selected()) |issue| self.loadActivity(issue.uuid, issue.updated_at);
        }
        self.restartRefreshTimer();
    }

    fn restartRefreshTimer(self: *App) void {
        self.stopRefreshTimer();
        const secs = self.cfg.file.refresh_seconds;
        if (secs == 0) return; // turned off in config
        self.refresh_id +%= 1;
        self.refresh_timer = self.io.concurrent(refreshTimer, .{ self, self.refresh_id, secs }) catch null;
    }

    fn stopRefreshTimer(self: *App) void {
        // Wakes the timer's sleep with error.Canceled and waits for it to
        // return. On a timer that already fired, this just cleans up.
        if (self.refresh_timer) |*f| f.cancel(self.io);
        self.refresh_timer = null;
    }

    fn refreshTimer(self: *App, id: u32, secs: u32) void {
        self.io.sleep(.fromSeconds(secs), .awake) catch return; // canceled
        self.loop.postEvent(.{ .refresh_due = id }) catch {};
    }

    fn statusTimer(self: *App, id: u32) void {
        self.io.sleep(.fromSeconds(3), .awake) catch return;
        self.loop.postEvent(.{ .status_timeout = id }) catch {};
    }

    // ------------------------------------------------------------ events

    pub fn handle(self: *App, ev: Event) !void {
        switch (ev) {
            .key_press => |key| try self.onKey(key),
            .fetched => |res| try self.onFetched(res),
            .action_done => |res| {
                defer {
                    self.gpa.free(res.message);
                    self.gpa.destroy(res);
                }
                if (res.ok)
                    self.setStatus(.ok, "✓ {s}", .{res.name})
                else
                    self.setStatus(.err, "✗ {s}: {s}", .{ res.name, res.message });
            },
            .status_timeout => |id| if (id == self.status.id and self.status.kind == .ok) {
                self.status.kind = .none;
            },
            .refresh_due => |id| if (id == self.refresh_id) self.refreshActive(),
            .mouse => |m| self.onMouse(m),
            .image_done => |res| self.onImage(res),
            .activity_due => |id| self.onActivityDue(id),
            .activity_done => |res| self.onActivityDone(res),
            .reacted => |job| self.onReacted(job),
            .choices_done => |res| self.onChoicesDone(res),
            .updated => |job| self.onUpdated(job),
            .commented => |job| self.onCommented(job),
            .labels_done => |res| self.onLabelsDone(res),
            .teams_done => |res| self.onTeamsDone(res),
            .action_applied => |run| self.onActionApplied(run),
            .winsize => {}, // handled in main, which owns the screen
        }
    }

    fn onFetched(self: *App, res: *FetchResult) !void {
        switch (res.kind) {
            .favorites => {
                defer res.destroy(self.gpa);
                switch (res.outcome) {
                    .favorites => |favs| try self.applyFavorites(favs),
                    .failed => |msg| {
                        self.favorites_failed = true;
                        self.setStatus(.err, "couldn't load favorites: {s}", .{msg});
                    },
                    .issues => unreachable,
                }
            },
            .tab => |source| {
                const tab = for (self.tabs.items) |*t| {
                    if (sourceEql(t.spec.source, source) and t.generation == res.generation) break t;
                } else {
                    // The tab was removed or refreshed again; this result is stale.
                    res.destroy(self.gpa);
                    return;
                };
                // A failed refresh keeps the issues we already have on screen.
                if (res.outcome == .failed and tab.issues().len > 0) {
                    self.setStatus(.err, "couldn't refresh {s}: {s}", .{ tab.label(), res.outcome.failed });
                    tab.state = .loaded;
                    res.destroy(self.gpa);
                    return;
                }
                const keep = if (tab.selected()) |s| s.uuid else null;
                const near = tab.cursor;
                const old = tab.data;
                tab.data = res;
                tab.state = if (res.outcome == .failed) .failed else .loaded;
                if (res.outcome == .issues) if (res.outcome.issues.name) |n| {
                    self.gpa.free(tab.name);
                    tab.name = try self.gpa.dupe(u8, n);
                };
                // `keep` points into the old data, so free it only afterwards.
                try tab.rebuildNear(self.gpa, keep, near);
                if (old) |o| o.destroy(self.gpa);
            },
        }
    }

    /// Rebuild the tab list now that favorites are known. Tabs that already
    /// exist (same source) keep their data, selection and filter.
    fn applyFavorites(self: *App, favs: []const tabs.Favorite) !void {
        // The favorites live in the result's arena, which is about to be
        // freed; copy what the tab specs will point at.
        const copied = try self.arena.alloc(tabs.Favorite, favs.len);
        for (favs, copied) |f, *c| c.* = .{
            .kind = f.kind,
            .id = try self.arena.dupe(u8, f.id),
            .name = try self.arena.dupe(u8, f.name),
            .sort_order = f.sort_order,
        };
        const specs = try self.buildSpecs(copied);

        const active_source = if (self.activeTab()) |t| t.spec.source else null;
        var old = self.tabs;
        self.tabs = .empty;
        // If anything below fails, put the old tabs back rather than leak them.
        errdefer {
            for (self.tabs.items) |*t| t.deinit(self.gpa);
            self.tabs.deinit(self.gpa);
            self.tabs = old;
        }
        try self.tabs.ensureTotalCapacity(self.gpa, specs.len);

        for (specs) |spec| {
            const existing = for (old.items, 0..) |t, i| {
                if (sourceEql(t.spec.source, spec.source)) break i;
            } else null;
            if (existing) |i| {
                var t = old.orderedRemove(i);
                t.spec = spec;
                self.tabs.appendAssumeCapacity(t);
            } else {
                self.tabs.appendAssumeCapacity(.{ .spec = spec, .sort_by = spec.sort });
                self.reload(self.tabs.items.len - 1);
            }
        }
        for (old.items) |*t| t.deinit(self.gpa);
        old.deinit(self.gpa);

        self.active = 0;
        if (active_source) |src| for (self.tabs.items, 0..) |t, i| {
            if (sourceEql(t.spec.source, src)) self.active = i;
        };
    }

    fn onKey(self: *App, key: vaxis.Key) !void {
        if (key.matches('c', .{ .ctrl = true })) {
            self.quit = true;
            return;
        }
        switch (self.mode) {
            .help => self.mode = .normal, // any key closes help
            .filter => try self.onFilterKey(key),
            .react => try self.onReactKey(key),
            .pick => try self.onPickKey(key),
            .reply => try self.onReplyKey(key),
            .confirm => try self.onConfirmKey(key),
            .menu => try self.onMenuKey(key),
            .summary => self.onSummaryKey(key),
            .normal => {
                // An error stays visible until the next key press.
                if (self.status.kind == .err) self.status.kind = .none;
                try self.onNormalKey(key);
                // Filter, help, the menu, or anything else that leaves the
                // list cancels a run still waiting for data.
                if (self.mode != .normal) self.cancelWaitingRun();
            },
        }
    }

    fn onFilterKey(self: *App, key: vaxis.Key) !void {
        const tab = self.activeTab() orelse {
            self.mode = .normal;
            return;
        };
        if (key.matches(vaxis.Key.escape, .{})) {
            tab.filter.clearRetainingCapacity();
            self.mode = .normal;
        } else if (key.matches(vaxis.Key.enter, .{})) {
            self.mode = .normal;
            return;
        } else {
            try self.input.update(.{ .key_press = key });
            tab.filter.clearRetainingCapacity();
            try tab.filter.appendSlice(self.gpa, self.input.buf.firstHalf());
            try tab.filter.appendSlice(self.gpa, self.input.buf.secondHalf());
        }
        try tab.rebuild(self.gpa, tab.selectedUuid());
    }

    /// Keys that mean something different while the preview is full screen:
    /// moving keys scroll it instead. Returns false for keys that work the
    /// same either way.
    fn onFullscreenKey(self: *App, key: vaxis.Key) bool {
        const Key = vaxis.Key;
        const page: i32 = if (self.preview_area) |a| @max(1, a.height -| 2) else 10;
        if (key.matches(Key.escape, .{}) or key.matches(Key.enter, .{})) {
            self.fullscreen = false;
        } else if (key.matches('j', .{}) or key.matches(Key.down, .{})) {
            self.scrollPreview(1);
        } else if (key.matches('k', .{}) or key.matches(Key.up, .{})) {
            self.scrollPreview(-1);
        } else if (key.matches(Key.page_down, .{})) {
            // Not space: that opens the action menu.
            self.scrollPreview(page);
        } else if (key.matches(Key.page_up, .{})) {
            self.scrollPreview(-page);
        } else if (key.matches('g', .{}) or key.matches(Key.home, .{})) {
            self.preview_scroll = 0;
        } else if (key.matches('G', .{}) or key.matches(Key.end, .{})) {
            // Clamped to the last screenful when drawn.
            self.preview_scroll = preview.max_scroll;
        } else return false;
        return true;
    }

    fn onNormalKey(self: *App, key: vaxis.Key) !void {
        const tab = self.activeTab();
        const Key = vaxis.Key;

        if (self.fullscreen and self.onFullscreenKey(key)) return;

        if (key.matches('q', .{})) {
            self.quit = true;
        } else if (key.matches('?', .{})) {
            self.mode = .help;
        } else if (key.matches('j', .{}) or key.matches(Key.down, .{})) {
            if (tab) |t| t.moveBy(1);
        } else if (key.matches('k', .{}) or key.matches(Key.up, .{})) {
            if (tab) |t| t.moveBy(-1);
        } else if (key.matches('d', .{ .ctrl = true }) or key.matches('u', .{ .ctrl = true })) {
            // Half a page of the preview, like gh-dash. With the preview
            // hidden, page the list instead.
            const down = key.matches('d', .{ .ctrl = true });
            if (self.preview_area) |a| {
                const half: i32 = @max(1, a.height / 2);
                self.scrollPreview(if (down) half else -half);
            } else if (tab) |t| t.moveBy(if (down) 10 else -10);
        } else if (key.matches(Key.page_down, .{})) {
            if (tab) |t| t.moveBy(10);
        } else if (key.matches(Key.page_up, .{})) {
            if (tab) |t| t.moveBy(-10);
        } else if (key.matches('g', .{}) or key.matches(Key.home, .{})) {
            if (tab) |t| t.cursor = t.firstIssueRow() orelse 0;
        } else if (key.matches('G', .{}) or key.matches(Key.end, .{})) {
            if (tab) |t| t.cursor = t.lastIssueRow() orelse 0;
        } else if (key.matches('s', .{})) {
            if (tab) |t| {
                t.sort_by = t.sort_by.next();
                try t.rebuild(self.gpa, t.selectedUuid());
            }
        } else if (key.matches(']', .{}) or key.matches(Key.tab, .{}) or key.matches('l', .{}) or key.matches(Key.right, .{})) {
            self.switchTab(1);
        } else if (key.matches('[', .{}) or key.matches(Key.tab, .{ .shift = true }) or key.matches('h', .{}) or key.matches(Key.left, .{})) {
            self.switchTab(-1);
        } else if (key.matches('p', .{})) {
            self.show_preview = !self.show_preview;
        } else if (key.matches(Key.enter, .{})) {
            self.fullscreen = true;
        } else if (key.matches(Key.space, .{})) {
            self.openMenu();
        } else if (key.matches('r', .{})) {
            self.refreshActive();
        } else if (key.matches('/', .{})) {
            if (tab) |t| {
                self.input.clearRetainingCapacity();
                try self.input.insertSliceAtCursor(t.filter.items);
                self.mode = .filter;
            }
        } else if (key.matches(Key.escape, .{})) {
            if (tab) |t| {
                t.filter.clearRetainingCapacity();
                try t.rebuild(self.gpa, t.selectedUuid());
            }
        } else if (digit(key)) |n| {
            if (n >= 1 and n <= self.tabs.items.len) self.selectTab(n - 1);
        } else if (boundAction(self.cfg, key)) |name| {
            // a/S/c/R/e and the config's keybindings. Menu keys only work
            // inside the menu.
            try self.startAction(name);
        }
    }

    fn digit(key: vaxis.Key) ?usize {
        inline for (1..10) |n| {
            if (key.matches('0' + n, .{})) return n;
        }
        return null;
    }

    fn switchTab(self: *App, delta: isize) void {
        const n = self.tabs.items.len;
        if (n == 0) return;
        const next = @mod(@as(isize, @intCast(self.active)) + delta, @as(isize, @intCast(n)));
        self.selectTab(@intCast(next));
    }

    /// Switch to tab `index`. A tab you switch to is refreshed straight away
    /// and the background timer starts over for it. It opens on its list:
    /// a full-screen preview belongs to the issue you were reading.
    fn selectTab(self: *App, index: usize) void {
        if (index == self.active) return;
        self.active = index;
        self.fullscreen = false;
        self.refreshActive();
    }

    /// Run an action made only of commands on the selected issue: one
    /// background task runs them in order, stopping at the first failure.
    fn runCommands(self: *App, a: action.Action) !void {
        const tab = self.activeTab() orelse return;
        const issue = tab.selected() orelse return self.setStatus(.err, "no issue selected", .{});
        // Everything the task needs is copied now: the issue's strings belong
        // to the tab's data, which a refresh could free while the task runs.
        const job = try self.gpa.create(ActionJob);
        job.* = .{ .arena = .init(self.gpa), .name = a.slug, .commands = &.{}, .env = undefined };
        errdefer job.destroy(self.gpa);
        const ja = job.arena.allocator();
        var buf: [1]action.Step = undefined;
        var commands: std.ArrayList([]const u8) = .empty;
        for (a.allSteps(&buf)) |s| if (s == .run) {
            const command = action.renderAlloc(ja, s.run, issue) catch |err| switch (err) {
                error.OutOfMemory => return error.OutOfMemory,
                // Templates are validated when config loads, so this is a bug.
                else => {
                    self.setStatus(.err, "{s}: bad command template", .{a.slug});
                    job.destroy(self.gpa);
                    return;
                },
            };
            try commands.append(ja, command);
        };
        job.commands = commands.items;
        job.env = try self.env.clone(ja);
        try action.putIssueEnv(&job.env, issue);

        self.setStatus(.info, "running {s}…", .{a.slug});
        self.group.concurrent(self.io, actionTask, .{ self, job }) catch {
            self.setStatus(.err, "couldn't start {s}", .{a.slug});
            job.destroy(self.gpa);
        };
    }

    fn setStatus(self: *App, kind: @FieldType(Status, "kind"), comptime fmt: []const u8, args: anytype) void {
        self.status.text.clearRetainingCapacity();
        self.status.text.print(self.gpa, fmt, args) catch {};
        self.status.kind = kind;
        self.status.id +%= 1;
        if (kind == .ok) self.spawn(statusTimer, .{ self, self.status.id });
    }
};

fn sourceEql(a: model.Source, b: model.Source) bool {
    return switch (a) {
        .my_issues => b == .my_issues,
        .view => |id| b == .view and std.mem.eql(u8, id, b.view),
        .project => |id| b == .project and std.mem.eql(u8, id, b.project),
        .issue => |id| b == .issue and std.mem.eql(u8, id, b.issue),
    };
}

/// `s`, unless it's missing or empty.
fn nonEmpty(s: ?[]const u8) ?[]const u8 {
    const v = s orelse return null;
    return if (v.len > 0) v else null;
}

fn lastLine(text: []const u8) ?[]const u8 {
    const trimmed = std.mem.trimEnd(u8, text, " \t\r\n");
    if (trimmed.len == 0) return null;
    const start = if (std.mem.lastIndexOfScalar(u8, trimmed, '\n')) |i| i + 1 else 0;
    return trimmed[start..];
}

/// How long Enter is ignored on a run's picker or summary that appeared on
/// its own, so a key already on its way (meant for whatever was on screen)
/// can't confirm it.
const enter_guard_ns: i96 = 300 * std.time.ns_per_ms;

/// Whether a run's box ignores Enter for a moment when it opens. The
/// summary always does: confirming it writes to Linear, so two quick Enters
/// (one answering a picker) mustn't send it unread. A picker only when data
/// opened it, not a key.
fn guardsEnter(box: enum { picker, summary }, by: App.Trigger) bool {
    return box == .summary or by == .data;
}

/// Whether a run shows its summary before applying `plan`: when the action
/// asks to, or when a name matched only loosely and may not be what the
/// config meant, whatever the action says.
fn showsSummary(a: action.Action, plan: resolve.Plan) bool {
    return a.confirms() or plan.loose;
}

/// `issue` as an update left it, for the commands after it. A field Linear
/// didn't send back ("") keeps the issue's own value.
fn afterUpdate(issue: model.Issue, u: linear.Client.Updated) model.Issue {
    var out = issue;
    if (u.identifier.len > 0) out.identifier = u.identifier;
    if (u.url.len > 0) out.url = u.url;
    if (u.branch.len > 0) out.branch = u.branch;
    if (u.team.len > 0) out.team = u.team;
    if (u.status.len > 0) out.status = u.status;
    return out;
}

/// Whether Enter may answer or confirm a run's box shown at `shown_at`
/// (null: a key opened it) when it's now `now`.
fn enterAccepted(shown_at: ?i96, now: i96) bool {
    const at = shown_at orelse return true;
    return now - at >= enter_guard_ns;
}

/// Whether `c` changes anything; with nothing to change, a run skips the
/// update and only runs its commands.
fn hasChanges(c: linear.Client.Changes) bool {
    return c.team_id != null or c.state_id != null or c.assignee != null or c.priority != null or
        c.clear_cycle or c.add_label_ids.len > 0 or c.remove_label_ids.len > 0;
}

// Copies into a run's arena, so it never points into tab or team data.

fn dupeStrings(arena: std.mem.Allocator, list: []const []const u8) ![]const []const u8 {
    const out = try arena.alloc([]const u8, list.len);
    for (list, out) |s, *o| o.* = try arena.dupe(u8, s);
    return out;
}

fn dupeOptional(arena: std.mem.Allocator, s: ?[]const u8) !?[]const u8 {
    return if (s) |v| try arena.dupe(u8, v) else null;
}

/// `a` with its steps copied, a legacy `.command` becoming its `.run` step.
fn copyAction(arena: std.mem.Allocator, a: action.Action) !action.Action {
    var buf: [1]action.Step = undefined;
    const steps = a.allSteps(&buf);
    const out = try arena.alloc(action.Step, steps.len);
    for (steps, out) |s, *o| o.* = switch (s) {
        .status => |v| .{ .status = try arena.dupe(u8, v) },
        .team => |v| .{ .team = try arena.dupe(u8, v) },
        .assign => |v| .{ .assign = try arena.dupe(u8, v) },
        .run => |v| .{ .run = try arena.dupe(u8, v) },
        .add_labels => |v| .{ .add_labels = try dupeStrings(arena, v) },
        .remove_labels => |v| .{ .remove_labels = try dupeStrings(arena, v) },
        .unassign, .priority, .ask => s,
    };
    return .{
        .slug = try arena.dupe(u8, a.slug),
        .steps = out,
        .confirm = a.confirm,
    };
}

fn copyIssue(arena: std.mem.Allocator, issue: model.Issue) !model.Issue {
    var out = issue;
    // Every string field, so one added later is copied too.
    const info = @typeInfo(model.Issue).@"struct";
    inline for (info.field_names, info.field_types) |name, T| {
        if (T == []const u8) @field(out, name) = try arena.dupe(u8, @field(issue, name));
    }
    if (issue.milestone) |m| out.milestone = .{ .name = try arena.dupe(u8, m.name), .order = m.order };
    return out;
}

/// The ticket as `resolve` needs it, from the list; its labels come later,
/// with the rest fresh from Linear (`ticketNow`).
fn ticketOf(issue: model.Issue) resolve.Ticket {
    return .{
        .identifier = issue.identifier,
        .team_id = issue.team_id,
        .team_key = issue.team,
        .state_id = issue.state_id,
        .state_name = issue.status,
        .state_type = issue.state_type,
        .assignee_id = issue.assignee_id,
        .priority = issue.priority,
        .current = .{ .labels = &.{}, .cycle_id = null },
    };
}

/// The ticket as `resolve` needs it, from the issue as Linear has it now;
/// copied into `arena`.
fn ticketNow(arena: std.mem.Allocator, identifier: []const u8, now: model.IssueNow) !resolve.Ticket {
    return .{
        .identifier = identifier,
        .team_id = try arena.dupe(u8, now.team_id),
        .team_key = try arena.dupe(u8, now.team_key),
        .state_id = try arena.dupe(u8, now.state_id),
        .state_name = try arena.dupe(u8, now.state_name),
        .state_type = now.state_type,
        .assignee_id = try arena.dupe(u8, now.assignee_id),
        .priority = now.priority,
        .current = try copyIssueLabels(arena, now.current),
    };
}

fn copyIssueLabels(arena: std.mem.Allocator, l: model.IssueLabels) !model.IssueLabels {
    const labels = try arena.alloc(model.Label, l.labels.len);
    for (l.labels, labels) |x, *o| o.* = .{
        .id = try arena.dupe(u8, x.id),
        .name = try arena.dupe(u8, x.name),
        .team_id = try dupeOptional(arena, x.team_id),
        .is_group = x.is_group,
        .parent_id = try dupeOptional(arena, x.parent_id),
    };
    return .{ .labels = labels, .cycle_id = try dupeOptional(arena, l.cycle_id) };
}

fn copyOptions(arena: std.mem.Allocator, opts: []const picker.Option) ![]const picker.Option {
    const out = try arena.alloc(picker.Option, opts.len);
    for (opts, out) |o, *c| {
        c.* = o;
        c.id = try dupeOptional(arena, o.id);
        c.label = try arena.dupe(u8, o.label);
        c.detail = try arena.dupe(u8, o.detail);
    }
    return out;
}

fn copyPlan(arena: std.mem.Allocator, p: resolve.Plan) !resolve.Plan {
    var c = p.changes;
    c.team_id = try dupeOptional(arena, c.team_id);
    c.state_id = try dupeOptional(arena, c.state_id);
    if (c.assignee) |a| if (a == .set) {
        c.assignee = .{ .set = try arena.dupe(u8, a.set) };
    };
    c.add_label_ids = try dupeStrings(arena, c.add_label_ids);
    c.remove_label_ids = try dupeStrings(arena, c.remove_label_ids);
    return .{
        .changes = c,
        .summary = try dupeStrings(arena, p.summary),
        .runs = try dupeStrings(arena, p.runs),
        .nothing_to_do = p.nothing_to_do,
        .loose = p.loose,
    };
}

test lastLine {
    try std.testing.expectEqualStrings("boom", lastLine("ok\nboom\n\n").?);
    try std.testing.expectEqual(@as(?[]const u8, null), lastLine("  \n"));
}

test "moving the selection skips group headers and stops at the ends" {
    const gpa = std.testing.allocator;
    var tab: Tab = .{ .spec = .{ .label = "t", .source = .my_issues }, .sort_by = .milestone };
    defer tab.rows.deinit(gpa);
    const h: sort.Row = .{ .header = .{ .project = "", .milestone = null, .count = 0 } };
    // [H] 0 1 [H] 2
    try tab.rows.appendSlice(gpa, &.{ h, .{ .issue = 0 }, .{ .issue = 1 }, h, .{ .issue = 2 } });

    tab.cursor = tab.firstIssueRow().?;
    try std.testing.expectEqual(@as(usize, 1), tab.cursor);
    tab.moveBy(-1); // nothing above but a header
    try std.testing.expectEqual(@as(usize, 1), tab.cursor);
    tab.moveBy(2); // 1 -> 2 -> (skip header) 4
    try std.testing.expectEqual(@as(usize, 4), tab.cursor);
    tab.moveBy(10);
    try std.testing.expectEqual(@as(usize, 4), tab.cursor);
    tab.moveBy(-1);
    try std.testing.expectEqual(@as(usize, 2), tab.cursor);
    try std.testing.expectEqual(@as(usize, 4), tab.lastIssueRow().?);
}

/// The commented-out examples from config.example.zon, switched on.
const test_config =
    \\.{
    \\    .actions = .{
    \\        .{ .slug = "misrouted", .steps = .{ .{ .ask = .team }, .{ .add_labels = .{"Misrouted"} } } },
    \\        .{ .slug = "blocked", .confirm = false, .steps = .{ .{ .status = "Blocked" }, .{ .add_labels = .{"Blocked: Other"} } } },
    \\        .{ .slug = "triage", .confirm = false, .steps = .{ .{ .assign = "me" }, .{ .run = "echo {{id}}" } } },
    \\        .{ .slug = "worktree", .command = "wt switch --create {{branch}}" },
    \\    },
    \\    .keybindings = .{ .{ .key = "ctrl+b", .action = "blocked" }, .{ .key = "t", .action = "triage" } },
    \\}
;

fn testConfig(arena: *std.heap.ArenaAllocator) !config.Config {
    return (try config.parse(arena.allocator(), std.testing.allocator, test_config, "config.zon")).ok;
}

test "menu lists built-ins then config actions" {
    var arena: std.heap.ArenaAllocator = .init(std.testing.allocator);
    defer arena.deinit();
    const cfg = try testConfig(&arena);
    const entries = try menuEntries(arena.allocator(), cfg);

    const builtins = [_][]const u8{ "assign", "status", "comment", "reply", "react" };
    try std.testing.expectEqual(builtins.len + cfg.actions.len, entries.len);
    for (builtins, entries[0..builtins.len]) |want, e| {
        try std.testing.expectEqualStrings(want, e.slug);
        try std.testing.expect(e.builtin);
    }
    const rest = entries[builtins.len..];
    const want = [_]struct { []const u8, []const u8 }{
        .{ "misrouted", "team…, + Misrouted" },
        .{ "blocked", "→ Blocked, + Blocked: Other" },
        .{ "triage", "assign → me, echo {{id}}" },
        .{ "worktree", "wt switch --create {{branch}}" },
        .{ "open", "open {{url}}" },
        .{ "copy-id", "printf %s {{id}} | pbcopy" },
        .{ "copy-branch", "printf %s {{branch}} | pbcopy" },
    };
    try std.testing.expectEqual(want.len, rest.len);
    for (want, rest) |w, e| {
        try std.testing.expectEqualStrings(w[0], e.slug);
        try std.testing.expectEqualStrings(w[1], e.description);
        try std.testing.expect(!e.builtin);
    }
}

test "searching the menu ranks slug matches first, then description matches" {
    var arena: std.heap.ArenaAllocator = .init(std.testing.allocator);
    defer arena.deinit();
    const a = arena.allocator();
    const entries = try menuEntries(a, try testConfig(&arena));

    // Nothing typed: everything, in menu order.
    const all = try searchMenu(a, entries, "  ");
    try std.testing.expectEqual(entries.len, all.len);
    try std.testing.expectEqualStrings("assign", all[0].slug);

    // Letters in order, not side by side.
    const blk = try searchMenu(a, entries, "blk");
    try std.testing.expectEqualStrings("blocked", blk[0].slug);

    // "cpb": copy-branch beats copy-id (no b) and anything else.
    const cpb = try searchMenu(a, entries, "cpb");
    try std.testing.expectEqualStrings("copy-branch", cpb[0].slug);

    // Found only in a description ("pbcopy"), after every slug match.
    const pbcopy = try searchMenu(a, entries, "pbcopy");
    try std.testing.expectEqual(@as(usize, 2), pbcopy.len);
    try std.testing.expectEqualStrings("copy-id", pbcopy[0].slug);

    try std.testing.expectEqual(@as(usize, 0), (try searchMenu(a, entries, "zzzz")).len);
}

test "global bindings find their action" {
    var arena: std.heap.ArenaAllocator = .init(std.testing.allocator);
    defer arena.deinit();
    const cfg = try testConfig(&arena);
    try std.testing.expectEqualStrings("assign", boundAction(cfg, .{ .codepoint = 'a' }).?);
    try std.testing.expectEqualStrings("status", boundAction(cfg, .{ .codepoint = 'S' }).?);
    try std.testing.expectEqualStrings("triage", boundAction(cfg, .{ .codepoint = 't' }).?);
    try std.testing.expectEqualStrings("blocked", boundAction(cfg, .{ .codepoint = 'b', .mods = .{ .ctrl = true } }).?);
    // React keeps e.
    try std.testing.expectEqualStrings("react", boundAction(cfg, .{ .codepoint = 'e' }).?);
    try std.testing.expectEqual(@as(?[]const u8, null), boundAction(cfg, .{ .codepoint = 'j' }));
    // ctrl+a isn't a.
    try std.testing.expectEqual(@as(?[]const u8, null), boundAction(cfg, .{ .codepoint = 'a', .mods = .{ .ctrl = true } }));
}

test "enter is ignored for a moment on a box that appeared on its own" {
    const ms = std.time.ns_per_ms;
    try std.testing.expect(enterAccepted(null, 0)); // opened by a key
    try std.testing.expect(!enterAccepted(1000 * ms, 1000 * ms));
    try std.testing.expect(!enterAccepted(1000 * ms, 1299 * ms));
    try std.testing.expect(enterAccepted(1000 * ms, 1300 * ms));
    try std.testing.expect(enterAccepted(1000 * ms, 5000 * ms));
}

test "the summary always ignores a quick Enter; a picker only when data opened it" {
    try std.testing.expect(guardsEnter(.summary, .key));
    try std.testing.expect(guardsEnter(.summary, .data));
    try std.testing.expect(guardsEnter(.picker, .data));
    try std.testing.expect(!guardsEnter(.picker, .key));
}

test "a loose match shows the summary even when the action skips it" {
    const steps = [_]action.Step{.{ .status = "Blocked" }};
    const quiet: action.Action = .{ .slug = "blocked", .steps = &steps, .confirm = false };
    const asks: action.Action = .{ .slug = "blocked", .steps = &steps };
    const exact: resolve.Plan = .{ .changes = .{ .state_id = "s" }, .summary = &.{}, .runs = &.{}, .nothing_to_do = false };
    var loose = exact;
    loose.loose = true;
    try std.testing.expect(!showsSummary(quiet, exact));
    try std.testing.expect(showsSummary(quiet, loose));
    try std.testing.expect(showsSummary(asks, exact));
}

test "commands see what the update left, or the issue as it was where Linear didn't say" {
    const before: model.Issue = .{
        .uuid = "u",
        .identifier = "PMS-1",
        .title = "t",
        .url = "https://linear.app/x/issue/PMS-1",
        .branch = "me/pms-1",
        .team = "PMS",
        .status = "Triage",
        .state_type = .triage,
    };
    const moved = afterUpdate(before, .{ .identifier = "INT-7", .url = "https://linear.app/x/issue/INT-7", .branch = "me/int-7", .team = "INT", .status = "Backlog" });
    try std.testing.expectEqualStrings("INT-7", moved.identifier);
    try std.testing.expectEqualStrings("me/int-7", moved.branch);
    try std.testing.expectEqualStrings("Backlog", moved.status);

    const unknown = afterUpdate(before, .{});
    try std.testing.expectEqualStrings("PMS-1", unknown.identifier);
    try std.testing.expectEqualStrings("https://linear.app/x/issue/PMS-1", unknown.url);
    try std.testing.expectEqualStrings("me/pms-1", unknown.branch);
    try std.testing.expectEqualStrings("PMS", unknown.team);
    try std.testing.expectEqualStrings("Triage", unknown.status);
}

test "the ticket a run resolves against is the issue as Linear has it now" {
    var arena: std.heap.ArenaAllocator = .init(std.testing.allocator);
    defer arena.deinit();
    const t = try ticketNow(arena.allocator(), "PMS-1", .{
        .team_id = "int",
        .team_key = "INT",
        .state_id = "s-b",
        .state_name = "Backlog",
        .state_type = .backlog,
        .assignee_id = "u-ada",
        .priority = 1,
        .current = .{ .labels = &.{.{ .id = "l1", .name = "Bug" }}, .cycle_id = "cy" },
    });
    try std.testing.expectEqualStrings("PMS-1", t.identifier);
    try std.testing.expectEqualStrings("int", t.team_id);
    try std.testing.expectEqualStrings("INT", t.team_key);
    try std.testing.expectEqualStrings("s-b", t.state_id);
    try std.testing.expectEqualStrings("Backlog", t.state_name);
    try std.testing.expectEqual(model.StateType.backlog, t.state_type);
    try std.testing.expectEqualStrings("u-ada", t.assignee_id);
    try std.testing.expectEqual(@as(u8, 1), t.priority);
    try std.testing.expectEqualStrings("Bug", t.current.labels[0].name);
    try std.testing.expectEqualStrings("cy", t.current.cycle_id.?);
}

test "starting an action over a run still loading says that run was cancelled" {
    const gpa = std.testing.allocator;
    var arena: std.heap.ArenaAllocator = .init(gpa);
    defer arena.deinit();
    var app = App.init(gpa, arena.allocator(), std.testing.io, undefined, undefined, undefined, try testConfig(&arena));
    defer app.input.deinit();
    defer app.status.text.deinit(gpa);
    const run = try gpa.create(Run);
    run.* = .{ .arena = .init(gpa), .action = .{ .slug = "blocked" }, .ticket = undefined, .uuid = "", .issue = undefined, .answers = &.{}, .waiting = .labels };
    app.run = run;
    // No tab, so the status picker opens nothing and leaves the footer be.
    try app.startAction("status");
    try std.testing.expect(app.run == null);
    try std.testing.expectEqualStrings("blocked: cancelled", app.status.text.items);
}

test "a plan with nothing to change sends no update" {
    try std.testing.expect(!hasChanges(.{}));
    try std.testing.expect(hasChanges(.{ .clear_cycle = true }));
    try std.testing.expect(hasChanges(.{ .assignee = .clear }));
    try std.testing.expect(hasChanges(.{ .remove_label_ids = &.{"l"} }));
}

test sourceEql {
    try std.testing.expect(sourceEql(.my_issues, .my_issues));
    try std.testing.expect(sourceEql(.{ .view = "a" }, .{ .view = "a" }));
    try std.testing.expect(!sourceEql(.{ .view = "a" }, .{ .project = "a" }));
}

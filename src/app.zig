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
    mode: enum { normal, filter, help } = .normal,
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
            else => {},
        }
    }

    // ------------------------------------------------------------ images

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
        // The upper bound is clamped when drawing, once the content height is known.
        self.preview_scroll = @intCast(std.math.clamp(next, 0, std.math.maxInt(u16)));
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

    const ActionJob = struct {
        name: []const u8,
        command: []u8,
        env: std.process.Environ.Map,
    };

    fn actionTask(self: *App, job: *ActionJob) void {
        defer {
            job.env.deinit();
            self.gpa.free(job.command);
            self.gpa.destroy(job);
        }
        const res = self.gpa.create(ActionResult) catch return;
        res.* = .{ .name = job.name, .ok = false, .message = &.{} };

        if (std.process.run(self.gpa, self.io, .{
            .argv = &.{ "/bin/sh", "-c", job.command },
            .environ_map = &job.env,
            .stdout_limit = .limited(64 * 1024),
            .stderr_limit = .limited(64 * 1024),
        })) |run| {
            defer self.gpa.free(run.stdout);
            defer self.gpa.free(run.stderr);
            res.ok = run.term.success();
            if (!res.ok) {
                const line = lastLine(run.stderr) orelse lastLine(run.stdout);
                res.message = if (line) |l|
                    self.gpa.dupe(u8, l) catch &.{}
                else switch (run.term) {
                    .exited => |code| std.fmt.allocPrint(self.gpa, "exited with code {d}", .{code}) catch &.{},
                    else => self.gpa.dupe(u8, "killed by a signal") catch &.{},
                };
            }
        } else |err| {
            res.message = std.fmt.allocPrint(self.gpa, "couldn't run: {s}", .{@errorName(err)}) catch &.{};
        }
        self.loop.postEvent(.{ .action_done = res }) catch {
            self.gpa.free(res.message);
            self.gpa.destroy(res);
        };
    }

    /// Refresh the active tab now and start the timer over.
    fn refreshActive(self: *App) void {
        if (self.activeTab()) |t| {
            // Already on its way; don't start a second fetch.
            if (t.state != .loading) self.reload(self.active);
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
                const old = tab.data;
                tab.data = res;
                tab.state = if (res.outcome == .failed) .failed else .loaded;
                if (res.outcome == .issues) if (res.outcome.issues.name) |n| {
                    self.gpa.free(tab.name);
                    tab.name = try self.gpa.dupe(u8, n);
                };
                // `keep` points into the old data, so free it only afterwards.
                try tab.rebuild(self.gpa, keep);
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
            .normal => {
                // An error stays visible until the next key press.
                if (self.status.kind == .err) self.status.kind = .none;
                try self.onNormalKey(key);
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
        } else if (key.matches(Key.space, .{}) or key.matches(Key.page_down, .{})) {
            self.scrollPreview(page);
        } else if (key.matches(Key.page_up, .{})) {
            self.scrollPreview(-page);
        } else if (key.matches('g', .{}) or key.matches(Key.home, .{})) {
            self.preview_scroll = 0;
        } else if (key.matches('G', .{}) or key.matches(Key.end, .{})) {
            // Clamped to the last screenful when drawn.
            self.preview_scroll = std.math.maxInt(u16);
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
        } else {
            for (self.cfg.actions) |a| {
                if (key.matches(a.key[0], .{})) return self.runAction(a);
            }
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
    /// and the background timer starts over for it.
    fn selectTab(self: *App, index: usize) void {
        if (index == self.active) return;
        self.active = index;
        self.refreshActive();
    }

    fn runAction(self: *App, a: action.Action) !void {
        const tab = self.activeTab() orelse return;
        const issue = tab.selected() orelse {
            self.setStatus(.err, "no issue selected", .{});
            return;
        };
        // Everything the task needs is copied now: the issue's strings belong
        // to the tab's data, which a refresh could free while the task runs.
        const job = try self.gpa.create(ActionJob);
        errdefer self.gpa.destroy(job);
        job.name = a.name;
        job.command = action.renderAlloc(self.gpa, a.command, issue) catch |err| switch (err) {
            error.OutOfMemory => return error.OutOfMemory,
            // Templates are validated when config loads, so this is a bug.
            else => {
                self.setStatus(.err, "{s}: bad command template", .{a.name});
                self.gpa.destroy(job);
                return;
            },
        };
        errdefer self.gpa.free(job.command);
        job.env = try self.env.clone(self.gpa);
        errdefer job.env.deinit();
        try action.putIssueEnv(&job.env, issue);

        self.setStatus(.info, "running {s}…", .{a.name});
        self.group.concurrent(self.io, actionTask, .{ self, job }) catch {
            self.setStatus(.err, "couldn't start {s}", .{a.name});
            job.env.deinit();
            self.gpa.free(job.command);
            self.gpa.destroy(job);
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

fn lastLine(text: []const u8) ?[]const u8 {
    const trimmed = std.mem.trimEnd(u8, text, " \t\r\n");
    if (trimmed.len == 0) return null;
    const start = if (std.mem.lastIndexOfScalar(u8, trimmed, '\n')) |i| i + 1 else 0;
    return trimmed[start..];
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

test sourceEql {
    try std.testing.expect(sourceEql(.my_issues, .my_issues));
    try std.testing.expect(sourceEql(.{ .view = "a" }, .{ .view = "a" }));
    try std.testing.expect(!sourceEql(.{ .view = "a" }, .{ .project = "a" }));
}

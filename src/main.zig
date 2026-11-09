const std = @import("std");
const vaxis = @import("vaxis");
const config = @import("config.zig");
const linear = @import("linear.zig");
const tabs = @import("tabs.zig");
const app_mod = @import("app.zig");
const ui = @import("ui.zig");

const usage =
    \\ltui - a terminal launchpad for your Linear issues
    \\
    \\Usage: ltui [option] [ISSUE]
    \\
    \\  (no option)      open the TUI
    \\  ISSUE            open the TUI on one issue, full screen: PMS-123 or its
    \\                   Linear URL (esc goes back to the list)
    \\  --list           print each tab and its issues, without the TUI
    \\  --print-config   print a commented sample config
    \\  --help           show this help
    \\
    \\Needs LINEAR_API_KEY (a personal API key from Linear settings).
    \\Config: $XDG_CONFIG_HOME/linear-tui/config.zon or ~/.config/linear-tui/config.zon
    \\
;

pub const sample_config = @embedFile("config.example.zon");

/// `std.process.Init` gives main the process-wide basics: allocators, the
/// Io implementation, args and environment.
pub fn main(init: std.process.Init) !u8 {
    const gpa = init.gpa;
    const io = init.io;
    const arena = init.arena.allocator();

    var stdout_buf: [4096]u8 = undefined;
    var stdout_file = std.Io.File.stdout().writerStreaming(io, &stdout_buf);
    const stdout = &stdout_file.interface;
    defer stdout.flush() catch {};

    var list_mode = false;
    var open_issue: ?[]const u8 = null;
    var args = init.minimal.args.iterate();
    _ = args.next(); // program name
    while (args.next()) |arg| {
        if (std.mem.eql(u8, arg, "--help") or std.mem.eql(u8, arg, "-h")) {
            try stdout.writeAll(usage);
            return 0;
        } else if (std.mem.eql(u8, arg, "--print-config")) {
            try stdout.writeAll(sample_config);
            return 0;
        } else if (std.mem.eql(u8, arg, "--list")) {
            list_mode = true;
        } else if (try linear.issueRef(arena, arg)) |id| {
            if (open_issue != null) {
                std.debug.print("ltui: give one issue at a time\n", .{});
                return 2;
            }
            open_issue = id;
        } else {
            std.debug.print("ltui: {s} isn't an option or an issue (like PMS-123)\n\n{s}", .{ arg, usage });
            return 2;
        }
    }

    const api_key = init.environ_map.get("LINEAR_API_KEY") orelse "";
    if (api_key.len == 0) {
        std.debug.print(
            \\ltui: LINEAR_API_KEY is not set.
            \\Create a personal API key in Linear (Settings > Account > Security & access)
            \\and export it, e.g. `export LINEAR_API_KEY=lin_api_...`.
            \\
        , .{});
        return 1;
    }

    const config_path = config.defaultPath(arena, init.environ_map) catch {
        std.debug.print("ltui: can't find a config directory (HOME is not set)\n", .{});
        return 1;
    };
    const cfg = switch (try config.load(arena, gpa, io, config_path)) {
        .ok => |c| c,
        .err => |msg| {
            std.debug.print("ltui: config error in {s}\n{s}\n", .{ config_path, msg });
            return 1;
        },
    };

    var client: linear.Client = .init(gpa, io, api_key);
    defer client.deinit();
    client.prepare();

    if (list_mode) {
        if (open_issue != null) {
            std.debug.print("ltui: --list shows tabs; leave out the issue\n", .{});
            return 2;
        }
        return listTabs(arena, &client, cfg, stdout);
    }
    try runTui(init, &client, cfg, open_issue);
    return 0;
}

/// Non-interactive check: fetch everything the TUI would show and print it.
fn listTabs(arena: std.mem.Allocator, client: *linear.Client, cfg: config.Config, out: *std.Io.Writer) !u8 {
    var diag: linear.Diagnostic = .{};
    const favs = client.favorites(arena, &diag) catch {
        std.debug.print("ltui: couldn't load favorites: {s}\n", .{diag.message});
        return 1;
    };
    const specs = try tabs.build(arena, cfg.file, favs);
    for (specs) |spec| {
        diag = .{};
        const result = client.issues(arena, spec.source, &diag) catch {
            try out.print("{s}: error: {s}\n\n", .{ spec.label, diag.message });
            continue;
        };
        const label = if (!spec.fixed_label) result.name orelse spec.label else spec.label;
        try out.print("{s} ({d}{s})\n", .{ label, result.issues.len, if (result.capped) "+" else "" });
        for (result.issues) |issue| {
            try out.print("  {s:<10} {s:<12} {s}\n", .{ issue.identifier, issue.status, issue.title });
        }
        try out.writeAll("\n");
        try out.flush();
    }
    try out.writeAll("Actions:");
    for (cfg.actions) |a| try out.print(" {s}", .{a.slug});
    try out.writeAll("\n");
    return 0;
}

fn runTui(init: std.process.Init, client: *linear.Client, cfg: config.Config, open_issue: ?[]const u8) !void {
    const gpa = init.gpa;
    const io = init.io;

    var tty_buf: [4096]u8 = undefined;
    var tty = try vaxis.Tty.init(io, &tty_buf);
    defer tty.deinit();
    const writer = tty.writer();

    var vx = try vaxis.init(io, gpa, init.environ_map, .{});
    defer vx.deinit(gpa, tty.writer());

    var loop: app_mod.Loop = .init(io, &tty, &vx);
    try loop.start();
    defer loop.stop();

    try vx.enterAltScreen(writer);
    // Mouse reporting, for the scroll wheel. (Hold Shift to select text.)
    try vx.setMouseMode(writer, true);
    try writer.flush();
    try vx.queryTerminal(tty.writer(), .fromSeconds(1));

    // Declared after `loop`, so its deinit runs first (defers run in
    // reverse): background tasks are stopped while the loop still exists.
    var app: app_mod.App = .init(gpa, init.arena.allocator(), io, init.environ_map, client, &loop, cfg);
    defer app.deinit();
    app.vx = &vx;
    app.tty = writer;
    app.graphics = vx.caps.kitty_graphics;
    app.open_issue = open_issue;
    try app.start();

    // Memory for text formatted while drawing one frame; reset every frame.
    var frame_arena: std.heap.ArenaAllocator = .init(gpa);
    defer frame_arena.deinit();

    while (!app.quit) {
        // Block for one event, then drain whatever else is queued so a burst
        // of results only costs one redraw.
        var next: ?app_mod.Event = try loop.nextEvent();
        while (next) |ev| : (next = try loop.tryEvent()) {
            switch (ev) {
                .winsize => |ws| try vx.resize(gpa, tty.writer(), ws),
                else => try app.handle(ev),
            }
        }
        // A comment to write: the editor gets the terminal until it quits.
        if (app.editor_wanted) {
            app.editor_wanted = false;
            if (app.editorStart()) |argv| {
                const ran = runEditor(io, &tty, &vx, &loop, argv);
                app.forgetImages();
                app.editorClosed(ran);
            }
        }

        _ = frame_arena.reset(.retain_capacity);
        const now: i64 = @intCast(@divFloor(std.Io.Clock.real.now(io).nanoseconds, std.time.ns_per_s));
        const wanted = ui.draw(&app, vx.window(), frame_arena.allocator(), now);
        app.fetchImages(wanted);
        try vx.render(writer);
        try writer.flush();
    }
}

/// Run the editor (`argv`) with the terminal to itself, then take the
/// terminal back. Returns whether the editor exited cleanly.
fn runEditor(io: std.Io, tty: *vaxis.Tty, vx: *vaxis.Vaxis, loop: *app_mod.Loop, argv: []const []const u8) !bool {
    const writer = tty.writer();
    // Stop reading keys: they're the editor's now. Stopping closes the event
    // queue, so reopen it: results from background work (a refresh, say)
    // still arrive while the editor is open.
    loop.stop();
    loop.queue.reopen();
    // Back to the normal screen, and the terminal settings it started with.
    try vx.resetState(writer);
    try writer.flush();
    std.posix.tcsetattr(tty.fd.handle, .FLUSH, tty.termios) catch {};
    defer {
        _ = vaxis.Tty.makeRaw(tty.fd.handle) catch {};
        loop.start() catch {};
        vx.enterAltScreen(writer) catch {};
        vx.enableDetectedFeatures(writer) catch {};
        vx.setMouseMode(writer, true) catch {};
        writer.flush() catch {};
        // The screen was the editor's: draw all of it again.
        vx.queueRefresh();
    }
    var child = try std.process.spawn(io, .{ .argv = argv });
    const term = try child.wait(io);
    return term.success();
}

test {
    _ = @import("model.zig");
    _ = @import("action.zig");
    _ = @import("keys.zig");
    _ = @import("filter.zig");
    _ = @import("config.zig");
    _ = @import("tabs.zig");
    _ = @import("linear.zig");
    _ = @import("app.zig");
    _ = @import("ui.zig");
    _ = @import("sort.zig");
    _ = @import("columns.zig");
    _ = @import("markdown.zig");
    _ = @import("preview.zig");
    _ = @import("images.zig");
    _ = @import("emoji.zig");
    _ = @import("colors.zig");
    _ = @import("picker.zig");
    _ = @import("draft.zig");
    _ = @import("fuzzy.zig");
    _ = @import("resolve.zig");
}

test "sample config parses" {
    var arena: std.heap.ArenaAllocator = .init(std.testing.allocator);
    defer arena.deinit();
    const r = try config.parse(arena.allocator(), std.testing.allocator, sample_config, "config.example.zon");
    try std.testing.expect(r == .ok);
}

//! Drawing. Called once per event with a cleared screen; vaxis diffs frames
//! so only changed cells reach the terminal.

const std = @import("std");
const vaxis = @import("vaxis");
const model = @import("model.zig");
const app_mod = @import("app.zig");
const config = @import("config.zig");
const sort = @import("sort.zig");
const App = app_mod.App;
const Tab = app_mod.Tab;
const Window = vaxis.Window;
const Style = vaxis.Style;

// 256-color palette indices; they read well on dark terminals.
const accent: vaxis.Color = .{ .index = 141 }; // purple
const dim: Style = .{ .fg = .{ .index = 244 } };
const id_style: Style = .{ .fg = .{ .index = 75 } }; // blue
const sel_bg: vaxis.Color = .{ .index = 236 };
const err_style: Style = .{ .fg = .{ .index = 203 } };
const ok_style: Style = .{ .fg = .{ .index = 114 } };

fn stateStyle(t: model.StateType) Style {
    return switch (t) {
        .started => .{ .fg = .{ .index = 179 } }, // amber
        .completed => .{ .fg = .{ .index = 114 } }, // green
        .triage => .{ .fg = .{ .index = 209 } }, // orange
        .unstarted => .{ .fg = .{ .index = 250 } },
        .backlog, .canceled, .duplicate, .unknown => dim,
    };
}

fn priorityText(p: u8) struct { []const u8, Style } {
    return switch (p) {
        1 => .{ "!!!", err_style },
        2 => .{ "!! ", .{ .fg = .{ .index = 209 } } },
        3 => .{ "!  ", .{ .fg = .{ .index = 250 } } },
        4 => .{ "·  ", dim },
        else => .{ "   ", .{} },
    };
}

/// Scratch formatting into a buffer that lives for one frame. vaxis keeps a
/// reference to printed text until `render`, so it can't be a stack buffer
/// that goes away when the function returns.
const Frame = struct {
    arena: std.mem.Allocator,
    now: i64,
    fn fmt(self: Frame, comptime f: []const u8, args: anytype) []const u8 {
        return std.fmt.allocPrint(self.arena, f, args) catch "";
    }
};

/// `now` is the current time in seconds since the epoch (for SLA countdowns).
pub fn draw(app: *App, win: Window, frame_arena: std.mem.Allocator, now: i64) void {
    const frame: Frame = .{ .arena = frame_arena, .now = now };
    win.clear();
    win.hideCursor();
    if (win.height < 4 or win.width < 20) return;

    drawTabBar(app, win.child(.{ .height = 1 }), frame);

    const body = win.child(.{ .y_off = 1, .height = win.height - 2 });
    const footer = win.child(.{ .y_off = @intCast(win.height - 1), .height = 1 });

    const tab = app.activeTab();
    const preview_w: u16 = if (app.show_preview and win.width >= 90) @max(36, win.width * 2 / 5) else 0;
    const list_win = body.child(.{ .width = body.width - preview_w });

    if (tab) |t| {
        drawList(t, list_win, frame);
        if (preview_w > 0) {
            const pane = body.child(.{
                .x_off = @intCast(body.width - preview_w),
                .width = preview_w,
                .border = .{ .where = .left, .style = dim },
            });
            if (t.selected()) |issue| drawPreview(issue, pane, frame);
        }
    } else {
        _ = list_win.printSegment(.{ .text = "  Loading tabs…", .style = dim }, .{ .row_offset = 1 });
    }

    drawFooter(app, footer, frame);
    if (app.mode == .help) drawHelp(app, win);
}

fn countText(t: *const Tab, frame: Frame) []const u8 {
    return switch (t.state) {
        .idle, .loading => if (t.data == null) "…" else frame.fmt("{d}…", .{t.issues().len}),
        .failed => "!",
        .loaded => blk: {
            const total = t.issues().len;
            const plus: []const u8 = if (t.capped()) "+" else "";
            if (t.filter.items.len > 0)
                break :blk frame.fmt("{d}/{d}{s}", .{ t.match_count, total, plus });
            break :blk frame.fmt("{d}{s}", .{ total, plus });
        },
    };
}

fn drawTabBar(app: *App, win: Window, frame: Frame) void {
    // Build every label first so we can scroll the bar to keep the active
    // tab on screen when there are more tabs than fit.
    const labels = frame.arena.alloc([]const u8, app.tabs.items.len) catch return;
    for (app.tabs.items, labels, 0..) |*t, *l, i| {
        const star: []const u8 = if (t.spec.source == .my_issues) "" else "★ ";
        l.* = frame.fmt(" {d} {s}{s} ({s}) ", .{ i + 1, star, t.label(), countText(t, frame) });
    }
    var first: usize = 0;
    while (first < app.active) : (first += 1) {
        var w: usize = 0;
        for (labels[first .. app.active + 1]) |l| w += win.gwidth(l) + 1;
        if (w <= win.width) break;
    }
    var col: u16 = 0;
    for (labels[first..], first..) |l, i| {
        const style: Style = if (i == app.active)
            .{ .fg = .{ .index = 0 }, .bg = accent, .bold = true }
        else
            dim;
        const res = win.printSegment(.{ .text = l, .style = style }, .{ .col_offset = col, .wrap = .none });
        if (res.overflow) break;
        col = res.col + 1;
    }
}

fn drawList(t: *Tab, win: Window, frame: Frame) void {
    const issues = t.issues();
    if (t.state == .failed) {
        _ = win.printSegment(.{ .text = frame.fmt("  Couldn't load: {s}", .{t.errorMessage()}), .style = err_style }, .{ .row_offset = 1 });
        _ = win.printSegment(.{ .text = "  Press r to retry.", .style = dim }, .{ .row_offset = 2 });
        return;
    }
    if (t.data == null) {
        _ = win.printSegment(.{ .text = "  Loading…", .style = dim }, .{ .row_offset = 1 });
        return;
    }
    if (t.match_count == 0) {
        const msg = if (issues.len == 0) "  No issues." else frame.fmt("  No issues match \"{s}\".", .{t.filter.items});
        _ = win.printSegment(.{ .text = msg, .style = dim }, .{ .row_offset = 1 });
        return;
    }

    // Column widths: ID fits the longest identifier; status is fixed.
    var id_w: u16 = 4;
    for (issues) |i| id_w = @max(id_w, @as(u16, @intCast(@min(i.identifier.len, 14))));
    const status_w: u16 = 13;
    const pri_w: u16 = 3;
    const gap: u16 = 2;
    const fixed = 2 + id_w + gap + gap + status_w + gap + pri_w;
    const title_w: u16 = if (win.width > fixed) win.width - fixed else 0;

    _ = win.printSegment(.{ .text = frame.fmt("  {[0]s:<[1]}  {[2]s}", .{ "ID", id_w, "Title" }), .style = dim }, .{ .wrap = .none });
    _ = win.printSegment(.{ .text = "Status", .style = dim }, .{ .col_offset = 2 + id_w + gap + title_w + gap, .wrap = .none });
    // Which sort is active, right-aligned over the title column.
    const sort_label = frame.fmt("sort: {s} (s)", .{t.sort_by.label()});
    const sort_col = (2 + id_w + gap + title_w) -| @as(u16, @intCast(sort_label.len));
    _ = win.printSegment(.{ .text = sort_label, .style = dim }, .{ .col_offset = sort_col, .wrap = .none });
    // Views can mix projects, so their milestone headers name the project too.
    const show_project = t.spec.source != .project;

    // Keep the cursor inside the visible rows.
    const rows: usize = win.height -| 1;
    if (rows == 0) return;
    if (t.cursor < t.scroll) t.scroll = t.cursor;
    if (t.cursor >= t.scroll + rows) t.scroll = t.cursor + 1 - rows;
    // When the first issue is selected, also show the group header above it.
    if (t.cursor == t.scroll and t.scroll > 0 and t.rows.items[t.scroll - 1] == .header) t.scroll -= 1;
    t.scroll = @min(t.scroll, t.rows.items.len -| rows);

    const end = @min(t.rows.items.len, t.scroll + rows);
    for (t.rows.items[t.scroll..end], t.scroll..) |entry, pos| {
        const row: u16 = @intCast(pos - t.scroll + 1);
        const idx = switch (entry) {
            .issue => |i| i,
            .header => |h| {
                drawGroupHeader(win.child(.{ .y_off = row, .height = 1 }), h, show_project, frame);
                continue;
            },
        };
        const issue = issues[idx];
        const is_sel = pos == t.cursor;
        const line = win.child(.{ .y_off = row, .height = 1 });
        if (is_sel) line.fill(.{ .style = .{ .bg = sel_bg } });

        const bg: vaxis.Color = if (is_sel) sel_bg else .default;
        var col: u16 = 0;
        _ = line.printSegment(.{ .text = if (is_sel) "▌ " else "  ", .style = .{ .fg = accent, .bg = bg } }, .{ .wrap = .none });
        col += 2;
        var ids = id_style;
        ids.bg = bg;
        _ = line.child(.{ .x_off = col, .width = id_w }).printSegment(.{ .text = issue.identifier, .style = ids }, .{ .wrap = .none });
        col += id_w + gap;
        _ = line.child(.{ .x_off = col, .width = title_w }).printSegment(.{ .text = issue.title, .style = .{ .bg = bg, .bold = is_sel } }, .{ .wrap = .none });
        col += title_w + gap;
        var ss = stateStyle(issue.state_type);
        ss.bg = bg;
        _ = line.child(.{ .x_off = col, .width = status_w }).printSegment(.{ .text = issue.status, .style = ss }, .{ .wrap = .none });
        col += status_w + gap;
        const ptext, var pstyle = priorityText(issue.priority);
        pstyle.bg = bg;
        _ = line.child(.{ .x_off = col, .width = pri_w }).printSegment(.{ .text = ptext, .style = pstyle }, .{ .wrap = .none });
    }
}

fn drawGroupHeader(line: Window, h: sort.Header, show_project: bool, frame: Frame) void {
    const name = h.milestone orelse "No milestone";
    const text = if (show_project and h.project.len > 0 and h.milestone != null)
        frame.fmt("── {s} · {s} ({d}) ", .{ h.project, name, h.count })
    else
        frame.fmt("── {s} ({d}) ", .{ name, h.count });
    const res = line.printSegment(.{ .text = text, .style = .{ .fg = accent, .bold = true } }, .{ .col_offset = 2, .wrap = .none });
    // Rule out to the edge.
    var col = res.col;
    while (col < line.width) : (col += 1) {
        line.writeCell(col, 0, .{ .char = .{ .grapheme = "─", .width = 1 }, .style = dim });
    }
}

fn drawPreview(issue: model.Issue, pane: Window, frame: Frame) void {
    const win = pane.child(.{ .x_off = 2, .width = pane.width -| 3 });
    var row: u16 = 0;
    _ = win.printSegment(.{ .text = issue.identifier, .style = .{ .fg = accent, .bold = true } }, .{ .row_offset = row, .wrap = .none });
    row += 1;
    const title = win.printSegment(.{ .text = issue.title, .style = .{ .bold = true } }, .{ .row_offset = row, .wrap = .word });
    row = title.row + 2;

    const fields = [_]struct { []const u8, []const u8, Style }{
        .{ "Status", issue.status, stateStyle(issue.state_type) },
        .{ "Team", issue.team, .{} },
        .{ "Project", if (issue.project.len > 0) issue.project else "—", .{} },
        .{ "Cycle", if (issue.cycle.len > 0) issue.cycle else "—", .{} },
        .{ "Milestone", if (issue.milestone) |m| m.name else "—", .{} },
        slaField(issue, frame),
        .{ "Branch", issue.branch, .{} },
    };
    for (fields) |f| {
        if (row >= win.height) return;
        _ = win.printSegment(.{ .text = f[0], .style = dim }, .{ .row_offset = row, .wrap = .none });
        _ = win.child(.{ .x_off = 11 }).printSegment(.{ .text = f[1], .style = f[2] }, .{ .row_offset = row, .wrap = .none });
        row += 1;
    }
    row += 1;
    if (row >= win.height or issue.description.len == 0) return;
    _ = win.child(.{ .y_off = row }).printSegment(.{ .text = descriptionText(issue.description, frame), .style = .{ .fg = .{ .index = 250 } } }, .{ .wrap = .word });
}

/// Light cleanup so raw markdown reads OK in a terminal: drop heading
/// markers, bold markers, and image lines.
fn descriptionText(md: []const u8, frame: Frame) []const u8 {
    var out: std.ArrayList(u8) = .empty;
    var lines = std.mem.splitScalar(u8, md, '\n');
    while (lines.next()) |raw| {
        var line = std.mem.trimEnd(u8, raw, "\r");
        if (std.mem.startsWith(u8, std.mem.trimStart(u8, line, " "), "![")) continue;
        line = std.mem.trimStart(u8, line, "#");
        line = std.mem.trimStart(u8, line, " ");
        var rest = line;
        while (std.mem.indexOf(u8, rest, "**")) |i| {
            out.appendSlice(frame.arena, rest[0..i]) catch return md;
            rest = rest[i + 2 ..];
        }
        out.appendSlice(frame.arena, rest) catch return md;
        out.append(frame.arena, '\n') catch return md;
    }
    return out.items;
}

fn drawFooter(app: *App, win: Window, frame: Frame) void {
    if (app.mode == .filter) {
        _ = win.printSegment(.{ .text = "/", .style = .{ .fg = accent, .bold = true } }, .{ .wrap = .none });
        app.input.draw(win.child(.{ .x_off = 2, .width = win.width -| 30 }));
        _ = win.printSegment(.{ .text = "enter keep  esc clear", .style = dim }, .{ .col_offset = win.width -| 22, .wrap = .none });
        return;
    }
    switch (app.status.kind) {
        .info, .ok, .err => {
            const style: Style = switch (app.status.kind) {
                .ok => ok_style,
                .err => err_style,
                else => dim,
            };
            _ = win.printSegment(.{ .text = app.status.text.items, .style = style }, .{ .col_offset = 1, .wrap = .none });
            return;
        },
        .none => {},
    }
    var col: u16 = 1;
    const key_style: Style = .{ .fg = .{ .index = 0 }, .bg = .{ .index = 244 } };
    const hint = struct {
        fn put(w: Window, c: *u16, f: Frame, key: []const u8, label: []const u8, ks: Style) void {
            const k = w.printSegment(.{ .text = f.fmt(" {s} ", .{key}), .style = ks }, .{ .col_offset = c.*, .wrap = .none });
            const l = w.printSegment(.{ .text = f.fmt(" {s}  ", .{label}), .style = dim }, .{ .col_offset = k.col, .wrap = .none });
            c.* = l.col;
        }
    }.put;
    for (app.cfg.actions) |a| hint(win, &col, frame, a.key, a.name, key_style);
    hint(win, &col, frame, "/", "filter", key_style);
    hint(win, &col, frame, "s", "sort", key_style);
    hint(win, &col, frame, "p", "preview", key_style);
    hint(win, &col, frame, "?", "help", key_style);
}

fn drawHelp(app: *App, win: Window) void {
    const core = [_][2][]const u8{
        .{ "j/k ↑/↓", "move" },
        .{ "ctrl-d/u", "page down / up" },
        .{ "g / G", "top / bottom" },
        .{ "[ ] h l tab", "previous / next tab" },
        .{ "1-9", "jump to tab" },
        .{ "/", "filter this tab (enter keeps, esc clears)" },
        .{ "esc", "clear filter" },
        .{ "s", "next sort: Linear, SLA, milestone, priority, updated" },
        .{ "p", "toggle preview" },
        .{ "r", "refresh this tab" },
        .{ "?", "this help" },
        .{ "q / ctrl-c", "quit" },
    };
    const height: u16 = @intCast(@min(win.height, core.len + app.cfg.actions.len + 6));
    const width: u16 = @min(win.width, 64);
    const box = win.child(.{
        .x_off = @intCast((win.width - width) / 2),
        .y_off = @intCast((win.height - height) / 2),
        .width = width,
        .height = height,
        .border = .{ .where = .all, .style = .{ .fg = accent } },
    });
    box.fill(.{ .style = .{} });
    var row: u16 = 0;
    _ = box.printSegment(.{ .text = " Keys", .style = .{ .bold = true } }, .{ .row_offset = row });
    row += 1;
    for (core) |k| {
        helpRow(box, row, k[0], k[1]);
        row += 1;
    }
    row += 1;
    _ = box.printSegment(.{ .text = " Actions", .style = .{ .bold = true } }, .{ .row_offset = row });
    row += 1;
    for (app.cfg.actions) |a| {
        helpRow(box, row, a.key, a.name);
        row += 1;
    }
}

/// Two columns. Printed separately (rather than padded with `{s:<14}`)
/// because format padding counts bytes, and "↑" is 3 bytes but 1 column.
fn helpRow(box: Window, row: u16, key: []const u8, desc: []const u8) void {
    _ = box.printSegment(.{ .text = key, .style = .{ .fg = accent } }, .{ .row_offset = row, .col_offset = 2, .wrap = .none });
    _ = box.printSegment(.{ .text = desc }, .{ .row_offset = row, .col_offset = 16, .wrap = .none });
}

fn slaField(issue: model.Issue, frame: Frame) struct { []const u8, []const u8, Style } {
    const buf = frame.arena.alloc(u8, 64) catch return .{ "SLA", "—", .{} };
    const sla = sort.slaText(buf, issue.sla_breaches_at, frame.now) orelse return .{ "SLA", "—", .{} };
    return .{ "SLA", sla.text, if (sla.urgent) err_style else .{} };
}

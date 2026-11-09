//! Drawing. Called once per event with a cleared screen; vaxis diffs frames
//! so only changed cells reach the terminal.

const std = @import("std");
const vaxis = @import("vaxis");
const model = @import("model.zig");
const app_mod = @import("app.zig");
const config = @import("config.zig");
const sort = @import("sort.zig");
const columns = @import("columns.zig");
const preview = @import("preview.zig");
const keys = @import("keys.zig");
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

fn priorityText(p: u8) Cell {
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
/// Returns image URLs the preview wants that haven't been fetched yet.
pub fn draw(app: *App, win: Window, frame_arena: std.mem.Allocator, now: i64) []const []const u8 {
    const frame: Frame = .{ .arena = frame_arena, .now = now };
    win.clear();
    win.hideCursor();
    app.preview_area = null;
    if (win.height < 4 or win.width < 20) return &.{};

    drawTabBar(app, win.child(.{ .height = 1 }), frame);

    // A blank row between the tabs and what's under them.
    const body = win.child(.{ .y_off = 2, .height = win.height - 3 });
    const footer = win.child(.{ .y_off = @intCast(win.height - 1), .height = 1 });

    const tab = app.activeTab();
    if (app.fullscreen) {
        var wanted: []const []const u8 = &.{};
        if (tab) |t| {
            if (t.selected()) |issue| {
                wanted = drawPreview(app, issue, body.child(.{ .x_off = 1, .width = body.width -| 2 }), frame);
            } else {
                // Nothing to read yet: loading, failed, or an empty tab.
                drawList(t, body, frame);
            }
        }
        drawFooter(app, footer, frame);
        drawOverlay(app, win, frame);
        return wanted;
    }
    const preview_w: u16 = if (app.show_preview and win.width >= 90) @max(36, win.width * 2 / 5) else 0;
    const list_win = body.child(.{ .width = body.width - preview_w });

    var wanted: []const []const u8 = &.{};
    if (tab) |t| {
        drawList(t, list_win, frame);
        if (preview_w > 0) {
            const pane = body.child(.{
                .x_off = @intCast(body.width - preview_w),
                .width = preview_w,
                .border = .{ .where = .left, .style = dim },
            });
            if (t.selected()) |issue| wanted = drawPreview(app, issue, pane, frame);
        }
    } else {
        _ = list_win.printSegment(.{ .text = "  Loading tabs…", .style = dim }, .{ .row_offset = 1 });
    }

    drawFooter(app, footer, frame);
    drawOverlay(app, win, frame);
    return wanted;
}

/// The box for the current mode, over everything else.
fn drawOverlay(app: *App, win: Window, frame: Frame) void {
    switch (app.mode) {
        .help => drawHelp(app, win, frame),
        .pick => drawPicker(app, win, frame),
        .confirm => drawConfirm(app, win, frame),
        .menu => drawMenu(app, win, frame),
        .summary => drawSummary(app, win, frame),
        else => {},
    }
}

/// The comment you wrote, in a box, while the footer asks whether to post
/// it, edit it again, or keep it as a draft.
fn drawConfirm(app: *App, win: Window, frame: Frame) void {
    const c = app.compose orelse return;
    const title = frame.fmt(" {s} on {s} ", .{ if (c.parent_id != null) "Reply" else "Comment", c.note.identifier });
    drawParagraph(win, frame, title, app.confirmText());
}

/// What an action is about to change on one ticket, in a box, while the
/// footer asks whether to apply it.
fn drawSummary(app: *App, win: Window, frame: Frame) void {
    const run = app.run orelse return;
    const plan = run.plan orelse return;
    const joined = std.mem.join(frame.arena, " · ", plan.summary) catch return;
    drawParagraph(win, frame, " Apply? ", frame.fmt("{s}: {s}", .{ run.ticket.identifier, joined }));
}

/// A wrapped paragraph in a titled box in the middle of the window.
fn drawParagraph(win: Window, frame: Frame, title: []const u8, text: []const u8) void {
    const segs = frame.arena.dupe(vaxis.Segment, &.{.{ .text = text }}) catch return;
    const width: u16 = @min(win.width -| 4, 84);
    const text_w = width -| 4;
    // As tall as the text, up to what fits.
    var measure = win.child(.{ .width = text_w });
    measure.height = std.math.maxInt(u16) / 2;
    const res = measure.print(segs, .{ .wrap = .word, .commit = false });
    const rows: u16 = @max(1, if (res.col > 0) res.row + 1 else res.row);
    const text_h = @min(rows, win.height -| 6);
    const height = text_h + 2;
    const outer = win.child(.{
        .x_off = @intCast((win.width - width) / 2),
        .y_off = @intCast((win.height -| height) / 2),
        .width = width,
        .height = height,
    });
    preview.cutImages(outer);
    const box = outer.child(.{ .border = .{ .where = .all, .style = .{ .fg = accent } } });
    box.fill(.{ .style = .{} });
    _ = outer.printSegment(.{ .text = title, .style = .{ .fg = accent, .bold = true } }, .{ .col_offset = 2, .wrap = .none });

    const body = box.child(.{ .x_off = 1, .width = text_w, .height = text_h });
    _ = body.print(segs, .{ .wrap = .word });
    // Too long to show it all: say how much is cut, on the bottom border.
    if (rows > text_h)
        _ = outer.printSegment(.{ .text = frame.fmt(" {d} more lines ", .{rows - text_h}), .style = dim }, .{ .row_offset = outer.height -| 1, .col_offset = 2, .wrap = .none });
}

/// The actions menu: a search box, then the actions. With nothing typed:
/// built-ins, a divider, then config's in order; with a search: the fuzzy
/// matches, best first. The cursor row is highlighted. The box keeps the
/// size of the full list so it doesn't jump around as you type.
fn drawMenu(app: *App, win: Window, frame: Frame) void {
    const ticket = if (app.activeTab()) |t| (if (t.selected()) |i| i.identifier else "") else "";
    const all = app_mod.menuEntries(frame.arena, app.cfg) catch return;
    const shown = app.menuView(frame.arena) catch return;
    const typed: []const u8 = app.inputText(frame.arena) catch "";
    const searching = std.mem.trim(u8, typed, " ").len > 0;

    var builtins: usize = 0;
    for (shown) |e| {
        if (e.builtin) builtins += 1;
    }
    const divider = !searching and builtins > 0 and builtins < shown.len;

    var name_w: usize = 0;
    var desc_w: usize = 0;
    for (all) |e| {
        name_w = @max(name_w, std.unicode.utf8CountCodepoints(e.slug) catch e.slug.len);
        desc_w = @max(desc_w, std.unicode.utf8CountCodepoints(e.description) catch e.description.len);
    }
    const want: usize = 3 + name_w + 2 + @max(desc_w, 1) + 2;
    const width: u16 = @intCast(@min(win.width -| 4, std.math.clamp(want, 36, 72)));
    const full: usize = all.len + 1; // and the divider
    const rows: u16 = @intCast(@min(win.height -| 5, full));
    const height: u16 = rows + 3; // borders and the search line
    const outer = win.child(.{
        .x_off = @intCast((win.width - width) / 2),
        .y_off = @intCast((win.height -| height) / 2),
        .width = width,
        .height = height,
    });
    preview.cutImages(outer);
    const box = outer.child(.{ .border = .{ .where = .all, .style = .{ .fg = accent } } });
    box.fill(.{ .style = .{} });
    const title = if (ticket.len > 0) frame.fmt(" Actions · {s} ", .{ticket}) else " Actions ";
    _ = outer.printSegment(.{ .text = title, .style = .{ .fg = accent, .bold = true } }, .{ .col_offset = 2, .wrap = .none });

    _ = box.printSegment(.{ .text = "›", .style = .{ .fg = accent, .bold = true } }, .{ .col_offset = 1, .wrap = .none });
    app.input.draw(box.child(.{ .x_off = 3, .width = box.width -| 4, .height = 1 }));

    const list = box.child(.{ .y_off = 1, .height = box.height -| 1 });
    if (shown.len == 0) {
        _ = list.printSegment(.{ .text = "  No match.", .style = dim }, .{ .wrap = .none });
        return;
    }
    const total: usize = shown.len + @intFromBool(divider);
    // Scroll just enough to keep the cursor in view.
    const cursor_row = app.menu_choice + @intFromBool(divider and app.menu_choice >= builtins);
    const first = (cursor_row + 1) -| list.height;
    var r: usize = first;
    while (r < total and r - first < list.height) : (r += 1) {
        const line = list.child(.{ .y_off = @intCast(r - first), .height = 1 });
        if (divider and r == builtins) {
            _ = line.printSegment(.{ .text = "───────", .style = dim }, .{ .col_offset = 3, .wrap = .none });
            continue;
        }
        const i = if (divider and r > builtins) r - 1 else r;
        const e = shown[i];
        const on = i == app.menu_choice;
        const bg: vaxis.Color = if (on) sel_bg else .default;
        if (on) {
            line.fill(.{ .style = .{ .bg = bg } });
            _ = line.printSegment(.{ .text = "▌", .style = .{ .fg = accent, .bg = bg } }, .{ .col_offset = 0, .wrap = .none });
        }
        if (e.builtin) {
            _ = line.printSegment(.{ .text = frame.fmt("{s}…", .{e.slug}), .style = .{ .bg = bg, .bold = on } }, .{ .col_offset = 3, .wrap = .none });
            continue;
        }
        _ = line.printSegment(.{ .text = e.slug, .style = .{ .bg = bg, .bold = on } }, .{ .col_offset = 3, .wrap = .none });
        const desc_col: u16 = @intCast(3 + name_w + 2);
        _ = line.printSegment(.{ .text = e.description, .style = .{ .fg = dim.fg, .bg = bg } }, .{ .col_offset = desc_col, .wrap = .none });
    }
}

const picker_rows = 6;

/// The assign or status picker: a box in the middle, what you've typed on
/// top and the options under it. The cursor row is highlighted; what the
/// issue has now is marked "now".
fn drawPicker(app: *App, win: Window, frame: Frame) void {
    const p = app.pick orelse return;
    const view = app.pickView(frame.arena);
    // At most `picker_rows` options show at once; the rest scroll.
    const rows: usize = switch (view) {
        .ready => |r| std.math.clamp(r.total, 1, picker_rows),
        .loading, .failed => 1,
    };
    const width: u16 = @min(win.width -| 4, 56);
    const height: u16 = @intCast(@min(win.height -| 2, rows + 3));
    const outer = win.child(.{
        .x_off = @intCast((win.width - width) / 2),
        .y_off = @intCast((win.height - height) / 2),
        .width = width,
        .height = height,
    });
    preview.cutImages(outer);
    const box = outer.child(.{ .border = .{ .where = .all, .style = .{ .fg = accent } } });
    box.fill(.{ .style = .{} });
    const title = if (p.title.len > 0) frame.fmt(" {s}: {s} ", .{ p.identifier, p.title }) else switch (p.kind) {
        .assignee => frame.fmt(" Assign {s} ", .{p.identifier}),
        .status => frame.fmt(" Status of {s} ", .{p.identifier}),
    };
    _ = outer.printSegment(.{ .text = title, .style = .{ .fg = accent, .bold = true } }, .{ .col_offset = 2, .wrap = .none });

    _ = box.printSegment(.{ .text = "›", .style = .{ .fg = accent, .bold = true } }, .{ .col_offset = 1, .wrap = .none });
    app.input.draw(box.child(.{ .x_off = 3, .width = box.width -| 4, .height = 1 }));

    const list = box.child(.{ .y_off = 1, .height = box.height -| 1 });
    const opts = switch (view) {
        .loading => {
            _ = list.printSegment(.{ .text = "  Loading…", .style = dim }, .{ .wrap = .none });
            return;
        },
        .failed => |msg| {
            _ = list.printSegment(.{ .text = frame.fmt("  Couldn't load: {s}", .{msg}), .style = err_style }, .{ .wrap = .none });
            return;
        },
        .ready => |r| r.options,
    };
    if (opts.len == 0) {
        _ = list.printSegment(.{ .text = "  No match.", .style = dim }, .{ .wrap = .none });
        return;
    }
    // Scroll just enough to keep the cursor in view.
    const first = (p.choice + 1) -| list.height;
    for (opts[first..], first..) |o, i| {
        const row: u16 = @intCast(i - first);
        if (row >= list.height) break;
        const line = list.child(.{ .y_off = row, .height = 1 });
        const on = i == p.choice;
        const bg: vaxis.Color = if (on) sel_bg else .default;
        if (on) {
            line.fill(.{ .style = .{ .bg = bg } });
            _ = line.printSegment(.{ .text = "▌", .style = .{ .fg = accent, .bg = bg } }, .{ .col_offset = 0, .wrap = .none });
        }
        var label_style: Style = if (p.kind == .status) preview.stateStyle(o.state_type, o.color) else .{};
        label_style.bg = bg;
        label_style.bold = on;
        var res = line.printSegment(.{ .text = o.label, .style = label_style }, .{ .col_offset = 3, .wrap = .none });
        if (o.detail.len > 0)
            res = line.printSegment(.{ .text = frame.fmt("  {s}", .{o.detail}), .style = .{ .fg = dim.fg, .bg = bg } }, .{ .col_offset = res.col, .wrap = .none });
        if (o.current and res.col + 6 < line.width)
            _ = line.printSegment(.{ .text = "now", .style = .{ .fg = accent, .bg = bg } }, .{ .col_offset = line.width - 4, .wrap = .none });
    }
}

fn drawPreview(app: *App, issue: model.Issue, pane: Window, frame: Frame) []const []const u8 {
    // A different issue starts at the top.
    if (!std.mem.eql(u8, app.preview_uuid.items, issue.uuid)) {
        app.preview_uuid.clearRetainingCapacity();
        app.preview_uuid.appendSlice(app.gpa, issue.uuid) catch {};
        app.preview_scroll = 0;
    }
    // A column of margin each side, and a blank row above the footer. The
    // react panel, when open, goes under the text.
    const panel_h: u16 = if (app.mode == .react) 3 else 0;
    const content = pane.child(.{ .x_off = 1, .width = pane.width -| 2, .height = pane.height -| 1 -| panel_h });
    var in: preview.Input = .{
        .issue = issue,
        .scroll = app.preview_scroll,
        .now = frame.now,
        .images = &app.images,
        .graphics = app.graphics,
        .arena = frame.arena,
        .activity = app.activityFor(issue),
        .react_target = if (app.mode == .react or app.mode == .reply) app.react_target else null,
    };
    var out = preview.draw(content, in);

    // Don't scroll past the end, and bring the comment being reacted to into
    // view. Either changes what's on screen, so draw again (rare: only right
    // after the content got shorter or the picked comment moved). Only the
    // part under the pinned header scrolls.
    const view_h = content.height -| out.pinned_rows;
    const max_scroll = out.total_rows -| view_h;
    var scroll = @min(app.preview_scroll, max_scroll);
    if ((app.mode == .react or app.mode == .reply) and app.react_follow) {
        app.react_follow = false;
        if (app.react_target < out.comments.len) {
            const c = out.comments[app.react_target];
            const shown = @min(c.height, view_h);
            if (c.top < scroll or c.top + shown > scroll + view_h)
                scroll = @min(c.top -| 1, max_scroll); // a row of context above it
        }
    }
    if (scroll != app.preview_scroll) {
        app.preview_scroll = scroll;
        in.scroll = scroll;
        content.clear();
        out = preview.draw(content, in);
    }
    app.preview_area = .{ .col = @intCast(content.x_off), .height = view_h };
    app.comment_rows.clearRetainingCapacity();
    app.comment_rows.appendSlice(app.gpa, out.comments) catch {};
    if (panel_h > 0) drawReactPanel(app, issue, pane.child(.{ .x_off = 1, .y_off = content.height, .width = content.width, .height = panel_h }), frame);

    if (app.preview_scroll > 0)
        _ = content.printSegment(.{ .text = " ↑ ", .style = .{ .fg = .{ .index = 0 }, .bg = .{ .index = 244 } } }, .{ .row_offset = out.pinned_rows, .col_offset = content.width -| 3, .wrap = .none });
    if (out.total_rows > app.preview_scroll + view_h)
        _ = content.printSegment(.{ .text = " ↓ more ", .style = .{ .fg = .{ .index = 0 }, .bg = .{ .index = 244 } } }, .{ .row_offset = content.height -| 1, .col_offset = content.width -| 8, .wrap = .none });
    return out.wanted;
}

/// The configured emoji, numbered. The one under the cursor is inverted;
/// ones you've already put on this comment are highlighted.
fn drawReactPanel(app: *App, issue: model.Issue, win: Window, frame: Frame) void {
    const box = win.child(.{ .border = .{ .where = .all, .style = .{ .fg = accent } } });
    box.fill(.{ .style = .{} });
    _ = win.printSegment(.{ .text = " React ", .style = .{ .fg = accent, .bold = true } }, .{ .col_offset = 2, .wrap = .none });

    const a = app.readyActivity(issue.uuid);
    const c = if (a) |act| act.comment(app.react_target) else null;
    var col: u16 = 1;
    for (app.cfg.reactions, 0..) |e, i| {
        const mine = if (c) |cm| cm.reactionBy(a.?.viewer_id, e.name) != null else false;
        const style: Style = if (i == app.react_choice)
            .{ .fg = .{ .index = 0 }, .bg = accent, .bold = true }
        else if (mine)
            .{ .fg = accent, .bg = .{ .index = 237 } }
        else
            .{};
        const res = box.printSegment(.{ .text = frame.fmt(" {d} {s} ", .{ i + 1, e.glyph }), .style = style }, .{ .col_offset = col, .wrap = .none });
        if (res.overflow) break;
        col = res.col + 1;
    }
    const legend = "highlighted = yours";
    if (col + legend.len + 2 < box.width)
        _ = box.printSegment(.{ .text = legend, .style = dim }, .{ .col_offset = box.width - @as(u16, legend.len) - 1, .wrap = .none });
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
        // Starred: it came from your Linear favorites (or config).
        const star: []const u8 = switch (t.spec.source) {
            .my_issues, .issue => "",
            .view, .project => "★ ",
        };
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

    // Each column is as wide as its widest cell (up to a cap), measured over
    // all the tab's issues so widths don't jump while scrolling. The title
    // takes whatever is left.
    var natural_buf: [std.enums.values(model.Column).len]u16 = undefined;
    const cols = t.spec.columns[0..@min(t.spec.columns.len, natural_buf.len)];
    const natural = natural_buf[0..cols.len];
    for (cols, natural) |c, *w| {
        w.* = @intCast(columns.header(c).len);
        if (c == .title) continue;
        for (issues) |issue| w.* = @max(w.*, win.gwidth(cell(c, issue, false, frame)[0]));
        w.* = @min(w.*, columns.maxWidth(c));
    }
    var placed_buf: [natural_buf.len]columns.Placed = undefined;
    const placed = columns.layout(&placed_buf, cols, natural, win.width);

    for (placed) |p| {
        _ = win.child(.{ .x_off = p.col, .width = p.width }).printSegment(.{ .text = columns.header(p.column), .style = dim }, .{ .wrap = .none });
    }
    // Which sort is active: right-aligned over the title, when there's room.
    const sort_label = frame.fmt("sort: {s} (s)", .{t.sort_by.label()});
    for (placed) |p| if (p.column == .title) {
        const sort_col = (p.col + p.width) -| @as(u16, @intCast(sort_label.len));
        if (sort_col > p.col + columns.header(.title).len + 1)
            _ = win.printSegment(.{ .text = sort_label, .style = dim }, .{ .col_offset = sort_col, .wrap = .none });
    };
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
        _ = line.printSegment(.{ .text = if (is_sel) "▌ " else "  ", .style = .{ .fg = accent, .bg = bg } }, .{ .wrap = .none });
        for (placed) |p| {
            const text, var style = cell(p.column, issue, is_sel, frame);
            style.bg = bg;
            _ = line.child(.{ .x_off = p.col, .width = p.width }).printSegment(.{ .text = text, .style = style }, .{ .wrap = .none });
        }
    }
}

const Cell = struct { []const u8, Style };

/// What one column shows for an issue, and how it looks.
fn cell(c: model.Column, issue: model.Issue, selected: bool, frame: Frame) Cell {
    const plain: Style = .{ .fg = .{ .index = 250 } };
    return switch (c) {
        .id => .{ issue.identifier, id_style },
        .title => .{ issue.title, .{ .bold = selected } },
        .status => .{ issue.status, preview.stateStyle(issue.state_type, issue.state_color) },
        .priority => priorityText(issue.priority),
        .sla => blk: {
            // From the frame arena: vaxis reads the text later, at render.
            const buf = frame.arena.create(columns.TimeBuf) catch break :blk .{ "", plain };
            const s = columns.sla(buf, issue.sla_breaches_at, frame.now) orelse break :blk .{ "", plain };
            break :blk .{ s.text, switch (s.state) {
                .ok => plain,
                .soon => err_style,
                .breached => .{ .fg = err_style.fg, .bold = true },
            } };
        },
        .age => .{ timeAgo(issue.created_at, frame), plain },
        .updated => .{ timeAgo(issue.updated_at, frame), dim },
        .project => .{ issue.project, dim },
        .milestone => .{ if (issue.milestone) |m| m.name else "", dim },
        .team => .{ issue.team, dim },
        .cycle => .{ issue.cycle, dim },
        .assignee => .{ issue.assignee, plain },
    };
}

fn timeAgo(iso: []const u8, frame: Frame) []const u8 {
    const buf = frame.arena.create(columns.TimeBuf) catch return "";
    return columns.ago(buf, iso, frame.now);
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

fn drawFooter(app: *App, win: Window, frame: Frame) void {
    if (app.mode == .filter) {
        _ = win.printSegment(.{ .text = "/", .style = .{ .fg = accent, .bold = true } }, .{ .wrap = .none });
        app.input.draw(win.child(.{ .x_off = 2, .width = win.width -| 30 }));
        _ = win.printSegment(.{ .text = "enter keep  esc clear", .style = dim }, .{ .col_offset = win.width -| 22, .wrap = .none });
        return;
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
    if (app.mode == .pick) {
        const verb = if (app.pick) |p| (if (p.for_run) "pick" else if (p.kind == .assignee) "assign" else "set status") else "pick";
        hint(win, &col, frame, "type", "narrow", key_style);
        hint(win, &col, frame, "↑/↓", "move", key_style);
        hint(win, &col, frame, "enter", verb, key_style);
        hint(win, &col, frame, "esc", "cancel", key_style);
        return;
    }
    if (app.mode == .reply) {
        hint(win, &col, frame, "j/k", "pick a comment", key_style);
        hint(win, &col, frame, "enter", "reply to it", key_style);
        hint(win, &col, frame, "esc", "cancel", key_style);
        return;
    }
    if (app.mode == .confirm) {
        hint(win, &col, frame, "enter", "post", key_style);
        hint(win, &col, frame, "e", "edit", key_style);
        hint(win, &col, frame, "esc", "keep as draft", key_style);
        return;
    }
    if (app.mode == .menu) {
        hint(win, &col, frame, "type", "search", key_style);
        hint(win, &col, frame, "↑/↓", "move", key_style);
        hint(win, &col, frame, "enter", "run", key_style);
        hint(win, &col, frame, "esc", "close", key_style);
        return;
    }
    if (app.mode == .summary) {
        hint(win, &col, frame, "enter", "apply", key_style);
        hint(win, &col, frame, "esc", "cancel", key_style);
        return;
    }
    if (app.mode == .react) {
        hint(win, &col, frame, "1-9", "react (yours again: take back)", key_style);
        hint(win, &col, frame, "←/→ enter", "pick", key_style);
        hint(win, &col, frame, "j/k", "other comment", key_style);
        hint(win, &col, frame, "esc", "close", key_style);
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
    if (app.fullscreen) {
        hint(win, &col, frame, "esc", "back to list", key_style);
        hint(win, &col, frame, "j/k", "scroll", key_style);
        hint(win, &col, frame, "space", "actions", key_style);
        hint(win, &col, frame, "r", if (loadingActive(app)) "refreshing…" else "refresh", key_style);
        hint(win, &col, frame, "?", "help", key_style);
        return;
    }
    hint(win, &col, frame, "/", "filter", key_style);
    hint(win, &col, frame, "s", "sort", key_style);
    hint(win, &col, frame, "r", if (loadingActive(app)) "refreshing…" else "refresh", key_style);
    hint(win, &col, frame, "p", "preview", key_style);
    hint(win, &col, frame, "enter", "full screen", key_style);
    hint(win, &col, frame, "space", "actions", key_style);
    hint(win, &col, frame, "?", "help", key_style);
}

fn loadingActive(app: *App) bool {
    return if (app.activeTab()) |t| t.state == .loading else false;
}

fn drawHelp(app: *App, win: Window, frame: Frame) void {
    const core = [_][2][]const u8{
        .{ "j/k ↑/↓", "move" },
        .{ "pgdn/pgup", "page the list down / up" },
        .{ "ctrl-d/u", "scroll the preview (or wheel over it)" },
        .{ "g / G", "top / bottom" },
        .{ "[ ] h l tab", "previous / next tab" },
        .{ "1-9", "jump to tab" },
        .{ "/", "filter this tab (enter keeps, esc clears)" },
        .{ "esc", "clear filter" },
        .{ "s", "next sort: Linear, SLA, milestone, priority, updated" },
        .{ "p", "toggle preview" },
        .{ "enter", "full-screen preview (j/k scroll, esc back)" },
        .{ "space", "actions menu (type to search, enter runs)" },
        .{ "esc / q", "cancel an action's summary (enter applies)" },
        .{ "r", "refresh this tab" },
        .{ "?", "this help" },
        .{ "q / ctrl-c", "quit" },
    };
    const icon_key = [_][]const u8{
        preview.icons.assignee ++ " assignee   " ++ preview.icons.team ++ " team   " ++ preview.icons.project ++ " project   " ++ preview.icons.milestone ++ " milestone",
        preview.icons.cycle ++ " cycle   " ++ preview.icons.sla ++ " SLA   " ++ preview.icons.branch ++ " branch   " ++ preview.icons.high ++ " priority",
    };
    const height: u16 = @intCast(@min(win.height, core.len + icon_key.len + app.cfg.bindings.len + 8));
    const width: u16 = @min(win.width, 64);
    const outer = win.child(.{
        .x_off = @intCast((win.width - width) / 2),
        .y_off = @intCast((win.height - height) / 2),
        .width = width,
        .height = height,
    });
    preview.cutImages(outer);
    const box = outer.child(.{ .border = .{ .where = .all, .style = .{ .fg = accent } } });
    box.fill(.{ .style = .{} });
    var row: u16 = 0;
    _ = box.printSegment(.{ .text = " Keys", .style = .{ .bold = true } }, .{ .row_offset = row });
    row += 1;
    for (core) |k| {
        helpRow(box, row, k[0], k[1]);
        row += 1;
    }
    row += 1;
    _ = box.printSegment(.{ .text = " Preview icons", .style = .{ .bold = true } }, .{ .row_offset = row });
    row += 1;
    for (icon_key) |line| {
        _ = box.printSegment(.{ .text = line, .style = dim }, .{ .row_offset = row, .col_offset = 2, .wrap = .none });
        row += 1;
    }
    row += 1;
    _ = box.printSegment(.{ .text = " Keybindings", .style = .{ .bold = true } }, .{ .row_offset = row });
    row += 1;
    for (app.cfg.bindings) |b| {
        const buf = frame.arena.alloc(u8, 16) catch return;
        helpRow(box, row, keys.format(buf, b.key), frame.fmt("→ {s}", .{b.action}));
        row += 1;
    }
}

/// Two columns. Printed separately (rather than padded with `{s:<14}`)
/// because format padding counts bytes, and "↑" is 3 bytes but 1 column.
fn helpRow(box: Window, row: u16, key: []const u8, desc: []const u8) void {
    _ = box.printSegment(.{ .text = key, .style = .{ .fg = accent } }, .{ .row_offset = row, .col_offset = 2, .wrap = .none });
    _ = box.printSegment(.{ .text = desc }, .{ .row_offset = row, .col_offset = 16, .wrap = .none });
}

const test_config =
    \\.{
    \\    .actions = .{
    \\        .{ .slug = "misrouted", .steps = .{ .{ .ask = .team }, .{ .add_labels = .{"Misrouted"} } } },
    \\    },
    \\}
;

/// An app that can only be drawn: nothing it points at is ever used.
fn testApp(arena: *std.heap.ArenaAllocator) !App {
    const cfg = (try config.parse(arena.allocator(), std.testing.allocator, test_config, "config.zon")).ok;
    return App.init(std.testing.allocator, arena.allocator(), std.testing.io, undefined, undefined, undefined, cfg);
}

fn testWindow(screen: *vaxis.Screen) Window {
    return .{ .x_off = 0, .y_off = 0, .parent_x_off = 0, .parent_y_off = 0, .width = screen.width, .height = screen.height, .screen = screen };
}

fn anyRowHas(arena: std.mem.Allocator, screen: *const vaxis.Screen, needle: []const u8) !bool {
    for (0..screen.height) |row| {
        if (std.mem.indexOf(u8, try preview.rowText(arena, screen, @intCast(row)), needle) != null) return true;
    }
    return false;
}

test "menu shows a search box, then each action's slug and description" {
    var arena: std.heap.ArenaAllocator = .init(std.testing.allocator);
    defer arena.deinit();
    var app = try testApp(&arena);
    defer app.input.deinit();
    app.mode = .menu;
    var screen = try vaxis.Screen.init(std.testing.allocator, .{ .rows = 24, .cols = 60, .x_pixel = 0, .y_pixel = 0 });
    defer screen.deinit(std.testing.allocator);
    const a = arena.allocator();

    drawMenu(&app, testWindow(&screen), .{ .arena = a, .now = 0 });
    try std.testing.expect(try anyRowHas(a, &screen, "│ ›"));
    try std.testing.expect(try anyRowHas(a, &screen, "assign…"));
    try std.testing.expect(try anyRowHas(a, &screen, "misrouted"));
    try std.testing.expect(try anyRowHas(a, &screen, "team…, + Misrouted"));
    try std.testing.expect(try anyRowHas(a, &screen, "open {{url}}"));
    try std.testing.expect(try anyRowHas(a, &screen, "│   ───────"));

    // Typing narrows the list, best match first, with no divider.
    try app.input.insertSliceAtCursor("msr");
    screen.clear();
    drawMenu(&app, testWindow(&screen), .{ .arena = a, .now = 0 });
    try std.testing.expect(try anyRowHas(a, &screen, "▌  misrouted"));
    try std.testing.expect(!try anyRowHas(a, &screen, "assign…"));
    try std.testing.expect(!try anyRowHas(a, &screen, "│   ───────"));

    try app.input.insertSliceAtCursor("zzz");
    screen.clear();
    drawMenu(&app, testWindow(&screen), .{ .arena = a, .now = 0 });
    try std.testing.expect(try anyRowHas(a, &screen, "No match."));
}

test "summary box shows the plan" {
    var arena: std.heap.ArenaAllocator = .init(std.testing.allocator);
    defer arena.deinit();
    var app = try testApp(&arena);
    defer app.input.deinit();
    var run: app_mod.Run = undefined;
    run.ticket.identifier = "PMS-1";
    run.plan = .{ .changes = .{}, .summary = &.{ "team → INT", "+ label Misrouted" }, .runs = &.{}, .nothing_to_do = false };
    app.run = &run;
    app.mode = .summary;
    var screen = try vaxis.Screen.init(std.testing.allocator, .{ .rows = 24, .cols = 60, .x_pixel = 0, .y_pixel = 0 });
    defer screen.deinit(std.testing.allocator);

    drawSummary(&app, testWindow(&screen), .{ .arena = arena.allocator(), .now = 0 });
    try std.testing.expect(try anyRowHas(arena.allocator(), &screen, "PMS-1: team → INT · + label Misrouted"));
}

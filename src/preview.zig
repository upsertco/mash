//! The preview pane. A header pinned to the top (ID, title, and the fields
//! that have a value, as icons), then two sections that scroll under it:
//! the description rendered as Markdown with inline images, and the issue's
//! activity (status changes and comments). Scrolled independently of the
//! list.
//!
//! How scrolling works: content is laid out top to bottom in "document
//! rows". Each block is measured in an unclipped window (nothing drawn),
//! then drawn into a window shifted up by `scroll`; vaxis clips anything
//! outside the pane. Images can't be clipped that way (the terminal draws
//! them, not vaxis), so for those we ask the terminal to draw only the
//! slice of the picture that's on screen.

const std = @import("std");
const vaxis = @import("vaxis");
const model = @import("model.zig");
const markdown = @import("markdown.zig");
const sort = @import("sort.zig");
const columns = @import("columns.zig");
const emoji = @import("emoji.zig");
const colors = @import("colors.zig");
const Window = vaxis.Window;
const Style = vaxis.Style;
const Segment = vaxis.Segment;

pub const ImageEntry = union(enum) {
    loading,
    ready: vaxis.Image,
    failed,
};

pub const ImageCache = std.StringHashMapUnmanaged(ImageEntry);

/// What we know about the issue's activity so far.
pub const ActivityView = union(enum) {
    loading,
    failed: []const u8,
    ready: *const model.Activity,
};

/// Where a comment landed, in document rows.
pub const CommentRows = struct { top: u16, height: u16 };

pub const Input = struct {
    issue: model.Issue,
    scroll: u16,
    /// Seconds since the epoch, for the SLA countdown.
    now: i64,
    images: *const ImageCache,
    /// The terminal can show kitty graphics.
    graphics: bool,
    arena: std.mem.Allocator,
    activity: ActivityView = .loading,
    /// The comment picked for a reaction (counting comments from the top),
    /// while the react panel is open.
    react_target: ?usize = null,
};

/// The most the preview can scroll. Leaves room under u16 for the pane's own
/// height: vaxis does its window math in u16, and a scroll near the top of
/// that range overflows it.
pub const max_scroll: u16 = std.math.maxInt(u16) / 2;

pub const Output = struct {
    /// Height of the scrolling part, in rows (for clamping the scroll).
    total_rows: u16,
    /// Rows at the top that don't scroll (the header). The scrolling part
    /// fills the rest of the pane.
    pinned_rows: u16,
    /// Image URLs in this description that aren't in the cache yet.
    wanted: []const []const u8,
    /// Each comment's position, top to bottom.
    comments: []const CommentRows,
};

const accent: vaxis.Color = .{ .index = 141 };
const dim: Style = .{ .fg = .{ .index = 244 } };
const err_style: Style = .{ .fg = .{ .index = 203 } };
const code_bg: vaxis.Color = .{ .index = 236 };

/// Nerd Font icons for the header fields (and the help screen's key).
pub const icons = struct {
    pub const assignee = "\u{F007}";
    pub const team = "\u{F0C0}";
    pub const project = "\u{F01A7}";
    pub const milestone = "\u{F45D}";
    pub const cycle = "\u{F021}";
    pub const sla = "\u{F06D}";
    pub const branch = "\u{F418}";
    pub const urgent = "\u{F0029}";
    pub const high = "\u{F08BE}";
    pub const medium = "\u{F08BD}";
    pub const low = "\u{F08BC}";
};

/// A shape for each kind of status, like Linear's.
pub fn stateShape(t: model.StateType) []const u8 {
    return switch (t) {
        .triage => "◇",
        .backlog => "◌",
        .unstarted, .unknown => "○",
        .started => "◐",
        .completed => "●",
        .canceled, .duplicate => "⊘",
    };
}

/// One header field: an icon and its value.
const Field = struct {
    icon: []const u8,
    value: []const u8,
    style: Style = .{},
    icon_style: Style = dim,
};

/// Linear's priority as a field, or null for "no priority".
fn priorityField(p: u8) ?Field {
    return switch (p) {
        1 => .{ .icon = icons.urgent, .value = "Urgent", .style = err_style, .icon_style = err_style },
        2 => .{ .icon = icons.high, .value = "High" },
        3 => .{ .icon = icons.medium, .value = "Medium" },
        4 => .{ .icon = icons.low, .value = "Low" },
        else => null,
    };
}

pub fn draw(pane: Window, in: Input) Output {
    // The header sits in a box: a border, and a column of space inside it on
    // each side. Measure it first (nothing is drawn while measuring).
    var probe: Renderer = .init(pane.child(.{ .width = pane.width -| 4 }), in, 0);
    probe.view_h = 0;
    probe.title();
    const title_h = probe.row;
    probe.fields();
    const full_h = probe.row + 2; // and the border above and below

    // Pin all of it, unless that takes more than a third of the pane: then
    // only the ID and title stay, and the fields scroll with the rest.
    const pin_fields = full_h * 3 <= pane.height;
    const pinned_h = @min(if (pin_fields) full_h else title_h + 2, pane.height);
    const box = pane.child(.{ .height = pinned_h, .border = .{ .where = .all, .style = dim } });
    var head: Renderer = .init(box.child(.{ .x_off = 1, .width = box.width -| 2 }), in, 0);
    head.title();
    if (pin_fields) head.fields();

    var r: Renderer = .init(pane.child(.{ .y_off = pinned_h, .height = pane.height - pinned_h }), in, in.scroll);
    if (!pin_fields) r.fields();
    r.description();
    r.activity();
    return .{ .total_rows = r.row, .pinned_rows = pinned_h, .wanted = r.wanted.items, .comments = r.comments.items };
}

/// Columns `segs` take on one line.
fn width(w: Window, segs: []const Segment) u16 {
    return w.print(segs, .{ .wrap = .none, .commit = false }).col;
}

/// The longest start of `s` that's at most `n` bytes and doesn't cut a
/// character in half.
fn utf8Floor(s: []const u8, n: usize) usize {
    if (n >= s.len) return s.len;
    var i = n;
    while (i > 0 and s[i] & 0xC0 == 0x80) i -= 1;
    return i;
}

/// Blank line between blocks, except inside a run of list items, code
/// lines, or table rows.
fn needsGap(prev: markdown.Block.Kind, next: markdown.Block.Kind) bool {
    if (prev != next) return true;
    return switch (next) {
        .list_item, .code, .table => false,
        else => true,
    };
}

/// A window as wide as `w` but effectively unlimited in height, used only
/// for measuring (printing with `commit = false` never touches the screen).
fn tallWindow(w: Window) Window {
    var t = w;
    t.y_off = 0;
    t.parent_y_off = 0;
    t.height = std.math.maxInt(u16) / 2;
    return t;
}

/// A status in Linear's color for it, or, when there's none, a color for
/// the kind of state it is.
pub fn stateStyle(t: model.StateType, color: ?[3]u8) Style {
    if (color) |c| return .{ .fg = .{ .rgb = colors.readable(c) } };
    return switch (t) {
        .started => .{ .fg = .{ .index = 179 } },
        .completed => .{ .fg = .{ .index = 114 } },
        .triage => .{ .fg = .{ .index = 209 } },
        .unstarted => .{ .fg = .{ .index = 250 } },
        .backlog, .canceled, .duplicate, .unknown => dim,
    };
}

const Wrap = @FieldType(vaxis.Window.PrintOptions, "wrap");

const Renderer = struct {
    /// Where things are drawn: the pane, shifted up by `scroll`.
    doc: Window,
    /// Same width, unclipped; for measuring.
    tall: Window,
    scroll: u16,
    view_h: u16,
    in: Input,
    /// Next free document row.
    row: u16 = 0,
    wanted: std.ArrayList([]const u8) = .empty,
    comments: std.ArrayList(CommentRows) = .empty,

    /// Draws into `win`, scrolled down by `scroll` rows.
    fn init(win: Window, in: Input, scroll: u16) Renderer {
        return .{
            .doc = win.child(.{ .y_off = -@as(i17, scroll), .height = win.height +| scroll }),
            .tall = tallWindow(win),
            .scroll = scroll,
            .view_h = win.height,
            .in = in,
        };
    }

    /// The ID, then the title beside it (wrapping under itself).
    fn title(r: *Renderer) void {
        const issue = r.in.issue;
        const id: []const Segment = &.{.{ .text = issue.identifier, .style = .{ .fg = accent, .bold = true } }};
        const name: []const Segment = &.{.{ .text = issue.title, .style = .{ .bold = true } }};
        const x = width(r.tall, id) + 2;
        r.text(id, 0, .none);
        // Too narrow to sit beside the ID: under it instead.
        if (x + 12 > r.doc.width) return r.text(name, 0, .word);
        r.row -= 1;
        r.text(name, x, .word);
    }

    /// The fields that have a value, each an icon and its value, side by side
    /// and wrapping onto more rows as needed. The branch gets its own row.
    fn fields(r: *Renderer) void {
        const issue = r.in.issue;
        var list: [8]Field = undefined;
        var n: usize = 0;

        const status_style = stateStyle(issue.state_type, issue.state_color);
        list[n] = .{ .icon = stateShape(issue.state_type), .value = issue.status, .style = status_style, .icon_style = status_style };
        n += 1;
        if (issue.assignee.len > 0) {
            list[n] = .{ .icon = icons.assignee, .value = issue.assignee };
            n += 1;
        }
        if (priorityField(issue.priority)) |f| {
            list[n] = f;
            n += 1;
        }
        if (issue.team.len > 0) {
            list[n] = .{ .icon = icons.team, .value = issue.team };
            n += 1;
        }
        if (issue.project.len > 0) {
            list[n] = .{ .icon = icons.project, .value = issue.project };
            n += 1;
        }
        if (issue.milestone) |m| {
            list[n] = .{ .icon = icons.milestone, .value = m.name };
            n += 1;
        }
        if (issue.cycle.len > 0) {
            list[n] = .{ .icon = icons.cycle, .value = issue.cycle };
            n += 1;
        }
        // vaxis keeps pointers to printed text until the frame is rendered,
        // so this can't be a stack buffer.
        const sla = if (r.in.arena.alloc(u8, 64)) |buf| sort.slaText(buf, issue.sla_breaches_at, r.in.now) else |_| null;
        if (sla) |t| {
            const style: Style = if (t.urgent) err_style else .{};
            list[n] = .{ .icon = icons.sla, .value = t.text, .style = style, .icon_style = if (t.urgent) err_style else dim };
            n += 1;
        }

        var col: u16 = 0;
        for (list[0..n]) |f| {
            const segs = r.in.arena.dupe(Segment, &.{
                .{ .text = f.icon, .style = f.icon_style },
                .{ .text = " " },
                .{ .text = f.value, .style = f.style },
            }) catch return;
            const w = width(r.tall, segs);
            if (col > 0 and col + w > r.doc.width) {
                r.row += 1;
                col = 0;
            }
            if (r.visible(r.row, 1))
                _ = r.doc.print(segs, .{ .row_offset = r.row, .col_offset = col, .wrap = .none });
            col += w + 3;
        }
        r.row += 1;

        if (issue.branch.len > 0) {
            // Cut short with "…" rather than wrapped; `b` copies all of it.
            const room = r.doc.width -| 2;
            const branch = if (issue.branch.len <= room) issue.branch else r.fmt("{s}…", .{issue.branch[0..utf8Floor(issue.branch, room -| 1)]});
            r.text(&.{ .{ .text = icons.branch, .style = dim }, .{ .text = " " }, .{ .text = branch, .style = dim } }, 0, .none);
        }
    }

    /// The description, under its heading; nothing at all when it's empty.
    fn description(r: *Renderer) void {
        if (std.mem.trim(u8, r.in.issue.description, " \t\r\n").len == 0) return;
        r.gap();
        r.heading("Description");
        r.markdownBody(r.in.issue.description, true);
    }

    fn gap(r: *Renderer) void {
        if (r.row > 0) r.row += 1;
    }

    fn visible(r: *const Renderer, top: u16, height: u16) bool {
        return top + height > r.scroll and top < r.scroll + r.view_h;
    }

    /// Lay out `segs` at column `x`; returns the rows used.
    fn text(r: *Renderer, segs: []const Segment, x: u16, wrap: Wrap) void {
        const h = measure(r.tall.child(.{ .x_off = x }), segs, wrap);
        if (r.visible(r.row, h))
            _ = r.doc.child(.{ .x_off = x }).print(segs, .{ .row_offset = r.row, .wrap = wrap });
        r.row += h;
    }

    fn measure(w: Window, segs: []const Segment, wrap: Wrap) u16 {
        const res = w.print(segs, .{ .wrap = wrap, .commit = false });
        return @max(1, if (res.col > 0) res.row + 1 else res.row);
    }

    fn block(r: *Renderer, b: markdown.Block) void {
        const segs = r.segments(b.spans, switch (b.kind) {
            .heading => .{ .fg = if (b.level <= 2) accent else .default, .bold = true },
            .quote => .{ .fg = .{ .index = 246 }, .italic = true },
            .code => .{ .fg = .{ .index = 250 }, .bg = code_bg },
            else => .{},
        });
        switch (b.kind) {
            .paragraph, .heading => r.text(segs, 0, .word),
            // Wrapping a wide row breaks the column alignment, so rows are cut
            // off at the pane edge instead (widen the pane or hide the list).
            .table => r.text(segs, 0, .none),
            .list_item => {
                const indent: u16 = @as(u16, b.depth) * 2;
                const top = r.row;
                if (b.marker.len > 0 and r.visible(top, 1))
                    _ = r.doc.child(.{ .x_off = indent }).print(&.{.{ .text = b.marker, .style = .{ .fg = accent } }}, .{ .row_offset = top, .wrap = .none });
                const marker_w: u16 = if (b.marker.len > 0) r.doc.gwidth(b.marker) + 1 else 2;
                r.text(segs, indent + marker_w, .word);
            },
            .quote => {
                const top = r.row;
                r.text(segs, 2, .word);
                var y = top;
                while (y < r.row) : (y += 1) r.doc.writeCell(0, y, .{ .char = .{ .grapheme = "│", .width = 1 }, .style = dim });
            },
            .code => {
                const top = r.row;
                const h = measure(r.tall.child(.{ .x_off = 1 }), segs, .grapheme);
                var y = top;
                while (y < top + h) : (y += 1) {
                    if (r.visible(y, 1)) r.doc.child(.{ .y_off = y, .height = 1 }).fill(.{ .style = .{ .bg = code_bg } });
                }
                r.text(segs, 1, .grapheme);
            },
            .rule => {
                if (r.visible(r.row, 1)) {
                    var x: u16 = 0;
                    while (x < r.doc.width) : (x += 1) r.doc.writeCell(x, r.row, .{ .char = .{ .grapheme = "─", .width = 1 }, .style = dim });
                }
                r.row += 1;
            },
            .image => r.image(b),
        }
    }

    /// Markdown blocks, with a blank row between them (and before the first
    /// one too, when `gap_before`).
    fn markdownBody(r: *Renderer, src: []const u8, gap_before: bool) void {
        const blocks = markdown.parse(r.in.arena, src) catch &.{};
        var prev: ?markdown.Block.Kind = null;
        for (blocks) |b| {
            if (if (prev) |p| needsGap(p, b.kind) else gap_before) r.gap();
            r.block(b);
            prev = b.kind;
        }
    }

    /// Draw what follows `x` columns further right, until `outdent`.
    fn indentBy(r: *Renderer, x: u16) [2]Window {
        const saved = [2]Window{ r.doc, r.tall };
        r.doc = r.doc.child(.{ .x_off = x });
        r.tall = r.tall.child(.{ .x_off = x });
        return saved;
    }

    fn outdent(r: *Renderer, saved: [2]Window) void {
        r.doc, r.tall = saved;
    }

    fn fmt(r: *Renderer, comptime f: []const u8, args: anytype) []const u8 {
        return std.fmt.allocPrint(r.in.arena, f, args) catch "";
    }

    fn ago(r: *Renderer, iso: []const u8) []const u8 {
        const buf = r.in.arena.create(columns.TimeBuf) catch return "";
        const t = columns.ago(buf, iso, r.in.now);
        return if (t.len > 0) r.fmt("{s} ago", .{t}) else "";
    }

    /// "── Activity ─────" across the pane.
    fn heading(r: *Renderer, label: []const u8) void {
        if (r.visible(r.row, 1)) {
            const res = r.doc.print(&.{.{ .text = label, .style = .{ .fg = accent, .bold = true } }}, .{ .row_offset = r.row, .col_offset = 3, .wrap = .none });
            var x: u16 = 0;
            while (x < r.doc.width) : (x += 1) {
                if (x == 2) x = res.col + 1;
                if (x >= r.doc.width) break;
                r.doc.writeCell(x, r.row, .{ .char = .{ .grapheme = "─", .width = 1 }, .style = dim });
            }
        }
        r.row += 1;
    }

    fn activity(r: *Renderer) void {
        r.gap();
        r.heading("Activity");
        const a = switch (r.in.activity) {
            .loading => return r.text(&.{.{ .text = "Loading…", .style = dim }}, 0, .none),
            .failed => |msg| return r.text(&.{.{ .text = r.fmt("Couldn't load it: {s}", .{msg}), .style = err_style }}, 0, .word),
            .ready => |a| a,
        };
        if (a.entries.len == 0) return r.text(&.{.{ .text = "Nothing yet.", .style = dim }}, 0, .none);

        var prev_status = false;
        for (a.entries) |e| switch (e.what) {
            .status => |s| {
                // A run of status changes stays together; comments get room.
                if (!prev_status) r.gap();
                prev_status = true;
                r.text(&.{
                    .{ .text = "• ", .style = dim },
                    .{ .text = e.actor },
                    .{ .text = " moved it from ", .style = dim },
                    .{ .text = s.from, .style = stateStyle(s.from_type, s.from_color) },
                    .{ .text = " to ", .style = dim },
                    .{ .text = s.to, .style = stateStyle(s.to_type, s.to_color) },
                    .{ .text = r.fmt("  {s}", .{r.ago(e.at)}), .style = dim },
                }, 0, .word);
            },
            .comment => |c| {
                prev_status = false;
                r.gap();
                r.comment(a.*, e, c);
            },
        };
    }

    fn comment(r: *Renderer, a: model.Activity, e: model.Entry, c: model.Comment) void {
        const index = r.comments.items.len;
        const picked = r.in.react_target == index;
        const bar: Style = if (picked) .{ .fg = accent, .bold = true } else dim;

        const saved = r.indentBy(if (c.reply) 4 else 0);
        defer r.outdent(saved);
        const top = r.row;

        r.text(&.{
            .{ .text = if (c.reply) "↳ " else "", .style = dim },
            .{ .text = e.actor, .style = .{ .bold = true, .fg = if (picked) accent else .default } },
            .{ .text = r.fmt("  {s}", .{r.ago(e.at)}), .style = dim },
            .{ .text = if (picked) "  ◀ reacting to this" else "", .style = .{ .fg = accent } },
        }, 0, .word);

        const inner = r.indentBy(2);
        r.markdownBody(c.body, false);
        if (c.reactions.len > 0) r.reactions(a, c);
        r.outdent(inner);

        // A bar down the left of the body ties it to its author.
        var y = top + 1;
        while (y < r.row) : (y += 1) {
            if (r.visible(y, 1)) r.doc.writeCell(0, y, .{ .char = .{ .grapheme = if (picked) "┃" else "│", .width = 1 }, .style = bar });
        }
        r.comments.append(r.in.arena, .{ .top = top, .height = r.row - top }) catch {};
    }

    /// "👍 2  🎉 1", yours highlighted, in the order they were first used.
    fn reactions(r: *Renderer, a: model.Activity, c: model.Comment) void {
        var segs: std.ArrayList(Segment) = .empty;
        for (c.reactions, 0..) |rx, i| {
            const first = for (c.reactions[0..i]) |p| {
                if (std.mem.eql(u8, p.emoji, rx.emoji)) break false;
            } else true;
            if (!first) continue;
            var count: usize = 0;
            for (c.reactions) |p| {
                if (std.mem.eql(u8, p.emoji, rx.emoji)) count += 1;
            }
            const mine = c.reactionBy(a.viewer_id, rx.emoji) != null;
            const look = emoji.glyph(rx.emoji) orelse r.fmt(":{s}:", .{rx.emoji});
            segs.append(r.in.arena, .{
                .text = r.fmt(" {s} {d} ", .{ look, count }),
                .style = if (mine) .{ .fg = accent, .bg = .{ .index = 237 } } else .{ .bg = .{ .index = 235 } },
            }) catch return;
            segs.append(r.in.arena, .{ .text = " " }) catch return;
        }
        r.gap();
        r.text(segs.items, 0, .word);
    }

    fn segments(r: *Renderer, spans: []const markdown.Span, base: Style) []const Segment {
        const out = r.in.arena.alloc(Segment, spans.len) catch return &.{};
        for (spans, out) |s, *seg| {
            var st = base;
            if (s.style.bold) st.bold = true;
            if (s.style.italic) st.italic = true;
            if (s.style.strike) st.strikethrough = true;
            if (s.style.code) {
                st.fg = .{ .index = 216 };
                st.bg = code_bg;
            }
            if (s.style.link) {
                st.fg = .{ .index = 75 };
                st.ul_style = .single;
            }
            seg.* =.{ .text = s.text, .style = st, .link = .{ .uri = s.url } };
        }
        return out;
    }

    fn placeholder(r: *Renderer, label: []const u8, alt: []const u8, url: []const u8, style: Style) void {
        const text_ = std.fmt.allocPrint(r.in.arena, "[{s}: {s}]", .{ label, if (alt.len > 0) alt else "image" }) catch "[image]";
        r.text(&.{.{ .text = text_, .style = style, .link = .{ .uri = url } }}, 0, .word);
    }

    fn image(r: *Renderer, b: markdown.Block) void {
        const screen = r.doc.screen;
        if (!r.in.graphics or screen.width_pix == 0 or screen.height_pix == 0)
            return r.placeholder("image", b.alt, b.url, .{ .fg = .{ .index = 75 }, .ul_style = .single });

        const entry = r.in.images.get(b.url) orelse {
            r.wanted.append(r.in.arena, b.url) catch {};
            return r.placeholder("loading image", b.alt, b.url, dim);
        };
        const img = switch (entry) {
            .loading => return r.placeholder("loading image", b.alt, b.url, dim),
            .failed => return r.placeholder("image failed", b.alt, b.url, err_style),
            .ready => |img| img,
        };
        if (img.width == 0 or img.height == 0) return;

        // Size to the full pane width, keeping the aspect ratio.
        const cols = r.doc.width;
        const ppc = std.math.divCeil(u32, screen.width_pix, screen.width) catch return;
        const ppr = std.math.divCeil(u32, screen.height_pix, screen.height) catch return;
        const height_px = @as(u64, img.height) * cols * ppc / img.width;
        const rows: u16 = @intCast(@max(1, @min(std.math.divCeil(u64, height_px, ppr) catch 1, 4000)));

        // Only the on-screen slice: document rows [a, b).
        const top = r.row;
        const a = @max(top, r.scroll);
        const b_ = @min(top + rows, r.scroll + r.view_h);
        if (a < b_) {
            const src_y: u32 = @intCast(@as(u64, a - top) * img.height / rows);
            const src_h: u32 = @intCast(@as(u64, b_ - a) * img.height / rows);
            r.doc.writeCell(0, a, .{ .image = .{
                .img_id = img.id,
                .options = .{
                    .size = .{ .rows = b_ - a, .cols = cols },
                    .clip_region = .{ .x = 0, .y = @intCast(src_y), .width = img.width, .height = @intCast(@max(src_h, 1)) },
                },
            } });
        }
        r.row += rows;
    }
};

/// Kitty images are drawn above all text, so a box drawn over one would end
/// up underneath it. This cuts every image around `box`: the parts above,
/// below, left and right of it are placed on their own, and nothing is
/// placed inside it. Call it before drawing the box.
pub fn cutImages(box: Window) void {
    const screen = box.screen;
    const hole: Rect = .{
        .x0 = @intCast(std.math.clamp(box.x_off, 0, screen.width)),
        .y0 = @intCast(std.math.clamp(box.y_off, 0, screen.height)),
        .x1 = @intCast(std.math.clamp(box.x_off + box.width, 0, screen.width)),
        .y1 = @intCast(std.math.clamp(box.y_off + box.height, 0, screen.height)),
    };
    for (0..screen.height) |row| for (0..screen.width) |col| {
        const cell = &screen.buf[row * screen.width + col];
        const p = cell.image orelse continue;
        // Only images placed with a size and a source region (the preview's).
        const size = p.options.size orelse continue;
        const clip = p.options.clip_region orelse continue;
        const img: Rect = .{
            .x0 = @intCast(col),
            .y0 = @intCast(row),
            .x1 = @intCast(col + (size.cols orelse continue)),
            .y1 = @intCast(row + (size.rows orelse continue)),
        };
        const mid_y0 = @max(img.y0, hole.y0);
        const mid_y1 = @min(img.y1, hole.y1);
        if (mid_y0 >= mid_y1 or @max(img.x0, hole.x0) >= @min(img.x1, hole.x1)) continue;

        cell.image = null;
        const pieces = [_]Rect{
            .{ .x0 = img.x0, .y0 = img.y0, .x1 = img.x1, .y1 = mid_y0 }, // above
            .{ .x0 = img.x0, .y0 = mid_y0, .x1 = @min(img.x1, hole.x0), .y1 = mid_y1 }, // left
            .{ .x0 = @max(img.x0, hole.x1), .y0 = mid_y0, .x1 = img.x1, .y1 = mid_y1 }, // right
            .{ .x0 = img.x0, .y0 = mid_y1, .x1 = img.x1, .y1 = img.y1 }, // below
        };
        for (pieces) |piece| {
            if (piece.x0 >= piece.x1 or piece.y0 >= piece.y1) continue;
            // The same share of the source picture as of the cells.
            const x = scale(piece.x0 - img.x0, piece.x1 - img.x0, img.x1 - img.x0, clip.x orelse 0, clip.width orelse continue);
            const y = scale(piece.y0 - img.y0, piece.y1 - img.y0, img.y1 - img.y0, clip.y orelse 0, clip.height orelse continue);
            var options = p.options;
            options.size = .{ .rows = piece.y1 - piece.y0, .cols = piece.x1 - piece.x0 };
            options.clip_region = .{ .x = x.start, .y = y.start, .width = x.len, .height = y.len };
            screen.buf[@as(usize, piece.y0) * screen.width + piece.x0].image = .{ .img_id = p.img_id, .options = options };
        }
    };
}

/// Screen cells from (x0, y0) up to, not including, (x1, y1).
const Rect = struct { x0: u16, y0: u16, x1: u16, y1: u16 };

/// Cells [from, to) of `cells` map to which pixels of a source run of `len`
/// pixels starting at `origin`?
fn scale(from: u16, to: u16, cells: u16, origin: u16, len: u16) struct { start: u16, len: u16 } {
    const a: u32 = @intCast(@as(u64, from) * len / cells);
    const b: u32 = @intCast(@as(u64, to) * len / cells);
    return .{ .start = @intCast(origin + a), .len = @intCast(@max(b - a, 1)) };
}

test "an image is cut around a box drawn over it" {
    var screen = try vaxis.Screen.init(std.testing.allocator, .{ .rows = 20, .cols = 40, .x_pixel = 400, .y_pixel = 400 });
    defer screen.deinit(std.testing.allocator);
    const win: Window = .{ .x_off = 0, .y_off = 0, .parent_x_off = 0, .parent_y_off = 0, .width = 40, .height = 20, .screen = &screen };

    // A 400x200 image filling 20 columns by 10 rows from (2, 3).
    win.writeCell(2, 3, .{ .image = .{ .img_id = 7, .options = .{
        .size = .{ .rows = 10, .cols = 20 },
        .clip_region = .{ .x = 0, .y = 0, .width = 400, .height = 200 },
    } } });
    // A box over columns 6..16, rows 5..9.
    cutImages(win.child(.{ .x_off = 6, .y_off = 5, .width = 10, .height = 4 }));

    const Piece = struct { col: u16, row: u16, cols: u16, rows: u16, x: u16, y: u16, w: u16, h: u16 };
    const want = [_]Piece{
        .{ .col = 2, .row = 3, .cols = 20, .rows = 2, .x = 0, .y = 0, .w = 400, .h = 40 }, // above
        .{ .col = 2, .row = 5, .cols = 4, .rows = 4, .x = 0, .y = 40, .w = 80, .h = 80 }, // left
        .{ .col = 16, .row = 5, .cols = 6, .rows = 4, .x = 280, .y = 40, .w = 120, .h = 80 }, // right
        .{ .col = 2, .row = 9, .cols = 20, .rows = 4, .x = 0, .y = 120, .w = 400, .h = 80 }, // below
    };
    var found: usize = 0;
    for (0..screen.height) |row| for (0..screen.width) |col| {
        const p = screen.readCell(@intCast(col), @intCast(row)).?.image orelse continue;
        const got: Piece = .{
            .col = @intCast(col),
            .row = @intCast(row),
            .cols = p.options.size.?.cols.?,
            .rows = p.options.size.?.rows.?,
            .x = p.options.clip_region.?.x.?,
            .y = p.options.clip_region.?.y.?,
            .w = p.options.clip_region.?.width.?,
            .h = p.options.clip_region.?.height.?,
        };
        try std.testing.expect(found < want.len);
        try std.testing.expectEqual(want[found], got);
        try std.testing.expectEqual(@as(u32, 7), p.img_id);
        found += 1;
    };
    try std.testing.expectEqual(want.len, found);
}

test "an image beside a box is left alone" {
    var screen = try vaxis.Screen.init(std.testing.allocator, .{ .rows = 20, .cols = 40, .x_pixel = 400, .y_pixel = 400 });
    defer screen.deinit(std.testing.allocator);
    const win: Window = .{ .x_off = 0, .y_off = 0, .parent_x_off = 0, .parent_y_off = 0, .width = 40, .height = 20, .screen = &screen };
    const placement: vaxis.Image.Placement = .{ .img_id = 1, .options = .{
        .size = .{ .rows = 3, .cols = 10 },
        .clip_region = .{ .x = 0, .y = 0, .width = 100, .height = 30 },
    } };
    win.writeCell(0, 0, .{ .image = placement });
    cutImages(win.child(.{ .x_off = 10, .y_off = 0, .width = 5, .height = 5 }));
    try std.testing.expectEqual(placement, screen.readCell(0, 0).?.image.?);
}

/// The text on one row of `screen`, for tests.
pub fn rowText(arena: std.mem.Allocator, screen: *const vaxis.Screen, row: u16) ![]const u8 {
    var out: std.ArrayList(u8) = .empty;
    for (0..screen.width) |col| {
        const cell = screen.readCell(@intCast(col), row).?;
        try out.appendSlice(arena, cell.char.grapheme);
    }
    return out.items;
}

fn testDraw(screen: *vaxis.Screen, arena: std.mem.Allocator, issue: model.Issue) Output {
    const win: Window = .{ .x_off = 0, .y_off = 0, .parent_x_off = 0, .parent_y_off = 0, .width = screen.width, .height = screen.height, .screen = screen };
    const cache: ImageCache = .empty;
    return draw(win, .{ .issue = issue, .scroll = 0, .now = 0, .images = &cache, .graphics = false, .arena = arena });
}

const test_issue: model.Issue = .{
    .uuid = "u",
    .identifier = "PMS-1",
    .title = "Rooms not syncing",
    .url = "",
    .branch = "drew/pms-1-rooms",
    .team = "PMS",
    .status = "Todo",
    .state_type = .unstarted,
    .assignee = "Drew",
    .description = "Some text.",
};

test "the header shows only fields with a value and stays pinned" {
    var arena: std.heap.ArenaAllocator = .init(std.testing.allocator);
    defer arena.deinit();
    var screen = try vaxis.Screen.init(std.testing.allocator, .{ .rows = 30, .cols = 60, .x_pixel = 0, .y_pixel = 0 });
    defer screen.deinit(std.testing.allocator);

    const out = testDraw(&screen, arena.allocator(), test_issue);
    // Title, fields and branch, in a box.
    try std.testing.expectEqual(@as(u16, 5), out.pinned_rows);
    try std.testing.expect(std.mem.startsWith(u8, try rowText(arena.allocator(), &screen, 0), "╭─"));
    try std.testing.expect(std.mem.startsWith(u8, try rowText(arena.allocator(), &screen, 1), "│ PMS-1"));
    const fields_row = try rowText(arena.allocator(), &screen, 2);
    try std.testing.expect(std.mem.indexOf(u8, fields_row, "○ Todo") != null);
    try std.testing.expect(std.mem.indexOf(u8, fields_row, icons.assignee ++ " Drew") != null);
    // No project, cycle, priority, milestone or SLA on this issue.
    for ([_][]const u8{ icons.project, icons.cycle, icons.milestone, icons.sla, icons.low, icons.urgent }) |icon|
        try std.testing.expect(std.mem.indexOf(u8, fields_row, icon) == null);
    try std.testing.expect(std.mem.startsWith(u8, try rowText(arena.allocator(), &screen, 4), "╰─"));
}

test "on a short pane only the ID and title stay pinned" {
    var arena: std.heap.ArenaAllocator = .init(std.testing.allocator);
    defer arena.deinit();
    var screen = try vaxis.Screen.init(std.testing.allocator, .{ .rows = 9, .cols = 60, .x_pixel = 0, .y_pixel = 0 });
    defer screen.deinit(std.testing.allocator);

    const out = testDraw(&screen, arena.allocator(), test_issue);
    try std.testing.expectEqual(@as(u16, 3), out.pinned_rows);
    // The fields scroll, at the top of the part under the box.
    try std.testing.expect(std.mem.indexOf(u8, try rowText(arena.allocator(), &screen, 3), "○ Todo") != null);
}

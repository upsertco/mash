//! The preview pane: issue fields plus the description rendered as Markdown,
//! with inline images, scrolled independently of the list.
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
const Window = vaxis.Window;
const Style = vaxis.Style;
const Segment = vaxis.Segment;

pub const ImageEntry = union(enum) {
    loading,
    ready: vaxis.Image,
    failed,
};

pub const ImageCache = std.StringHashMapUnmanaged(ImageEntry);

pub const Input = struct {
    issue: model.Issue,
    scroll: u16,
    /// Seconds since the epoch, for the SLA countdown.
    now: i64,
    images: *const ImageCache,
    /// The terminal can show kitty graphics.
    graphics: bool,
    arena: std.mem.Allocator,
};

pub const Output = struct {
    /// Height of everything, in rows (for clamping the scroll).
    total_rows: u16,
    /// Image URLs in this description that aren't in the cache yet.
    wanted: []const []const u8,
};

const accent: vaxis.Color = .{ .index = 141 };
const dim: Style = .{ .fg = .{ .index = 244 } };
const err_style: Style = .{ .fg = .{ .index = 203 } };
const code_bg: vaxis.Color = .{ .index = 236 };

pub fn draw(pane: Window, in: Input) Output {
    var r: Renderer = .{
        .doc = pane.child(.{ .y_off = -@as(i17, in.scroll), .height = pane.height +| in.scroll }),
        .tall = tallWindow(pane),
        .scroll = in.scroll,
        .view_h = pane.height,
        .in = in,
    };

    const issue = in.issue;
    r.text(&.{.{ .text = issue.identifier, .style = .{ .fg = accent, .bold = true } }}, 0, .none);
    r.text(&.{.{ .text = issue.title, .style = .{ .bold = true } }}, 0, .word);
    r.gap();

    // vaxis keeps pointers to printed text until the frame is rendered, so
    // this can't be a stack buffer.
    const sla = if (in.arena.alloc(u8, 64)) |buf| sort.slaText(buf, issue.sla_breaches_at, in.now) else |_| null;
    const fields = [_]struct { []const u8, []const u8, Style }{
        .{ "Status", issue.status, stateStyle(issue.state_type) },
        .{ "Team", issue.team, .{} },
        .{ "Project", orDash(issue.project), .{} },
        .{ "Cycle", orDash(issue.cycle), .{} },
        .{ "Milestone", if (issue.milestone) |m| m.name else "—", .{} },
        .{ "SLA", if (sla) |s| s.text else "—", if (sla != null and sla.?.urgent) err_style else .{} },
        .{ "Branch", issue.branch, .{} },
    };
    for (fields) |f| {
        r.text(&.{
            .{ .text = f[0], .style = dim },
        }, 0, .none);
        r.row -= 1; // value goes on the same row as its label
        r.text(&.{.{ .text = f[1], .style = f[2] }}, 11, .none);
    }

    const blocks = markdown.parse(in.arena, issue.description) catch &.{};
    var prev: ?markdown.Block.Kind = null;
    for (blocks) |b| {
        if (prev == null or needsGap(prev.?, b.kind)) r.gap();
        r.block(b);
        prev = b.kind;
    }
    return .{ .total_rows = r.row, .wanted = r.wanted.items };
}

fn orDash(s: []const u8) []const u8 {
    return if (s.len > 0) s else "—";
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

fn stateStyle(t: model.StateType) Style {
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

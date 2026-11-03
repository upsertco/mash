//! A small Markdown parser for issue descriptions. It covers what Linear
//! actually produces (headings, emphasis, code, lists, task lists, quotes,
//! rules, links, images, tables) and turns it into blocks of styled spans.
//! Layout and drawing happen in preview.zig.

const std = @import("std");

pub const Style = packed struct {
    bold: bool = false,
    italic: bool = false,
    strike: bool = false,
    code: bool = false,
    link: bool = false,
};

pub const Span = struct {
    text: []const u8,
    style: Style = .{},
    /// Target for links.
    url: []const u8 = "",
};

pub const Block = struct {
    kind: Kind,
    spans: []const Span = &.{},
    /// Heading level (1-6).
    level: u8 = 0,
    /// List nesting (0 = top level).
    depth: u8 = 0,
    /// List bullet, number, or checkbox, e.g. "•", "3.", "☐".
    marker: []const u8 = "",
    /// Images: where to fetch it and its alt text.
    url: []const u8 = "",
    alt: []const u8 = "",

    pub const Kind = enum {
        paragraph,
        heading,
        list_item,
        quote,
        /// One line of a fenced code block (in `spans[0]`, may be empty).
        code,
        /// One table row, cells joined with " │ ".
        table,
        rule,
        image,
    };
};

/// Parse `src` into blocks. Everything is allocated in `arena`.
pub fn parse(arena: std.mem.Allocator, src: []const u8) ![]Block {
    var p: Parser = .{ .arena = arena };
    var lines = std.mem.splitScalar(u8, src, '\n');
    while (lines.next()) |raw| try p.line(std.mem.trimEnd(u8, raw, "\r"));
    try p.flush();
    return p.blocks.items;
}

const Parser = struct {
    arena: std.mem.Allocator,
    blocks: std.ArrayList(Block) = .empty,
    /// Text of the paragraph / list item / quote being collected.
    pending: std.ArrayList(u8) = .empty,
    pending_kind: Block.Kind = .paragraph,
    pending_depth: u8 = 0,
    pending_marker: []const u8 = "",
    /// Inside a ``` block: the fence that will close it.
    fence: ?[]const u8 = null,
    /// Rows of the table being collected; each row is a list of cells.
    /// Emitted together so columns can be padded to line up.
    table: std.ArrayList([]const []const Span) = .empty,

    fn line(p: *Parser, text: []const u8) !void {
        const trimmed = std.mem.trim(u8, text, " \t");

        if (p.fence) |fence| {
            if (std.mem.startsWith(u8, trimmed, fence)) {
                p.fence = null;
            } else {
                // Tabs have no fixed width in a terminal cell grid.
                const expanded = try std.mem.replaceOwned(u8, p.arena, text, "\t", "    ");
                try p.blocks.append(p.arena, .{ .kind = .code, .spans = try p.one(expanded, .{ .code = true }) });
            }
            return;
        }

        if (trimmed.len == 0) return p.flush();

        if (std.mem.startsWith(u8, trimmed, "```") or std.mem.startsWith(u8, trimmed, "~~~")) {
            try p.flush();
            p.fence = trimmed[0..3];
            return;
        }

        if (headingLevel(trimmed)) |level| {
            try p.flush();
            const body = std.mem.trim(u8, std.mem.trimEnd(u8, trimmed[level..], "#"), " ");
            try p.blocks.append(p.arena, .{ .kind = .heading, .level = level, .spans = try parseInline(p.arena, body, .{ .bold = true }) });
            return;
        }

        if (isRule(trimmed)) {
            try p.flush();
            try p.blocks.append(p.arena, .{ .kind = .rule });
            return;
        }

        if (trimmed[0] == '|') {
            try p.flushText();
            if (isTableSeparator(trimmed)) return;
            try p.table.append(p.arena, try p.tableCells(trimmed));
            return;
        }
        try p.flushTable();

        if (trimmed[0] == '>') {
            const body = std.mem.trimStart(u8, trimmed[1..], " ");
            if (p.pending_kind != .quote) try p.flush();
            p.pending_kind = .quote;
            return p.append(body);
        }

        if (listItem(text)) |item| {
            try p.flush();
            p.pending_kind = .list_item;
            p.pending_depth = item.depth;
            p.pending_marker = item.marker;
            return p.append(item.body);
        }

        // Plain text continues whatever is pending (a wrapped list item or
        // paragraph); a quote ends at the first unquoted line.
        if (p.pending_kind == .quote) try p.flush();
        try p.append(trimmed);
    }

    fn append(p: *Parser, text: []const u8) !void {
        if (p.pending.items.len > 0) try p.pending.append(p.arena, ' ');
        try p.pending.appendSlice(p.arena, text);
    }

    fn flush(p: *Parser) !void {
        try p.flushTable();
        try p.flushText();
    }

    /// Turn the pending text into blocks. Images inside it become their own
    /// blocks, splitting the text around them.
    fn flushText(p: *Parser) !void {
        defer {
            p.pending = .empty;
            p.pending_kind = .paragraph;
            p.pending_depth = 0;
            p.pending_marker = "";
        }
        if (p.pending.items.len == 0) return;

        var pieces: std.ArrayList(Piece) = .empty;
        try inlineInto(p.arena, &pieces, p.pending.items, .{});

        var spans: std.ArrayList(Span) = .empty;
        var first = true;
        for (pieces.items) |piece| switch (piece) {
            .span => |s| try spans.append(p.arena, s),
            .image => |img| {
                try p.emitText(&spans, &first);
                try p.blocks.append(p.arena, .{ .kind = .image, .url = img.url, .alt = img.alt });
            },
        };
        try p.emitText(&spans, &first);
    }

    fn emitText(p: *Parser, spans: *std.ArrayList(Span), first: *bool) !void {
        if (!hasText(spans.items)) {
            spans.clearRetainingCapacity();
            return;
        }
        // Text split around an image shouldn't start or end with a space.
        const items = spans.items;
        items[0].text = std.mem.trimStart(u8, items[0].text, " ");
        items[items.len - 1].text = std.mem.trimEnd(u8, items[items.len - 1].text, " ");
        try p.blocks.append(p.arena, .{
            .kind = p.pending_kind,
            .spans = try spans.toOwnedSlice(p.arena),
            .depth = p.pending_depth,
            // Only the first piece of a list item gets the bullet.
            .marker = if (first.*) p.pending_marker else "",
        });
        first.* = false;
    }

    fn one(p: *Parser, text: []const u8, style: Style) ![]const Span {
        const spans = try p.arena.alloc(Span, 1);
        spans[0] = .{ .text = text, .style = style };
        return spans;
    }

    fn tableCells(p: *Parser, row: []const u8) ![]const []const Span {
        var cells: std.ArrayList([]const Span) = .empty;
        // The first row is the header.
        const style: Style = .{ .bold = p.table.items.len == 0 };
        var it = std.mem.splitScalar(u8, std.mem.trim(u8, row, "|"), '|');
        while (it.next()) |cell| {
            var spans: std.ArrayList(Span) = .empty;
            try inlineSpans(p.arena, &spans, std.mem.trim(u8, cell, " "), style);
            try cells.append(p.arena, spans.items);
        }
        return cells.items;
    }

    /// Emit the collected table, one block per row, with each column padded
    /// to its widest cell and joined by " │ ".
    fn flushTable(p: *Parser) !void {
        defer p.table = .empty;
        if (p.table.items.len == 0) return;

        var widths: std.ArrayList(usize) = .empty;
        for (p.table.items) |row| for (row, 0..) |cell, c| {
            if (c >= widths.items.len) try widths.append(p.arena, 0);
            widths.items[c] = @max(widths.items[c], cellWidth(cell));
        };

        for (p.table.items) |row| {
            var spans: std.ArrayList(Span) = .empty;
            for (row, 0..) |cell, c| {
                if (c > 0) try spans.append(p.arena, .{ .text = " │ " });
                try spans.appendSlice(p.arena, cell);
                // No padding after the last column (nothing to line up).
                if (c + 1 < row.len) {
                    const pad = widths.items[c] - cellWidth(cell);
                    if (pad > 0) try spans.append(p.arena, .{ .text = try p.arena.dupe(u8, spaces[0..@min(pad, spaces.len)]) });
                }
            }
            try p.blocks.append(p.arena, .{ .kind = .table, .spans = spans.items });
        }
    }
};

const spaces: [120]u8 = @splat(' ');

/// Display width of a cell, counting code points (good enough for the
/// text tickets contain; wide CJK characters would be off by one each).
fn cellWidth(spans: []const Span) usize {
    var w: usize = 0;
    for (spans) |s| w += std.unicode.utf8CountCodepoints(s.text) catch s.text.len;
    return w;
}

fn hasText(spans: []const Span) bool {
    for (spans) |s| {
        if (std.mem.trim(u8, s.text, " ").len > 0) return true;
    }
    return false;
}

fn headingLevel(s: []const u8) ?u8 {
    var n: u8 = 0;
    while (n < s.len and s[n] == '#') n += 1;
    if (n == 0 or n > 6) return null;
    if (n < s.len and s[n] != ' ') return null;
    return n;
}

fn isRule(s: []const u8) bool {
    const c = s[0];
    if (c != '-' and c != '*' and c != '_') return false;
    var count: usize = 0;
    for (s) |ch| {
        if (ch == c) count += 1 else if (ch != ' ') return false;
    }
    return count >= 3;
}

fn isTableSeparator(s: []const u8) bool {
    for (s) |ch| if (std.mem.indexOfScalar(u8, "|-: ", ch) == null) return false;
    return true;
}

const ListItem = struct { depth: u8, marker: []const u8, body: []const u8 };

fn listItem(text: []const u8) ?ListItem {
    var indent: usize = 0;
    while (indent < text.len and (text[indent] == ' ' or text[indent] == '\t')) indent += 1;
    const rest = text[indent..];
    if (rest.len < 2) return null;
    const depth: u8 = @intCast(@min(indent / 2, 6));

    var marker: []const u8 = undefined;
    var body: []const u8 = undefined;
    if ((rest[0] == '-' or rest[0] == '*' or rest[0] == '+') and rest[1] == ' ') {
        marker = "•";
        body = rest[2..];
    } else {
        var d: usize = 0;
        while (d < rest.len and std.ascii.isDigit(rest[d])) d += 1;
        if (d == 0 or d > 9 or d + 1 >= rest.len) return null;
        if ((rest[d] != '.' and rest[d] != ')') or rest[d + 1] != ' ') return null;
        marker = rest[0 .. d + 1];
        body = rest[d + 2 ..];
    }
    body = std.mem.trimStart(u8, body, " ");
    if (std.mem.startsWith(u8, body, "[ ] ")) return .{ .depth = depth, .marker = "☐", .body = body[4..] };
    if (std.mem.startsWith(u8, body, "[x] ") or std.mem.startsWith(u8, body, "[X] "))
        return .{ .depth = depth, .marker = "☑", .body = body[4..] };
    return .{ .depth = depth, .marker = marker, .body = body };
}

// ---------------------------------------------------------------- inline

const Piece = union(enum) {
    span: Span,
    image: struct { url: []const u8, alt: []const u8 },
};

/// Inline Markdown to spans, dropping any images (used where an image can't
/// become its own block, e.g. headings and table cells).
pub fn parseInline(arena: std.mem.Allocator, text: []const u8, base: Style) ![]const Span {
    var out: std.ArrayList(Span) = .empty;
    try inlineSpans(arena, &out, text, base);
    return out.items;
}

fn inlineSpans(arena: std.mem.Allocator, out: *std.ArrayList(Span), text: []const u8, base: Style) !void {
    var pieces: std.ArrayList(Piece) = .empty;
    try inlineInto(arena, &pieces, text, base);
    for (pieces.items) |piece| switch (piece) {
        .span => |s| try out.append(arena, s),
        .image => |img| try out.append(arena, .{ .text = if (img.alt.len > 0) img.alt else "image", .style = .{ .link = true }, .url = img.url }),
    };
}

/// Strip the `<...>` Linear sometimes wraps link targets in.
fn cleanUrl(url: []const u8) []const u8 {
    const u = std.mem.trim(u8, url, " ");
    if (u.len >= 2 and u[0] == '<' and u[u.len - 1] == '>') return u[1 .. u.len - 1];
    return u;
}

/// For `[text](url)` starting at `text[i] == '['`: the label, url, and the
/// index just past the `)`.
fn linkAt(text: []const u8, i: usize) ?struct { label: []const u8, url: []const u8, end: usize } {
    const close = std.mem.indexOfScalarPos(u8, text, i + 1, ']') orelse return null;
    if (close + 1 >= text.len or text[close + 1] != '(') return null;
    const end = std.mem.indexOfScalarPos(u8, text, close + 2, ')') orelse return null;
    return .{ .label = text[i + 1 .. close], .url = cleanUrl(text[close + 2 .. end]), .end = end + 1 };
}

fn isWordChar(c: u8) bool {
    return std.ascii.isAlphanumeric(c);
}

/// Find the closing `delim` for an opening one ending at `from`. For `_`
/// delimiters the closer must not be followed by a word character, so
/// snake_case_names stay literal.
fn findCloser(text: []const u8, from: usize, delim: []const u8) ?usize {
    var pos = from;
    while (std.mem.indexOfPos(u8, text, pos, delim)) |at| {
        const after = at + delim.len;
        const word_after = after < text.len and isWordChar(text[after]);
        if (at > from and text[at - 1] != ' ' and !(delim[0] == '_' and word_after)) return at;
        pos = at + 1;
    }
    return null;
}

fn inlineInto(arena: std.mem.Allocator, out: *std.ArrayList(Piece), text: []const u8, style: Style) !void {
    var buf: std.ArrayList(u8) = .empty;
    const flushText = struct {
        fn f(a: std.mem.Allocator, o: *std.ArrayList(Piece), b: *std.ArrayList(u8), s: Style) !void {
            if (b.items.len == 0) return;
            try o.append(a, .{ .span = .{ .text = try b.toOwnedSlice(a), .style = s } });
        }
    }.f;

    var i: usize = 0;
    while (i < text.len) {
        const c = text[i];
        const prev: u8 = if (i > 0) text[i - 1] else ' ';

        // Backslash escape.
        if (c == '\\' and i + 1 < text.len and std.ascii.isPunctuation(text[i + 1])) {
            try buf.append(arena, text[i + 1]);
            i += 2;
            continue;
        }

        // `code`
        if (c == '`') if (std.mem.indexOfScalarPos(u8, text, i + 1, '`')) |end| {
            try flushText(arena, out, &buf, style);
            var s = style;
            s.code = true;
            try out.append(arena, .{ .span = .{ .text = text[i + 1 .. end], .style = s } });
            i = end + 1;
            continue;
        };

        // ![alt](url)
        if (c == '!' and i + 1 < text.len and text[i + 1] == '[') if (linkAt(text, i + 1)) |l| {
            try flushText(arena, out, &buf, style);
            try out.append(arena, .{ .image = .{ .url = l.url, .alt = l.label } });
            i = l.end;
            continue;
        };

        // [label](url)
        if (c == '[') if (linkAt(text, i)) |l| {
            try flushText(arena, out, &buf, style);
            var s = style;
            s.link = true;
            const label = if (l.label.len > 0) l.label else l.url;
            var label_pieces: std.ArrayList(Piece) = .empty;
            try inlineInto(arena, &label_pieces, label, s);
            for (label_pieces.items) |lp| switch (lp) {
                .span => |sp| try out.append(arena, .{ .span = .{ .text = sp.text, .style = sp.style, .url = l.url } }),
                .image => {},
            };
            i = l.end;
            continue;
        };

        // <https://autolink>
        if (c == '<' and (std.mem.startsWith(u8, text[i + 1 ..], "http://") or std.mem.startsWith(u8, text[i + 1 ..], "https://"))) {
            if (std.mem.indexOfScalarPos(u8, text, i + 1, '>')) |end| {
                try flushText(arena, out, &buf, style);
                var s = style;
                s.link = true;
                const url = text[i + 1 .. end];
                try out.append(arena, .{ .span = .{ .text = url, .style = s, .url = url } });
                i = end + 1;
                continue;
            }
        }

        // **bold**, __bold__, ~~strike~~
        const doubles = [_]struct { []const u8, enum { bold, strike } }{ .{ "**", .bold }, .{ "__", .bold }, .{ "~~", .strike } };
        const matched_double = for (doubles) |d| {
            if (!std.mem.startsWith(u8, text[i..], d[0])) continue;
            if (d[0][0] == '_' and isWordChar(prev)) continue;
            const end = findCloser(text, i + 2, d[0]) orelse continue;
            try flushText(arena, out, &buf, style);
            var s = style;
            switch (d[1]) {
                .bold => s.bold = true,
                .strike => s.strike = true,
            }
            try inlineInto(arena, out, text[i + 2 .. end], s);
            i = end + 2;
            break true;
        } else false;
        if (matched_double) continue;

        // *italic*, _italic_
        if ((c == '*' or c == '_') and i + 1 < text.len and text[i + 1] != ' ' and !(c == '_' and isWordChar(prev))) {
            if (findCloser(text, i + 1, text[i .. i + 1])) |end| {
                try flushText(arena, out, &buf, style);
                var s = style;
                s.italic = true;
                try inlineInto(arena, out, text[i + 1 .. end], s);
                i = end + 1;
                continue;
            }
        }

        try buf.append(arena, c);
        i += 1;
    }
    try flushText(arena, out, &buf, style);
}

// ---------------------------------------------------------------- tests

const testing = std.testing;

/// A compact text form of blocks for assertions: one line per block,
/// styled spans wrapped in markers (b: bold, i: italic, s: strike, c: code,
/// l: link).
fn dump(blocks: []const Block) ![]const u8 {
    var out: std.Io.Writer.Allocating = .init(testing.allocator);
    const w = &out.writer;
    for (blocks) |b| {
        try w.print("{s}", .{@tagName(b.kind)});
        if (b.level > 0) try w.print("{d}", .{b.level});
        if (b.marker.len > 0) try w.print("[{d}{s}]", .{ b.depth, b.marker });
        if (b.kind == .image) try w.print(" {s} <{s}>", .{ b.alt, b.url });
        try w.writeAll(":");
        for (b.spans) |s| {
            var tags: [5]u8 = undefined;
            var n: usize = 0;
            inline for (.{ .{ "bold", 'b' }, .{ "italic", 'i' }, .{ "strike", 's' }, .{ "code", 'c' }, .{ "link", 'l' } }) |f| {
                if (@field(s.style, f[0])) {
                    tags[n] = f[1];
                    n += 1;
                }
            }
            if (n == 0) try w.print(" {s}", .{s.text}) else try w.print(" {s}({s})", .{ tags[0..n], s.text });
            if (s.url.len > 0) try w.print("<{s}>", .{s.url});
        }
        try w.writeAll("\n");
    }
    return out.toOwnedSlice();
}

fn expectParse(src: []const u8, expected: []const u8) !void {
    var arena: std.heap.ArenaAllocator = .init(testing.allocator);
    defer arena.deinit();
    const got = try dump(try parse(arena.allocator(), src));
    defer testing.allocator.free(got);
    try testing.expectEqualStrings(expected, got);
}

test "headings, paragraphs and soft line breaks" {
    try expectParse(
        \\#### Hotel
        \\
        \\The Coeur d'Alene
        \\Resort
    ,
        \\heading4: b(Hotel)
        \\paragraph: The Coeur d'Alene Resort
        \\
    );
}

test "inline styles, escapes, and snake_case stays literal" {
    try expectParse(
        \\**Submitted by:** a *b* `code` ~~gone~~ \_x\_ my_snake_case __strong__
    ,
        \\paragraph: b(Submitted by:)  a  i(b)   c(code)   s(gone)  _x_ my_snake_case  b(strong)
        \\
    );
}

test "links, angle-bracket urls, autolinks" {
    try expectParse(
        \\See [PMS-9779](https://linear.app/x/PMS-9779) and [shot](<https://a.b/c d.png>) or <https://x.y>.
    ,
        \\paragraph: See  l(PMS-9779)<https://linear.app/x/PMS-9779>  and  l(shot)<https://a.b/c d.png>  or  l(https://x.y)<https://x.y> .
        \\
    );
}

test "images become their own blocks and split the paragraph" {
    try expectParse(
        \\Before ![image.png](https://uploads.linear.app/a/b) after
    ,
        \\paragraph: Before
        \\image image.png <https://uploads.linear.app/a/b>:
        \\paragraph: after
        \\
    );
}

test "lists: bullets, numbers, nesting, tasks, wrapped continuation" {
    try expectParse(
        \\1. Locate the reservation
        \\   for Oct 31.
        \\2. Confirm
        \\- [ ] todo
        \\- [x] done
        \\  * nested
    ,
        \\list_item[01.]: Locate the reservation for Oct 31.
        \\list_item[02.]: Confirm
        \\list_item[0☐]: todo
        \\list_item[0☑]: done
        \\list_item[1•]: nested
        \\
    );
}

test "code fences keep lines verbatim" {
    try expectParse(
        \\```python
        \\def f(**kw):
        \\
        \\    return 1
        \\```
        \\after
    ,
        \\code: c(def f(**kw):)
        \\code: c()
        \\code: c(    return 1)
        \\paragraph: after
        \\
    );
}

test "quotes, rules and tables" {
    try expectParse(
        \\> quoted
        \\> more
        \\---
        \\| Field | Value |
        \\|---|:--:|
        \\| room | **512** |
    ,
        \\quote: quoted more
        \\rule:
        \\table: b(Field)  │  b(Value)
        \\table: room    │  b(512)
        \\
    );
}

test "unclosed markers stay literal" {
    try expectParse("2 * 3 and a ` tick and [x] y", "paragraph: 2 * 3 and a ` tick and [x] y\n");
}

//! Key names for config keybindings: one character, or `ctrl+` and one
//! character. Anything fancier is rejected so a binding is easy to read.

const std = @import("std");
const vaxis = @import("vaxis");

/// A key a binding can be spelled as.
pub const Key = struct {
    codepoint: u21,
    ctrl: bool = false,

    /// Whether a terminal key press is this key.
    pub fn matches(self: Key, k: vaxis.Key) bool {
        return k.matches(self.codepoint, .{ .ctrl = self.ctrl });
    }
};

/// Read a key name such as "a", "B" or "ctrl+b". Null if malformed, or if
/// the key could never fire: control characters, `ctrl+` with a capital
/// (terminals report the lowercase letter), and the ctrl keys terminals send
/// as tab, enter, esc and backspace.
pub fn parse(s: []const u8) ?Key {
    const prefix = "ctrl+";
    const ctrl = std.mem.startsWith(u8, s, prefix);
    const rest = if (ctrl) s[prefix.len..] else s;
    const cp = oneChar(rest) orelse return null;
    if (cp < 0x20 or cp == 0x7f) return null;
    if (ctrl) {
        if (cp >= 'A' and cp <= 'Z') return null;
        if (cp == 'i' or cp == 'm' or cp == '[' or cp == 'h') return null;
    }
    return .{ .codepoint = cp, .ctrl = ctrl };
}

/// The code point of `s` if it is exactly one character.
fn oneChar(s: []const u8) ?u21 {
    if (s.len == 0) return null;
    const len = std.unicode.utf8ByteSequenceLength(s[0]) catch return null;
    if (len != s.len) return null;
    return std.unicode.utf8Decode(s) catch null;
}

/// Whether the key is one of ltui's own and so can't be rebound.
pub fn isFixed(k: Key) bool {
    if (k.ctrl) return k.codepoint == 'c' or k.codepoint == 'd' or k.codepoint == 'u';
    return switch (k.codepoint) {
        vaxis.Key.space,
        'j',
        'k',
        'h',
        'l',
        'g',
        'G',
        '[',
        ']',
        '1'...'9',
        '/',
        's',
        'p',
        'r',
        '?',
        'q',
        => true,
        else => false,
    };
}

/// Write the key's name into `buf` and return the written part. `buf` must
/// be at least 9 bytes.
pub fn format(buf: []u8, k: Key) []const u8 {
    var n: usize = 0;
    if (k.ctrl) {
        @memcpy(buf[0..5], "ctrl+");
        n = 5;
    }
    n += std.unicode.utf8Encode(k.codepoint, buf[n..]) catch 0;
    return buf[0..n];
}

/// A key bound to the name of an action.
pub const Binding = struct { key: []const u8, action: []const u8 };

/// Bindings used when the config has none.
pub const default_bindings = [_]Binding{
    .{ .key = "a", .action = "assign" },
    .{ .key = "S", .action = "status" },
    .{ .key = "c", .action = "comment" },
    .{ .key = "R", .action = "reply" },
    .{ .key = "e", .action = "react" },
};

test "key names parse" {
    try std.testing.expectEqual(Key{ .codepoint = 'a' }, parse("a").?);
    try std.testing.expectEqual(Key{ .codepoint = 'B' }, parse("B").?);
    try std.testing.expectEqual(Key{ .codepoint = 'b', .ctrl = true }, parse("ctrl+b").?);
    try std.testing.expect(parse("ctrl+") == null);
    try std.testing.expect(parse("") == null);
    try std.testing.expect(parse("ab") == null);
    try std.testing.expect(parse("ctrl+ab") == null);
    try std.testing.expect(parse("shift+a") == null);
}

test "keys that can never fire are not keys" {
    for ([_][]const u8{ "\t", "\n", "\x1b", "\x7f", "ctrl+\t", "ctrl+\x7f", "ctrl+B", "ctrl+i", "ctrl+m", "ctrl+[", "ctrl+h" }) |s| {
        try std.testing.expect(parse(s) == null);
    }
    try std.testing.expect(parse("ctrl+j") != null);
}

test "fixed keys" {
    for ([_][]const u8{ "j", "/", "?", "1", " ", "ctrl+d" }) |s| {
        try std.testing.expect(isFixed(parse(s).?));
    }
    for ([_][]const u8{ "a", "t", "B", "ctrl+b" }) |s| {
        try std.testing.expect(!isFixed(parse(s).?));
    }
}

test "matches" {
    const ctrl_b = parse("ctrl+b").?;
    try std.testing.expect(ctrl_b.matches(.{ .codepoint = 'b', .mods = .{ .ctrl = true } }));
    try std.testing.expect(!ctrl_b.matches(.{ .codepoint = 'b' }));
    const big_s = parse("S").?;
    const k: vaxis.Key = .{ .codepoint = 'S' };
    try std.testing.expectEqual(k.matches('S', .{}), big_s.matches(k));
    try std.testing.expect(big_s.matches(k));
}

test "format" {
    var buf: [16]u8 = undefined;
    try std.testing.expectEqualStrings("ctrl+b", format(&buf, parse("ctrl+b").?));
    try std.testing.expectEqualStrings("a", format(&buf, parse("a").?));
}

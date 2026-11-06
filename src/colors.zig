//! Linear's own colors (each workflow state has one, like "#f2c94c"),
//! read from hex and made readable as text on a dark background.

const std = @import("std");

pub const Rgb = [3]u8;

/// "#RRGGBB" (or without the #) to RGB; null for anything else.
pub fn parseHex(s: ?[]const u8) ?Rgb {
    var hex = s orelse return null;
    if (hex.len > 0 and hex[0] == '#') hex = hex[1..];
    if (hex.len != 6) return null;
    var out: Rgb = undefined;
    for (&out, 0..) |*c, i| {
        c.* = std.fmt.parseInt(u8, hex[i * 2 ..][0..2], 16) catch return null;
    }
    return out;
}

/// Lighten a color toward white until it's bright enough to read on a dark
/// terminal. Linear picks some state colors (a deep teal, a dark green) for
/// small icons, and as text they'd almost vanish.
pub fn readable(c: Rgb) Rgb {
    var out = c;
    var step: u8 = 0;
    while (luminance(out) < min_luminance and step < 10) : (step += 1) {
        for (&out) |*ch| ch.* += (255 - ch.*) / 10 + 1;
    }
    return out;
}

/// Below this, text gets hard to pick out against a dark background.
/// Linear's red (#eb5757) sits just above it and stays as it is.
const min_luminance = 0.2;

/// How bright a color looks, from 0 (black) to 1 (white): the WCAG
/// "relative luminance", which weighs green most because eyes do.
fn luminance(c: Rgb) f32 {
    return 0.2126 * linear(c[0]) + 0.7152 * linear(c[1]) + 0.0722 * linear(c[2]);
}

/// Undo sRGB's gamma curve, so channels add up the way light does.
fn linear(ch: u8) f32 {
    const v = @as(f32, @floatFromInt(ch)) / 255;
    return if (v <= 0.04045) v / 12.92 else std.math.pow(f32, (v + 0.055) / 1.055, 2.4);
}

const testing = std.testing;

test "parseHex reads #RRGGBB and rejects the rest" {
    try testing.expectEqual(@as(?Rgb, .{ 0xf2, 0xc9, 0x4c }), parseHex("#f2c94c"));
    try testing.expectEqual(@as(?Rgb, .{ 0xFC, 0x78, 0x40 }), parseHex("FC7840"));
    try testing.expectEqual(@as(?Rgb, null), parseHex(null));
    try testing.expectEqual(@as(?Rgb, null), parseHex("#fff"));
    try testing.expectEqual(@as(?Rgb, null), parseHex("#gg0000"));
}

test "readable keeps bright colors and lifts dark ones" {
    const yellow: Rgb = .{ 0xf2, 0xc9, 0x4c };
    try testing.expectEqual(yellow, readable(yellow));
    const red: Rgb = .{ 0xeb, 0x57, 0x57 };
    try testing.expectEqual(red, readable(red));

    const teal: Rgb = .{ 0x0f, 0x74, 0x88 };
    const lifted = readable(teal);
    try testing.expect(luminance(lifted) >= min_luminance);
    // Still teal: blue and green lead, red trails.
    try testing.expect(lifted[2] > lifted[0] and lifted[1] > lifted[0]);
}

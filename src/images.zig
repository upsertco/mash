//! Preparing downloaded images for the kitty graphics protocol. Runs on a
//! background thread; the main thread only sends the result to the terminal.

const std = @import("std");
const zigimg = @import("vaxis").zigimg;

/// Skip anything bigger than this; it's not worth the memory or the wait.
pub const max_bytes = 16 * 1024 * 1024;

pub const Encoded = struct {
    /// Base64 of a PNG file, which is what the terminal is sent.
    base64: []u8,
    width: u16,
    height: u16,
};

const png_signature = "\x89PNG\r\n\x1a\n";

/// Turn image file bytes into base64 PNG. PNGs pass straight through; other
/// formats (JPEG, GIF, ...) are decoded and re-encoded as PNG.
pub fn encode(gpa: std.mem.Allocator, bytes: []const u8) !Encoded {
    if (pngSize(bytes)) |size| return .{
        .base64 = try base64(gpa, bytes),
        .width = size.width,
        .height = size.height,
    };

    var img = try zigimg.Image.fromMemory(gpa, bytes);
    defer img.deinit(gpa);
    if (img.width == 0 or img.height == 0 or img.width > std.math.maxInt(u16) or img.height > std.math.maxInt(u16))
        return error.UnsupportedSize;
    const buf = try gpa.alloc(u8, img.imageByteSize() + 1024);
    defer gpa.free(buf);
    const png = try img.writeToMemory(gpa, buf, .{ .png = .{} });
    return .{
        .base64 = try base64(gpa, png),
        .width = @intCast(img.width),
        .height = @intCast(img.height),
    };
}

fn base64(gpa: std.mem.Allocator, bytes: []const u8) ![]u8 {
    const enc = std.base64.standard.Encoder;
    const out = try gpa.alloc(u8, enc.calcSize(bytes.len));
    _ = enc.encode(out, bytes);
    return out;
}

/// Width and height from a PNG's header, or null if `bytes` isn't a PNG.
/// The first chunk is always IHDR: width and height are big-endian u32s at
/// byte offsets 16 and 20.
fn pngSize(bytes: []const u8) ?struct { width: u16, height: u16 } {
    if (bytes.len < 24 or !std.mem.startsWith(u8, bytes, png_signature)) return null;
    if (!std.mem.eql(u8, bytes[12..16], "IHDR")) return null;
    const w = std.mem.readInt(u32, bytes[16..20], .big);
    const h = std.mem.readInt(u32, bytes[20..24], .big);
    if (w == 0 or h == 0 or w > std.math.maxInt(u16) or h > std.math.maxInt(u16)) return null;
    return .{ .width = @intCast(w), .height = @intCast(h) };
}

test "PNG passes through with its size read from the header" {
    // A 1x1 PNG.
    const one_px = png_signature ++ "\x00\x00\x00\x0dIHDR\x00\x00\x00\x03\x00\x00\x00\x02\x08\x06\x00\x00\x00";
    const e = try encode(std.testing.allocator, one_px);
    defer std.testing.allocator.free(e.base64);
    try std.testing.expectEqual(@as(u16, 3), e.width);
    try std.testing.expectEqual(@as(u16, 2), e.height);
    try std.testing.expect(std.mem.startsWith(u8, e.base64, "iVBORw0KGgo"));
}

test "garbage is an error, not a crash" {
    if (encode(std.testing.allocator, "not an image at all")) |e| {
        std.testing.allocator.free(e.base64);
        return error.TestUnexpectedResult;
    } else |_| {}
}

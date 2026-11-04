//! Emoji names. Linear stores a reaction as a Slack-style name ("+1",
//! "tada"), not the emoji itself, so we keep a table to turn names into
//! something drawable and to let config use either form.

const std = @import("std");

pub const Emoji = struct {
    /// What Linear calls it ("+1").
    name: []const u8,
    /// What it looks like ("👍").
    glyph: []const u8,
};

/// Common emoji. The first entry for a glyph is the name we send to Linear;
/// later ones with the same glyph are aliases people might type.
const table = [_]Emoji{
    .{ .name = "+1", .glyph = "👍" },
    .{ .name = "thumbsup", .glyph = "👍" },
    .{ .name = "-1", .glyph = "👎" },
    .{ .name = "thumbsdown", .glyph = "👎" },
    .{ .name = "heart", .glyph = "❤️" },
    .{ .name = "tada", .glyph = "🎉" },
    .{ .name = "eyes", .glyph = "👀" },
    .{ .name = "rocket", .glyph = "🚀" },
    .{ .name = "white_check_mark", .glyph = "✅" },
    .{ .name = "heavy_check_mark", .glyph = "✔️" },
    .{ .name = "x", .glyph = "❌" },
    .{ .name = "joy", .glyph = "😂" },
    .{ .name = "smile", .glyph = "😄" },
    .{ .name = "laughing", .glyph = "😆" },
    .{ .name = "slightly_smiling_face", .glyph = "🙂" },
    .{ .name = "upside_down_face", .glyph = "🙃" },
    .{ .name = "wink", .glyph = "😉" },
    .{ .name = "sweat_smile", .glyph = "😅" },
    .{ .name = "heart_eyes", .glyph = "😍" },
    .{ .name = "partying_face", .glyph = "🥳" },
    .{ .name = "thinking_face", .glyph = "🤔" },
    .{ .name = "thinking", .glyph = "🤔" },
    .{ .name = "grimacing", .glyph = "😬" },
    .{ .name = "confused", .glyph = "😕" },
    .{ .name = "cry", .glyph = "😢" },
    .{ .name = "sob", .glyph = "😭" },
    .{ .name = "scream", .glyph = "😱" },
    .{ .name = "rage", .glyph = "😡" },
    .{ .name = "melting_face", .glyph = "🫠" },
    .{ .name = "saluting_face", .glyph = "🫡" },
    .{ .name = "skull", .glyph = "💀" },
    .{ .name = "pray", .glyph = "🙏" },
    .{ .name = "clap", .glyph = "👏" },
    .{ .name = "raised_hands", .glyph = "🙌" },
    .{ .name = "facepunch", .glyph = "👊" },
    .{ .name = "punch", .glyph = "👊" },
    .{ .name = "ok_hand", .glyph = "👌" },
    .{ .name = "wave", .glyph = "👋" },
    .{ .name = "muscle", .glyph = "💪" },
    .{ .name = "handshake", .glyph = "🤝" },
    .{ .name = "point_up", .glyph = "☝️" },
    .{ .name = "raised_hand", .glyph = "✋" },
    .{ .name = "100", .glyph = "💯" },
    .{ .name = "fire", .glyph = "🔥" },
    .{ .name = "zap", .glyph = "⚡" },
    .{ .name = "star", .glyph = "⭐" },
    .{ .name = "sparkles", .glyph = "✨" },
    .{ .name = "bulb", .glyph = "💡" },
    .{ .name = "bug", .glyph = "🐛" },
    .{ .name = "warning", .glyph = "⚠️" },
    .{ .name = "rotating_light", .glyph = "🚨" },
    .{ .name = "memo", .glyph = "📝" },
    .{ .name = "pushpin", .glyph = "📌" },
    .{ .name = "hourglass", .glyph = "⌛" },
    .{ .name = "coffee", .glyph = "☕" },
    .{ .name = "beers", .glyph = "🍻" },
    .{ .name = "ship", .glyph = "🚢" },
    .{ .name = "heavy_plus_sign", .glyph = "➕" },
    .{ .name = "question", .glyph = "❓" },
    .{ .name = "exclamation", .glyph = "❗" },
    .{ .name = "green_heart", .glyph = "💚" },
    .{ .name = "blue_heart", .glyph = "💙" },
    .{ .name = "purple_heart", .glyph = "💜" },
    .{ .name = "broken_heart", .glyph = "💔" },
    .{ .name = "see_no_evil", .glyph = "🙈" },
    .{ .name = "shrug", .glyph = "🤷" },
    .{ .name = "facepalm", .glyph = "🤦" },
    .{ .name = "mag", .glyph = "🔍" },
    .{ .name = "lock", .glyph = "🔒" },
    .{ .name = "link", .glyph = "🔗" },
    .{ .name = "calendar", .glyph = "📅" },
    .{ .name = "chart_with_upwards_trend", .glyph = "📈" },
    .{ .name = "construction", .glyph = "🚧" },
    .{ .name = "no_entry", .glyph = "⛔" },
    .{ .name = "white_circle", .glyph = "⚪" },
    .{ .name = "red_circle", .glyph = "🔴" },
    .{ .name = "large_green_circle", .glyph = "🟢" },
};

/// What a reaction named `name` looks like, if we know it.
pub fn glyph(name: []const u8) ?[]const u8 {
    for (table) |e| if (std.mem.eql(u8, e.name, name)) return e.glyph;
    return null;
}

/// Read an emoji from config: a name ("tada", ":tada:") or the emoji itself
/// ("🎉"). Returns the name Linear uses for it, or null if we don't know it.
pub fn fromConfig(s: []const u8) ?Emoji {
    const bare = std.mem.trim(u8, s, ":");
    for (table) |e| {
        if (std.mem.eql(u8, e.name, bare) or sameGlyph(e.glyph, s)) return canonical(e.glyph);
    }
    return null;
}

/// The first (canonical) entry for a glyph.
fn canonical(g: []const u8) Emoji {
    for (table) |e| if (std.mem.eql(u8, e.glyph, g)) return e;
    unreachable;
}

/// "❤️" and "❤" are the same emoji: the trailing U+FE0F only asks for the
/// colored form, and people type it either way.
fn sameGlyph(a: []const u8, b: []const u8) bool {
    return std.mem.eql(u8, withoutVs16(a), withoutVs16(b));
}

fn withoutVs16(s: []const u8) []const u8 {
    const vs16 = "\u{FE0F}";
    return if (std.mem.endsWith(u8, s, vs16)) s[0 .. s.len - vs16.len] else s;
}

/// The emoji offered when nothing is configured.
pub const defaults = [_][]const u8{ "+1", "heart", "tada", "eyes", "rocket", "white_check_mark" };

test glyph {
    try std.testing.expectEqualStrings("👍", glyph("+1").?);
    try std.testing.expectEqual(@as(?[]const u8, null), glyph("ack"));
}

test fromConfig {
    try std.testing.expectEqualStrings("+1", fromConfig("👍").?.name);
    try std.testing.expectEqualStrings("+1", fromConfig("thumbsup").?.name);
    try std.testing.expectEqualStrings("tada", fromConfig(":tada:").?.name);
    try std.testing.expectEqualStrings("heart", fromConfig("❤").?.name);
    try std.testing.expectEqualStrings("heart", fromConfig("❤️").?.name);
    try std.testing.expectEqual(@as(?Emoji, null), fromConfig("not-an-emoji"));
    for (defaults) |d| try std.testing.expect(fromConfig(d) != null);
}

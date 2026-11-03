//! Plain data types shared across the app. Nothing here talks to the network
//! or the terminal.

const std = @import("std");

/// Linear's workflow-state `type`. State *names* are free-form per team, but
/// the type is a fixed vocabulary, so colors and filters key off this.
pub const StateType = enum {
    triage,
    backlog,
    unstarted,
    started,
    completed,
    canceled,
    duplicate,
    unknown,

    pub fn parse(s: []const u8) StateType {
        return std.meta.stringToEnum(StateType, s) orelse .unknown;
    }
};

/// One Linear issue, flattened for display. Every string is borrowed from the
/// arena of the tab that loaded it, so an `Issue` must not outlive its tab's
/// current data.
pub const Issue = struct {
    uuid: []const u8,
    identifier: []const u8,
    title: []const u8,
    url: []const u8,
    branch: []const u8,
    team: []const u8,
    project: []const u8 = "",
    cycle: []const u8 = "",
    status: []const u8,
    state_type: StateType,
    /// 0 = none, 1 = urgent, 2 = high, 3 = medium, 4 = low (Linear's scale).
    priority: u8 = 0,
    description: []const u8 = "",
};

/// Where a tab's issues come from.
pub const Source = union(enum) {
    my_issues,
    view: []const u8,
    project: []const u8,
};

test "StateType.parse falls back to unknown" {
    try std.testing.expectEqual(StateType.started, StateType.parse("started"));
    try std.testing.expectEqual(StateType.unknown, StateType.parse("something-new"));
}

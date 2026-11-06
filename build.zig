const std = @import("std");

pub fn build(b: *std.Build) void {
    const target = b.standardTargetOptions(.{});
    // Optimized, but keeping safety checks: a bug (overflow, out-of-bounds,
    // null unwrap) still stops with a stack trace instead of misbehaving.
    // `-Doptimize=debug` for faster compiles and fuller traces. (std's
    // `standardOptimizeOption` would only use a preferred mode with --release.)
    const optimize = b.option(std.builtin.Optimize, "optimize", "debug, safe (default), fast, or small") orelse .safe;

    const vaxis = b.dependency("vaxis", .{
        .target = target,
        .optimize = optimize,
    });

    const exe_mod = b.createModule(.{
        .root_source_file = b.path("src/main.zig"),
        .target = target,
        .optimize = optimize,
        .imports = &.{
            .{ .name = "vaxis", .module = vaxis.module("vaxis") },
        },
    });

    const exe = b.addExecutable(.{
        .name = "ltui",
        .root_module = exe_mod,
    });
    b.installArtifact(exe);

    const run_cmd = b.addRunArtifact(exe);
    run_cmd.step.dependOn(b.getInstallStep());
    run_cmd.addPassthruArgs();
    const run_step = b.step("run", "Run ltui");
    run_step.dependOn(&run_cmd.step);

    // `zig build test` runs every `test` block reachable from main.zig.
    const tests = b.addTest(.{ .root_module = exe_mod });
    const test_step = b.step("test", "Run unit tests");
    test_step.dependOn(&b.addRunArtifact(tests).step);
}

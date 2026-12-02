package main

import (
	"runtime/debug"
	"strings"
	"testing"
)

// built is build information as Go records it: the module's version, and
// the checkout's commit, time and state when it was built from one.
func built(version string, vcs ...string) *debug.BuildInfo {
	info := &debug.BuildInfo{Main: debug.Module{Path: "github.com/upsertco/mash", Version: version}}
	keys := []string{"vcs.revision", "vcs.time", "vcs.modified"}
	for i, v := range vcs {
		info.Settings = append(info.Settings, debug.BuildSetting{Key: keys[i], Value: v})
	}
	return info
}

func TestVersionSaysWhichMashThisIs(t *testing.T) {
	const commit, at = "0a905538a1785268e577630e55dea2c4da188719", "2026-12-02T17:35:41Z"
	tests := []struct {
		name string
		info *debug.BuildInfo
		want string
	}{
		{"a release, as go install builds it", built("v0.1.0"), "mash 0.1.0"},
		{"a release, built from its own commit", built("v0.1.0", commit, at, "false"), "mash 0.1.0 (0a90553)"},
		{"a commit after a release", built("v0.1.1-0.20261202173541-0a905538a178", commit, at, "false"),
			"mash development build (0a90553, 2026-12-02)"},
		{"a commit before any release", built("v0.0.0-20261201160236-d18a5cacae7f", commit, at, "false"),
			"mash development build (0a90553, 2026-12-02)"},
		{"a release's commit with changes on top", built("v0.1.0+dirty", commit, at, "true"),
			"mash development build (0a90553, 2026-12-02), with uncommitted changes"},
		{"changes on top of a later commit", built("v0.1.1-0.20261202173541-0a905538a178+dirty", commit, at, "true"),
			"mash development build (0a90553, 2026-12-02), with uncommitted changes"},
		{"a commit go install fetched", built("v0.1.1-0.20261202173541-0a905538a178"),
			"mash v0.1.1-0.20261202173541-0a905538a178"},
		{"a checkout with no time recorded", built("(devel)", commit), "mash development build (0a90553)"},
		{"built outside a checkout", built("(devel)"), "mash (version unknown)"},
		{"no version recorded", built(""), "mash (version unknown)"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := versionLine(tt.info, true); got != tt.want {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
	if got := versionLine(nil, false); got != "mash (version unknown)" {
		t.Errorf("no build information: got %q", got)
	}
}

func TestVersionFlagPrintsOneLineAndNeedsNoKey(t *testing.T) {
	code, out, errOut := runWith(t, nil, "--version")
	if code != 0 || errOut != "" {
		t.Fatalf("code %d, stderr %q", code, errOut)
	}
	if !strings.HasPrefix(out, "mash ") || strings.Count(out, "\n") != 1 || !strings.HasSuffix(out, "\n") {
		t.Fatalf("out = %q", out)
	}
	if !strings.Contains(usage, "--version") {
		t.Error("the usage doesn't list --version")
	}
}

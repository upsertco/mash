package main

import (
	"regexp"
	"runtime/debug"
	"strings"
)

// A release's version, as its tag writes it: v0.1.0. Anything longer is a
// build from between releases, or one with changes that weren't committed.
var releaseTag = regexp.MustCompile(`^v\d+\.\d+\.\d+$`)

// versionLine is what --version prints: which mash this is, from what the
// Go toolchain recorded in it when it was built.
//
//   - A release, as `go install ...@latest` builds it: "mash 0.1.0".
//   - A build from a checkout says which commit, since that is what tells
//     two of them apart: "mash 0.1.0 (7e44f21)" on a release's own commit,
//     else "mash development build (0a90553, 2026-12-02)".
//
// ok is false when the binary has no build information at all.
func versionLine(info *debug.BuildInfo, ok bool) string {
	if !ok || info == nil {
		return "mash (version unknown)"
	}
	var commit, date string
	var modified bool
	for _, s := range info.Settings {
		switch s.Key {
		case "vcs.revision":
			commit = s.Value
		case "vcs.time":
			// RFC 3339; the day is enough.
			date, _, _ = strings.Cut(s.Value, "T")
		case "vcs.modified":
			modified = s.Value == "true"
		}
	}
	if len(commit) > 7 {
		commit = commit[:7]
	}

	version := info.Main.Version
	if releaseTag.MatchString(version) && !modified {
		line := "mash " + strings.TrimPrefix(version, "v")
		if commit != "" {
			line += " (" + commit + ")"
		}
		return line
	}
	if commit == "" {
		// Built from a commit Go fetched rather than from a checkout: its
		// version names the commit, in Go's own form.
		if version == "" || version == "(devel)" {
			return "mash (version unknown)"
		}
		return "mash " + version
	}
	line := "mash development build (" + commit
	if date != "" {
		line += ", " + date
	}
	line += ")"
	if modified {
		line += ", with uncommitted changes"
	}
	return line
}

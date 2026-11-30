package resume

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The token, pids, time and hashes are the examples in the protocol's
// specification, so they check this against what a terminal expects.
const specToken = "dummy-token-replace-me"

var specTime = time.Unix(1795543200, 0)

func TestReportMatchesTheSpecificationsExamples(t *testing.T) {
	tests := []struct {
		name string
		pid  int
		argv []string
		want string
	}{
		{
			name: "neovim loading a session",
			pid:  74877,
			argv: []string{"nvim", "-S", "/home/user/.local/state/nvim/sessions/8f2c1d.vim"},
			want: "\x1b]7577;pid=74877:time=1795543200:argv=bnZpbQ==,LVM=,L2hvbWUvdXNlci8ubG9jYWwvc3RhdGUvbnZpbS9zZXNzaW9ucy84ZjJjMWQudmlt:mac=9dbb99bfb856749a87563839d7ce9062818d78cf25909db93f309e0cd3b1909b\x1b\\",
		},
		{
			name: "a wrapper around ssh",
			pid:  90412,
			argv: []string{"resume-wrap", "ssh", "devbox"},
			want: "\x1b]7577;pid=90412:time=1795543200:argv=cmVzdW1lLXdyYXA=,c3No,ZGV2Ym94:mac=e76149d0ba54a83570ffab0583867dacdfa23928ba9d18604f0badea88b62b65\x1b\\",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Report(specToken, tt.pid, specTime, tt.argv)
			if err != nil {
				t.Fatal(err)
			}
			if got != tt.want {
				t.Errorf("got  %q\nwant %q", got, tt.want)
			}
		})
	}
}

func TestClearMatchesTheSpecificationsExample(t *testing.T) {
	want := "\x1b]7577;pid=74877:time=1795543200:clear=1:mac=c30603369f98fef581a4098be889175b0c74f0641e49f8b25f4326cb38f97c93\x1b\\"
	if got := Clear(specToken, 74877, specTime); got != want {
		t.Errorf("got  %q\nwant %q", got, want)
	}
}

func TestAnEmptyArgumentIsKept(t *testing.T) {
	got, err := Report(specToken, 1, specTime, []string{"mash", "", "PMS-1"})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(got, ":argv=bWFzaA==,,UE1TLTE=:mac=") {
		t.Errorf("got %q", got)
	}
}

func TestACommandATerminalWouldRejectIsNotReported(t *testing.T) {
	tests := []struct {
		name string
		argv []string
	}{
		{"no command", nil},
		{"an empty program", []string{""}},
		{"a relative path", []string{"./mash"}},
		{"a path below the directory", []string{"bin/mash"}},
		{"a program that looks like a flag", []string{"-mash"}},
		{"a newline in an argument", []string{"mash", "a\nb"}},
		{"an escape in an argument", []string{"mash", "a\x1bb"}},
		{"a delete in an argument", []string{"mash", "a\x7fb"}},
		{"a C1 control in an argument", []string{"mash", "a\u0085b"}},
		{"bytes that aren't UTF-8", []string{"mash", "a\xffb"}},
		{"more arguments than a terminal has to take", append([]string{"mash"}, make([]string, 64)...)},
		{"a report longer than a terminal has to take", []string{"mash", strings.Repeat("a", 2000)}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got, err := Report(specToken, 1, specTime, tt.argv); err == nil {
				t.Errorf("reported %q", got)
			}
		})
	}
}

func TestTheLongestCommandATerminalHasToTakeIsReported(t *testing.T) {
	argv := append([]string{"/usr/local/bin/mash"}, make([]string, 63)...)
	if _, err := Report(specToken, 1, specTime, argv); err != nil {
		t.Error(err)
	}
}

func TestCommandNamesTheProgramByNameWhenPATHLeadsToIt(t *testing.T) {
	// This mash, a link to it on PATH, and another mash altogether.
	dir := t.TempDir()
	this := filepath.Join(dir, "work", "mash")
	linked := filepath.Join(dir, "bin", "mash")
	other := filepath.Join(dir, "other", "mash")
	for _, path := range []string{this, linked, other} {
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	for _, path := range []string{this, other} {
		if err := os.WriteFile(path, nil, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(this, linked); err != nil {
		t.Fatal(err)
	}
	exe := func() (string, error) { return this, nil }
	onPATH := func(path string) func(string) (string, error) {
		return func(string) (string, error) { return path, nil }
	}
	notOnPATH := func(string) (string, error) { return "", errors.New("not found") }
	unused := func(string) (string, error) {
		t.Error("looked on PATH for a program that was started by name")
		return "", nil
	}

	tests := []struct {
		name     string
		arg0     string
		lookPath func(string) (string, error)
		args     []string
		want     []string
	}{
		{"started by name", "mash", unused, nil, []string{"mash"}},
		{"started by name, on an issue", "mash", unused, []string{"PMS-123"}, []string{"mash", "PMS-123"}},
		{"started by a path PATH also leads to", this, onPATH(this), []string{"--issue", "PMS-123"}, []string{"mash", "--issue", "PMS-123"}},
		{"started by a path PATH links to", "./work/mash", onPATH(linked), nil, []string{"mash"}},
		{"started by a path, another mash on PATH", this, onPATH(other), []string{"PMS-123"}, []string{this, "PMS-123"}},
		{"started by a path, none on PATH", "./work/mash", notOnPATH, nil, []string{this}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Command(tt.arg0, exe, tt.lookPath, tt.args...)
			if strings.Join(got, "\x00") != strings.Join(tt.want, "\x00") {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}

	noExe := func() (string, error) { return "", errors.New("unknown") }
	if got := Command("./work/mash", noExe, onPATH(this)); got != nil {
		t.Errorf("a program that can't be named: got %q", got)
	}
}

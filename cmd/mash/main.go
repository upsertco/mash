// Command mash is a terminal launchpad for your Linear issues.
package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"runtime/debug"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/upsertco/mash/internal/app"
	"github.com/upsertco/mash/internal/config"
	"github.com/upsertco/mash/internal/images"
	"github.com/upsertco/mash/internal/linear"
	"github.com/upsertco/mash/internal/prompt"
	"github.com/upsertco/mash/internal/resume"
	"github.com/upsertco/mash/internal/tabs"
)

const usage = `mash - a terminal launchpad for your Linear issues

Usage: mash [option] [ISSUE]
       mash show ISSUE [-t TEMPLATE]
       mash list LIST  [-t TEMPLATE]
       mash check

  (no option)      open the TUI
  ISSUE            open the TUI on one issue, full screen: PMS-123 or its
                   Linear URL (esc goes back to the list)
  --issue ISSUE    the same, as an option: the form a terminal can be told
                   to trust when it brings mash back after a restart
  --list           print each tab and its issues, without the TUI
  --print-config   print a commented sample config
  --print-template NAME
                   print a built-in template (agent or json), to save in
                   templates/ beside the config and make your own
  --version        print which mash this is: its release, or the commit
                   it was built from
  --help         show this help

  show ISSUE       print one issue through a template
  list LIST        print a list's issues through a template, in the order
                   the TUI shows them. LIST is a tab's name ("Unblocked
                   Triage"), me (My Issues), bookmarks, or a view's or
                   project's URL or id
  -t, --template   the template: json (the default: everything, as
                   JSON), agent (Linear's agent prompt), or one of yours
                   from templates/ beside the config
  check            say what is wrong with the config and the templates.
                   It tries every template on a made-up issue, so it
                   reads nothing from Linear and needs no API key. It
                   exits 0 when nothing is wrong and 1 when something is

show and list only read from Linear; they print nothing but the result.
A template that is wrong doesn't stop mash from starting: what uses it
fails with the reason, and check says what to fix.

Needs LINEAR_API_KEY (a personal API key from Linear settings).
Config: $XDG_CONFIG_HOME/mash/config.toml or ~/.config/mash/config.toml
`

func main() {
	// The token signs what mash tells the terminal to run after a restart.
	// It is for mash alone: an action's command or the editor must not
	// inherit it, or they could have the terminal run something else.
	token := os.Getenv(resume.TokenEnv)
	os.Unsetenv(resume.TokenEnv)
	tui := func(client *linear.Client, cfg config.Config, openIssue string, again []string) error {
		return runTUI(client, cfg, openIssue, again, token)
	}
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr, os.Getenv, tui))
}

// tuiFunc runs the full-screen app; a seam so run can be tested. again is
// the arguments that open it the same way another time.
type tuiFunc func(client *linear.Client, cfg config.Config, openIssue string, again []string) error

// args is what the command line asked for.
type args struct {
	help, version, printConfig, list bool
	// The built-in template to print, for --print-template.
	printTemplate string
	openIssue     string
	// The arguments that open the TUI on openIssue again, for the terminal
	// to bring mash back with. An issue given with --issue is kept exactly
	// as it was typed: a terminal compares the options a program says to
	// start it with against the ones it was started with (Rex does), and
	// won't bring it back when they differ.
	again []string
	// "show" or "list", with what to show or list and the template; or
	// "check", which takes neither.
	command, target, template string
}

// parseArgs reads the command line. On a mistake it returns the message
// for stderr.
func parseArgs(argv []string) (args, string) {
	if len(argv) > 0 && (argv[0] == "show" || argv[0] == "list") {
		return parseRead(argv[0], argv[1:])
	}
	if len(argv) > 0 && argv[0] == "check" {
		switch {
		case len(argv) == 1:
			return args{command: "check"}, ""
		case argv[1] == "--help" || argv[1] == "-h":
			return args{help: true}, ""
		}
		return args{}, "mash: check takes no arguments: it checks the config and every template\n"
	}
	var a args
	for i := 0; i < len(argv); i++ {
		arg := argv[i]
		// The issue to open, and the arguments that named it.
		var ref string
		var given []string
		switch {
		case arg == "--help" || arg == "-h":
			a.help = true
			return a, ""
		case arg == "--version":
			a.version = true
			return a, ""
		case arg == "--print-config":
			a.printConfig = true
			return a, ""
		case arg == "--print-template" || strings.HasPrefix(arg, "--print-template="):
			builtins := prompt.BuiltinNames()
			name, inline := strings.CutPrefix(arg, "--print-template=")
			if !inline {
				if i+1 >= len(argv) {
					return a, fmt.Sprintf("mash: --print-template needs a built-in template: %s\n", strings.Join(builtins, " or "))
				}
				name = argv[i+1]
			}
			if _, ok := prompt.Builtin(name); !ok {
				return a, fmt.Sprintf("mash: no built-in template %q; there's %s\n", name, strings.Join(builtins, ", "))
			}
			a.printTemplate = name
			return a, ""
		case arg == "--list":
			a.list = true
			continue
		case arg == "--issue":
			if i+1 >= len(argv) {
				return a, "mash: --issue needs an issue (like PMS-123)\n"
			}
			i++
			ref, given = argv[i], []string{arg, argv[i]}
		case strings.HasPrefix(arg, "--issue="):
			ref, given = strings.TrimPrefix(arg, "--issue="), []string{arg}
		default:
			ref = arg
		}
		id, ok := linear.IssueRef(ref)
		switch {
		case !ok && given != nil:
			return a, fmt.Sprintf("mash: --issue needs an issue (like PMS-123), not %q\n", ref)
		case !ok:
			return a, fmt.Sprintf("mash: %s isn't an option or an issue (like PMS-123)\n\n%s", arg, usage)
		case a.openIssue != "":
			return a, "mash: give one issue at a time\n"
		}
		if given == nil {
			given = []string{id}
		}
		a.openIssue, a.again = id, given
	}
	return a, ""
}

// parseRead reads what follows show or list: one target and -t TEMPLATE
// (or --template TEMPLATE, --template=TEMPLATE), in any order.
func parseRead(command string, rest []string) (args, string) {
	a := args{command: command, template: "json"}
	var targets []string
	for i := 0; i < len(rest); i++ {
		arg := rest[i]
		switch {
		case arg == "--help" || arg == "-h":
			return args{help: true}, ""
		case arg == "-t" || arg == "--template":
			if i+1 >= len(rest) || rest[i+1] == "" {
				return a, fmt.Sprintf("mash: %s needs a template name\n", arg)
			}
			i++
			a.template = rest[i]
		case strings.HasPrefix(arg, "--template="):
			a.template = strings.TrimPrefix(arg, "--template=")
			if a.template == "" {
				return a, "mash: --template needs a template name\n"
			}
		case strings.HasPrefix(arg, "-") && len(arg) > 1:
			return a, fmt.Sprintf("mash: %s doesn't take %s\n", command, arg)
		default:
			targets = append(targets, arg)
		}
	}
	if command == "show" {
		switch {
		case len(targets) == 0:
			return a, "mash: show needs an issue (like PMS-123)\n"
		case len(targets) > 1:
			return a, "mash: show takes one issue\n"
		}
		id, ok := linear.IssueRef(targets[0])
		if !ok {
			return a, fmt.Sprintf("mash: %s isn't an issue (like PMS-123)\n", targets[0])
		}
		a.target = id
		return a, ""
	}
	switch {
	case len(targets) == 0:
		return a, "mash: list needs a tab, view or project (or me)\n"
	case len(targets) > 1:
		return a, "mash: list takes one tab, view or project\n"
	}
	a.target = targets[0]
	return a, ""
}

// run is main, returning the exit status.
func run(argv []string, stdout, stderr io.Writer, getenv func(string) string, tui tuiFunc) int {
	a, bad := parseArgs(argv)
	switch {
	case bad != "":
		fmt.Fprint(stderr, bad)
		return 2
	case a.help:
		fmt.Fprint(stdout, usage)
		return 0
	case a.version:
		fmt.Fprintln(stdout, versionLine(debug.ReadBuildInfo()))
		return 0
	case a.printConfig:
		fmt.Fprint(stdout, config.Sample)
		return 0
	case a.printTemplate != "":
		text, _ := prompt.Builtin(a.printTemplate)
		fmt.Fprint(stdout, text)
		return 0
	case a.command == "check":
		// Before the API key: check reads nothing from Linear.
		path, err := config.DefaultPath()
		if err != nil {
			fmt.Fprintln(stderr, "mash: can't find a config directory (HOME is not set)")
			return 1
		}
		return checkConfig(path, stdout, stderr)
	}

	apiKey := getenv("LINEAR_API_KEY")
	if apiKey == "" {
		fmt.Fprint(stderr, `mash: LINEAR_API_KEY is not set.
Create a personal API key in Linear (Settings > Account > Security & access)
and export it, e.g. `+"`export LINEAR_API_KEY=lin_api_...`"+`.
`)
		return 1
	}

	path, err := config.DefaultPath()
	if err != nil {
		fmt.Fprintln(stderr, "mash: can't find a config directory (HOME is not set)")
		return 1
	}
	cfg, err := config.Load(path)
	if err != nil {
		fmt.Fprintf(stderr, "mash: config error in %s\n%s\n", path, err)
		return 1
	}

	client := linear.New(apiKey)
	switch a.command {
	case "show":
		return showIssue(context.Background(), client, cfg, a.target, a.template, stdout, stderr)
	case "list":
		return listIssues(context.Background(), client, cfg, a.target, a.template, stdout, stderr)
	}
	if a.list {
		if a.openIssue != "" {
			fmt.Fprintln(stderr, "mash: --list shows tabs; leave out the issue")
			return 2
		}
		return listTabs(context.Background(), client, cfg, stdout, stderr)
	}
	if err := tui(client, cfg, a.openIssue, a.again); err != nil {
		fmt.Fprintf(stderr, "mash: %s\n", err)
		return 1
	}
	return 0
}

// listTabs is a non-interactive check: fetch everything the TUI would show
// and print it.
func listTabs(ctx context.Context, client app.Client, cfg config.Config, out, stderr io.Writer) int {
	favs, err := client.Favorites(ctx)
	if err != nil {
		fmt.Fprintf(stderr, "mash: couldn't load favorites: %s\n", err)
		return 1
	}
	for _, spec := range tabs.Build(cfg.File, favs) {
		res, err := client.Issues(ctx, spec.Source)
		if err != nil {
			fmt.Fprintf(out, "%s: error: %s\n\n", spec.Label, err)
			continue
		}
		label := spec.Label
		if !spec.FixedLabel && res.Name != "" {
			label = res.Name
		}
		plus := ""
		if res.Capped {
			plus = "+"
		}
		fmt.Fprintf(out, "%s (%d%s)\n", label, len(res.Issues), plus)
		for _, issue := range res.Issues {
			fmt.Fprintf(out, "  %-10s %-12s %s\n", issue.Identifier, issue.Status, issue.Title)
		}
		fmt.Fprintln(out)
	}
	fmt.Fprint(out, "Actions:")
	for _, a := range cfg.Actions {
		fmt.Fprint(out, " "+a.Slug)
	}
	fmt.Fprintln(out)
	return 0
}

// runTUI runs the app. again is the arguments that open it the same way
// another time, and token is the terminal's resume token, "" when the
// terminal can't bring programs back.
func runTUI(client *linear.Client, cfg config.Config, openIssue string, again []string, token string) error {
	cell, ok := images.CellSizeFromTTY(os.Stdout.Fd())
	if !ok {
		cell = images.DefaultCellSize
	}
	m := app.New(context.Background(), app.Options{
		Client:    client,
		Config:    cfg,
		OpenIssue: openIssue,
		Graphics:  images.Supported(os.Getenv),
		Cell:      cell,
		CellSizeFromTTY: func() (images.CellSize, bool) {
			return images.CellSizeFromTTY(os.Stdout.Fd())
		},
	})
	if token != "" {
		// Tell the terminal how to start this mash again, on the same
		// issue, so it can bring mash back after the terminal restarts.
		argv := resume.Command(os.Args[0], os.Executable, exec.LookPath, again...)
		if report, err := resume.Report(token, os.Getpid(), time.Now(), argv); err == nil {
			toTerminal(report)
		}
	}
	_, err := tea.NewProgram(m).Run()
	if token != "" && err == nil && m.UserQuit() {
		// The user is done with it, so it shouldn't come back. A mash that
		// was killed or lost its terminal says nothing: that is how a
		// terminal's restart looks from here.
		toTerminal(resume.Clear(token, os.Getpid(), time.Now()))
	}
	return err
}

// toTerminal writes an escape sequence to the terminal itself, since
// stdout may be going somewhere else. Without a terminal it does nothing.
func toTerminal(seq string) {
	tty, err := os.OpenFile("/dev/tty", os.O_WRONLY, 0)
	if err != nil {
		return
	}
	defer tty.Close()
	io.WriteString(tty, seq)
}

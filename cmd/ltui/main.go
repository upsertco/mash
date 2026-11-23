// Command ltui is a terminal launchpad for your Linear issues.
package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/delianides/linear-tui/internal/app"
	"github.com/delianides/linear-tui/internal/config"
	"github.com/delianides/linear-tui/internal/images"
	"github.com/delianides/linear-tui/internal/linear"
	"github.com/delianides/linear-tui/internal/tabs"
)

const usage = `ltui - a terminal launchpad for your Linear issues

Usage: ltui [option] [ISSUE]
       ltui show ISSUE [-t TEMPLATE]
       ltui list LIST  [-t TEMPLATE]

  (no option)      open the TUI
  ISSUE            open the TUI on one issue, full screen: PMS-123 or its
                   Linear URL (esc goes back to the list)
  --list           print each tab and its issues, without the TUI
  --print-config   print a commented sample config
  --help           show this help

  show ISSUE       print one issue through a template
  list LIST        print a list's issues through a template, in the order
                   the TUI shows them. LIST is a tab's name ("Unblocked
                   Triage"), me (My Issues), bookmarks, or a view's or
                   project's URL or id
  -t, --template   the template: json (the default: everything, as
                   JSON), agent (Linear's agent prompt), or one of yours
                   from templates/ beside the config

show and list only read from Linear; they print nothing but the result.

Needs LINEAR_API_KEY (a personal API key from Linear settings).
Config: $XDG_CONFIG_HOME/linear-tui/config.toml or ~/.config/linear-tui/config.toml
`

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr, os.Getenv, runTUI))
}

// tuiFunc runs the full-screen app; a seam so run can be tested.
type tuiFunc func(client *linear.Client, cfg config.Config, openIssue string) error

// args is what the command line asked for.
type args struct {
	help, printConfig, list bool
	openIssue               string
	// "show" or "list", with what to show or list and the template.
	command, target, template string
}

// parseArgs reads the command line. On a mistake it returns the message
// for stderr.
func parseArgs(argv []string) (args, string) {
	if len(argv) > 0 && (argv[0] == "show" || argv[0] == "list") {
		return parseRead(argv[0], argv[1:])
	}
	var a args
	for _, arg := range argv {
		switch arg {
		case "--help", "-h":
			a.help = true
			return a, ""
		case "--print-config":
			a.printConfig = true
			return a, ""
		case "--list":
			a.list = true
		default:
			id, ok := linear.IssueRef(arg)
			if !ok {
				return a, fmt.Sprintf("ltui: %s isn't an option or an issue (like PMS-123)\n\n%s", arg, usage)
			}
			if a.openIssue != "" {
				return a, "ltui: give one issue at a time\n"
			}
			a.openIssue = id
		}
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
				return a, fmt.Sprintf("ltui: %s needs a template name\n", arg)
			}
			i++
			a.template = rest[i]
		case strings.HasPrefix(arg, "--template="):
			a.template = strings.TrimPrefix(arg, "--template=")
			if a.template == "" {
				return a, "ltui: --template needs a template name\n"
			}
		case strings.HasPrefix(arg, "-") && len(arg) > 1:
			return a, fmt.Sprintf("ltui: %s doesn't take %s\n", command, arg)
		default:
			targets = append(targets, arg)
		}
	}
	if command == "show" {
		switch {
		case len(targets) == 0:
			return a, "ltui: show needs an issue (like PMS-123)\n"
		case len(targets) > 1:
			return a, "ltui: show takes one issue\n"
		}
		id, ok := linear.IssueRef(targets[0])
		if !ok {
			return a, fmt.Sprintf("ltui: %s isn't an issue (like PMS-123)\n", targets[0])
		}
		a.target = id
		return a, ""
	}
	switch {
	case len(targets) == 0:
		return a, "ltui: list needs a tab, view or project (or me)\n"
	case len(targets) > 1:
		return a, "ltui: list takes one tab, view or project\n"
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
	case a.printConfig:
		fmt.Fprint(stdout, config.Sample)
		return 0
	}

	apiKey := getenv("LINEAR_API_KEY")
	if apiKey == "" {
		fmt.Fprint(stderr, `ltui: LINEAR_API_KEY is not set.
Create a personal API key in Linear (Settings > Account > Security & access)
and export it, e.g. `+"`export LINEAR_API_KEY=lin_api_...`"+`.
`)
		return 1
	}

	path, err := config.DefaultPath()
	if err != nil {
		fmt.Fprintln(stderr, "ltui: can't find a config directory (HOME is not set)")
		return 1
	}
	cfg, err := config.Load(path)
	if err != nil {
		fmt.Fprintf(stderr, "ltui: config error in %s\n%s\n", path, err)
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
			fmt.Fprintln(stderr, "ltui: --list shows tabs; leave out the issue")
			return 2
		}
		return listTabs(context.Background(), client, cfg, stdout, stderr)
	}
	if err := tui(client, cfg, a.openIssue); err != nil {
		fmt.Fprintf(stderr, "ltui: %s\n", err)
		return 1
	}
	return 0
}

// listTabs is a non-interactive check: fetch everything the TUI would show
// and print it.
func listTabs(ctx context.Context, client app.Client, cfg config.Config, out, stderr io.Writer) int {
	favs, err := client.Favorites(ctx)
	if err != nil {
		fmt.Fprintf(stderr, "ltui: couldn't load favorites: %s\n", err)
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

func runTUI(client *linear.Client, cfg config.Config, openIssue string) error {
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
	_, err := tea.NewProgram(m).Run()
	return err
}

// Command ltui is a terminal launchpad for your Linear issues.
package main

import (
	"context"
	"fmt"
	"io"
	"os"

	tea "charm.land/bubbletea/v2"

	"github.com/delianides/linear-tui/internal/app"
	"github.com/delianides/linear-tui/internal/config"
	"github.com/delianides/linear-tui/internal/images"
	"github.com/delianides/linear-tui/internal/linear"
	"github.com/delianides/linear-tui/internal/tabs"
)

const usage = `ltui - a terminal launchpad for your Linear issues

Usage: ltui [option] [ISSUE]

  (no option)      open the TUI
  ISSUE            open the TUI on one issue, full screen: PMS-123 or its
                   Linear URL (esc goes back to the list)
  --list           print each tab and its issues, without the TUI
  --print-config   print a commented sample config
  --help           show this help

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
}

// parseArgs reads the command line. On a mistake it returns the message
// for stderr.
func parseArgs(argv []string) (args, string) {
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

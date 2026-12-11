# mash

A terminal launchpad for your Linear issues. Named for M\*A\*S\*H, where
triage comes first.

mash shows your Linear issues in tabs: My Issues, your Linear favorites
(views and projects), any views or projects you add in config, and your
bookmarks. Pick an issue to read it in a preview pane, with its
description, images, activity and comment threads. Then act on it without
leaving the terminal: change its status, team, assignee or labels; comment,
reply or react; or run your own actions, which can be shell commands that
get the issue's details.

From the command line, `mash show` and `mash list` print issues through Go
templates (JSON by default), so scripts and agents can read them too.

## Install

With Homebrew:

```sh
brew install upsertco/tap/mash
```

The formula is in [upsertco/homebrew-tap](https://github.com/upsertco/homebrew-tap).
Give its full name when installing: Homebrew takes that as you trusting
the tap, and refuses a plain `brew install mash` from a tap you haven't
trusted. It builds the latest release from source, and `brew upgrade mash`
gets the next one.

The formula used to live in this repo, tapped as `upsertco/mash`. If you
installed it from there, `brew update` moves it to `upsertco/tap`, and
`brew untap upsertco/mash` then removes the old tap.

Or with Go 1.27.3 or newer:

```sh
go install github.com/upsertco/mash/cmd/mash@latest
```

Or from a checkout, which needs the same Go:

```sh
git clone https://github.com/upsertco/mash.git
cd mash
make install          # builds and installs to ~/.local/bin/mash
```

mash needs a personal API key, made in Linear's settings, in
`LINEAR_API_KEY`:

```sh
export LINEAR_API_KEY=lin_api_...
```

Images in the preview need a terminal that draws kitty graphics
placeholders: kitty, Ghostty (or cmux) or Rex, and not inside tmux or
screen. Elsewhere the preview leaves images out.

### Coming back after a terminal restart

mash tells the terminal how to start it again, with the
[Program Resume Protocol](https://www.superlogical.com/rex/docs/build/program-resume)
(OSC 7577). A terminal that supports it can then bring mash back after the
terminal itself restarts: on the list, or on the issue it was opened with.
A mash you quit stays gone.

Rex supports it from server 0.1.0-preview.25, and only resumes commands it
is told to trust, with a
[resume rule](https://www.superlogical.com/rex/docs/customize/resume-rules)
in its `init.lua`:

```lua
rex.set("resume.trust.mash", {
  command = { "mash" },
  flags = { ["--issue"] = { "keep", values = 1 } },
})
```

That rule brings back `mash` and `mash --issue PMS-123`. Where mash should
come back on its issue, open it with `--issue`: Rex 0.1.0-preview.25 has no
rule that trusts the shorter `mash PMS-123`, so a mash started that way
comes back as a shell.

The rule names the command `mash`, so mash has to be on your `PATH`. A mash
that `PATH` doesn't lead to reports its full path, and needs a rule with
that path as its command.

The mash that comes back starts in a new shell's environment, so
`LINEAR_API_KEY` has to come from your shell's startup files.

## Use

```
mash                 open the TUI
mash PMS-123         open the TUI on one issue, full screen (an issue's URL works too)
mash --issue PMS-123 the same, in the form a terminal can bring back after a restart
mash --list          print each tab and its issues, without the TUI
mash --print-config  print a commented sample config
mash --print-template agent
                     print a built-in template (agent or json), to make your own from
mash check           say what is wrong with the config and the templates
mash --version       print which mash this is: its release, or the commit it was built from
```

### Keys

| Key | Does |
|-----|------|
| `j` `k` / `↑` `↓` | move |
| `pgdn` `pgup` | page the list |
| `ctrl-d` `ctrl-u` | scroll the preview |
| `g` `G` | top, bottom |
| `[` `]` `h` `l` `tab` | previous, next tab |
| `1`–`9` | jump to a tab |
| `/` | filter this tab (enter keeps it, esc clears it) |
| `F` | search the whole workspace by words or ID |
| `s` | next sort: Linear, SLA, milestone, priority, updated |
| `p` | show or hide the preview |
| `enter` | full-screen preview (esc goes back) |
| `space` | actions menu (type to search, enter runs) |
| `r` | refresh this tab |
| `?` | help |
| `q` `ctrl-c` | quit |

Default action keys, which you can rebind:

| Key | Action |
|-----|--------|
| `a` | assign |
| `S` | status |
| `P` | priority |
| `D` | SLA |
| `M` | milestone |
| `T` | move to another team |
| `c` | comment |
| `R` | reply to a comment |
| `e` | react to a comment |
| `b` | bookmark |

The actions menu shows each action's key beside it, with `ctrl+s` written
`^s`. The keys work from the issue list; inside the menu, typing searches.

`D` sets how long the SLA runs, counted from now: pick a length, type one
(`36h`, `5d`, `2w`), or pick No SLA to remove it.

`M` moves the issue to another milestone of its project, or out of the one
it's in. An issue that isn't in a project has no milestones to pick from.

Actions that change Linear show a summary of what they'll do and ask
before sending it.

## Command line

`show` and `list` only read from Linear, and print nothing but the result.

```sh
mash show PMS-123                    # one issue, as JSON
mash show PMS-123 -t agent | pbcopy  # Linear's "copy context for agent" prompt
mash list me                         # My Issues, as JSON
mash list "Unblocked Triage"         # a tab, by name
mash list https://linear.app/acme/project/big-launch-0a1b2c3d4e5f
```

`list` takes a tab's name, `me`, `bookmarks`, or a view's or project's URL,
slug or id, and prints its issues in the order the TUI shows them. Each
issue has the same shape as `show`'s, including its project and milestone.

`-t NAME` picks the template: `json` (the default), `agent`, or one of your
own.

Your own templates are files in `templates/` beside the config, named
`NAME.md`. To start one from a built-in template, print its source there:

```sh
mkdir -p ~/.config/mash/templates
mash --print-template agent > ~/.config/mash/templates/agent.md
```

Saved as `agent.md` it replaces the built-in `agent`; under another name,
such as `mine.md`, it is a new template (`-t mine`). The comment at the top
of the file says how its parts work.

### When a template is wrong

A template that is wrong doesn't stop mash from starting. The TUI opens
and says at the bottom that there is a problem; an action that uses the
template fails with the reason and doesn't run its command; `mash show`
and `mash list` fail only when `-t` names it. Your other templates work.

To see what is wrong with each, run:

```sh
mash check
```

It reads no issue from Linear, so it needs no API key. It loads the config
and tries every template on a made-up issue: one with everything set, and
one with nothing. That finds mistakes that otherwise wait for the issue
that meets them, such as a misspelled name (`{{.titel}}`) inside a
`{{range}}`, or `.project_info` used without `{{with}}` on an issue that
has no project. It exits 0 when nothing is wrong and 1 when something is.

If your own `agent.md` is the one that is wrong, `agent` fails until you
fix it: mash doesn't go back to the built-in, which would send a prompt
you didn't write.

## Config

Config lives at `~/.config/mash/config.toml` (or
`$XDG_CONFIG_HOME/mash/config.toml`). Every setting is optional. Run
`mash --print-config` for a commented sample covering all of them:

- **tabs:** add views or projects, and set their order, which to hide,
  their columns and their sort
- **actions:** steps that change the issue (status, team, labels,
  assignee, priority, SLA, milestone) or run a shell command with the issue's details,
  such as `open {{url}}` or `git switch {{branch}}`
- **keybindings:** bind your actions to keys
- **templates:** Go `text/template` files in `templates/` beside the
  config, used by actions (`{{template.NAME}}`) and by `show`/`list`
  (`-t NAME`)
- **refresh, preview and activity:** how often to refresh, whether the
  preview starts open, and which changes the activity list shows

Bookmarks are kept only on your machine, in `bookmarks` beside the config:
one issue id per line.

A minimal config:

```toml
order = ["My Issues", "Unblocked Triage"]
refresh_seconds = 120

[[actions]]
slug = "copy-prompt"
command = "printf %s {{template.agent}} | pbcopy"

[[keybindings]]
key = "ctrl+p"
action = "copy-prompt"
```

## Develop

```sh
make          # build ./mash
make test     # go vet, then the tests with the race detector
make install  # build and copy to ~/.local/bin
```

CI runs the tests on every push to main. Commit titles follow
[Conventional Commits](https://www.conventionalcommits.org) (`feat:`,
`fix:`), and release-please turns them into `CHANGELOG.md`, a version tag
and a GitHub release. `AGENTS.md` has the details for anyone changing the
code.

Built with [Bubble Tea](https://github.com/charmbracelet/bubbletea) and
Linear's GraphQL API.

## License

MIT. See [LICENSE](LICENSE).

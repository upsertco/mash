# Working on mash

mash is a terminal launchpad for Linear issues: a Bubble Tea TUI that lists
your issues in tabs, previews one, and runs actions on it. `README.md` is
the user's guide; this file is for whoever changes the code.

## Commands

```sh
make            # build ./mash
make test       # go vet, then the tests with the race detector
make install    # build and copy to ~/.local/bin/mash
```

It needs Go 1.27.3 or newer. Run `make test` before you call a change done.
CI (`.github/workflows/ci.yml`) runs `gofmt -l .` and `make test` on every
push to main and on pull requests.

## Where things are

- **`cmd/mash`:** `main.go` reads the command line and starts the TUI;
  `read.go` is `mash show` and `mash list`; `check.go` is `mash check`.
- **`internal/app`:** the TUI. One `Model` owns all the state: `update.go`
  handles events, `view.go` and `overlays.go` draw, `actions.go` runs
  actions. Background work is a `tea.Cmd` that sends a message back.
- **`internal/linear`:** the Linear client. Each query is a hand-written
  string in `queries.go` with a decoder in `decode.go`.
- **`internal/model`:** plain data shared by the other packages.
- **`internal/config`:** loads and checks `config.toml`.
  `config.example.toml` is the sample `mash --print-config` prints.
- **`internal/action` and `internal/resolve`:** what an action's steps are,
  and what they do to one issue. Both are pure.
- **`internal/prompt`:** templates. The built-in ones are files in
  `builtin/`, in the same format as a user's. A template that doesn't load
  is a `Problem` on the set, not an error, so mash still starts; `Check`
  renders each one on a made-up issue (`madeUpIssue` in `check.go`), which
  has to fill everything `Data` provides.
- **`internal/resume`:** tells the terminal how to start mash again (OSC
  7577).
- **The Homebrew formula** is `Formula/mash.rb` in upsertco/homebrew-tap.
  `tap_migrations.json` here sends installs from when this repo was its own
  tap (`upsertco/mash`) there.
  If Homebrew's mash is installed on your machine it comes first on PATH,
  and `make install` warns that your build isn't the one that runs.
- **The rest of `internal/`:** small pure helpers for the list and preview
  (`preview`, `picker`, `columns`, `issuesort`, `tabs`, `markdown`,
  `images`, and so on). Each package's doc comment says what it is for.

## How the code is written

- **Keep logic out of the TUI.** Work that can be a pure function goes in
  its own package and takes its inputs as arguments, the clock included.
  `internal/app` loads data, asks the user, and calls it.
- **Comments say why.** Write them as plain sentences for someone who
  hasn't seen the change. Don't restate the code.
- **Messages are for the user.** An error says what was wrong and what to
  write instead, like the ones in `internal/config`.
- **A test's name is a sentence** about behaviour, such as
  `TestPickingThePriorityItHasChangesNothing`. Every change comes with
  tests.
- **TUI tests use the harness** in `internal/app/harness_test.go`: a fake
  client, a clock you move by hand, and key presses. Nothing in the tests
  reaches the network.

## Rules

- **No real issue content in the repo.** Fixtures, tests, comments and
  commit messages use made-up issues. `internal/prompt/testdata` came from a
  real issue and was scrubbed of names; keep it that way.
- **Never print or log a secret.** That means `LINEAR_API_KEY` and the
  terminal's `OSC7577_TOKEN`. mash removes the token from the environment
  of everything it starts; keep that true.
- **The command line only reads.** `mash show` and `mash list` never change
  Linear, and `mash check` doesn't contact it at all. Changes happen in
  the TUI, from a key the user pressed.
- **A template that is wrong never stops mash from starting.** It is
  reported, and what uses it fails with the reason. Don't fall back to a
  built-in in its place: that would send a prompt the user didn't write.
- **mash doesn't know about terminals' tooling.** Opening panes, sessions
  or workspaces in Rex, cmux or tmux is done by the user's own actions and
  scripts, not by mash.
- **Don't change Linear while trying something out.** Open pickers and
  press esc. Send a real change only to an issue the user named for it.

## When a change is visible to the user

Update each of these that it touches:

- the usage text at the top of `cmd/mash/main.go`
- `README.md`
- `internal/config/config.example.toml`. `TestSampleExamplesParse` switches
  its commented-out examples on and parses them, so an example has to be
  valid config.
- the key list in `internal/app/overlays.go`

A new built-in action goes in `config.BuiltinActions`, `startAction` in
`internal/app/actions.go`, and `keys.DefaultBindings` if it has a key. A
few tests count the built-ins and the default keys.

## Linear's API

- **Check the schema, not your memory.** Ask the live API with an
  introspection query, which only reads.
- **A query over about 10,000 complexity points is refused.** Full issue
  details are fetched in batches (`promptBatch` in
  `internal/linear/prompt.go`), and a tab stops at `MaxIssues`.
- **An absent field means "leave it".** To clear something, such as the
  assignee or the cycle, send it as null.
- **SLAs use fields the schema doesn't list.** `issueUpdate` takes
  `slaStartedAt` and `slaBreachesAt`. See `changesInput` in
  `internal/linear/client.go`.

## Shipping

Work in a git worktree, never on a new branch in the main checkout. Commit,
merge, push and install only when the user asks. The usual order is:

```sh
git commit
wt merge --no-squash --no-remove
git push origin main
make install
go version -m ~/.local/bin/mash   # vcs.revision should be the new commit
```

Then remove the worktree. Design notes and plans are kept outside the repo;
don't add them here.

## Commit messages and releases

The changelog and the version come from the commit titles on main, so a
title follows [Conventional Commits](https://www.conventionalcommits.org):
a type, a colon, then what changed, in the imperative.

```
feat: add a built-in action to set the SLA
fix: keep the picker's cursor on the current priority
docs: say where templates go
```

- **`feat:`** is something a user can now do. It goes in the changelog and
  raises the minor version.
- **`fix:`** is a bug a user could hit. It goes in the changelog and raises
  the patch version.
- **`feat!:` or `fix!:`** breaks something a user relies on, such as a
  config key or a command-line option. Say what in a `BREAKING CHANGE:`
  footer. Before 1.0 it raises the minor version.
- **`docs:`, `test:`, `refactor:`, `ci:`, `chore:`** don't reach the
  changelog and don't cause a release.

The title is what users read in the changelog, so write it for them. The
body says why, as before.

After each push to main passes its tests, release-please opens or updates a
pull request named `chore(main): release X.Y.Z`. Merging it writes
`CHANGELOG.md`, tags `vX.Y.Z` and creates the GitHub release. Never edit
`CHANGELOG.md` or `.release-please-manifest.json` by hand.

A minute or two after a release is tagged, the "Homebrew formula" job in
CI commits `mash X.Y.Z` to upsertco/homebrew-tap, which moves its
`Formula/mash.rb` to the new tag and its commit so `brew upgrade mash`
follows each release. It pushes with `TAP_TOKEN`, a secret of the
upsertco organization that can write to homebrew-tap. Don't edit the formula's tag or
revision by hand; `.github/point-formula.sh` writes them.

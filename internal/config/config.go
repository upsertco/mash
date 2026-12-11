// Package config loads and validates ~/.config/mash/config.toml.
package config

import (
	_ "embed"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/BurntSushi/toml"

	"github.com/upsertco/mash/internal/action"
	"github.com/upsertco/mash/internal/emoji"
	"github.com/upsertco/mash/internal/keys"
	"github.com/upsertco/mash/internal/model"
	"github.com/upsertco/mash/internal/prompt"
)

// Sample is a commented example config, printed by `mash --print-config`.
//
//go:embed config.example.toml
var Sample string

// File is the shape of config.toml. Every field has a default (see
// DefaultFile), so an empty file, or no file at all, is a valid config.
type File struct {
	// Show the "My Issues" tab first.
	ShowMyIssues bool `toml:"show_my_issues"`
	// Your own actions. They are added to the built-in ones; giving one a
	// default action's slug replaces that action.
	Actions []ActionEntry `toml:"actions"`
	// Slugs of default actions to turn off ("open", "copy-id", "copy-branch",
	// "copy-url").
	DisableDefaults []string `toml:"disable_defaults"`
	// Keys that run an action straight from the list, added to the default
	// ones. A key that is already bound replaces that binding.
	Keybindings []keys.Binding `toml:"keybindings"`
	// Keys whose default binding to drop.
	Unbind []string `toml:"unbind"`
	// Extra tabs that aren't Linear favorites.
	Tabs []TabEntry `toml:"tabs"`
	// Tab names (or ids) to put first, in this order. Unlisted tabs follow.
	Order []string `toml:"order"`
	// Tab names (or ids) to hide.
	Hide []string `toml:"hide"`
	// Starting sort for particular tabs. Project tabs otherwise start
	// grouped by milestone; everything else in Linear's order.
	Sort []SortRule `toml:"sort"`
	// Which columns particular tabs show, left to right. A rule for tab
	// "*" sets the default for every tab; a rule naming a tab wins over it.
	Columns []ColumnRule `toml:"columns"`
	// Seconds between background refreshes of the tab you're looking at.
	// Switching tabs or pressing r refreshes now and restarts the wait.
	// 0 turns background refresh off.
	RefreshSeconds int `toml:"refresh_seconds"`
	// Open the preview pane when mash starts. Off by default; p opens and
	// closes it either way.
	ShowPreview bool `toml:"show_preview"`
	// The emoji offered when you react to a comment (e), in order; up to
	// nine, picked with 1-9. A name ("+1", "tada") or the emoji itself.
	Reactions []string `toml:"reactions"`
	// Which changes the preview's activity shows, such as "status" or
	// "labels". Comments always show. [] shows only comments.
	Activity []model.Event `toml:"activity"`
	// Templates beside the ones in templates/*.md, for actions to use as
	// {{template.NAME}}.
	Templates []TemplateEntry `toml:"templates"`

	// Where your bookmarks are kept: "bookmarks" beside the config file.
	// Not a setting; Load fills it in. "" (a config that wasn't loaded from
	// a file) means no Bookmarks tab.
	BookmarksPath string `toml:"-"`
}

// DefaultFile is the config you get with no file.
func DefaultFile() File {
	return File{
		ShowMyIssues:   true,
		RefreshSeconds: 120,
		Reactions:      emoji.Defaults(),
		Activity:       model.DefaultEvents(),
	}
}

type SortRule struct {
	// Tab name or id.
	Tab string `toml:"tab"`
	// "linear", "sla", "milestone", "priority" or "updated".
	By string `toml:"by"`
}

// SortBy is the rule's sort. Load has checked By, so it's always known.
func (r SortRule) SortBy() model.SortBy {
	s, _ := model.ParseSortBy(r.By)
	return s
}

type ColumnRule struct {
	// Tab name or id, or "*" for every tab.
	Tab string `toml:"tab"`
	// For example ["id", "title", "sla", "age", "status", "priority"].
	Show []model.Column `toml:"show"`
}

// TabEntry is a tab from config. Exactly one of View and Project is set.
type TabEntry struct {
	// A custom view id, slug, or URL.
	View string `toml:"view"`
	// A project id, slug, or URL.
	Project string `toml:"project"`
	// Label to show instead of the view/project name; "" for Linear's name.
	Label string `toml:"label"`
}

// ActionEntry is an action as written in config.toml.
type ActionEntry struct {
	Slug string `toml:"slug"`
	// Each step is a one-key table such as { status = "Done" }; Load turns
	// them into action.Steps.
	Steps   []any  `toml:"steps"`
	Command string `toml:"command"`
	Confirm *bool  `toml:"confirm"`
	// From before slugs; only here so config can say what to write instead.
	LegacyName *string `toml:"name"`
	LegacyKey  *string `toml:"key"`
}

// TemplateEntry is a [[templates]] entry: a name and exactly one of text
// (the template) or file (a path to it, relative to the config's
// directory).
type TemplateEntry struct {
	Name string `toml:"name"`
	Text string `toml:"text"`
	File string `toml:"file"`
}

type Config struct {
	File File
	// The built-in templates, templates/*.md and File.Templates, loaded.
	Templates *prompt.Set
	// What is wrong with the templates.
	Problems []prompt.Problem
	// Built-in and user actions merged; user actions first.
	Actions []action.Action
	// The global keybindings: the defaults with File.Unbind and
	// File.Keybindings applied.
	Bindings []Bound
	// File.Reactions, as Linear's names plus how they look.
	Reactions []emoji.Emoji
}

// Bound is a global key bound to the slug of an action.
type Bound struct {
	Key    keys.Key
	Action string
}

// BoundAction is the slug of the action a global keybinding runs for msg.
func (c Config) BoundAction(msg tea.KeyPressMsg) (string, bool) {
	for _, b := range c.Bindings {
		if b.Key.Matches(msg) {
			return b.Action, true
		}
	}
	return "", false
}

// BuiltinActions are the slugs of the actions mash implements itself. They
// can't be redefined, but they can be bound to keys or unbound.
var BuiltinActions = []string{"assign", "status", "priority", "sla", "milestone", "team", "comment", "reply", "react", "bookmark"}

// DefaultActions are the actions you get unless you replace them (same
// slug) or turn them off.
func DefaultActions() []action.Action {
	return []action.Action{
		{Slug: "open", Command: "open {{url}}"},
		{Slug: "copy-id", Command: "printf %s {{id}} | pbcopy"},
		{Slug: "copy-branch", Command: "printf %s {{branch}} | pbcopy"},
		{Slug: "copy-url", Command: "printf %s {{url}} | pbcopy"},
	}
}

// MinRefreshSeconds is the shortest background refresh; shorter waits risk
// Linear's API rate limit.
const MinRefreshSeconds = 15

// MaxReactions is one per number key.
const MaxReactions = 9

// ErrNoHome means there's nowhere to look for the config.
var ErrNoHome = errors.New("HOME is not set")

// DefaultPath is $XDG_CONFIG_HOME/mash/config.toml, falling back to
// ~/.config/mash/config.toml.
func DefaultPath() (string, error) {
	if x := os.Getenv("XDG_CONFIG_HOME"); x != "" {
		return filepath.Join(x, "mash", "config.toml"), nil
	}
	home := os.Getenv("HOME")
	if home == "" {
		return "", ErrNoHome
	}
	return filepath.Join(home, ".config", "mash", "config.toml"), nil
}

// Load reads and parses the config at path. A missing file gives the
// defaults, unless an old config.zon sits beside it: then the error says to
// convert it, so its settings aren't silently ignored.
func Load(path string) (Config, error) {
	cfg, err := load(path)
	if err != nil {
		return Config{}, err
	}
	cfg.File.BookmarksPath = filepath.Join(filepath.Dir(path), "bookmarks")
	return cfg, nil
}

func load(path string) (Config, error) {
	src, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		zon := filepath.Join(filepath.Dir(path), "config.zon")
		if _, zerr := os.Stat(zon); zerr == nil {
			return Config{}, fmt.Errorf("found %s, but mash now reads TOML from %s; "+
				"convert it (`mash --print-config` prints a commented sample in the new format)", zon, path)
		}
		return parse("", path, filepath.Dir(path))
	}
	if err != nil {
		return Config{}, err
	}
	return parse(string(src), path, filepath.Dir(path))
}

// Parse parses and validates config source. path is only used in messages.
// Errors are written for the user, naming fields as TOML spells them.
// Templates come from the source only: no templates directory is read.
func Parse(src, path string) (Config, error) {
	return parse(src, path, "")
}

// parse is Parse, reading templates/*.md and relative template files from
// configDir ("" for none).
func parse(src, path, configDir string) (Config, error) {
	file := DefaultFile()
	md, err := toml.Decode(src, &file)
	if err != nil {
		return Config{}, decodeError(err, src, path)
	}
	for _, k := range md.Undecoded() {
		// Step tables are read by parseStep, which checks their keys itself.
		if len(k) > 2 && k[0] == "actions" && k[1] == "steps" {
			continue
		}
		return Config{}, unknownKey(k, src, path)
	}
	return validate(file, configDir)
}

func validate(file File, configDir string) (Config, error) {
	var mine []action.Action
	for i, a := range file.Actions {
		act, err := checkAction(a)
		if err != nil {
			return Config{}, err
		}
		for _, prev := range file.Actions[:i] {
			if prev.Slug == a.Slug {
				return Config{}, fmt.Errorf("two actions have the slug %q", a.Slug)
			}
		}
		mine = append(mine, act)
	}
	for _, slug := range file.DisableDefaults {
		if !slices.ContainsFunc(DefaultActions(), func(d action.Action) bool { return d.Slug == slug }) {
			return Config{}, fmt.Errorf("disable_defaults: no default action %q", slug)
		}
	}
	for _, t := range file.Tabs {
		if (t.View == "") == (t.Project == "") {
			return Config{}, errors.New("tabs: each entry needs exactly one of view or project")
		}
	}
	for _, rule := range file.Sort {
		if _, ok := model.ParseSortBy(rule.By); !ok {
			return Config{}, fmt.Errorf("sort for %q: unknown sort %q; use linear, sla, milestone, priority or updated", rule.Tab, rule.By)
		}
	}
	for _, rule := range file.Columns {
		if len(rule.Show) == 0 {
			return Config{}, fmt.Errorf("columns for %q: show needs at least one column", rule.Tab)
		}
		for i, c := range rule.Show {
			if !slices.Contains(model.AllColumns, c) {
				return Config{}, fmt.Errorf("columns for %q: unknown column %q; use %s", rule.Tab, c, columnNames())
			}
			if slices.Contains(rule.Show[:i], c) {
				return Config{}, fmt.Errorf("columns for %q: %q is listed twice", rule.Tab, c)
			}
		}
	}
	for i, ev := range file.Activity {
		if !slices.Contains(model.AllEvents, ev) {
			return Config{}, fmt.Errorf("activity: unknown event %q; use %s", ev, eventNames())
		}
		if slices.Contains(file.Activity[:i], ev) {
			return Config{}, fmt.Errorf("activity: %q is listed twice", ev)
		}
	}
	if len(file.Reactions) > MaxReactions {
		return Config{}, fmt.Errorf("reactions: at most %d (one per number key), got %d", MaxReactions, len(file.Reactions))
	}
	reactions := make([]emoji.Emoji, 0, len(file.Reactions))
	for _, s := range file.Reactions {
		e, ok := emoji.FromConfig(s)
		if !ok {
			return Config{}, fmt.Errorf("reactions: don't know %q; use a name like \"+1\" or \"tada\", or the emoji itself", s)
		}
		if slices.ContainsFunc(reactions, func(p emoji.Emoji) bool { return p.Name == e.Name }) {
			return Config{}, fmt.Errorf("reactions: %s is listed twice", e.Glyph)
		}
		reactions = append(reactions, e)
	}
	if file.RefreshSeconds != 0 && file.RefreshSeconds < MinRefreshSeconds {
		return Config{}, fmt.Errorf("refresh_seconds: use 0 (off) or at least %d, got %d", MinRefreshSeconds, file.RefreshSeconds)
	}

	entries := make([]prompt.Entry, len(file.Templates))
	for i, t := range file.Templates {
		entries[i] = prompt.Entry{Name: t.Name, Text: t.Text, File: t.File}
	}
	templates, err := prompt.Load(configDir, entries)
	if err != nil {
		return Config{}, err
	}
	// A template that is wrong doesn't stop the config loading, or mash
	// couldn't be used until it was fixed. The action that needs it fails
	// when it runs, with the template's problem as the reason.
	problems := slices.Clone(templates.Problems())
	for _, a := range mine {
		problems = append(problems, missingTemplates(a, templates)...)
	}

	// Merge: user actions, then defaults that aren't disabled or replaced
	// by a user action with the same slug.
	actions := mine
	for _, d := range DefaultActions() {
		replaced := slices.ContainsFunc(file.Actions, func(a ActionEntry) bool { return a.Slug == d.Slug })
		if !replaced && !slices.Contains(file.DisableDefaults, d.Slug) {
			actions = append(actions, d)
		}
	}

	actions, err = expandActions(actions, file.DisableDefaults)
	if err != nil {
		return Config{}, err
	}

	bindings, err := mergeBindings(file, actions)
	if err != nil {
		return Config{}, err
	}
	return Config{File: file, Templates: templates, Problems: problems, Actions: actions, Bindings: bindings, Reactions: reactions}, nil
}

// missingTemplates is a problem for each {{template.NAME}} in the action's
// commands that names no template. A template that is there but didn't
// load is the template's problem, already among the set's.
func missingTemplates(a action.Action, templates *prompt.Set) []prompt.Problem {
	var out []prompt.Problem
	var seen []string
	for _, s := range a.AllSteps() {
		if s.Kind != action.StepRun {
			continue
		}
		for _, name := range action.TemplateRefs(s.Value) {
			if templates.Has(name) || slices.Contains(seen, name) {
				continue
			}
			seen = append(seen, name)
			out = append(out, prompt.Problem{
				Name:   name,
				Source: fmt.Sprintf("action %q", a.Slug),
				Err:    fmt.Errorf("there is no template of that name; there's %s", strings.Join(templates.Names(), ", ")),
			})
		}
	}
	return out
}

func columnNames() string {
	names := make([]string, len(model.AllColumns))
	for i, c := range model.AllColumns {
		names[i] = string(c)
	}
	return strings.Join(names, ", ")
}

func eventNames() string {
	names := make([]string, len(model.AllEvents))
	for i, e := range model.AllEvents {
		names[i] = string(e)
	}
	return strings.Join(names, ", ")
}

// checkAction turns a config action into an action.Action, or says why it
// isn't valid. Messages name the action.
func checkAction(a ActionEntry) (action.Action, error) {
	// From before slugs: say what to write now.
	if a.LegacyName != nil || a.LegacyKey != nil {
		was := a.Slug
		if a.LegacyName != nil {
			was = *a.LegacyName
		}
		return action.Action{}, fmt.Errorf("action %q: actions no longer have name or key; write slug = %q and bind a key in [[keybindings]]", was, was)
	}
	if !isSlug(a.Slug) {
		return action.Action{}, fmt.Errorf("action slug %q: use lowercase letters, digits and dashes, like \"copy-branch\"", a.Slug)
	}
	if slices.Contains(BuiltinActions, a.Slug) {
		return action.Action{}, fmt.Errorf("action %q: that's a built-in action; pick another slug", a.Slug)
	}
	if len(a.Steps) == 0 && a.Command == "" {
		return action.Action{}, fmt.Errorf("action %q needs steps or command", a.Slug)
	}
	if len(a.Steps) > 0 && a.Command != "" {
		return action.Action{}, fmt.Errorf("action %q: use steps or command, not both", a.Slug)
	}
	if err := checkTemplate(a.Slug, a.Command); err != nil {
		return action.Action{}, err
	}
	steps := make([]action.Step, 0, len(a.Steps))
	for _, raw := range a.Steps {
		s, err := parseStep(raw)
		if err != nil {
			return action.Action{}, fmt.Errorf("action %q: %w", a.Slug, err)
		}
		if s.Kind == action.StepRun {
			if err := checkTemplate(a.Slug, s.Value); err != nil {
				return action.Action{}, err
			}
		}
		steps = append(steps, s)
	}
	return action.Action{Slug: a.Slug, Steps: steps, Command: a.Command, Confirm: a.Confirm}, nil
}

// builtinAsks is the step to write in place of a built-in action named
// in an action step.
var builtinAsks = map[string]string{
	"status": `{ ask = "status" }`,
	"team":   `{ ask = "team" }`,
	"assign": `{ ask = "assignee" }`,

	"priority":  `{ ask = "priority" }`,
	"sla":       `{ ask = "sla" }`,
	"milestone": `{ ask = "milestone" }`,
}

// expandActions puts each action step's action's steps in its place, so
// running an action never has to look another up. An action with no
// action step is left as it is.
func expandActions(actions []action.Action, disabled []string) ([]action.Action, error) {
	bySlug := make(map[string]action.Action, len(actions))
	for _, a := range actions {
		bySlug[a.Slug] = a
	}
	out := make([]action.Action, len(actions))
	for i, a := range actions {
		if !slices.ContainsFunc(a.Steps, func(s action.Step) bool { return s.Kind == action.StepAction }) {
			out[i] = a
			continue
		}
		steps, err := expandSteps(a.Steps, bySlug, disabled, []string{a.Slug})
		if err != nil {
			return nil, err
		}
		a.Steps = steps
		out[i] = a
	}
	return out, nil
}

// expandSteps is steps with each action step replaced by that action's
// steps, themselves expanded. path is the chain of actions so far, the
// one being loaded first.
func expandSteps(steps []action.Step, bySlug map[string]action.Action, disabled, path []string) ([]action.Step, error) {
	var out []action.Step
	for _, s := range steps {
		if s.Kind != action.StepAction {
			out = append(out, s)
			continue
		}
		slug := s.Value
		if slices.Contains(BuiltinActions, slug) {
			if ask, ok := builtinAsks[slug]; ok {
				return nil, fmt.Errorf("action %q: %q is built in, so it can't be a step; write %s", path[0], slug, ask)
			}
			return nil, fmt.Errorf("action %q: %q is built in, so it can't be a step", path[0], slug)
		}
		target, ok := bySlug[slug]
		if !ok {
			if slices.Contains(disabled, slug) {
				return nil, fmt.Errorf("action %q: runs %q, which disable_defaults turns off", path[0], slug)
			}
			return nil, fmt.Errorf("action %q: no action %q to run", path[0], slug)
		}
		chain := append(slices.Clone(path), slug)
		if slices.Contains(path, slug) {
			return nil, fmt.Errorf("action %q runs itself: %s", path[0], strings.Join(chain, " → "))
		}
		inner, err := expandSteps(target.AllSteps(), bySlug, disabled, chain)
		if err != nil {
			return nil, err
		}
		out = append(out, inner...)
	}
	return out, nil
}

// isSlug: lowercase letters, digits and dashes, starting with a letter or
// digit.
func isSlug(s string) bool {
	if s == "" || s[0] == '-' {
		return false
	}
	for _, c := range []byte(s) {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
			return false
		}
	}
	return true
}

func checkTemplate(slug, template string) error {
	bad, found := action.FindBadPlaceholder(template)
	if !found {
		return nil
	}
	if bad == "{{" {
		return fmt.Errorf("action %q: a \"{{\" is never closed with \"}}\"", slug)
	}
	return fmt.Errorf("action %q: unknown placeholder {{%s}}", slug, bad)
}

// stepExamples shows how each step is written, for error messages, in the
// order the docs list them.
var stepExamples = []struct{ key, example string }{
	{"status", `{ status = "Done" }`},
	{"team", `{ team = "Platform" }`},
	{"add_labels", `{ add_labels = ["Bug"] }`},
	{"remove_labels", `{ remove_labels = ["Triage"] }`},
	{"assign", `{ assign = "me" }`},
	{"unassign", `{ unassign = true }`},
	{"priority", `{ priority = "urgent" }`},
	{"sla", `{ sla = "24h" }`},
	{"ask", `{ ask = "team" }`},
	{"run", `{ run = "open {{url}}" }`},
	{"action", `{ action = "copy-url" }`},
}

func stepExample(key string) string {
	for _, e := range stepExamples {
		if e.key == key {
			return e.example
		}
	}
	return ""
}

// parseStep reads one step table, such as { status = "Done" }.
func parseStep(raw any) (action.Step, error) {
	table, ok := raw.(map[string]any)
	if !ok {
		return action.Step{}, fmt.Errorf("each step is a table with one key, like %s", stepExamples[0].example)
	}
	if len(table) != 1 {
		names := make([]string, 0, len(table))
		for k := range table {
			names = append(names, k)
		}
		slices.Sort(names)
		got := "it's empty"
		if len(names) > 0 {
			got = "this one has " + strings.Join(names, ", ")
		}
		return action.Step{}, fmt.Errorf("each step has exactly one key, like %s; %s", stepExamples[0].example, got)
	}
	var key string
	var value any
	for k, v := range table {
		key, value = k, v
	}
	wrongType := fmt.Errorf("write %s like %s", key, stepExample(key))

	switch key {
	case "status", "team", "assign", "run", "action":
		s, ok := value.(string)
		if !ok {
			return action.Step{}, wrongType
		}
		if key != "run" && strings.Trim(s, " \t") == "" {
			return action.Step{}, fmt.Errorf("%s has an empty name", key)
		}
		kind := map[string]action.StepKind{
			"status": action.StepStatus, "team": action.StepTeam,
			"assign": action.StepAssign, "run": action.StepRun,
			"action": action.StepAction,
		}[key]
		return action.Step{Kind: kind, Value: s}, nil

	case "add_labels", "remove_labels":
		list, ok := value.([]any)
		if !ok {
			return action.Step{}, wrongType
		}
		if len(list) == 0 {
			return action.Step{}, fmt.Errorf("%s needs at least one label", key)
		}
		labels := make([]string, 0, len(list))
		for _, l := range list {
			s, ok := l.(string)
			if !ok {
				return action.Step{}, wrongType
			}
			if strings.Trim(s, " \t") == "" {
				return action.Step{}, fmt.Errorf("%s has an empty name", key)
			}
			labels = append(labels, s)
		}
		kind := action.StepAddLabels
		if key == "remove_labels" {
			kind = action.StepRemoveLabels
		}
		return action.Step{Kind: kind, Labels: labels}, nil

	case "unassign":
		if b, ok := value.(bool); !ok || !b {
			return action.Step{}, wrongType
		}
		return action.Step{Kind: action.StepUnassign}, nil

	case "priority":
		s, ok := value.(string)
		if !ok {
			return action.Step{}, wrongType
		}
		p := action.Priority(s)
		switch p {
		case action.PriorityNone, action.PriorityUrgent, action.PriorityHigh, action.PriorityMedium, action.PriorityLow:
			return action.Step{Kind: action.StepPriority, Priority: p}, nil
		}
		return action.Step{}, fmt.Errorf("priority %q: use none, urgent, high, medium or low", s)

	case "sla":
		s, ok := value.(string)
		if !ok {
			return action.Step{}, wrongType
		}
		d, ok := action.ParseSLA(s)
		if !ok {
			return action.Step{}, fmt.Errorf("sla %q: use how long it runs from when the action runs, as a number and m, h, d or w (\"24h\", \"3d\"), or \"none\" to remove it", s)
		}
		return action.Step{Kind: action.StepSLA, SLA: d}, nil

	case "ask":
		s, ok := value.(string)
		if !ok {
			return action.Step{}, wrongType
		}
		a := action.Ask(s)
		switch a {
		case action.AskStatus, action.AskTeam, action.AskLabels, action.AskAssignee, action.AskPriority, action.AskSLA, action.AskMilestone:
			return action.Step{Kind: action.StepAsk, Ask: a}, nil
		}
		return action.Step{}, fmt.Errorf("ask %q: use status, team, labels, assignee, priority, sla or milestone", s)
	}

	names := make([]string, len(stepExamples))
	for i, e := range stepExamples {
		names[i] = e.key
	}
	return action.Step{}, fmt.Errorf("unknown step %q; use %s or %s", key,
		strings.Join(names[:len(names)-1], ", "), names[len(names)-1])
}

func isAction(actions []action.Action, slug string) bool {
	return slices.Contains(BuiltinActions, slug) ||
		slices.ContainsFunc(actions, func(a action.Action) bool { return a.Slug == slug })
}

func indexOfKey(bound []Bound, k keys.Key) int {
	return slices.IndexFunc(bound, func(b Bound) bool { return b.Key == k })
}

// mergeBindings is the default bindings minus unbind, plus keybindings,
// which win over a default on the same key.
func mergeBindings(file File, actions []action.Action) ([]Bound, error) {
	var out []Bound
	for _, d := range keys.DefaultBindings() {
		k, _ := keys.Parse(d.Key)
		out = append(out, Bound{Key: k, Action: d.Action})
	}
	for _, name := range file.Unbind {
		i := -1
		if k, ok := keys.Parse(name); ok {
			i = indexOfKey(out, k)
		}
		if i < 0 {
			return nil, fmt.Errorf("unbind: %q has no default binding", name)
		}
		out = slices.Delete(out, i, i+1)
	}
	nDefaults := len(out)
	for i, kb := range file.Keybindings {
		k, ok := keys.Parse(kb.Key)
		if !ok {
			return nil, fmt.Errorf("keybinding %q: not a key (use one character, or ctrl+ and one letter)", kb.Key)
		}
		if k.IsFixed() {
			return nil, fmt.Errorf("keybinding %q: %s is one of mash's own keys", kb.Key, kb.Key)
		}
		if !isAction(actions, kb.Action) {
			return nil, fmt.Errorf("keybinding %q: no action %q", kb.Key, kb.Action)
		}
		for _, prev := range file.Keybindings[:i] {
			if pk, ok := keys.Parse(prev.Key); ok && pk == k {
				return nil, fmt.Errorf("two keybindings for %q", kb.Key)
			}
		}
		if at := indexOfKey(out[:nDefaults], k); at >= 0 {
			out = slices.Delete(out, at, at+1)
			nDefaults--
		}
		out = append(out, Bound{Key: k, Action: kb.Action})
	}
	return out, nil
}

// ExtractID accepts a bare id/slug or a Linear URL and returns the id/slug
// part, e.g. ".../view/unblocked-triage-694d0489ca85" -> "694d0489ca85".
func ExtractID(s string) string {
	if !strings.Contains(s, "linear.app/") {
		return s
	}
	segs := strings.Split(s, "/")
	for i, seg := range segs {
		if seg != "view" && seg != "project" {
			continue
		}
		if i+1 >= len(segs) {
			return s
		}
		nameAndSlug := segs[i+1]
		if dash := strings.LastIndexByte(nameAndSlug, '-'); dash >= 0 {
			return nameAndSlug[dash+1:]
		}
		return nameAndSlug
	}
	return s
}

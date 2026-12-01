// Package prompt renders an issue through named text/template templates:
// the built-in "agent", which rebuilds Linear's "copy context for agent"
// text, plus the user's, from templates/*.md beside the config and from
// [[templates]] in it.
//
// Every template goes into one set, so any of them can {{template "x" .}}
// another, or a {{define}} block from another file. The built-in is split
// into layers (agent.issue, agent.labels, agent.relations,
// agent.sub_issues, agent.attachments, agent.thread, agent.comment); a
// user template that defines one replaces it everywhere it's used.
package prompt

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"text/template"
	"text/template/parse"

	"github.com/upsertco/mash/internal/model"
)

// The built-in templates, each written the way a file in the user's
// templates directory is: builtin/NAME.md is the template NAME, and its
// {{define}}s are its layers.
//
//go:embed builtin/*.md
var builtinFiles embed.FS

// Builtin is the source of the built-in template name. Saved as
// templates/NAME.md beside the config, it replaces the built-in and
// renders the same.
func Builtin(name string) (string, bool) {
	if !ValidName(name) {
		return "", false
	}
	b, err := builtinFiles.ReadFile("builtin/" + name + ".md")
	return string(b), err == nil
}

// BuiltinNames is the built-in templates, sorted.
func BuiltinNames() []string {
	files, _ := builtinFiles.ReadDir("builtin")
	names := make([]string, len(files))
	for i, f := range files {
		names[i] = strings.TrimSuffix(f.Name(), ".md")
	}
	return names
}

// Entry is a [[templates]] entry: exactly one of Text (the template) or
// File (a path to it, relative to the config directory).
type Entry struct {
	Name string
	Text string
	File string
}

// Set is every template, ready to render.
type Set struct {
	root *template.Template
}

// ValidName says whether name can name a template: lowercase letters,
// digits, dashes and underscores.
func ValidName(name string) bool {
	if name == "" {
		return false
	}
	for _, c := range []byte(name) {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_') {
			return false
		}
	}
	return true
}

// source is one user template before it joins the set: label says where
// it came from, for messages.
type source struct {
	name, label, text string
}

// Load reads configDir/templates/*.md, then entries, then the built-in
// templates for whatever names those left. configDir "" reads no directory
// (a config not loaded from a file).
func Load(configDir string, entries []Entry) (*Set, error) {
	templatesDir := ""
	if configDir != "" {
		templatesDir = filepath.Join(configDir, "templates")
	}
	root := template.New("").Funcs(funcs(templatesDir)).Option("missingkey=error")

	sources, err := dirSources(templatesDir)
	if err != nil {
		return nil, err
	}
	for _, e := range entries {
		label := fmt.Sprintf("[[templates]] %q", e.Name)
		if !ValidName(e.Name) {
			return nil, fmt.Errorf("%s: use lowercase letters, digits, dashes and underscores in a template name", label)
		}
		if (e.Text == "") == (e.File == "") {
			return nil, fmt.Errorf("%s needs exactly one of text or file", label)
		}
		text := e.Text
		if e.File != "" {
			path := resolve(e.File, configDir)
			b, err := os.ReadFile(path)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", label, err)
			}
			text = string(b)
		}
		sources = append(sources, source{name: e.Name, label: label, text: text})
	}

	// User templates go in first, and the built-in fills only the names
	// they leave: text/template won't let an empty tree replace a template
	// that already exists, and {{define "agent.labels"}}{{end}} is how you
	// blank a layer.
	definedBy := map[string]string{} // template name → label of the source defining it
	var bodiless []string            // sources that are only {{define}}s
	for _, src := range sources {
		t, err := template.New(src.name).Funcs(funcs(templatesDir)).Parse(src.text)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", src.label, err)
		}
		names := []string{src.name}
		for _, d := range t.Templates() {
			if d.Name() != src.name {
				names = append(names, d.Name())
			}
		}
		for _, n := range names {
			if prev, ok := definedBy[n]; ok {
				return nil, fmt.Errorf("template %q is defined in both %s and %s", n, prev, src.label)
			}
			definedBy[n] = src.label
		}
		for _, d := range t.Templates() {
			if d.Tree == nil {
				continue
			}
			// A file of only {{define}}s has an empty body of its own,
			// which shouldn't blank a built-in of the same name (agent.md
			// holding layers).
			if d.Name() == src.name && parse.IsEmptyTree(d.Tree.Root) {
				bodiless = append(bodiless, src.name)
				continue
			}
			if _, err := root.AddParseTree(d.Name(), d.Tree); err != nil {
				return nil, fmt.Errorf("%s: %w", src.label, err)
			}
		}
	}
	for _, name := range BuiltinNames() {
		text, _ := Builtin(name)
		t, err := template.New(name).Funcs(funcs(templatesDir)).Parse(text)
		if err != nil {
			return nil, fmt.Errorf("built-in template %s: %w", name, err)
		}
		for _, b := range t.Templates() {
			if b.Tree != nil && root.Lookup(b.Name()) == nil {
				if _, err := root.AddParseTree(b.Name(), b.Tree); err != nil {
					return nil, fmt.Errorf("built-in template %s: %w", name, err)
				}
			}
		}
	}
	for _, name := range bodiless {
		if root.Lookup(name) == nil {
			if _, err := root.New(name).Parse(""); err != nil {
				return nil, err
			}
		}
	}
	return &Set{root: root}, nil
}

// dirSources is each *.md file in dir, named after the file. A missing
// directory has none.
func dirSources(dir string) ([]source, error) {
	if dir == "" {
		return nil, nil
	}
	files, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []source
	for _, f := range files {
		if f.IsDir() || filepath.Ext(f.Name()) != ".md" {
			continue
		}
		path := filepath.Join(dir, f.Name())
		name := strings.TrimSuffix(f.Name(), ".md")
		if !ValidName(name) {
			return nil, fmt.Errorf("%s: name template files with lowercase letters, digits, dashes and underscores", path)
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return nil, err
		}
		out = append(out, source{name: name, label: path, text: string(b)})
	}
	return out, nil
}

// Has says whether name is a template an action can use: a file, an
// entry or the built-in, not a layer.
func (s *Set) Has(name string) bool {
	return ValidName(name) && s.root.Lookup(name) != nil
}

// Names is every template an action can use, sorted.
func (s *Set) Names() []string {
	var names []string
	for _, t := range s.root.Templates() {
		if ValidName(t.Name()) {
			names = append(names, t.Name())
		}
	}
	slices.Sort(names)
	return names
}

// Render runs the template name on the issue.
func (s *Set) Render(name string, p model.Prompt) (string, error) {
	return s.execute(name, Data(p))
}

// List is a list of issues to render: a view, a project, a tab.
type List struct {
	// The list's name: the view's or project's, or the tab's label.
	Name string
	// More issues exist than were fetched.
	Capped bool
	Issues []model.Prompt
}

// RenderList runs the template name on a list: `.name`, `.capped`, and
// `.issues`, each issue the same shape Render gives.
func (s *Set) RenderList(name string, l List) (string, error) {
	issues := make([]map[string]any, len(l.Issues))
	for i, p := range l.Issues {
		issues[i] = Data(p)
	}
	return s.execute(name, map[string]any{"name": l.Name, "capped": l.Capped, "issues": issues})
}

func (s *Set) execute(name string, data any) (string, error) {
	var b strings.Builder
	if err := s.root.ExecuteTemplate(&b, name, data); err != nil {
		return "", err
	}
	return b.String(), nil
}

var attrEscaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;")

// toJSON is v as JSON, indented by indent ("" for compact). Text stays as
// written: no < for < as Go would do for HTML.
func toJSON(v any, indent string) (string, error) {
	var b strings.Builder
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", indent)
	if err := enc.Encode(v); err != nil {
		return "", err
	}
	return strings.TrimSuffix(b.String(), "\n"), nil
}

func funcs(templatesDir string) template.FuncMap {
	return template.FuncMap{
		// json is v as compact JSON; json_indent indents it by two spaces.
		"json":        func(v any) (string, error) { return toJSON(v, "") },
		"json_indent": func(v any) (string, error) { return toJSON(v, "  ") },
		// dict builds an object from key, value pairs.
		"dict": func(pairs ...any) (map[string]any, error) {
			if len(pairs)%2 != 0 {
				return nil, errors.New("dict takes key, value pairs")
			}
			m := make(map[string]any, len(pairs)/2)
			for i := 0; i < len(pairs); i += 2 {
				k, ok := pairs[i].(string)
				if !ok {
					return nil, fmt.Errorf("dict key %v isn't a string", pairs[i])
				}
				m[k] = pairs[i+1]
			}
			return m, nil
		},
		// list builds an array.
		"list": func(items ...any) []any {
			if items == nil {
				return []any{}
			}
			return items
		},
		// file is a file's contents, read now. Relative paths are from the
		// templates directory.
		"file": func(path string) (string, error) {
			b, err := os.ReadFile(resolve(path, templatesDir))
			if err != nil {
				return "", err
			}
			return string(b), nil
		},
		// attr escapes s for an XML attribute value.
		"attr": attrEscaper.Replace,
	}
}

// resolve expands a leading ~ and makes a relative path relative to dir.
func resolve(path, dir string) string {
	if path == "~" || strings.HasPrefix(path, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, path[1:])
		}
	}
	if filepath.IsAbs(path) || dir == "" {
		return path
	}
	return filepath.Join(dir, path)
}

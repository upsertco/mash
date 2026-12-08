package main

import (
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/upsertco/mash/internal/config"
	"github.com/upsertco/mash/internal/prompt"
)

// checkConfig is `mash check`: it loads the config at path and tries every
// template, and prints what is wrong. It reads no issue, so it needs no API
// key and can run anywhere, a commit hook included. It exits 0 when
// nothing is wrong and 1 when something is.
//
// mash starts with templates that are wrong, so this is where the user
// finds out what is wrong with them. It also finds what starting can't: a
// name mash doesn't provide is only an error when a template reaches it.
func checkConfig(path string, stdout, stderr io.Writer) int {
	cfg, err := config.Load(path)
	if err != nil {
		fmt.Fprintf(stderr, "mash: config error in %s\n%s\n", path, err)
		return 1
	}
	problems := slices.Concat(cfg.Problems, cfg.Templates.Check())
	if len(problems) == 0 {
		fmt.Fprintf(stdout, "mash: no problems in %s or the templates: %s\n", path, strings.Join(cfg.Templates.Names(), ", "))
		return 0
	}
	if len(problems) == 1 {
		fmt.Fprintln(stdout, "mash: 1 template problem")
	} else {
		fmt.Fprintf(stdout, "mash: %d template problems\n", len(problems))
	}
	for _, p := range problems {
		fmt.Fprintf(stdout, "\n%s\n", p.Source)
		// Go starts a template's error with "template: ", which the line
		// already says.
		what := strings.Replace(p.Err.Error(), "template: ", "", 1)
		if p.Name != "" {
			what = "template " + p.Name + ": " + what
		}
		fmt.Fprintf(stdout, "  %s\n", what)
		if hint := problemHint(p); hint != "" {
			fmt.Fprintf(stdout, "  %s\n", hint)
		}
	}
	return 1
}

// problemHint is what to do about the two mistakes whose error, in Go's
// words, doesn't say: a name mash doesn't provide, and a value the issue
// doesn't have. "" for the rest.
func problemHint(p prompt.Problem) string {
	msg := p.Err.Error()
	switch {
	case strings.Contains(msg, "map has no entry for key"):
		return "mash doesn't provide that name there. `mash show ISSUE` prints every name a template can use."
	case strings.Contains(msg, "nil pointer evaluating"):
		return "The issue has nothing there. Put it inside {{with .project_info}} … {{end}} " +
			"(or .milestone_info), which is skipped when there is none."
	}
	return ""
}

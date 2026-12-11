package app

import (
	"strings"
	"testing"

	"github.com/upsertco/mash/internal/config"
)

// menuRow is the screen line of the open menu that has the action slug,
// and the column slug starts at.
func menuRow(t *testing.T, h *harness, slug string) (line string, col int) {
	t.Helper()
	for l := range strings.SplitSeq(h.screen(), "\n") {
		if !strings.Contains(l, "│") {
			continue
		}
		for _, sep := range []string{" " + slug + "…", " " + slug + " "} {
			if i := strings.Index(l, sep); i >= 0 {
				return l, len([]rune(l[:i])) + 1
			}
		}
	}
	t.Fatalf("no menu row for %s:\n%s", slug, h.screen())
	return "", 0
}

func TestMenuEntriesCarryTheKeyBoundToThem(t *testing.T) {
	keyOf := map[string]string{}
	for _, e := range menuEntries(testConfig(t, "")) {
		keyOf[e.Slug] = e.Key
	}
	for slug, want := range map[string]string{
		"assign": "a", "status": "S", "milestone": "M", "blocked": "ctrl+b", "triage": "t",
		// Nothing is bound to these.
		"misrouted": "", "copy-id": "",
	} {
		if got := keyOf[slug]; got != want {
			t.Errorf("%s: key %q, want %q", slug, got, want)
		}
	}
}

func TestAnActionBoundToTwoKeysShowsTheFirst(t *testing.T) {
	cfg := testConfig(t, "[[keybindings]]\nkey = \"x\"\naction = \"assign\"\n")
	for _, e := range menuEntries(cfg) {
		if e.Slug == "assign" && e.Key != "a" {
			t.Errorf("assign: key %q, want the default a, which comes first", e.Key)
		}
	}
}

func TestTheMenuShowsEachActionsKeyToItsLeft(t *testing.T) {
	h := loaded(t, testConfig(t, ""), issue(1, "A"))
	h.keys("space")
	// The column is as wide as the longest key, ctrl+b.
	for _, want := range []string{"a       assign…", "S       status…", "M       milestone…", "ctrl+b  blocked", "t       triage"} {
		h.wantScreen(want)
	}
	// An action with no key leaves the column blank, and still lines up.
	bound, boundCol := menuRow(t, h, "assign")
	unbound, unboundCol := menuRow(t, h, "misrouted")
	if boundCol != unboundCol {
		t.Errorf("slugs don't line up: column %d and %d\n%s\n%s", boundCol, unboundCol, bound, unbound)
	}
	if strings.Contains(unbound, "ctrl") || !strings.Contains(unbound, "          misrouted") {
		t.Errorf("an unbound action's key column isn't blank: %q", unbound)
	}
}

func TestTheKeyShownIsNotSearched(t *testing.T) {
	h := loaded(t, testConfig(t, ""), issue(1, "A"))
	h.keys("space")
	// "ctrl" is the key of blocked, and in no slug or description.
	h.typeText("ctrl")
	h.wantScreen("No match.")
}

func TestTheMenuHasNoKeyColumnWhenNothingIsBound(t *testing.T) {
	// Not testConfig, which binds two keys of its own.
	cfg, err := config.Parse(`unbind = ["a", "S", "P", "D", "M", "T", "c", "R", "e", "b"]`, "config.toml")
	if err != nil || len(cfg.Bindings) != 0 {
		t.Fatalf("bindings left: %+v, %v", cfg.Bindings, err)
	}
	h := loaded(t, cfg, issue(1, "A"))
	h.keys("space")
	h.wantScreen("│▌  assign…")
}

func TestTheMenuWithKeysStillFitsItsDescriptions(t *testing.T) {
	h := loaded(t, testConfig(t, ""), issue(1, "A"))
	h.keys("space")
	// The widest line: the key column must widen the box, not cut this short.
	h.wantScreen("printf %s {{branch}} | pbcopy")
}

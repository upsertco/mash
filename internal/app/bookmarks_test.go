package app

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/delianides/linear-tui/internal/bookmarks"
	"github.com/delianides/linear-tui/internal/linear"
	"github.com/delianides/linear-tui/internal/model"
)

// bookmarked is a harness with a Bookmarks tab (file in a temp dir) and
// the given issues in My Issues.
func bookmarked(t *testing.T, issues ...model.Issue) (*harness, string) {
	t.Helper()
	cfg := testConfig(t, "")
	cfg.File.BookmarksPath = filepath.Join(t.TempDir(), "bookmarks")
	client := &fakeClient{issues: map[model.Source]linear.IssuesResult{myIssues: {Issues: issues}}}
	return newHarness(t, cfg, client, Options{}), cfg.File.BookmarksPath
}

func TestBTogglesTheSelectedIssuesBookmark(t *testing.T) {
	h, path := bookmarked(t, issue(1, "First"), issue(2, "Second"))
	h.wantScreen(" 2 Bookmarks ")
	fetches := h.client.called("Issues " + path)

	h.keys("j", "b")
	h.wantStatus("bookmarked PMS-2")
	if ids, _ := bookmarks.Load(path); len(ids) != 1 || ids[0] != "PMS-2" {
		t.Fatalf("file = %v", ids)
	}
	// The Bookmarks tab is fetched again to show it.
	if n := h.client.called("Issues " + path); n != fetches+1 {
		t.Errorf("bookmarks fetched %d times, want %d", n, fetches+1)
	}

	h.keys("b")
	h.wantStatus("PMS-2 is no longer bookmarked")
	if ids, _ := bookmarks.Load(path); len(ids) != 0 {
		t.Fatalf("file = %v", ids)
	}
}

func TestAnEmptyBookmarksTabSaysHowToAddOne(t *testing.T) {
	h, _ := bookmarked(t, issue(1, "First"))
	h.keys("2")
	h.wantScreen("No bookmarks yet")
}

func TestABookmarkThatCantBeSavedSaysSo(t *testing.T) {
	h, path := bookmarked(t, issue(1, "First"))
	// A directory where the file should be: it can't be written.
	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatal(err)
	}
	h.keys("b")
	if h.m.status.Kind != statusErr {
		t.Errorf("status = %+v", h.m.status)
	}
}

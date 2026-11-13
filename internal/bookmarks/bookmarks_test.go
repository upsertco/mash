package bookmarks

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestParseSkipsCommentsBlanksAndDuplicates(t *testing.T) {
	got := Parse("# mine\n\n  pms-1 \nPMS-2\n# PMS-9\npms-1\n")
	if want := []string{"PMS-1", "PMS-2"}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestMissingFileIsNoBookmarks(t *testing.T) {
	ids, err := Load(filepath.Join(t.TempDir(), "nope", "bookmarks"))
	if err != nil || len(ids) != 0 {
		t.Errorf("got %v, %v", ids, err)
	}
}

func TestToggleAddsToTheTopAndRemoves(t *testing.T) {
	path := filepath.Join(t.TempDir(), "linear-tui", "bookmarks")

	for _, id := range []string{"PMS-1", "pms-2"} {
		added, err := Toggle(path, id)
		if err != nil || !added {
			t.Fatalf("Toggle(%s) = %v, %v", id, added, err)
		}
	}
	if ids, _ := Load(path); !slices.Equal(ids, []string{"PMS-2", "PMS-1"}) {
		t.Errorf("after adding: %v", ids)
	}

	added, err := Toggle(path, "PMS-1")
	if err != nil || added {
		t.Fatalf("second Toggle(PMS-1) = %v, %v", added, err)
	}
	if ids, _ := Load(path); !slices.Equal(ids, []string{"PMS-2"}) {
		t.Errorf("after removing: %v", ids)
	}
}

func TestSaveWritesOneIDPerLineUnderAHeader(t *testing.T) {
	path := filepath.Join(t.TempDir(), "bookmarks")
	if err := Save(path, []string{"PMS-2", "PMS-1"}); err != nil {
		t.Fatal(err)
	}
	src, _ := os.ReadFile(path)
	if want := Header + "PMS-2\nPMS-1\n"; string(src) != want {
		t.Errorf("got %q, want %q", src, want)
	}
}

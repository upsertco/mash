package tabs

import (
	"slices"
	"strings"
	"testing"

	"github.com/delianides/linear-tui/internal/config"
	"github.com/delianides/linear-tui/internal/model"
)

var favs = []model.Favorite{
	{Kind: model.FavoriteIssueView, ID: "v2", Name: "Unblocked Triage", SortOrder: -2052},
	{Kind: model.FavoriteProject, ID: "p1", Name: "Room Queue", SortOrder: -21968},
	{Kind: model.FavoriteUnsupported, ID: "l1", Name: "Eng Triage", SortOrder: -3947},
	{Kind: model.FavoriteIssueView, ID: "v1", Name: "Blocked Triage", SortOrder: -3035},
}

func labels(tabs []TabSpec) string {
	out := make([]string, len(tabs))
	for i, t := range tabs {
		out[i] = t.Label
	}
	return strings.Join(out, " | ")
}

func TestDefaultMyIssuesThenFavoritesInSidebarOrder(t *testing.T) {
	tabs := Build(config.DefaultFile(), favs)
	if got, want := labels(tabs), "My Issues | Room Queue | Blocked Triage | Unblocked Triage"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if s := tabs[1].Source; s.Kind != model.SourceProject || s.ID != "p1" {
		t.Errorf("Room Queue source = %+v", s)
	}
}

func TestConfigTabsHideAndOrder(t *testing.T) {
	file := config.DefaultFile()
	file.Tabs = []config.TabEntry{
		{View: "https://linear.app/acme/view/bugs-abc123", Label: "Bugs"},
		{Project: "proj9"},
	}
	file.Hide = []string{"blocked triage"}
	file.Order = []string{"Bugs", "Unblocked Triage"}
	tabs := Build(file, favs)
	if got, want := labels(tabs), "Bugs | Unblocked Triage | My Issues | Room Queue | proj9"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if s := tabs[0].Source; s.Kind != model.SourceView || s.ID != "abc123" {
		t.Errorf("Bugs source = %+v", s)
	}
	if !tabs[0].FixedLabel || tabs[4].FixedLabel {
		t.Error("only a config label is fixed")
	}
}

func TestStartingSort(t *testing.T) {
	file := config.DefaultFile()
	file.Sort = []config.SortRule{
		{Tab: "unblocked triage", By: "sla"},
		{Tab: "my issues", By: "priority"},
	}
	tabs := Build(file, favs)
	// My Issues | Room Queue | Blocked Triage | Unblocked Triage
	want := []model.SortBy{model.SortPriority, model.SortMilestone, model.SortLinear, model.SortSLA}
	for i, w := range want {
		if tabs[i].Sort != w {
			t.Errorf("%s: sort %v, want %v", tabs[i].Label, tabs[i].Sort, w)
		}
	}
}

func TestColumnsDefaultStarAndNamedRuleWins(t *testing.T) {
	plain := Build(config.DefaultFile(), favs)
	if !slices.Equal(plain[0].Columns, model.DefaultColumns()) {
		t.Errorf("default columns = %v", plain[0].Columns)
	}

	file := config.DefaultFile()
	file.Columns = []config.ColumnRule{
		{Tab: "unblocked triage", Show: []model.Column{model.ColID, model.ColTitle, model.ColSLA, model.ColAge}},
		{Tab: "*", Show: []model.Column{model.ColID, model.ColTitle}},
	}
	tabs := Build(file, favs)
	// My Issues | Room Queue | Blocked Triage | Unblocked Triage
	if !slices.Equal(tabs[0].Columns, []model.Column{model.ColID, model.ColTitle}) {
		t.Errorf("star rule: %v", tabs[0].Columns)
	}
	if !slices.Equal(tabs[3].Columns, []model.Column{model.ColID, model.ColTitle, model.ColSLA, model.ColAge}) {
		t.Errorf("named rule: %v", tabs[3].Columns)
	}
}

func TestBookmarksComeLastAndCanBeOrderedOrHidden(t *testing.T) {
	file := config.DefaultFile()
	file.BookmarksPath = "/cfg/bookmarks"
	tabs := Build(file, favs[:1])
	if got, want := labels(tabs), "My Issues | Unblocked Triage | Bookmarks"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if s := tabs[2].Source; s.Kind != model.SourceBookmarks || s.ID != "/cfg/bookmarks" {
		t.Errorf("Bookmarks source = %+v", s)
	}

	file.Order = []string{"bookmarks"}
	if got, want := labels(Build(file, favs[:1])), "Bookmarks | My Issues | Unblocked Triage"; got != want {
		t.Errorf("ordered: got %q, want %q", got, want)
	}
	file.Hide = []string{"Bookmarks"}
	if got, want := labels(Build(file, favs[:1])), "My Issues | Unblocked Triage"; got != want {
		t.Errorf("hidden: got %q, want %q", got, want)
	}
}

func TestMyIssuesCanBeTurnedOff(t *testing.T) {
	file := config.DefaultFile()
	file.ShowMyIssues = false
	if got := labels(Build(file, favs[:1])); got != "Unblocked Triage" {
		t.Errorf("got %q", got)
	}
}

// Package tabs builds the tab list from Linear favorites plus config.
package tabs

import (
	"slices"
	"strings"

	"github.com/delianides/linear-tui/internal/config"
	"github.com/delianides/linear-tui/internal/model"
)

type TabSpec struct {
	Label  string
	Source model.Source
	// True when the label came from config and must not be replaced by the
	// name Linear returns.
	FixedLabel bool
	// How the tab is sorted when it opens.
	Sort model.SortBy
	// Columns in the list, left to right.
	Columns []model.Column
}

func (t TabSpec) id() string {
	switch t.Source.Kind {
	case model.SourceMyIssues:
		return "my_issues"
	case model.SourceBookmarks:
		return "bookmarks"
	}
	return t.Source.ID
}

// matchesName: config names a tab by its label (any case) or its id.
func (t TabSpec) matchesName(name string) bool {
	return strings.EqualFold(t.Label, name) || t.id() == name
}

// Build orders tabs as My Issues, favorites (sidebar order), config tabs,
// Bookmarks; then applies hide, then pulls the names in order to the front.
func Build(file config.File, favorites []model.Favorite) []TabSpec {
	var list []TabSpec

	if file.ShowMyIssues {
		list = append(list, TabSpec{Label: "My Issues", Source: model.Source{Kind: model.SourceMyIssues}})
	}

	sorted := slices.Clone(favorites)
	slices.SortStableFunc(sorted, func(a, b model.Favorite) int {
		switch {
		case a.SortOrder < b.SortOrder:
			return -1
		case a.SortOrder > b.SortOrder:
			return 1
		}
		return 0
	})
	for _, f := range sorted {
		switch f.Kind {
		case model.FavoriteIssueView:
			list = append(list, TabSpec{Label: f.Name, Source: model.Source{Kind: model.SourceView, ID: f.ID}})
		case model.FavoriteProject:
			list = append(list, TabSpec{Label: f.Name, Source: model.Source{Kind: model.SourceProject, ID: f.ID}})
		}
	}

	for _, t := range file.Tabs {
		src := model.Source{Kind: model.SourceView, ID: config.ExtractID(t.View)}
		if t.View == "" {
			src = model.Source{Kind: model.SourceProject, ID: config.ExtractID(t.Project)}
		}
		label := t.Label
		if label == "" {
			// Until it loads we only know the id; the app swaps in Linear's name.
			label = src.ID
		}
		list = append(list, TabSpec{Label: label, Source: src, FixedLabel: t.Label != ""})
	}

	// Last, so adding it didn't renumber the tabs before it.
	if file.BookmarksPath != "" {
		list = append(list, TabSpec{
			Label:      "Bookmarks",
			Source:     model.Source{Kind: model.SourceBookmarks, ID: file.BookmarksPath},
			FixedLabel: true,
		})
	}

	list = slices.DeleteFunc(list, func(t TabSpec) bool {
		return slices.ContainsFunc(file.Hide, t.matchesName)
	})

	// Reorder: each listed name moves to position front, in order.
	front := 0
	for _, name := range file.Order {
		for i := front; i < len(list); i++ {
			if list[i].matchesName(name) {
				tab := list[i]
				copy(list[front+1:i+1], list[front:i])
				list[front] = tab
				front++
				break
			}
		}
	}

	for i := range list {
		tab := &list[i]
		// Starting sort: projects group by milestone unless config says
		// otherwise.
		tab.Sort = model.SortLinear
		if tab.Source.Kind == model.SourceProject {
			tab.Sort = model.SortMilestone
		}
		for _, rule := range file.Sort {
			if tab.matchesName(rule.Tab) {
				tab.Sort = rule.SortBy()
			}
		}

		// Columns: "*" rules first, then rules naming the tab, so those win.
		tab.Columns = model.DefaultColumns()
		for _, rule := range file.Columns {
			if rule.Tab == "*" {
				tab.Columns = rule.Show
			}
		}
		for _, rule := range file.Columns {
			if tab.matchesName(rule.Tab) {
				tab.Columns = rule.Show
			}
		}
	}

	return list
}

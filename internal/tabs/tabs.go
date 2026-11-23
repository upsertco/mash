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
	// The view's or project's slug (the code ending its URL), for a
	// favorite; "" otherwise.
	Slug string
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

// Named says whether name picks this tab on the command line: its label
// (any case), its id, its view's or project's slug, or a Linear URL of
// that view or project.
func (t TabSpec) Named(name string) bool {
	if name == "" {
		return false
	}
	if t.matchesName(name) {
		return true
	}
	id := config.ExtractID(name)
	return id == t.Source.ID || t.Slug != "" && id == t.Slug
}

// Build orders tabs as My Issues, favorites (sidebar order), config tabs,
// Bookmarks; then applies hide, then pulls the names in order to the front.
func Build(file config.File, favorites []model.Favorite) []TabSpec {
	list := every(file, favorites, file.ShowMyIssues)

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
	return settle(list, file)
}

// All is every tab there could be, in Build's starting order, with each
// one's sort and columns: My Issues even when it's turned off, and hidden
// tabs too. For the command line, where naming a tab is asking for it.
func All(file config.File, favorites []model.Favorite) []TabSpec {
	return settle(every(file, favorites, true), file)
}

// every is the tabs in their starting order: My Issues (when myIssues),
// favorites (sidebar order), config tabs, Bookmarks.
func every(file config.File, favorites []model.Favorite, myIssues bool) []TabSpec {
	var list []TabSpec

	if myIssues {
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
			list = append(list, TabSpec{Label: f.Name, Source: model.Source{Kind: model.SourceView, ID: f.ID}, Slug: f.Slug})
		case model.FavoriteProject:
			list = append(list, TabSpec{Label: f.Name, Source: model.Source{Kind: model.SourceProject, ID: f.ID}, Slug: f.Slug})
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

	return list
}

// settle sets each tab's starting sort and its columns from config.
func settle(list []TabSpec, file config.File) []TabSpec {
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

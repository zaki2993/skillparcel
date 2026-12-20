package catalog

import (
	"cmp"
	"slices"
	"strings"
)

// SortBy controls how Filter orders catalog entries.
type SortBy string

const (
	SortStars    SortBy = "stars"
	SortInstalls SortBy = "installs"
	SortName     SortBy = "name"
)

// Query describes a category, keyword, and sort filter over a Catalog.
type Query struct {
	Category string
	Text     string
	Sort     SortBy
}

// Filter returns a new sorted slice of entries matching q. An empty category
// or "All" matches every category. Every whitespace-separated token in Text
// must match Name, Description, Repo, Path, or Categories (case-insensitive).
func (c Catalog) Filter(q Query) []Entry {
	cat := strings.TrimSpace(q.Category)
	matchAllCats := cat == "" || strings.EqualFold(cat, "All")
	tokens := strings.Fields(strings.ToLower(q.Text))

	var out []Entry
	for _, e := range c.Entries {
		if !matchAllCats && !hasCategory(e.Categories, cat) {
			continue
		}
		if len(tokens) > 0 && !matchesTokens(e, tokens) {
			continue
		}
		out = append(out, e)
	}

	sortMode := q.Sort
	if sortMode == "" {
		sortMode = SortStars
	}
	slices.SortFunc(out, func(a, b Entry) int {
		return compareEntries(a, b, sortMode)
	})
	return out
}

// CategoryCounts returns the number of entries assigned to each category.
func (c Catalog) CategoryCounts() map[string]int {
	counts := make(map[string]int, len(Categories))
	for _, cat := range Categories {
		counts[cat] = 0
	}
	for _, e := range c.Entries {
		seen := make(map[string]bool, len(e.Categories))
		for _, cat := range e.Categories {
			if isValidCategory(cat) && !seen[cat] {
				seen[cat] = true
				counts[cat]++
			}
		}
	}
	return counts
}

func hasCategory(cats []string, want string) bool {
	for _, c := range cats {
		if strings.EqualFold(c, want) {
			return true
		}
	}
	return false
}

func matchesTokens(e Entry, tokens []string) bool {
	haystack := strings.ToLower(
		e.Name + "\n" + e.Description + "\n" + e.Repo + "\n" + e.Path + "\n" + strings.Join(e.Categories, " "),
	)
	for _, tok := range tokens {
		if !strings.Contains(haystack, tok) {
			return false
		}
	}
	return true
}

func compareEntries(a, b Entry, mode SortBy) int {
	aName := strings.ToLower(a.Name)
	bName := strings.ToLower(b.Name)
	aRepo := strings.ToLower(a.Repo)
	bRepo := strings.ToLower(b.Repo)

	switch mode {
	case SortInstalls:
		if n := cmp.Compare(b.Installs, a.Installs); n != 0 {
			return n
		}
		if n := cmp.Compare(b.Stars, a.Stars); n != 0 {
			return n
		}
		if n := cmp.Compare(aName, bName); n != 0 {
			return n
		}
	case SortName:
		if n := cmp.Compare(aName, bName); n != 0 {
			return n
		}
		if n := cmp.Compare(b.Stars, a.Stars); n != 0 {
			return n
		}
	default: // SortStars
		if n := cmp.Compare(b.Stars, a.Stars); n != 0 {
			return n
		}
		if n := cmp.Compare(b.Installs, a.Installs); n != 0 {
			return n
		}
		if n := cmp.Compare(aName, bName); n != 0 {
			return n
		}
	}
	if n := cmp.Compare(aRepo, bRepo); n != 0 {
		return n
	}
	return cmp.Compare(a.Path, b.Path)
}

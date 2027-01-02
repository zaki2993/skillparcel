package catalog

import (
	"cmp"
	"slices"
	"strings"
)

// SortBy controls how Filter orders catalog entries.
type SortBy string

const (
	SortPopular  SortBy = "popular"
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
// Copies of one skill in several repositories show once.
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

	// The copies go after the filter, so a search that names a repository
	// still finds the copy in it.
	out = c.withoutCopies(out)

	sortMode := q.Sort
	if sortMode == "" {
		sortMode = SortPopular
	}
	slices.SortFunc(out, func(a, b Entry) int {
		return compareEntries(a, b, sortMode)
	})
	if sortMode == SortPopular {
		out = Spread(out)
	}
	return out
}

// Matches reports whether e matches every word of text, as in Filter.
func Matches(e Entry, text string) bool {
	return matchesTokens(e, strings.Fields(strings.ToLower(text)))
}

// copyKey is the same for two entries with the same name and description.
func copyKey(e Entry) string {
	if e.Description == "" {
		return ""
	}
	return strings.ToLower(e.Name) + "\x00" + e.Description
}

// withoutCopies keeps, for each skill that several repositories hold, the
// entries of the repository with the most stars, and sets their Copies.
func (c Catalog) withoutCopies(list []Entry) []Entry {
	repos := make(map[string]map[string]bool)
	for _, e := range c.Entries {
		if k := copyKey(e); k != "" {
			if repos[k] == nil {
				repos[k] = make(map[string]bool)
			}
			repos[k][strings.ToLower(e.Repo)] = true
		}
	}
	best := make(map[string]Entry)
	for _, e := range list {
		k := copyKey(e)
		if b, ok := best[k]; !ok || compareEntries(e, b, SortStars) < 0 {
			best[k] = e
		}
	}
	out := list[:0]
	for _, e := range list {
		k := copyKey(e)
		if k != "" {
			if !strings.EqualFold(e.Repo, best[k].Repo) {
				continue
			}
			e.Copies = len(repos[k]) - 1
		}
		out = append(out, e)
	}
	return out
}

const (
	spreadMax    = 2
	spreadWindow = 8
)

// Spread returns list with at most 2 skills of one repository in any 8 rows.
// It moves the others down and keeps their order. When only such skills are
// left, they stay at the end.
func Spread(list []Entry) []Entry {
	rest := slices.Clone(list)
	out := make([]Entry, 0, len(list))
	recent := make(map[string]int)
	for len(rest) > 0 {
		next := max(0, slices.IndexFunc(rest, func(e Entry) bool {
			return recent[strings.ToLower(e.Repo)] < spreadMax
		}))
		out = append(out, rest[next])
		recent[strings.ToLower(rest[next].Repo)]++
		rest = slices.Delete(rest, next, next+1)
		if len(out) >= spreadWindow {
			recent[strings.ToLower(out[len(out)-spreadWindow].Repo)]--
		}
	}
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
	case SortPopular:
		// The order of sqrt(installs x stars) is the order of the product.
		if n := cmp.Compare(float64(b.Installs)*float64(b.Stars), float64(a.Installs)*float64(a.Stars)); n != 0 {
			return n
		}
		return compareEntries(a, b, SortStars)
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

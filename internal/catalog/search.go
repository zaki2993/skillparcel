package catalog

import (
	"slices"
	"strings"
	"unicode"
)

// stopWords carry no task, so a search ignores them.
var stopWords = map[string]bool{}

func init() {
	for _, w := range strings.Fields(`a about add all also an and any app are as at be by can could
		did do does fix for from get good has have help how i if in into is it its just like make me
		more most my need no not of on one or our should so some than that the their them then
		there they this to too up use want was we were what when where which who why will with
		would you your skill`) {
		stopWords[w] = true
	}
}

// Field weights: a match in the name counts most, then a tag, then the
// sample task, then the description.
const (
	nameWeight  = 4
	tagWeight   = 3
	taskWeight  = 2
	textWeight  = 1
	minFraction = 2 // Keep results with more than 1/minFraction of the best score.
	minScore    = 2 // One word of a description alone is too weak a fit.
)

// Search returns the entries that fit the task in query, the best fit
// first. Entries with the same fit keep their editorial order. Weak matches
// next to a much better one are left out.
func (c Catalog) Search(query string) []Entry {
	terms := []string{}
	for _, w := range words(query) {
		if !slices.Contains(terms, w) {
			terms = append(terms, w)
		}
	}
	scores := make([]int, len(c.Skills))
	best := 0
	for i, e := range c.Skills {
		fields := []struct {
			words  []string
			weight int
		}{
			{words(e.Name), nameWeight},
			{words(strings.Join(e.Tags, " ")), tagWeight},
			{words(e.Task), taskWeight},
			{words(e.Purpose + " " + e.Why), textWeight},
		}
		for _, t := range terms {
			weight := 0
			for _, f := range fields {
				if f.weight > weight && slices.Contains(f.words, t) {
					weight = f.weight
				}
			}
			scores[i] += weight
		}
		best = max(best, scores[i])
	}
	if best < minScore {
		return nil
	}

	var order []int
	for i, score := range scores {
		if score*minFraction > best {
			order = append(order, i)
		}
	}
	slices.SortStableFunc(order, func(a, b int) int { return scores[b] - scores[a] })
	list := make([]Entry, len(order))
	for i, n := range order {
		list[i] = c.Skills[n]
	}
	return list
}

// words splits s into lowercase words, drops stop words, and reduces each
// word to a simple stem, so that "queries" matches "query" and "indexes"
// matches "index".
func words(s string) []string {
	var list []string
	for _, w := range strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		if stopWords[w] {
			continue
		}
		// Check the stem too, so that "helps" counts as "help".
		if w = stem(w); !stopWords[w] {
			list = append(list, w)
		}
	}
	return list
}

// stem removes a plural ending, then an -ing ending, so that "settings"
// and "setting" share a stem.
func stem(w string) string {
	switch {
	case len(w) > 4 && strings.HasSuffix(w, "ies"):
		w = w[:len(w)-3] + "y"
	case len(w) > 4 && (strings.HasSuffix(w, "xes") || strings.HasSuffix(w, "ches") || strings.HasSuffix(w, "shes") || strings.HasSuffix(w, "sses")):
		w = w[:len(w)-2]
	case len(w) > 3 && strings.HasSuffix(w, "s") && !strings.HasSuffix(w, "ss"):
		w = w[:len(w)-1]
	}
	if len(w) > 5 && strings.HasSuffix(w, "ing") {
		w = w[:len(w)-3]
	}
	return w
}

package catalog

import (
	"slices"
	"strings"
	"unicode"
)

// stopWords carry no task, so a search ignores them.
var stopWords = map[string]bool{
	"a": true, "an": true, "and": true, "app": true, "at": true, "be": true, "by": true,
	"can": true, "do": true, "for": true, "from": true, "get": true, "help": true,
	"how": true, "i": true, "in": true, "into": true, "is": true, "it": true, "make": true,
	"me": true, "my": true, "need": true, "of": true, "on": true, "or": true, "our": true,
	"skill": true, "the": true, "this": true, "to": true, "up": true, "use": true,
	"want": true, "we": true, "with": true, "you": true, "your": true,
}

// Field weights: a match in the name or a tag counts most, then the sample
// task, then the description.
const (
	nameWeight  = 3
	tagWeight   = 3
	taskWeight  = 2
	textWeight  = 1
	minFraction = 2 // Keep results with at least 1/minFraction of the best score.
)

// Search returns the entries that fit the task in query, the best fit
// first. Entries with the same fit keep their editorial order. Weak matches
// next to a much better one are left out.
func (c Catalog) Search(query string) []Entry {
	terms := []string{}
	for _, w := range words(query) {
		if !stopWords[w] && !slices.Contains(terms, w) {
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
	if best == 0 {
		return nil
	}

	var order []int
	for i, score := range scores {
		if score*minFraction >= best {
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

// words splits s into lowercase words and reduces each to a simple stem, so
// that "queries" matches "query" and "indexes" matches "index".
func words(s string) []string {
	var list []string
	for _, w := range strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	}) {
		list = append(list, stem(w))
	}
	return list
}

func stem(w string) string {
	switch {
	case len(w) > 4 && strings.HasSuffix(w, "ies"):
		return w[:len(w)-3] + "y"
	case len(w) > 4 && (strings.HasSuffix(w, "xes") || strings.HasSuffix(w, "ches") || strings.HasSuffix(w, "shes") || strings.HasSuffix(w, "sses")):
		return w[:len(w)-2]
	case len(w) > 5 && strings.HasSuffix(w, "ing"):
		return w[:len(w)-3]
	case len(w) > 3 && strings.HasSuffix(w, "s") && !strings.HasSuffix(w, "ss"):
		return w[:len(w)-1]
	}
	return w
}

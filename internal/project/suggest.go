package project

import (
	"slices"
	"strings"
	"unicode"

	"github.com/zaki2993/skillparcel/internal/catalog"
)

const maxSuggestions = 30

// words are the words that stand for a technology, when its name alone is not
// one. "go", "next", "three", and "ai" are also plain words.
var words = map[string][]string{
	"go":           {"golang"},
	"next":         {"nextjs"},
	"three":        {"threejs"},
	"ai":           {"aisdk"},
	"react-native": {"reactnative"},
	"tailwindcss":  {"tailwind", "tailwindcss"},
	"svelte":       {"svelte", "sveltekit"},
	"cloudflare":   {"cloudflare", "wrangler"},
	"docker":       {"docker", "dockerfile"},
	"swift":        {"swift", "swiftui"},
}

// joined makes one word of the names that have two parts.
var joined = strings.NewReplacer(
	"next.js", "nextjs", "next-js", "nextjs",
	"three.js", "threejs", "three-js", "threejs",
	"react-native", "reactnative", "react native", "reactnative",
	"ai-sdk", "aisdk", "ai sdk", "aisdk",
)

func split(s string) []string {
	return strings.FieldsFunc(joined.Replace(strings.ToLower(s)), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r)
	})
}

// Suggestion is one skill for the folder.
type Suggestion struct {
	Entry catalog.Entry
	Tech  Tech
}

// Suggest returns at most 30 skills of c for techs, mixed across the
// technologies, in popular order in each. Only the name and the repository of a
// skill count: a description often names a technology that the skill is not for.
func Suggest(techs []Tech, c catalog.Catalog) []Suggestion {
	if len(techs) == 0 {
		return nil
	}
	entries := c.Filter(catalog.Query{Sort: catalog.SortPopular})
	var lists [][]Suggestion
	for _, tech := range techs {
		want := words[tech.Name]
		if want == nil {
			want = []string{tech.Name}
		}
		var list []Suggestion
		for _, e := range entries {
			if slices.ContainsFunc(split(e.Name+" "+e.Repo), func(w string) bool { return slices.Contains(want, w) }) {
				list = append(list, Suggestion{e, tech})
			}
		}
		lists = append(lists, list)
	}

	out := spread(roundRobin(lists))
	return out[:min(len(out), maxSuggestions)]
}

func key(e catalog.Entry) string { return e.Repo + "\x00" + e.Path + "\x00" + e.Name }

// roundRobin takes one skill of each list in turn, and each skill once.
func roundRobin(lists [][]Suggestion) []Suggestion {
	seen := make(map[string]bool)
	var out []Suggestion
	for more := true; more; {
		more = false
		for i := range lists {
			for len(lists[i]) > 0 {
				s := lists[i][0]
				lists[i] = lists[i][1:]
				if !seen[key(s.Entry)] {
					seen[key(s.Entry)] = true
					out = append(out, s)
					more = true
					break
				}
			}
		}
	}
	return out
}

// spread applies catalog.Spread and keeps the reason of each skill.
func spread(list []Suggestion) []Suggestion {
	entries := make([]catalog.Entry, len(list))
	byKey := make(map[string]Suggestion, len(list))
	for i, s := range list {
		entries[i] = s.Entry
		byKey[key(s.Entry)] = s
	}
	for i, e := range catalog.Spread(entries) {
		list[i] = byKey[key(e)]
	}
	return list
}

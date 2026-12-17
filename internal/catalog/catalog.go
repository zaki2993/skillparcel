// Package catalog holds the reviewed skills that come with Skillparcel.
// The list is part of the program, so browsing it needs no network.
package catalog

import (
	_ "embed"
	"encoding/json"
	"fmt"
	"path"
	"reflect"
	"regexp"
	"slices"
	"strings"
)

//go:embed catalog.json
var data []byte

// Entry is one reviewed skill at one commit.
type Entry struct {
	Name     string   `json:"name"`
	Category string   `json:"category"`
	Purpose  string   `json:"purpose"`
	Tags     []string `json:"tags"`   // Words that a search matches.
	Task     string   `json:"task"`   // A sample task that the skill helps with.
	Repo     string   `json:"repo"`   // owner/repo on GitHub.
	Path     string   `json:"path"`   // The skill folder in the repository.
	Commit   string   `json:"commit"` // The reviewed commit.
	Hash     string   `json:"hash"`   // SHA-256 of the reviewed files, as skills.Read gives it.
	License  string   `json:"license"`
	// Stars is the repository's star count on StarsDate. A scheduled job
	// refreshes both.
	Stars     int    `json:"stars"`
	StarsDate string `json:"stars_date"`
	Reviewed  string `json:"reviewed"` // The date of the review.
	Why       string `json:"why"`      // Why the skill fits its category.
}

// Catalog lists the entries in editorial order.
type Catalog struct {
	Skills []Entry `json:"skills"`
}

// Load returns the catalog that comes with the program.
func Load() (Catalog, error) {
	return Parse(data)
}

// Parse reads a catalog from JSON.
func Parse(b []byte) (Catalog, error) {
	var c Catalog
	err := json.Unmarshal(b, &c)
	return c, err
}

// Marshal returns c as indented JSON, in the form of catalog.json.
func (c Catalog) Marshal() ([]byte, error) {
	b, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

// Categories returns the categories in the order of their first entry.
func (c Catalog) Categories() []string {
	var list []string
	for _, e := range c.Skills {
		if !slices.Contains(list, e.Category) {
			list = append(list, e.Category)
		}
	}
	return list
}

// In returns the entries of category in editorial order.
func (c Catalog) In(category string) []Entry {
	var list []Entry
	for _, e := range c.Skills {
		if e.Category == category {
			list = append(list, e)
		}
	}
	return list
}

// Find returns the entry for the skill folder p in repo. GitHub names
// ignore case.
func (c Catalog) Find(repo, p string) (Entry, bool) {
	for _, e := range c.Skills {
		if strings.EqualFold(e.Repo, repo) && e.Path == p {
			return e, true
		}
	}
	return Entry{}, false
}

var (
	namePattern = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
	repoPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]*/[A-Za-z0-9._-]+$`)
)

// Safe returns an error if the name, repo, or path of e could lead a
// download or a folder out of its place.
func (e Entry) Safe() error {
	if !namePattern.MatchString(e.Name) || len(e.Name) > 64 {
		return fmt.Errorf("%q is not a valid skill name", e.Name)
	}
	// The path must stay inside the repository.
	if !repoPattern.MatchString(e.Repo) || e.Path == "" || e.Path == "." || path.Clean(e.Path) != e.Path ||
		path.IsAbs(e.Path) || e.Path == ".." || strings.HasPrefix(e.Path, "../") || strings.Contains(e.Path, `\`) {
		return fmt.Errorf("%s: repo %q or path %q is not valid", e.Name, e.Repo, e.Path)
	}
	return nil
}

// Changed returns the names of the entries that next adds, removes, or
// edits compared with prev. A new star count alone is not an edit.
func Changed(prev, next Catalog) []string {
	old := map[string]Entry{}
	for _, e := range prev.Skills {
		old[e.Name] = e
	}
	var names []string
	for _, e := range next.Skills {
		p, ok := old[e.Name]
		delete(old, e.Name)
		p.Stars, p.StarsDate, e.Stars, e.StarsDate = 0, "", 0, ""
		if !ok || !reflect.DeepEqual(p, e) {
			names = append(names, e.Name)
		}
	}
	for _, e := range prev.Skills {
		if _, ok := old[e.Name]; ok {
			names = append(names, e.Name)
		}
	}
	return names
}

// RefreshStars sets the star count of each repository that stars returns
// without an error, dated today. Entries of a repository that failed keep
// their prior count and date. It returns one error per failed repository.
func (c *Catalog) RefreshStars(stars func(repo string) (int, error), today string) []error {
	var errs []error
	done := map[string]int{}
	failed := map[string]bool{}
	for i := range c.Skills {
		e := &c.Skills[i]
		key := strings.ToLower(e.Repo)
		if failed[key] {
			continue
		}
		n, ok := done[key]
		if !ok {
			var err error
			if n, err = stars(e.Repo); err != nil {
				failed[key] = true
				errs = append(errs, err)
				continue
			}
			done[key] = n
		}
		if e.Stars != n {
			e.Stars, e.StarsDate = n, today
		}
	}
	return errs
}

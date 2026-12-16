package catalog

import (
	"bytes"
	"errors"
	"path"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

var (
	namePattern = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
	repoPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]*/[A-Za-z0-9._-]+$`)
	shaPattern  = regexp.MustCompile(`^[0-9a-f]{40}$`)
	hashPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// The catalog that comes with the program is complete and safe to use.
func TestEmbedded(t *testing.T) {
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if got := c.Categories(); !slices.Equal(got, []string{"Frontend", "Databases"}) {
		t.Errorf("categories = %q", got)
	}
	for _, category := range c.Categories() {
		if n := len(c.In(category)); n != 5 {
			t.Errorf("%s has %d skills, want 5", category, n)
		}
	}
	var names, sources []string
	for _, e := range c.Skills {
		if !namePattern.MatchString(e.Name) || len(e.Name) > 64 {
			t.Errorf("%q is not a valid skill name", e.Name)
		}
		if slices.Contains(names, e.Name) {
			t.Errorf("%s appears twice", e.Name)
		}
		names = append(names, e.Name)
		source := strings.ToLower(e.Repo) + "/" + e.Path
		if slices.Contains(sources, source) {
			t.Errorf("%s: %s appears twice", e.Name, source)
		}
		sources = append(sources, source)
		// The path must stay inside the repository.
		if !repoPattern.MatchString(e.Repo) || e.Path == "" || e.Path == "." || path.Clean(e.Path) != e.Path ||
			path.IsAbs(e.Path) || e.Path == ".." || strings.HasPrefix(e.Path, "../") || strings.Contains(e.Path, `\`) {
			t.Errorf("%s: repo %q or path %q is not valid", e.Name, e.Repo, e.Path)
		}
		if !shaPattern.MatchString(e.Commit) || !hashPattern.MatchString(e.Hash) {
			t.Errorf("%s: commit %q or hash %q is not valid", e.Name, e.Commit, e.Hash)
		}
		for _, date := range []string{e.StarsDate, e.Reviewed} {
			if _, err := time.Parse(time.DateOnly, date); err != nil {
				t.Errorf("%s: %v", e.Name, err)
			}
		}
		if e.Purpose == "" || e.Why == "" || e.License == "" || e.Stars <= 0 {
			t.Errorf("%s lacks a purpose, reason, license, or star count", e.Name)
		}
	}

	// The refresh job writes the file with Marshal, so its diffs show only
	// the changed values.
	b, err := c.Marshal()
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(b, data) {
		t.Error("catalog.json is not in the form that Marshal writes")
	}
}

func TestFind(t *testing.T) {
	c := Catalog{Skills: []Entry{{Name: "a", Repo: "Owner/Repo", Path: "skills/a"}}}
	if e, ok := c.Find("owner/repo", "skills/a"); !ok || e.Name != "a" {
		t.Errorf("Find = %v, %v", e, ok)
	}
	if _, ok := c.Find("owner/repo", "skills/b"); ok {
		t.Error("Find matched another path")
	}
}

func TestRefreshStars(t *testing.T) {
	c := Catalog{Skills: []Entry{
		{Name: "a", Repo: "o/up", Stars: 10, StarsDate: "2026-01-01"},
		{Name: "b", Repo: "o/down", Stars: 20, StarsDate: "2026-01-01"},
		{Name: "c", Repo: "O/Up", Stars: 10, StarsDate: "2026-01-01"},
		{Name: "d", Repo: "o/same", Stars: 30, StarsDate: "2026-01-01"},
	}}
	calls := map[string]int{}
	errs := c.RefreshStars(func(repo string) (int, error) {
		calls[strings.ToLower(repo)]++
		switch strings.ToLower(repo) {
		case "o/up":
			return 15, nil
		case "o/same":
			return 30, nil
		}
		return 0, errors.New("GitHub failed")
	}, "2026-02-01")

	if len(errs) != 1 {
		t.Errorf("errors = %v, want 1", errs)
	}
	for repo, n := range calls {
		if n != 1 {
			t.Errorf("%s was asked %d times", repo, n)
		}
	}
	want := []Entry{
		{Name: "a", Repo: "o/up", Stars: 15, StarsDate: "2026-02-01"},
		{Name: "b", Repo: "o/down", Stars: 20, StarsDate: "2026-01-01"}, // GitHub failed: keep the prior values.
		{Name: "c", Repo: "O/Up", Stars: 15, StarsDate: "2026-02-01"},
		{Name: "d", Repo: "o/same", Stars: 30, StarsDate: "2026-01-01"}, // No change, so no new date.
	}
	if !slices.Equal(c.Skills, want) {
		t.Errorf("entries = %+v", c.Skills)
	}
}

package catalog

import (
	"bytes"
	"errors"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"
)

var (
	shaPattern  = regexp.MustCompile(`^[0-9a-f]{40}$`)
	hashPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// The catalog that comes with the program is complete and safe to use.
func TestEmbedded(t *testing.T) {
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	// A new category needs a maintainer's change here, so a typo cannot add one.
	for _, category := range c.Categories() {
		if !slices.Contains([]string{"Frontend", "Backend"}, category) {
			t.Errorf("unknown category %q", category)
		}
	}
	var names, sources []string
	for _, e := range c.Skills {
		if err := e.Safe(); err != nil {
			t.Error(err)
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
		if !shaPattern.MatchString(e.Commit) || !hashPattern.MatchString(e.Hash) {
			t.Errorf("%s: commit %q or hash %q is not valid", e.Name, e.Commit, e.Hash)
		}
		for _, date := range []string{e.StarsDate, e.Reviewed} {
			if _, err := time.Parse(time.DateOnly, date); err != nil {
				t.Errorf("%s: %v", e.Name, err)
			}
		}
		if e.Purpose == "" || e.Why == "" || e.License == "" || e.Stars <= 0 || len(e.Tags) == 0 || e.Task == "" {
			t.Errorf("%s lacks a purpose, reason, license, star count, tags, or sample task", e.Name)
		}
		// Each entry must fit its own sample task.
		if !slices.ContainsFunc(c.Search(e.Task), func(f Entry) bool { return f.Name == e.Name }) {
			t.Errorf("a search for the sample task %q does not find %s", e.Task, e.Name)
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

func TestChanged(t *testing.T) {
	prev := Catalog{Skills: []Entry{
		{Name: "a", Commit: "1", Stars: 10, StarsDate: "2026-01-01"},
		{Name: "b", Commit: "1", Tags: []string{"x"}},
		{Name: "c", Commit: "1"},
	}}
	next := Catalog{Skills: []Entry{
		{Name: "a", Commit: "1", Stars: 20, StarsDate: "2026-02-01"}, // Only the stars changed.
		{Name: "b", Commit: "1", Tags: []string{"x", "y"}},
		{Name: "d", Commit: "1"},
	}}
	if got := Changed(prev, next); !slices.Equal(got, []string{"b", "d", "c"}) {
		t.Errorf("Changed = %q, want [b d c]", got)
	}
	if got := Changed(prev, prev); got != nil {
		t.Errorf("Changed of the same catalog = %q, want nothing", got)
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
	if !reflect.DeepEqual(c.Skills, want) {
		t.Errorf("entries = %+v", c.Skills)
	}
}

func TestSearch(t *testing.T) {
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	names := func(list []Entry) []string {
		var n []string
		for _, e := range list {
			n = append(n, e.Name)
		}
		return n
	}
	for _, q := range []string{"speed up Postgres queries", "slow postgres query", "Postgres indexes"} {
		got := names(c.Search(q))
		if len(got) < 2 || !strings.Contains(got[0], "postgres") || !strings.Contains(got[1], "postgres") {
			t.Errorf("Search(%q) = %v, want the Postgres skills first", q, got)
		}
		if slices.Contains(got, "frontend-design") || slices.Contains(got, "mongodb-schema-design") {
			t.Errorf("Search(%q) = %v, has a skill that does not fit", q, got)
		}
	}
	for q, want := range map[string]string{
		"react performance":         "vercel-react-best-practices",
		"mongo schema":              "mongodb-schema-design",
		"mongodb performance":       "mongodb-schema-design",
		"prisma schema":             "prisma-orm-setup",
		"nextjs":                    "vercel-react-best-practices",
		"rls":                       "supabase-postgres-best-practices",
		"migrations":                "supabase-postgres-best-practices",
		"this needs authentication": "auth-implementation-patterns",
		"design a rest api":         "api-design-principles",
		"go worker pool":            "go-concurrency-patterns",
		"fastify routes":            "fastify-best-practices",
		"oauth2":                    "auth-implementation-patterns",
		"paging":                    "api-design-principles",
		"node streams":              "node",
	} {
		got := names(c.Search(q))
		if len(got) == 0 || got[0] != want {
			t.Errorf("Search(%q) = %v, want %s first", q, got, want)
		}
		if q == "react performance" && slices.ContainsFunc(got, func(n string) bool { return strings.Contains(n, "postgres") }) {
			t.Errorf("Search(%q) = %v, has a Postgres skill", q, got)
		}
	}
	if got := names(c.Search("database migrations")); !slices.Contains(got, "postgres-best-practices") {
		t.Errorf("Search(%q) = %v, lacks postgres-best-practices", "database migrations", got)
	}
	for _, q := range []string{
		"bake sourdough bread", "how does bread rise", "why does my build fail", "use this skill",
		"how do I", "", "!!!", "write a cover letter", "add a form", "fix a bug", "rust skills",
		"mobile apps", "help with docker", "helps",
	} {
		if got := c.Search(q); got != nil {
			t.Errorf("Search(%q) = %v, want nothing", q, names(got))
		}
	}

	// The same fit keeps the editorial order.
	tie := Catalog{Skills: []Entry{
		{Name: "b", Tags: []string{"react"}},
		{Name: "a", Tags: []string{"react"}},
		{Name: "c", Tags: []string{"vue"}},
	}}
	if got := names(tie.Search("React")); !slices.Equal(got, []string{"b", "a"}) {
		t.Errorf("tie = %v, want [b a]", got)
	}
	// Two words of a description are a fit. One word alone is not.
	text := Catalog{Skills: []Entry{{Name: "a", Why: "It tunes vacuum and autovacuum."}}}
	if got := names(text.Search("vacuum autovacuum")); !slices.Equal(got, []string{"a"}) {
		t.Errorf("description match = %v, want [a]", got)
	}
	if got := text.Search("vacuum"); got != nil {
		t.Errorf("one description word = %v, want nothing", names(got))
	}
	// A better fit comes first, and a much weaker fit is left out.
	rank := Catalog{Skills: []Entry{
		{Name: "weak", Purpose: "Uses an index."},
		{Name: "mid", Task: "Add indexes to a table."},
		{Name: "strong", Tags: []string{"index", "table"}},
	}}
	if got := names(rank.Search("indexes tables")); !slices.Equal(got, []string{"strong", "mid"}) {
		t.Errorf("rank = %v, want [strong mid]", got)
	}
}

func TestStem(t *testing.T) {
	for w, want := range map[string]string{
		"queries": "query", "indexes": "index", "patches": "patch", "classes": "class",
		"testing": "test", "tables": "table", "class": "class", "bus": "bus", "ring": "ring",
		"settings": "sett", "setting": "sett", "strings": "str", "string": "str",
	} {
		if got := stem(w); got != want {
			t.Errorf("stem(%q) = %q, want %q", w, got, want)
		}
	}
}

// A name or path from a pull request must not lead out of a folder.
func TestSafe(t *testing.T) {
	good := Entry{Name: "my-skill", Repo: "owner/repo", Path: "skills/my-skill"}
	if err := good.Safe(); err != nil {
		t.Fatal(err)
	}
	for _, e := range []Entry{
		{Name: "../../x", Repo: "owner/repo", Path: "skills/x"},
		{Name: "x/y", Repo: "owner/repo", Path: "skills/x"},
		{Name: "x", Repo: "owner/repo", Path: "../../../victim"},
		{Name: "x", Repo: "owner/repo", Path: "skills/../../victim"},
		{Name: "x", Repo: "owner/repo", Path: "/etc"},
		{Name: "x", Repo: "owner/repo", Path: `skills\x`},
		{Name: "x", Repo: "owner/repo", Path: ""},
		{Name: "x", Repo: "../repo", Path: "x"},
	} {
		if e.Safe() == nil {
			t.Errorf("Safe accepts name %q, repo %q, path %q", e.Name, e.Repo, e.Path)
		}
	}
}

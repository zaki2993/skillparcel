package catalog

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/zaki2993/skillparcel/internal/github"
)

func TestFilterShowsCopiesOnce(t *testing.T) {
	c := Catalog{Entries: []Entry{
		{Name: "review", Repo: "small/copy", Description: "Review code.", Stars: 5, Installs: 1000},
		{Name: "review", Repo: "big/source", Description: "Review code.", Stars: 900, Installs: 10},
		{Name: "review", Repo: "other/own", Description: "Another text.", Stars: 1},
	}}
	got := c.Filter(Query{})
	if len(got) != 2 || got[0].Repo != "big/source" || got[0].Copies != 1 || got[1].Repo != "other/own" {
		t.Fatalf("Filter = %+v", got)
	}
	got = c.Filter(Query{Text: "small/copy"})
	if len(got) != 1 || got[0].Repo != "small/copy" || got[0].Copies != 1 {
		t.Fatalf("Filter(small/copy) = %+v", got)
	}
}

func TestSpreadLimitsOneRepository(t *testing.T) {
	var list []Entry
	for i := range 6 {
		list = append(list, Entry{Name: fmt.Sprintf("a%d", i), Repo: "o/a"})
	}
	for i := range 8 {
		list = append(list, Entry{Name: fmt.Sprintf("b%d", i), Repo: fmt.Sprintf("o/b%d", i)})
	}
	var names []string
	for _, e := range Spread(list) {
		names = append(names, e.Name)
	}
	want := "a0 a1 b0 b1 b2 b3 b4 b5 a2 a3 b6 b7 a4 a5"
	if got := strings.Join(names, " "); got != want {
		t.Fatalf("Spread = %s, want %s", got, want)
	}
	if list[2].Name != "a2" {
		t.Error("Spread changed its argument")
	}
}

func TestPopularOrder(t *testing.T) {
	c := Catalog{Entries: []Entry{
		{Name: "installs", Repo: "a/a", Stars: 20, Installs: 1000000},
		{Name: "both", Repo: "b/b", Stars: 10000, Installs: 100000},
		{Name: "stars", Repo: "c/c", Stars: 100000, Installs: 100},
	}}
	got := c.Filter(Query{})
	if got[0].Name != "both" || got[1].Name != "installs" || got[2].Name != "stars" {
		t.Fatalf("popular order = %+v", got)
	}
}

func TestLoadEmbedded(t *testing.T) {
	cat, err := Load()
	if err != nil {
		t.Fatalf("Load() failed: %v", err)
	}
	if len(cat.Entries) < 500 {
		t.Fatalf("Load() returned %d entries, want >= 500", len(cat.Entries))
	}
	seen := make(map[string]bool, len(cat.Entries))
	for i, e := range cat.Entries {
		if !ValidSkillName(e.Name) {
			t.Errorf("entry %d has invalid Name %q", i, e.Name)
		}
		if hasControlChar(e.Name) || hasControlChar(e.Path) || hasControlChar(e.Description) {
			t.Errorf("entry %d (%q) contains control characters", i, e.Name)
		}
		if _, ok := github.Parse(e.Repo); !ok {
			t.Errorf("entry %d (%q) has invalid Repo %q", i, e.Name, e.Repo)
		}
		if strings.TrimSpace(e.Path) == "" {
			t.Errorf("entry %d (%q) has empty Path", i, e.Name)
		}
		if e.Path != "." && IgnoredSkillPath(e.Path+"/SKILL.md") {
			t.Errorf("entry %d (%q) has ignored Path %q", i, e.Name, e.Path)
		}
		if strings.EqualFold(e.Name, "template-skill") {
			t.Errorf("entry %d has disallowed Name %q", i, e.Name)
		}
		if !strings.HasPrefix(e.GitHubURL, "https://github.com/") {
			t.Errorf("entry %d (%q) has invalid GitHubURL %q", i, e.Name, e.GitHubURL)
		}
		if strings.TrimSpace(e.Description) == "" {
			t.Errorf("entry %d (%q) has empty Description", i, e.Name)
		}
		if e.Stars < 0 || e.Installs < 0 {
			t.Errorf("entry %d (%q) has negative counts: stars=%d installs=%d", i, e.Name, e.Stars, e.Installs)
		}
		if len(e.Categories) == 0 {
			t.Errorf("entry %d (%q) has no categories", i, e.Name)
		}
		for _, c := range e.Categories {
			if !isValidCategory(c) {
				t.Errorf("entry %d (%q) has invalid category %q", i, e.Name, c)
			}
		}
		key := strings.ToLower(e.Repo) + "\x00" + e.Path
		if seen[key] {
			t.Errorf("duplicate entry key %s (%s)", e.Repo, e.Path)
		}
		seen[key] = true
	}
}

func TestClassify(t *testing.T) {
	tests := []struct {
		name, desc, repo string
		topics           []string
		want             []string
	}{
		{"react-best-practices", "Optimize React and Next.js rendering", "vercel-labs/agent-skills", nil, []string{"Frontend"}},
		{"postgres-tuning", "Tune PostgreSQL queries and migrations", "supabase/agent-skills", []string{"sql"}, []string{"Backend"}},
		{"playwright-e2e", "Write reliable e2e tests", "org/repo", nil, []string{"Testing"}},
		{"docker-deploy", "Automate Docker and Kubernetes CI/CD", "org/repo", nil, []string{"DevOps"}},
		{"ui-polish", "Improve typography and accessibility", "org/repo", nil, []string{"Design"}},
		{"owasp-audit", "Security audit for XSS and CSRF", "org/repo", nil, []string{"Security"}},
		{"design-audit", "Visual audit for typography and contrast", "org/repo", nil, []string{"Design"}},
		{"web-design-guidelines", "Review UI code for Web Interface Guidelines compliance", "org/repo", nil, []string{"Design"}},
		{"security-compliance", "Check regulatory compliance and security compliance controls", "org/repo", nil, []string{"Security"}},
		{"topic-not-overtagged", "Optimize React rendering", "org/ai-skills", []string{"ai", "security"}, []string{"Frontend"}},
		{"topic-fallback", "Helpful utilities", "org/repo", []string{"ai"}, []string{"AI"}},
		{"rag-evals", "Build RAG prompts with LLM embeddings", "org/repo", nil, []string{"Testing", "AI"}},
		{"openapi-docs", "Generate Markdown documentation and README files", "org/repo", nil, []string{"Docs"}},
		{"email-helper", "Maintain daily main tasks and detail lists", "org/repo", nil, []string{"General"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := Classify(tt.name, tt.desc, tt.repo, tt.topics)
			if !slices.Equal(got, tt.want) {
				t.Errorf("Classify() = %v, want %v", got, tt.want)
			}
			for _, c := range got {
				if !isValidCategory(c) {
					t.Errorf("invalid category %q", c)
				}
			}
		})
	}
}

func TestIgnoredSkillPath(t *testing.T) {
	tests := []struct {
		filePath string
		want     bool
	}{
		{"SKILL.md", false},
		{".claude/skills/ui-ux-pro-max/SKILL.md", false},
		{".agents/skills/hyperframes/SKILL.md", false},
		{".AGENT/skills/demo/SKILL.md", false},
		{".cursor/skills/demo/SKILL.md", false},
		{".codex/skills/demo/SKILL.md", false},
		{".opencode/skills/demo/SKILL.md", false},
		{".gemini/skills/demo/SKILL.md", false},
		{".pi/skills/demo/SKILL.md", false},
		{".automations/demo/SKILL.md", true},
		{".github/skills/demo/SKILL.md", true},
		{".vc/demo/SKILL.md", true},
		{"tests/foo/.claude/skills/bar/SKILL.md", true},
		{"fixtures/demo/SKILL.md", true},
		{"testdata/demo/SKILL.md", true},
		{"__tests__/demo/SKILL.md", true},
		{"test/demo/SKILL.md", true},
		{"skills/tests/SKILL.md", false},
		{"skills/template-skill/SKILL.md", true},
		{"skills/TEMPLATE-SKILL/SKILL.md", true},
	}
	for _, tt := range tests {
		if got := IgnoredSkillPath(tt.filePath); got != tt.want {
			t.Errorf("IgnoredSkillPath(%q) = %v, want %v", tt.filePath, got, tt.want)
		}
	}
}

func TestValidSkillName(t *testing.T) {
	for _, valid := range []string{"a", "pdf", "react-best-practices", "skill-2", strings.Repeat("a", 64)} {
		if !ValidSkillName(valid) {
			t.Errorf("ValidSkillName(%q) = false, want true", valid)
		}
	}
	for _, invalid := range []string{"", "Nia", "bad_name", "bad--name", "-leading", "trailing-", "has space", strings.Repeat("a", 65)} {
		if ValidSkillName(invalid) {
			t.Errorf("ValidSkillName(%q) = true, want false", invalid)
		}
	}
}

func TestCleanDescription(t *testing.T) {
	got := CleanDescription("  Hello\x00\tworld\r\n\n  from\x1b   Skillparcel.  ")
	if got != "Hello world from Skillparcel." {
		t.Errorf("CleanDescription = %q", got)
	}

	gotBidi := CleanDescription("Safe\u202eText\u200dHere\u200f!\u061c")
	if gotBidi != "SafeTextHere!" {
		t.Errorf("CleanDescription bidi = %q, want %q", gotBidi, "SafeTextHere!")
	}

	long := strings.Repeat("word ", 140)
	trunc := CleanDescription(long)
	if n := utf8.RuneCountInString(trunc); n > maxDescRunes {
		t.Errorf("truncated length = %d runes, want <= %d", n, maxDescRunes)
	}
	if !strings.HasSuffix(trunc, "…") {
		t.Errorf("truncated string missing ellipsis: %q", trunc)
	}
	if strings.Contains(trunc, "wor…") {
		t.Errorf("truncated mid-word: %q", trunc)
	}

	oneWord := strings.Repeat("a", 700)
	truncOne := CleanDescription(oneWord)
	if n := utf8.RuneCountInString(truncOne); n > maxDescRunes {
		t.Errorf("single-word truncated length = %d runes, want <= %d", n, maxDescRunes)
	}
}

func TestFilterAndSort(t *testing.T) {
	cat := Catalog{
		Entries: []Entry{
			{Name: "zeta", Repo: "o/r", Path: "skills/zeta", Description: "React state", Stars: 100, Installs: 500, Categories: []string{"Frontend"}},
			{Name: "alpha", Repo: "o/r", Path: "skills/alpha", Description: "React forms", Stars: 100, Installs: 500, Categories: []string{"Frontend"}},
			{Name: "beta", Repo: "o/r", Path: "skills/beta", Description: "Postgres SQL", Stars: 200, Installs: 100, Categories: []string{"Backend"}},
			{Name: "gamma", Repo: "o/r", Path: "skills/gamma", Description: "React testing with vitest", Stars: 150, Installs: 900, Categories: []string{"Frontend", "Testing"}},
		},
	}

	gotStars := names(cat.Filter(Query{Sort: SortStars}))
	if want := "beta gamma alpha zeta"; gotStars != want {
		t.Errorf("SortStars = %q, want %q", gotStars, want)
	}

	gotInstalls := names(cat.Filter(Query{Sort: SortInstalls}))
	if want := "gamma alpha zeta beta"; gotInstalls != want {
		t.Errorf("SortInstalls = %q, want %q", gotInstalls, want)
	}

	gotName := names(cat.Filter(Query{Sort: SortName}))
	if want := "alpha beta gamma zeta"; gotName != want {
		t.Errorf("SortName = %q, want %q", gotName, want)
	}

	gotCat := names(cat.Filter(Query{Category: "frontend", Text: "react", Sort: SortName}))
	if want := "alpha gamma zeta"; gotCat != want {
		t.Errorf("Category+Text = %q, want %q", gotCat, want)
	}

	gotMulti := names(cat.Filter(Query{Category: "All", Text: "vitest react"}))
	if want := "gamma"; gotMulti != want {
		t.Errorf("multi-token = %q, want %q", gotMulti, want)
	}

	counts := cat.CategoryCounts()
	if counts["Frontend"] != 3 || counts["Backend"] != 1 || counts["Testing"] != 1 || counts["General"] != 0 {
		t.Errorf("CategoryCounts = %+v", counts)
	}
}

func TestGzipRoundTrip(t *testing.T) {
	in := Catalog{
		GeneratedAt: "2026-12-20T00:00:00Z",
		Entries: []Entry{
			{
				Name:        "demo",
				Repo:        "owner/repo",
				Path:        ".",
				GitHubURL:   "https://github.com/owner/repo",
				Description: "Demo skill",
				Stars:       42,
				Installs:    100,
				License:     "MIT",
				Official:    true,
				Categories:  []string{"General"},
			},
		},
	}
	data, err := EncodeGzip(in)
	if err != nil {
		t.Fatalf("EncodeGzip: %v", err)
	}
	out, err := ParseGzip(data)
	if err != nil {
		t.Fatalf("ParseGzip: %v", err)
	}
	if out.GeneratedAt != in.GeneratedAt || len(out.Entries) != 1 || out.Entries[0].Name != "demo" {
		t.Errorf("round-trip mismatch: got %+v, want %+v", out, in)
	}
}

func hasControlChar(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

func names(entries []Entry) string {
	out := make([]string, len(entries))
	for i, e := range entries {
		out[i] = e.Name
	}
	return strings.Join(out, " ")
}

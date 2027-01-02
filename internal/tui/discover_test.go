package tui

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/zaki2993/skillparcel/internal/agents"
	"github.com/zaki2993/skillparcel/internal/catalog"
	"github.com/zaki2993/skillparcel/internal/github"
	"github.com/zaki2993/skillparcel/internal/registry"
	"github.com/zaki2993/skillparcel/internal/store"
)

func sampleDiscoverCatalog() *catalog.Catalog {
	return &catalog.Catalog{
		Entries: []catalog.Entry{
			{
				Name:        "react-best-practices",
				Repo:        "vercel-labs/agent-skills",
				Path:        "skills/react-best-practices",
				GitHubURL:   "https://github.com/vercel-labs/agent-skills/tree/main/skills/react-best-practices",
				Description: "Optimize React and Next.js rendering performance and bundle size.",
				Stars:       25000,
				Installs:    500000,
				License:     "MIT",
				Official:    true,
				Categories:  []string{"Frontend"},
			},
			{
				Name:        "postgres-tuning",
				Repo:        "supabase/agent-skills",
				Path:        "skills/postgres-tuning",
				GitHubURL:   "https://github.com/supabase/agent-skills/tree/main/skills/postgres-tuning",
				Description: "Tune PostgreSQL queries, indexes, and schema migrations.",
				Stars:       42000,
				Installs:    400000,
				License:     "Apache-2.0",
				Official:    true,
				Categories:  []string{"Backend"},
			},
			{
				Name:        "alpha-css",
				Repo:        "acme/web-skills",
				Path:        "skills/alpha-css",
				GitHubURL:   "https://github.com/acme/web-skills/tree/main/skills/alpha-css",
				Description: "Clean CSS layout helpers for modern frontend apps.",
				Stars:       1500,
				Installs:    900000,
				Categories:  []string{"Frontend", "Design"},
			},
			{
				Name:        "docker-deploy",
				Repo:        "ops/infra-skills",
				Path:        "skills/docker-deploy",
				GitHubURL:   "https://github.com/ops/infra-skills/tree/main/skills/docker-deploy",
				Description: "Deploy containers reliably with Docker and Kubernetes.",
				Stars:       8000,
				Installs:    200000,
				Categories:  []string{"DevOps"},
			},
		},
	}
}

func assertBounds(t *testing.T, label string, content string, width, height int) {
	t.Helper()
	lines := strings.Split(content, "\n")
	if len(lines) > height {
		t.Errorf("%s (%dx%d): got %d lines, want <= %d", label, width, height, len(lines), height)
	}
	for i, line := range lines {
		if got := lipgloss.Width(line); got > width {
			t.Errorf("%s (%dx%d) line %d: width = %d, want <= %d\nline: %q", label, width, height, i+1, got, width, line)
		}
	}
}

func TestDiscoverLoadsEmbeddedCatalogPopular(t *testing.T) {
	m := NewModel(Options{InitialTab: TabDiscover})
	if len(m.discoverItems) <= 500 {
		t.Fatalf("embedded catalog loaded %d items, want > 500", len(m.discoverItems))
	}
	if m.discoverSort != catalog.SortPopular {
		t.Fatalf("default sort = %q, want %q", m.discoverSort, catalog.SortPopular)
	}
	m, _ = updateModel(m, keyPress('s', "s", 0))
	for i := 1; i < len(m.discoverItems); i++ {
		if m.discoverItems[i].Stars > m.discoverItems[i-1].Stars {
			t.Fatalf("items not sorted by stars desc at index %d: %d > %d",
				i, m.discoverItems[i].Stars, m.discoverItems[i-1].Stars)
		}
	}
}

func TestDiscoverCategoryToggle(t *testing.T) {
	m := NewModel(Options{
		InitialTab: TabDiscover,
		Catalog:    sampleDiscoverCatalog(),
	})
	if m.activeDiscoverCategory() != "All" || len(m.discoverItems) != 4 {
		t.Fatalf("initial category=%q items=%d, want All/4", m.activeDiscoverCategory(), len(m.discoverItems))
	}

	// Cycle right with ArrowRight -> Frontend.
	m, _ = updateModel(m, keyPress(tea.KeyRight, "", 0))
	if m.activeDiscoverCategory() != "Frontend" {
		t.Fatalf("after right, category=%q, want Frontend", m.activeDiscoverCategory())
	}
	if len(m.discoverItems) != 2 {
		t.Fatalf("Frontend items = %d, want 2", len(m.discoverItems))
	}
	for _, item := range m.discoverItems {
		if !slices.Contains(item.Categories, "Frontend") {
			t.Errorf("non-Frontend item shown: %+v", item)
		}
	}

	// Cycle right with 'l' -> Backend.
	m, _ = updateModel(m, keyPress('l', "l", 0))
	if m.activeDiscoverCategory() != "Backend" || len(m.discoverItems) != 1 {
		t.Fatalf("after l, category=%q items=%d, want Backend/1", m.activeDiscoverCategory(), len(m.discoverItems))
	}

	// Cycle left with 'h' -> Frontend, ArrowLeft -> All.
	m, _ = updateModel(m, keyPress('h', "h", 0))
	if m.activeDiscoverCategory() != "Frontend" {
		t.Fatalf("after h, category=%q, want Frontend", m.activeDiscoverCategory())
	}
	m, _ = updateModel(m, keyPress(tea.KeyLeft, "", 0))
	if m.activeDiscoverCategory() != "All" || len(m.discoverItems) != 4 {
		t.Fatalf("after left, category=%q items=%d, want All/4", m.activeDiscoverCategory(), len(m.discoverItems))
	}

	// Wrap backward with '[' -> General, forward with ']' -> All.
	m, _ = updateModel(m, keyPress('[', "[", 0))
	if m.activeDiscoverCategory() != "General" {
		t.Fatalf("after [, category=%q, want General", m.activeDiscoverCategory())
	}
	m, _ = updateModel(m, keyPress(']', "]", 0))
	if m.activeDiscoverCategory() != "All" {
		t.Fatalf("after ], category=%q, want All", m.activeDiscoverCategory())
	}
}

func TestDiscoverSortToggle(t *testing.T) {
	m := NewModel(Options{
		InitialTab: TabDiscover,
		Catalog:    sampleDiscoverCatalog(),
	})

	// Default popular: postgres-tuning first.
	if m.discoverItems[0].Name != "postgres-tuning" {
		t.Fatalf("stars sort first = %q, want postgres-tuning", m.discoverItems[0].Name)
	}

	// Toggle -> Stars, then Installs desc: alpha-css (900k) first.
	m, _ = updateModel(m, keyPress('s', "s", 0))
	m, _ = updateModel(m, keyPress('s', "s", 0))
	if m.discoverSort != catalog.SortInstalls || m.discoverItems[0].Name != "alpha-css" {
		t.Fatalf("installs sort: mode=%q first=%q, want installs/alpha-css", m.discoverSort, m.discoverItems[0].Name)
	}

	// Toggle -> Name asc: alpha-css, docker-deploy, postgres-tuning, react-best-practices.
	m, _ = updateModel(m, keyPress('s', "s", 0))
	if m.discoverSort != catalog.SortName || m.discoverItems[0].Name != "alpha-css" || m.discoverItems[1].Name != "docker-deploy" {
		t.Fatalf("name sort: mode=%q order=%q,%q", m.discoverSort, m.discoverItems[0].Name, m.discoverItems[1].Name)
	}

	// Toggle -> back to popular.
	m, _ = updateModel(m, keyPress('s', "s", 0))
	if m.discoverSort != catalog.SortPopular || m.discoverItems[0].Name != "postgres-tuning" {
		t.Fatalf("wrapped popular sort: mode=%q first=%q, want popular/postgres-tuning", m.discoverSort, m.discoverItems[0].Name)
	}
}

func TestDiscoverSearchFocusTypingAndEsc(t *testing.T) {
	m := NewModel(Options{
		InitialTab: TabDiscover,
		Catalog:    sampleDiscoverCatalog(),
		SearchFn: func(context.Context, string, int) ([]registry.Result, error) {
			return nil, nil
		},
	})

	// Focus search with '/'.
	m, _ = updateModel(m, keyPress('/', "/", 0))
	if !m.searchFocused {
		t.Fatal("searchFocused = false after '/'")
	}

	// Typing q, 1, 2, 3, s, h, l, space must go into search input and NOT quit or switch tabs.
	for _, r := range "q123shl " {
		var cmd tea.Cmd
		m, cmd = updateModel(m, keyPress(r, string(r), 0))
		if m.tab != TabDiscover {
			t.Fatalf("typing %q switched tab to %v", r, m.tab)
		}
		if cmd != nil {
			if _, isQuit := cmd().(tea.QuitMsg); isQuit {
				t.Fatalf("typing %q unexpectedly quit", r)
			}
		}
	}
	if got := m.searchInput.Value(); got != "q123shl " {
		t.Fatalf("search value = %q, want %q", got, "q123shl ")
	}

	// Ctrl+C still quits while search is focused.
	_, quitCmd := updateModel(m, keyPress('c', "", tea.ModCtrl))
	if quitCmd == nil {
		t.Fatal("ctrl+c in search returned nil cmd")
	}
	if _, ok := quitCmd().(tea.QuitMsg); !ok {
		t.Fatalf("ctrl+c in search returned %T, want tea.QuitMsg", quitCmd())
	}

	// Clear input and type "react".
	m.searchInput.SetValue("")
	m = typeText(m, "react")
	if len(m.discoverItems) != 1 || m.discoverItems[0].Name != "react-best-practices" {
		t.Fatalf("after typing react, got %d items: %+v", len(m.discoverItems), m.discoverItems)
	}

	// First Esc exits search input and keeps query active.
	m, _ = updateModel(m, keyPress(tea.KeyEsc, "", 0))
	if m.searchFocused {
		t.Fatal("expected searchFocused=false after Esc")
	}
	if m.searchInput.Value() != "react" || len(m.discoverItems) != 1 {
		t.Fatalf("expected filter kept after first Esc: val=%q len=%d", m.searchInput.Value(), len(m.discoverItems))
	}

	// Second Esc (in list) clears query and restores all catalog items.
	m, _ = updateModel(m, keyPress(tea.KeyEsc, "", 0))
	if m.searchInput.Value() != "" || len(m.discoverItems) != 4 {
		t.Fatalf("expected filter cleared after second Esc: val=%q len=%d", m.searchInput.Value(), len(m.discoverItems))
	}

	// Enter and Down also blur search keeping query.
	m, _ = updateModel(m, keyPress('/', "/", 0))
	m = typeText(m, "docker")
	m, _ = updateModel(m, keyPress(tea.KeyEnter, "", 0))
	if m.searchFocused || m.searchInput.Value() != "docker" {
		t.Fatalf("after Enter in search: focused=%v val=%q", m.searchFocused, m.searchInput.Value())
	}
	m, _ = updateModel(m, keyPress('/', "/", 0))
	m, _ = updateModel(m, keyPress(tea.KeyDown, "", 0))
	if m.searchFocused || m.searchInput.Value() != "docker" {
		t.Fatalf("after Down in search: focused=%v val=%q", m.searchFocused, m.searchInput.Value())
	}
}

func TestDiscoverMultiSelectPersistenceAndEnterFeedback(t *testing.T) {
	m := NewModel(Options{
		InitialTab: TabDiscover,
		Catalog:    sampleDiscoverCatalog(),
		SearchFn: func(context.Context, string, int) ([]registry.Result, error) {
			return nil, nil
		},
	})

	// Enter on focused item with no agents selected warns without downloading.
	m, _ = updateModel(m, keyPress(tea.KeyEnter, "", 0))
	if m.status != "No agents selected. Press 3 to choose agents first." {
		t.Fatalf("unexpected enter status with no agents: %q", m.status)
	}

	// Select postgres-tuning (index 0) with Space.
	m, _ = updateModel(m, keyPress(tea.KeySpace, " ", 0))
	// Move down to react-best-practices (index 1) and select with 'x'.
	m, _ = updateModel(m, keyPress('j', "j", 0))
	m, _ = updateModel(m, keyPress('x', "x", 0))
	if m.checkedCount() != 2 {
		t.Fatalf("checkedCount = %d, want 2", m.checkedCount())
	}

	// Switch category and search — checked keys must persist.
	m, _ = updateModel(m, keyPress(tea.KeyRight, "", 0)) // Frontend
	if m.checkedCount() != 2 {
		t.Fatalf("checkedCount after category switch = %d, want 2", m.checkedCount())
	}
	m, _ = updateModel(m, keyPress('/', "/", 0))
	m = typeText(m, "docker")
	m, _ = updateModel(m, keyPress(tea.KeyEsc, "", 0))
	if m.checkedCount() != 2 {
		t.Fatalf("checkedCount after search = %d, want 2", m.checkedCount())
	}

	// Enter with no agents selected keeps selection and prompts user to choose agents.
	m, _ = updateModel(m, keyPress(tea.KeyEnter, "", 0))
	if m.status != "No agents selected. Press 3 to choose agents first." {
		t.Fatalf("unexpected enter status for multi-select with no agents: %q", m.status)
	}

	// Clear search and switch back to All — postgres-tuning still checked.
	m, _ = updateModel(m, keyPress(tea.KeyEsc, "", 0))
	m, _ = updateModel(m, keyPress(tea.KeyLeft, "", 0))
	if !m.discoverChecked[catalogKey("supabase/agent-skills", "skills/postgres-tuning")] {
		t.Fatal("expected postgres-tuning to remain checked")
	}
	// Toggle off.
	m, _ = updateModel(m, keyPress(tea.KeySpace, " ", 0))
	if m.checkedCount() != 1 {
		t.Fatalf("checkedCount after uncheck = %d, want 1", m.checkedCount())
	}
}

func TestDiscoverLiveSearchDedupStaleAndCachedLookup(t *testing.T) {
	var lookupCalls atomic.Int32
	m := NewModel(Options{
		InitialTab:     TabDiscover,
		Catalog:        sampleDiscoverCatalog(),
		SearchDebounce: -1,
		SearchFn: func(_ context.Context, query string, _ int) ([]registry.Result, error) {
			return []registry.Result{
				// Duplicate of catalog entry (should be deduplicated).
				{Source: "vercel-labs/agent-skills", SkillID: "react-best-practices", Name: "react-best-practices", Installs: 500000},
				// Unlisted live result.
				{Source: "community/react-tools", SkillID: "react-query-pro", Name: "react-query-pro", Installs: 4200},
			}, nil
		},
		LookupFn: func(_ context.Context, source, skillID string) (registry.Detail, error) {
			lookupCalls.Add(1)
			return registry.Detail{
				Name:        "react-query-pro",
				Repo:        source,
				Path:        "skills/react-query-pro",
				GitHubURL:   "https://github.com/community/react-tools/tree/main/skills/react-query-pro",
				Description: "TanStack Query patterns and caching strategies.",
				Stars:       1350,
				License:     "MIT",
				Categories:  []string{"Frontend"},
			}, nil
		},
	})
	m, _ = updateModel(m, tea.WindowSizeMsg{Width: 120, Height: 30})

	// Focus search and type "react".
	m, _ = updateModel(m, keyPress('/', "/", 0))
	var searchCmd tea.Cmd
	for _, r := range "react" {
		m, searchCmd = updateModel(m, keyPress(r, string(r), 0))
	}
	if searchCmd == nil {
		t.Fatal("expected live search command")
	}

	// Send a stale result from an earlier sequence — must be ignored.
	m, _ = updateModel(m, discoverSearchResultMsg{
		seq:   m.discoverSearchSeq - 1,
		query: "reac",
		results: []registry.Result{
			{Source: "stale/repo", SkillID: "stale-skill", Name: "stale-skill", Installs: 99},
		},
	})
	if len(m.discoverItems) != 1 {
		t.Fatalf("stale result was applied: got %d items", len(m.discoverItems))
	}

	// Execute real search cmd.
	liveMsg := searchCmd()
	if batch, ok := liveMsg.(tea.BatchMsg); ok {
		for _, sub := range batch {
			if sub == nil {
				continue
			}
			msg := sub()
			if res, ok := msg.(discoverSearchResultMsg); ok {
				m, _ = updateModel(m, res)
			}
		}
	} else {
		m, _ = updateModel(m, liveMsg)
	}

	if len(m.discoverItems) != 2 {
		t.Fatalf("after live search, got %d items (want 1 catalog + 1 live): %+v", len(m.discoverItems), m.discoverItems)
	}
	if m.discoverItems[1].Origin != "live" || m.discoverItems[1].Enriched {
		t.Fatalf("unexpected live item state: %+v", m.discoverItems[1])
	}
	if m.discoverLiveCount != 1 {
		t.Fatalf("discoverLiveCount = %d, want 1", m.discoverLiveCount)
	}

	// Leave search and move down to focus the live result -> triggers LookupFn.
	m, _ = updateModel(m, keyPress(tea.KeyEsc, "", 0))
	var lookupCmd tea.Cmd
	m, lookupCmd = updateModel(m, keyPress(tea.KeyDown, "", 0))
	if lookupCmd == nil {
		t.Fatal("expected LookupFn cmd when focusing unenriched live item")
	}

	// View while loading shows loading details.
	loadingView := m.View().Content
	if !strings.Contains(loadingView, "Loading GitHub details") {
		t.Error("expected inspector to show 'Loading GitHub details' while lookup is in flight")
	}

	// Deliver lookup result.
	m, _ = updateModel(m, lookupCmd())
	if lookupCalls.Load() != 1 {
		t.Fatalf("lookupCalls = %d, want 1", lookupCalls.Load())
	}
	enriched := m.discoverItems[1]
	if !enriched.Enriched || enriched.Stars != 1350 || !strings.Contains(enriched.Description, "TanStack Query") {
		t.Fatalf("live item not enriched: %+v", enriched)
	}

	// View contains OSC-8 hyperlink for validated GitHub URL.
	view := m.View().Content
	wantOSC := "\x1b]8;;https://github.com/community/react-tools/tree/main/skills/react-query-pro\x1b\\"
	if !strings.Contains(view, wantOSC) {
		t.Errorf("inspector missing OSC-8 hyperlink %q", wantOSC)
	}

	// Move away, clear/re-search, focus again -> served from cache, NO second LookupFn call.
	m, _ = updateModel(m, keyPress(tea.KeyUp, "", 0))
	m, _ = updateModel(m, keyPress(tea.KeyDown, "", 0))
	if lookupCalls.Load() != 1 {
		t.Fatalf("expected cached lookup (1 call), got %d calls", lookupCalls.Load())
	}

	// Rebuild from live raw applies cached detail immediately.
	m.rebuildDiscoverItems()
	if !m.discoverItems[1].Enriched || m.discoverItems[1].Stars != 1350 {
		t.Fatalf("expected rebuilt live item enriched from cache: %+v", m.discoverItems[1])
	}
}

func TestDiscoverSearchDebounceTick(t *testing.T) {
	var called atomic.Int32
	m := NewModel(Options{
		InitialTab:     TabDiscover,
		Catalog:        sampleDiscoverCatalog(),
		SearchDebounce: 15 * time.Millisecond,
		SearchFn: func(_ context.Context, _ string, _ int) ([]registry.Result, error) {
			called.Add(1)
			return nil, nil
		},
	})
	m, _ = updateModel(m, keyPress('/', "/", 0))
	m.searchInput.SetValue("g")
	var cmd tea.Cmd
	m, cmd = updateModel(m, keyPress('o', "o", 0))
	if cmd == nil {
		t.Fatal("expected debounced tick command")
	}
	if called.Load() != 0 {
		t.Fatal("SearchFn should not run before debounce tick fires")
	}
	// Fire stale tick -> ignored.
	_, staleCmd := updateModel(m, discoverSearchTickMsg{seq: m.discoverSearchSeq - 1, query: "g"})
	if staleCmd != nil {
		t.Fatal("stale tick should return nil cmd")
	}
	// Fire matching tick -> returns search cmd.
	_, realCmd := updateModel(m, discoverSearchTickMsg{seq: m.discoverSearchSeq, query: "go"})
	if realCmd == nil {
		t.Fatal("matching tick should return search cmd")
	}
	realCmd()
	if called.Load() != 1 {
		t.Fatalf("called = %d, want 1", called.Load())
	}
}

func TestDiscoverSearchEnterFlushCacheCancelAndImmediateLookup(t *testing.T) {
	var searchCalls, lookupCalls atomic.Int32
	var canceledSeen atomic.Bool

	m := NewModel(Options{
		InitialTab:     TabDiscover,
		Catalog:        &catalog.Catalog{},
		SearchDebounce: 100 * time.Millisecond,
		SearchFn: func(ctx context.Context, query string, _ int) ([]registry.Result, error) {
			if ctx.Err() != nil {
				canceledSeen.Store(true)
				return nil, ctx.Err()
			}
			searchCalls.Add(1)
			return []registry.Result{
				{Source: "org/tools", SkillID: query + "-skill", Name: query + "-skill", Installs: 50},
			}, nil
		},
		LookupFn: func(_ context.Context, source, skillID string) (registry.Detail, error) {
			lookupCalls.Add(1)
			return registry.Detail{
				Name:        skillID,
				Repo:        source,
				Path:        "skills/" + skillID,
				GitHubURL:   "https://github.com/" + source + "/tree/main/skills/" + skillID,
				Description: "Fast lookup.",
				Stars:       99,
			}, nil
		},
	})

	// Type "go" -> debounced, then press Enter to flush immediately.
	m, _ = updateModel(m, keyPress('/', "/", 0))
	m.searchInput.SetValue("g")
	m, _ = updateModel(m, keyPress('o', "o", 0))
	staleSeq := m.discoverSearchSeq
	var enterCmd tea.Cmd
	m, enterCmd = updateModel(m, keyPress(tea.KeyEnter, "", 0))
	if enterCmd == nil {
		t.Fatal("expected Enter to flush pending search immediately")
	}
	// Stale tick must now be ignored.
	if _, staleCmd := updateModel(m, discoverSearchTickMsg{seq: staleSeq, query: "go"}); staleCmd != nil {
		t.Fatal("stale tick after Enter flush should be ignored")
	}

	// Execute flushed search cmd and deliver its discoverSearchResultMsg.
	var searchMsg tea.Msg
	rawMsg := enterCmd()
	if batch, ok := rawMsg.(tea.BatchMsg); ok {
		for _, c := range batch {
			if c == nil {
				continue
			}
			if res, ok := c().(discoverSearchResultMsg); ok {
				searchMsg = res
			}
		}
	} else {
		searchMsg = rawMsg
	}
	if searchCalls.Load() != 1 {
		t.Fatalf("searchCalls = %d, want 1", searchCalls.Load())
	}

	// Delivering search results must trigger focused LookupFn immediately (no tick).
	var lookupCmd tea.Cmd
	m, lookupCmd = updateModel(m, searchMsg)
	if lookupCmd == nil {
		t.Fatal("expected immediate lookup cmd when search results arrive")
	}
	lookupRes := lookupCmd()
	if _, ok := lookupRes.(discoverLookupResultMsg); !ok {
		t.Fatalf("expected discoverLookupResultMsg immediately, got %T", lookupRes)
	}
	m, _ = updateModel(m, lookupRes)
	if lookupCalls.Load() != 1 {
		t.Fatalf("lookupCalls = %d, want 1", lookupCalls.Load())
	}

	// Start a second search ("gox"), then immediately backspace back to "go".
	// The in-flight "gox" context must be canceled and "go" must hit searchCache.
	m, _ = updateModel(m, keyPress('/', "/", 0))
	m.searchInput.SetValue("go")
	m, _ = updateModel(m, keyPress('x', "x", 0))
	var flushCmd2 tea.Cmd
	m, flushCmd2 = updateModel(m, keyPress(tea.KeyEnter, "", 0))
	if flushCmd2 == nil {
		t.Fatal("expected second flushed search")
	}
	m, _ = updateModel(m, keyPress('/', "/", 0))
	m.searchInput.SetValue("gox")
	m, _ = updateModel(m, keyPress(tea.KeyBackspace, "", 0)) // back to "go" -> cached!
	if batch, ok := flushCmd2().(tea.BatchMsg); ok {
		for _, c := range batch {
			if c != nil {
				c()
			}
		}
	}
	if !canceledSeen.Load() {
		t.Fatal("expected superseded search context to be canceled")
	}
	if m.discoverSearching {
		t.Fatal("cached query should resolve immediately without discoverSearching")
	}
	if len(m.discoverItems) != 1 || m.discoverItems[0].Name != "go-skill" {
		t.Fatalf("expected cached go-skill immediately, got %+v", m.discoverItems)
	}
	if searchCalls.Load() != 1 {
		t.Fatalf("cached query should not call SearchFn again, got %d", searchCalls.Load())
	}
}

func TestDiscoverLivePoolRefinementAndDiskCachePersistence(t *testing.T) {
	cacheDir := t.TempDir()
	var searchCalls atomic.Int32
	m := NewModel(Options{
		InitialTab:     TabDiscover,
		Catalog:        &catalog.Catalog{},
		CacheDir:       cacheDir,
		SearchDebounce: -1,
		SearchFn: func(_ context.Context, query string, _ int) ([]registry.Result, error) {
			searchCalls.Add(1)
			return []registry.Result{
				{Source: "t3dotgg/tstack", SkillID: "full-stop", Name: "full-stop", Installs: 2500},
				{Source: "t3dotgg/tstack", SkillID: "full-send", Name: "full-send", Installs: 2400},
				{Source: "other/repo", SkillID: "unrelated", Name: "unrelated", Installs: 100},
			}, nil
		},
		LookupFn: func(_ context.Context, source, skillID string) (registry.Detail, error) {
			return registry.Detail{
				Name:        skillID,
				Repo:        source,
				Path:        "skills/" + skillID,
				GitHubURL:   "https://github.com/" + source + "/tree/main/skills/" + skillID,
				Description: "Cached on disk.",
				Stars:       500,
			}, nil
		},
	})

	// Run initial search for "tsta" and enrich the focused skill.
	m, _ = updateModel(m, keyPress('/', "/", 0))
	m.searchInput.SetValue("tst")
	var cmd tea.Cmd
	m, cmd = updateModel(m, keyPress('a', "a", 0))
	if batch, ok := cmd().(tea.BatchMsg); ok {
		for _, c := range batch {
			if c == nil {
				continue
			}
			if res, ok := c().(discoverSearchResultMsg); ok {
				var lcmd tea.Cmd
				m, lcmd = updateModel(m, res)
				if lcmd != nil {
					m, _ = updateModel(m, lcmd())
				}
			}
		}
	}
	if searchCalls.Load() != 1 {
		t.Fatalf("searchCalls = %d, want 1", searchCalls.Load())
	}

	// Narrow query to "tstack" -> pool immediately keeps tstack results visible while searching.
	m.searchInput.SetValue("tstac")
	m.searchInput.CursorEnd()
	m, _ = updateModel(m, keyPress('k', "k", 0))
	if !m.discoverSearching {
		t.Fatal("expected background search to be in progress for uncached refinement")
	}
	if len(m.discoverItems) != 2 || m.discoverItems[0].Name != "full-stop" || m.discoverItems[1].Name != "full-send" {
		t.Fatalf("expected live pool to refine instantaneously to 2 tstack items, got %+v", m.discoverItems)
	}

	// New session with same CacheDir loads search and lookup caches from disk with 0 network calls.
	var secondSessionCalls atomic.Int32
	m2 := NewModel(Options{
		InitialTab:     TabDiscover,
		Catalog:        &catalog.Catalog{},
		CacheDir:       cacheDir,
		SearchDebounce: -1,
		SearchFn: func(_ context.Context, _ string, _ int) ([]registry.Result, error) {
			secondSessionCalls.Add(1)
			return nil, nil
		},
		LookupFn: func(_ context.Context, _, _ string) (registry.Detail, error) {
			secondSessionCalls.Add(1)
			return registry.Detail{}, nil
		},
	})
	m2, _ = updateModel(m2, keyPress('/', "/", 0))
	m2.searchInput.SetValue("tst")
	m2, _ = updateModel(m2, keyPress('a', "a", 0))
	if secondSessionCalls.Load() != 0 {
		t.Fatalf("expected 0 network calls from warm disk cache, got %d", secondSessionCalls.Load())
	}
	if len(m2.discoverItems) != 3 || !m2.discoverItems[0].Enriched || m2.discoverItems[0].Stars != 500 {
		t.Fatalf("expected enriched results restored from disk cache, got %+v", m2.discoverItems)
	}
}

func TestDiscoverPrefetchSameRepoSiblings(t *testing.T) {
	var metaCalls, treeCalls, rawCalls atomic.Int32
	ghSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/acme/pack":
			metaCalls.Add(1)
			w.Write([]byte(`{"owner":{"login":"acme"},"name":"pack","default_branch":"main","stargazers_count":888,"description":"Pack repo"}`))
		case "/repos/acme/pack/git/trees/HEAD":
			treeCalls.Add(1)
			w.Write([]byte(`{"tree":[
				{"path":"skills/one/SKILL.md","type":"blob"},
				{"path":"skills/two/SKILL.md","type":"blob"},
				{"path":"skills/three/SKILL.md","type":"blob"}
			]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer ghSrv.Close()

	rawSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rawCalls.Add(1)
		switch r.URL.Path {
		case "/acme/pack/HEAD/skills/one/SKILL.md", "/acme/pack/main/skills/one/SKILL.md":
			w.Write([]byte("---\nname: one\ndescription: Skill one.\n---\n"))
		case "/acme/pack/main/skills/two/SKILL.md":
			w.Write([]byte("---\nname: two\ndescription: Skill two.\n---\n"))
		case "/acme/pack/main/skills/three/SKILL.md":
			w.Write([]byte("---\nname: three\ndescription: Skill three.\n---\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer rawSrv.Close()

	oldBase, oldRaw := github.BaseURL, github.RawBaseURL
	github.BaseURL, github.RawBaseURL = ghSrv.URL, rawSrv.URL
	t.Cleanup(func() {
		github.BaseURL, github.RawBaseURL = oldBase, oldRaw
	})

	m := NewModel(Options{
		InitialTab:     TabDiscover,
		Catalog:        &catalog.Catalog{},
		SearchDebounce: -1,
		LookupFn:       registry.Lookup,
	})
	m.discoverLiveRaw = []registry.Result{
		{Source: "acme/pack", SkillID: "one", Name: "one", Installs: 300},
		{Source: "acme/pack", SkillID: "two", Name: "two", Installs: 200},
		{Source: "acme/pack", SkillID: "three", Name: "three", Installs: 100},
	}
	m.rebuildDiscoverItems()

	// Lookup item 0 ("one") -> caches repo snapshot -> returns per-item sibling prefetch cmds.
	cmd := m.maybeLookupFocusedNow()
	if cmd == nil {
		t.Fatal("expected lookup cmd for item 0")
	}
	var prefetchCmd tea.Cmd
	m, prefetchCmd = updateModel(m, cmd())
	if prefetchCmd == nil {
		t.Fatal("expected sibling prefetch cmd after repo snapshot cached")
	}
	rawPrefetch := prefetchCmd()
	if batch, ok := rawPrefetch.(tea.BatchMsg); ok {
		for _, c := range batch {
			if c != nil {
				m, _ = updateModel(m, c())
			}
		}
	} else {
		m, _ = updateModel(m, rawPrefetch)
	}

	for i, wantDesc := range []string{"Skill one.", "Skill two.", "Skill three."} {
		if !m.discoverItems[i].Enriched || m.discoverItems[i].Description != wantDesc || m.discoverItems[i].Stars != 888 {
			t.Errorf("item[%d] not enriched by prefetch: %+v", i, m.discoverItems[i])
		}
	}
	if metaCalls.Load() != 1 || treeCalls.Load() != 1 {
		t.Fatalf("expected 1 meta and 1 tree API call for all 3 siblings, got meta=%d tree=%d", metaCalls.Load(), treeCalls.Load())
	}
	if rawCalls.Load() != 3 {
		t.Fatalf("expected 3 raw fetches total (one per skill), got %d", rawCalls.Load())
	}

	// If a focused sibling's prefetch misses, the handler immediately starts full LookupFn.
	var fullCalls atomic.Int32
	m2 := NewModel(Options{
		InitialTab:     TabDiscover,
		Catalog:        &catalog.Catalog{},
		SearchDebounce: -1,
		LookupFn: func(_ context.Context, source, skillID string) (registry.Detail, error) {
			fullCalls.Add(1)
			return registry.Detail{
				Name:        skillID,
				Repo:        source,
				Path:        "skills/folder-mismatch",
				GitHubURL:   "https://github.com/" + source + "/tree/main/skills/folder-mismatch",
				Description: "Loaded via full lookup fallback.",
				Stars:       42,
			}, nil
		},
	})
	m2.discoverLiveRaw = []registry.Result{
		{Source: "acme/pack", SkillID: "aliased-skill", Name: "aliased-skill", Installs: 100},
	}
	m2.rebuildDiscoverItems()
	k := m2.discoverItems[0].Key
	m2.lookupInFlight[k] = true

	var retryCmd tea.Cmd
	m2, retryCmd = updateModel(m2, discoverLookupResultMsg{
		key:      k,
		source:   "acme/pack",
		err:      errors.New("not prefetched"),
		prefetch: true,
	})
	if retryCmd == nil {
		t.Fatal("expected full lookup retry cmd when focused sibling prefetch fails")
	}
	m2, _ = updateModel(m2, retryCmd())
	if fullCalls.Load() != 1 || !m2.discoverItems[0].Enriched || m2.discoverItems[0].Description != "Loaded via full lookup fallback." {
		t.Fatalf("expected focused item enriched after prefetch miss, calls=%d item=%+v", fullCalls.Load(), m2.discoverItems[0])
	}
}

func TestDiscoverDiskCacheSafety(t *testing.T) {
	// Symlink cache file must be ignored.
	symDir := t.TempDir()
	target := filepath.Join(t.TempDir(), "real.json")
	now := time.Now()
	validJSON := `{"version":3,"registry_base_url":"https://skills.sh","github_base_url":"https://api.github.com","searches":{"go":{"results":[{"source":"a/b","skillId":"s","name":"s","installs":1}],"saved_at":"` + now.Format(time.RFC3339) + `"}}}`
	if err := os.WriteFile(target, []byte(validJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, filepath.Join(symDir, discoverDiskCacheFile)); err != nil {
		t.Fatal(err)
	}
	mSym := NewModel(Options{InitialTab: TabDiscover, Catalog: &catalog.Catalog{}, CacheDir: symDir})
	if len(mSym.searchCache) != 0 {
		t.Fatalf("expected symlinked disk cache to be ignored, got %+v", mSym.searchCache)
	}

	// Future timestamps and expired entries must be rejected; valid fresh entries load.
	tsDir := t.TempDir()
	future := now.Add(2 * time.Hour).Format(time.RFC3339)
	expired := now.Add(-2 * time.Hour).Format(time.RFC3339)
	fresh := now.Add(-1 * time.Minute).Format(time.RFC3339)
	tsJSON := `{"version":3,"registry_base_url":"https://skills.sh","github_base_url":"https://api.github.com","searches":{` +
		`"future":{"results":[{"source":"a/b","skillId":"f","name":"f","installs":1}],"saved_at":"` + future + `"},` +
		`"expired":{"results":[{"source":"a/b","skillId":"e","name":"e","installs":1}],"saved_at":"` + expired + `"},` +
		`"fresh":{"results":[{"source":"a/b","skillId":"ok","name":"ok","installs":1}],"saved_at":"` + fresh + `"}` +
		`}}`
	if err := os.WriteFile(filepath.Join(tsDir, discoverDiskCacheFile), []byte(tsJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	mTS := NewModel(Options{InitialTab: TabDiscover, Catalog: &catalog.Catalog{}, CacheDir: tsDir})
	if _, ok := mTS.searchCache["future"]; ok {
		t.Error("future SavedAt entry should not load")
	}
	if _, ok := mTS.searchCache["expired"]; ok {
		t.Error("expired entry should not load")
	}
	if _, ok := mTS.searchCache["fresh"]; !ok {
		t.Error("fresh entry should load")
	}

	// Corrupt JSON must be ignored without panicking.
	badDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(badDir, discoverDiskCacheFile), []byte("{corrupt"), 0o600); err != nil {
		t.Fatal(err)
	}
	mBad := NewModel(Options{InitialTab: TabDiscover, Catalog: &catalog.Catalog{}, CacheDir: badDir})
	if len(mBad.searchCache) != 0 {
		t.Fatalf("expected corrupt cache ignored, got %+v", mBad.searchCache)
	}
}

func TestDiscoverDirectRepoInput(t *testing.T) {
	for _, input := range []string{"acme/my-skills", "https://github.com/acme/my-skills"} {
		t.Run(input, func(t *testing.T) {
			var gotRepo github.Repo
			m := NewModel(Options{
				InitialTab:     TabDiscover,
				Catalog:        sampleDiscoverCatalog(),
				SearchDebounce: -1,
				RepoBrowseFn: func(_ context.Context, repo github.Repo) ([]DiscoverItem, error) {
					gotRepo = repo
					return []DiscoverItem{
						{
							Key:         repoKey(repo.String(), "skills/hello"),
							Name:        "hello-skill",
							Repo:        repo.String(),
							SkillID:     "hello-skill",
							Path:        "skills/hello",
							GitHubURL:   repo.Tree("main", "skills/hello"),
							Description: "A greeting skill from direct repo lookup.",
							Stars:       777,
							Categories:  []string{"General"},
							Origin:      "github",
							Enriched:    true,
						},
					}, nil
				},
			})
			m, _ = updateModel(m, tea.WindowSizeMsg{Width: 120, Height: 30})
			m.searchFocused = true
			m.searchInput.SetValue(input)
			cmd := m.onDiscoverQueryChanged()
			if cmd == nil {
				t.Fatal("expected RepoBrowseFn command")
			}
			m, _ = updateModel(m, cmd())
			if gotRepo.String() != "acme/my-skills" {
				t.Fatalf("RepoBrowseFn got %q, want acme/my-skills", gotRepo.String())
			}
			if len(m.discoverItems) != 1 || m.discoverItems[0].Name != "hello-skill" || m.discoverItems[0].Origin != "github" {
				t.Fatalf("unexpected repo items: %+v", m.discoverItems)
			}
			if !strings.Contains(m.View().Content, "hello-skill") {
				t.Error("view missing hello-skill from repo browse")
			}
		})
	}

	// Explicit GitHub URL error case shows warning cleanly without live-search fallback.
	m := NewModel(Options{
		InitialTab:     TabDiscover,
		Catalog:        sampleDiscoverCatalog(),
		SearchDebounce: -1,
		RepoBrowseFn: func(_ context.Context, _ github.Repo) ([]DiscoverItem, error) {
			return nil, errors.New("not found")
		},
	})
	m.searchInput.SetValue("https://github.com/missing/repo")
	cmd := m.onDiscoverQueryChanged()
	m, _ = updateModel(m, cmd())
	if !strings.Contains(m.status, "Cannot load missing/repo") {
		t.Fatalf("expected repo error status, got %q", m.status)
	}
}

func TestDiscoverDirectRepoIgnoresCategoryFilterAndNotesCap(t *testing.T) {
	m := NewModel(Options{
		InitialTab:     TabDiscover,
		Catalog:        sampleDiscoverCatalog(),
		SearchDebounce: -1,
		RepoBrowseFn: func(_ context.Context, repo github.Repo) ([]DiscoverItem, error) {
			items := make([]DiscoverItem, maxRepoBrowseSkills)
			for i := range items {
				items[i] = DiscoverItem{
					Key:         repoKey(repo.String(), "skills/be-"+string(rune('a'+i%26))),
					Name:        "backend-skill",
					Repo:        repo.String(),
					SkillID:     "backend-skill",
					Path:        "skills/backend-skill",
					GitHubURL:   repo.Tree("main", "skills/backend-skill"),
					Description: "Backend-only repo skill.",
					Categories:  []string{"Backend"},
					Origin:      "github",
					Enriched:    true,
				}
			}
			return items, nil
		},
	})
	m, _ = updateModel(m, tea.WindowSizeMsg{Width: 120, Height: 30})
	// Switch category chip to Frontend.
	m, _ = updateModel(m, keyPress(tea.KeyRight, "", 0))
	if m.activeDiscoverCategory() != "Frontend" {
		t.Fatalf("category = %q, want Frontend", m.activeDiscoverCategory())
	}

	m.searchInput.SetValue("acme/backend-pack")
	cmd := m.onDiscoverQueryChanged()
	m, _ = updateModel(m, cmd())
	if len(m.discoverItems) != maxRepoBrowseSkills {
		t.Fatalf("got %d items with Frontend active, want %d repo items", len(m.discoverItems), maxRepoBrowseSkills)
	}
	summary := m.renderDiscoverSummary(100)
	if !strings.Contains(summary, "acme/backend-pack") || strings.Contains(summary, "Frontend") {
		t.Fatalf("summary = %q, want acme/backend-pack instead of Frontend", summary)
	}
	if !strings.Contains(m.status, "Showing first 50 skills from acme/backend-pack.") {
		t.Fatalf("expected 50-skill cap status note, got %q", m.status)
	}
	chips := m.renderCategoryChips(100)
	if !strings.Contains(chips, "Repo: acme/backend-pack") || strings.Contains(chips, "Frontend") {
		t.Fatalf("chips = %q, want Repo: acme/backend-pack without category chips", chips)
	}
	// Left/Right category cycling is ignored while in repo mode.
	catIdxBefore := m.discoverCatIdx
	m, _ = updateModel(m, keyPress(tea.KeyLeft, "", 0))
	m, _ = updateModel(m, keyPress(tea.KeyRight, "", 0))
	m, _ = updateModel(m, keyPress('[', "[", 0))
	m, _ = updateModel(m, keyPress(']', "]", 0))
	if m.discoverCatIdx != catIdxBefore {
		t.Fatalf("discoverCatIdx changed in repo mode: got %d, want %d", m.discoverCatIdx, catIdxBefore)
	}
}

func TestDiscoverRepoModeSortsWithDiscoverSort(t *testing.T) {
	m := NewModel(Options{
		InitialTab:     TabDiscover,
		Catalog:        &catalog.Catalog{},
		SearchDebounce: -1,
		RepoBrowseFn: func(_ context.Context, repo github.Repo) ([]DiscoverItem, error) {
			return []DiscoverItem{
				{
					Key:      repoKey(repo.String(), "skills/zeta"),
					Name:     "zeta",
					Repo:     repo.String(),
					Path:     "skills/zeta",
					Stars:    100,
					Installs: 10,
					Origin:   "github",
					Enriched: true,
				},
				{
					Key:      repoKey(repo.String(), "skills/alpha"),
					Name:     "alpha",
					Repo:     repo.String(),
					Path:     "skills/alpha",
					Stars:    50,
					Installs: 900,
					Origin:   "github",
					Enriched: true,
				},
				{
					Key:      repoKey(repo.String(), "skills/beta"),
					Name:     "beta",
					Repo:     repo.String(),
					Path:     "skills/beta",
					Stars:    300,
					Installs: 20,
					Origin:   "github",
					Enriched: true,
				},
			}, nil
		},
	})
	m.searchInput.SetValue("acme/pack")
	cmd := m.onDiscoverQueryChanged()
	m, _ = updateModel(m, cmd())

	// Default popular: alpha, beta, zeta (installs x stars).
	if m.discoverItems[0].Name != "alpha" || m.discoverItems[1].Name != "beta" || m.discoverItems[2].Name != "zeta" {
		t.Fatalf("repo SortPopular order = %q,%q,%q", m.discoverItems[0].Name, m.discoverItems[1].Name, m.discoverItems[2].Name)
	}
	// Toggle -> SortStars: beta (300), zeta (100), alpha (50).
	m, _ = updateModel(m, keyPress('s', "s", 0))
	if m.discoverItems[0].Name != "beta" || m.discoverItems[1].Name != "zeta" || m.discoverItems[2].Name != "alpha" {
		t.Fatalf("repo SortStars order = %q,%q,%q", m.discoverItems[0].Name, m.discoverItems[1].Name, m.discoverItems[2].Name)
	}
	// Toggle -> SortInstalls: alpha (900), beta (20), zeta (10).
	m, _ = updateModel(m, keyPress('s', "s", 0))
	if m.discoverItems[0].Name != "alpha" || m.discoverItems[1].Name != "beta" || m.discoverItems[2].Name != "zeta" {
		t.Fatalf("repo SortInstalls order = %q,%q,%q", m.discoverItems[0].Name, m.discoverItems[1].Name, m.discoverItems[2].Name)
	}
	// Toggle -> SortName: alpha, beta, zeta.
	m, _ = updateModel(m, keyPress('s', "s", 0))
	if m.discoverItems[0].Name != "alpha" || m.discoverItems[1].Name != "beta" || m.discoverItems[2].Name != "zeta" {
		t.Fatalf("repo SortName order = %q,%q,%q", m.discoverItems[0].Name, m.discoverItems[1].Name, m.discoverItems[2].Name)
	}
}

func TestDiscoverShortSlashQueryFallsBackToLiveSearch(t *testing.T) {
	var searched atomic.Int32
	var gotQuery string
	m := NewModel(Options{
		InitialTab:     TabDiscover,
		Catalog:        sampleDiscoverCatalog(),
		SearchDebounce: -1,
		RepoBrowseFn: func(_ context.Context, _ github.Repo) ([]DiscoverItem, error) {
			return nil, github.ErrNotFound
		},
		SearchFn: func(_ context.Context, query string, _ int) ([]registry.Result, error) {
			searched.Add(1)
			gotQuery = query
			return []registry.Result{
				{Source: "design/kit", SkillID: "ui-ux-guide", Name: "ui-ux-guide", Installs: 900},
			}, nil
		},
	})
	m.searchInput.SetValue("ui/ux")
	repoCmd := m.onDiscoverQueryChanged()
	if repoCmd == nil {
		t.Fatal("expected initial repo browse cmd for ui/ux")
	}
	var fallbackCmd tea.Cmd
	m, fallbackCmd = updateModel(m, repoCmd())
	if fallbackCmd == nil {
		t.Fatal("expected live search fallback cmd after 404")
	}
	m, _ = updateModel(m, fallbackCmd())
	if searched.Load() != 1 || gotQuery != "ui/ux" {
		t.Fatalf("live search calls=%d query=%q, want 1 / ui/ux", searched.Load(), gotQuery)
	}
	if m.discoverRepoMode {
		t.Fatal("expected discoverRepoMode=false after fallback")
	}
	if len(m.discoverItems) != 1 || m.discoverItems[0].Name != "ui-ux-guide" || m.discoverItems[0].Origin != "live" {
		t.Fatalf("unexpected fallback items: %+v", m.discoverItems)
	}
	if strings.Contains(m.status, "Cannot load ui/ux") {
		t.Fatalf("unexpected repo error status after fallback: %q", m.status)
	}
}

func TestDiscoverNon404RepoErrorDoesNotFallBack(t *testing.T) {
	var searched atomic.Int32
	m := NewModel(Options{
		InitialTab:     TabDiscover,
		Catalog:        sampleDiscoverCatalog(),
		SearchDebounce: -1,
		RepoBrowseFn: func(_ context.Context, _ github.Repo) ([]DiscoverItem, error) {
			return nil, github.ErrRateLimited
		},
		SearchFn: func(_ context.Context, _ string, _ int) ([]registry.Result, error) {
			searched.Add(1)
			return nil, nil
		},
	})
	m.searchInput.SetValue("acme/rate-limited")
	repoCmd := m.onDiscoverQueryChanged()
	var nextCmd tea.Cmd
	m, nextCmd = updateModel(m, repoCmd())
	if nextCmd != nil {
		t.Fatal("expected nil cmd (no fallback) on rate limit error")
	}
	if searched.Load() != 0 {
		t.Fatalf("SearchFn called %d times on rate limit error, want 0", searched.Load())
	}
	if !strings.Contains(m.status, "Cannot load acme/rate-limited") {
		t.Fatalf("status = %q, want Cannot load acme/rate-limited", m.status)
	}
}

func TestDiscover404FallbackEmptyResultsKeepsRepoError(t *testing.T) {
	var searched atomic.Int32
	m := NewModel(Options{
		InitialTab:     TabDiscover,
		Catalog:        sampleDiscoverCatalog(),
		SearchDebounce: -1,
		RepoBrowseFn: func(_ context.Context, _ github.Repo) ([]DiscoverItem, error) {
			return nil, github.ErrNotFound
		},
		SearchFn: func(_ context.Context, _ string, _ int) ([]registry.Result, error) {
			searched.Add(1)
			return nil, nil
		},
	})
	m.searchInput.SetValue("acme/typo")
	repoCmd := m.onDiscoverQueryChanged()
	var fallbackCmd tea.Cmd
	m, fallbackCmd = updateModel(m, repoCmd())
	if fallbackCmd == nil {
		t.Fatal("expected live search fallback cmd on 404")
	}
	m, _ = updateModel(m, fallbackCmd())
	if searched.Load() != 1 {
		t.Fatalf("SearchFn calls = %d, want 1", searched.Load())
	}
	if len(m.discoverItems) != 0 {
		t.Fatalf("expected 0 items, got %+v", m.discoverItems)
	}
	if !strings.Contains(m.status, "Cannot load acme/typo") {
		t.Fatalf("status = %q, want Cannot load acme/typo", m.status)
	}
}

func TestDiscoverLiveSearchDedupsAgainstAllCatalogCategories(t *testing.T) {
	m := NewModel(Options{
		InitialTab:     TabDiscover,
		Catalog:        sampleDiscoverCatalog(),
		SearchDebounce: -1,
	})
	// Filter to Frontend so Backend skill "postgres-tuning" is hidden from catEntries.
	m, _ = updateModel(m, keyPress(tea.KeyRight, "", 0))
	if m.activeDiscoverCategory() != "Frontend" {
		t.Fatalf("category = %q, want Frontend", m.activeDiscoverCategory())
	}
	m.discoverLiveRaw = []registry.Result{
		// Hidden catalog entry (Backend).
		{Source: "supabase/agent-skills", SkillID: "postgres-tuning", Name: "postgres-tuning", Installs: 120000},
		// Truly new live result.
		{Source: "community/new", SkillID: "fresh-skill", Name: "fresh-skill", Installs: 500},
	}
	m.rebuildDiscoverItems()
	for _, it := range m.discoverItems {
		if it.Origin == "live" && it.Name == "postgres-tuning" {
			t.Fatalf("hidden catalog skill leaked as duplicate live item: %+v", it)
		}
	}
	if m.discoverLiveCount != 1 {
		t.Fatalf("discoverLiveCount = %d, want 1", m.discoverLiveCount)
	}
}

func TestDiscoverLookupDebounceAndRetryOnRefocus(t *testing.T) {
	var calls atomic.Int32
	shouldFail := true
	var lastKey string
	m := NewModel(Options{
		InitialTab:     TabDiscover,
		Catalog:        &catalog.Catalog{},
		SearchDebounce: 15 * time.Millisecond,
		LookupFn: func(_ context.Context, source, skillID string) (registry.Detail, error) {
			calls.Add(1)
			lastKey = liveKey(source, skillID)
			if shouldFail {
				return registry.Detail{}, errors.New("temporary failure")
			}
			return registry.Detail{
				Name:        skillID,
				Repo:        source,
				Path:        "skills/" + skillID,
				GitHubURL:   "https://github.com/" + source + "/tree/main/skills/" + skillID,
				Description: "Loaded after retry.",
				Stars:       42,
			}, nil
		},
	})
	m, _ = updateModel(m, tea.WindowSizeMsg{Width: 120, Height: 30})
	m.discoverLiveRaw = []registry.Result{
		{Source: "org/a", SkillID: "skill-a", Name: "skill-a", Installs: 100},
		{Source: "org/b", SkillID: "skill-b", Name: "skill-b", Installs: 90},
		{Source: "org/c", SkillID: "skill-c", Name: "skill-c", Installs: 80},
	}
	m.rebuildDiscoverItems()

	// Rapidly move cursor 0 -> 1 -> 2, tracking seqs.
	seq0 := m.discoverLookupSeq
	m, _ = updateModel(m, keyPress(tea.KeyDown, "", 0))
	seq1 := m.discoverLookupSeq
	m, _ = updateModel(m, keyPress(tea.KeyDown, "", 0))
	seq2 := m.discoverLookupSeq

	// Earlier ticks must be ignored.
	_, stale0 := updateModel(m, discoverLookupTickMsg{seq: seq0, key: liveKey("org/a", "skill-a")})
	_, stale1 := updateModel(m, discoverLookupTickMsg{seq: seq1, key: liveKey("org/b", "skill-b")})
	if stale0 != nil || stale1 != nil {
		t.Fatal("stale lookup ticks should be ignored")
	}
	if calls.Load() != 0 {
		t.Fatalf("expected 0 lookups before final tick, got %d", calls.Load())
	}

	// Final tick fires lookup for skill-c and fails.
	var lookupCmd tea.Cmd
	m, lookupCmd = updateModel(m, discoverLookupTickMsg{seq: seq2, key: liveKey("org/c", "skill-c")})
	if lookupCmd == nil {
		t.Fatal("expected lookup cmd for paused row skill-c")
	}
	m, _ = updateModel(m, lookupCmd())
	if calls.Load() != 1 || lastKey != liveKey("org/c", "skill-c") {
		t.Fatalf("calls=%d lastKey=%q, want 1 / skill-c", calls.Load(), lastKey)
	}
	if _, failed := m.lookupFailed[liveKey("org/c", "skill-c")]; !failed {
		t.Fatal("expected lookupFailed set while still focused on skill-c")
	}
	if !strings.Contains(m.View().Content, "Could not load GitHub details.") {
		t.Error("expected inspector to display failure message while focused")
	}

	// Move away -> clears lookupFailed for skill-c.
	m, _ = updateModel(m, keyPress(tea.KeyUp, "", 0))
	if _, failed := m.lookupFailed[liveKey("org/c", "skill-c")]; failed {
		t.Fatal("expected lookupFailed cleared after moving focus away from skill-c")
	}

	// Move back to skill-c -> retries and succeeds!
	shouldFail = false
	m, _ = updateModel(m, keyPress(tea.KeyDown, "", 0))
	seqRetry := m.discoverLookupSeq
	m, lookupCmd = updateModel(m, discoverLookupTickMsg{seq: seqRetry, key: liveKey("org/c", "skill-c")})
	if lookupCmd == nil {
		t.Fatal("expected retry lookup cmd after refocusing skill-c")
	}
	m, _ = updateModel(m, lookupCmd())
	if calls.Load() != 2 {
		t.Fatalf("calls = %d, want 2 after retry", calls.Load())
	}
	if !m.discoverItems[2].Enriched || m.discoverItems[2].Stars != 42 {
		t.Fatalf("expected skill-c enriched after retry: %+v", m.discoverItems[2])
	}
}

func TestDiscoverSharedAgentFolderDetection(t *testing.T) {
	home, cfgPath, statePath, all, dets, lookPath := testEnv(t)

	// Place postgres-tuning in ~/.agents/skills (shared folder read by Pi and OpenCode).
	sharedDir := filepath.Join(home, ".agents", "skills", "postgres-tuning")
	if err := os.MkdirAll(sharedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sharedDir, "SKILL.md"), []byte("---\nname: postgres-tuning\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Place react-best-practices in ~/.claude/skills (secondary folder read by OpenCode).
	claudeDir := filepath.Join(home, ".claude", "skills", "react-best-practices")
	if err := os.MkdirAll(claudeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(claudeDir, "SKILL.md"), []byte("---\nname: react-best-practices\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	m := NewModel(Options{
		Home:        home,
		ConfigPath:  cfgPath,
		StatePath:   statePath,
		Config:      store.Config{Agents: []string{"pi", "opencode"}},
		ConfigFound: true,
		AllAgents:   all,
		Detections:  dets,
		LookPath:    lookPath,
		Catalog:     sampleDiscoverCatalog(),
	})
	m, _ = updateModel(m, tea.WindowSizeMsg{Width: 130, Height: 34})

	// Cursor 0 = postgres-tuning: both Pi and OpenCode see it in ~/.agents/skills.
	view := m.View().Content
	if !strings.Contains(view, "✓ Installed for all 2 agents") {
		t.Errorf("expected all-installed summary for shared ~/.agents/skills:\n%s", view)
	}
	if !m.isAgentSkillInstalled("pi", "postgres-tuning") || !m.isAgentSkillInstalled("opencode", "postgres-tuning") {
		t.Errorf("expected Pi and OpenCode installed flags true")
	}

	// Cursor 1 = react-best-practices: OpenCode sees it in ~/.claude/skills; Pi does not.
	m, _ = updateModel(m, keyPress('j', "j", 0))
	view = m.View().Content
	if !strings.Contains(view, "Status (1/2 installed)") {
		t.Errorf("expected partial status summary (1/2 installed):\n%s", view)
	}
	if !strings.Contains(view, "○ Pi") {
		t.Errorf("expected Pi not installed for ~/.claude/skills skill:\n%s", view)
	}
	if !strings.Contains(view, "✓ OpenCode") {
		t.Errorf("expected OpenCode installed from ~/.claude/skills:\n%s", view)
	}
	if got := shortPath(home, m.agentSkillPath(m.allAgents[3], "react-best-practices")); got != "~/.claude/skills/react-best-practices" {
		t.Errorf("detected OpenCode path = %q, want ~/.claude/skills/react-best-practices", got)
	}
}

func TestControlCharSanitizationC1(t *testing.T) {
	dirty := "hello\u009b[31mworld\u009dfoo\u009cbar\u202ebaz"
	got := sanitizeOneLine(dirty)
	if strings.ContainsAny(got, "\u009b\u009d\u009c\u202e") {
		t.Fatalf("sanitizeOneLine kept C1/Cf controls: %q", got)
	}
	if got != "hello[31mworldfoobarbaz" {
		t.Fatalf("sanitizeOneLine = %q, want %q", got, "hello[31mworldfoobarbaz")
	}

	style := lipgloss.NewStyle()
	for _, bad := range []string{
		"https://github.com/acme/repo\u009b31m",
		"https://github.com/acme/repo\u009dfoo",
		"https://github.com/acme/repo\u009cbar",
		"https://github.com/acme/repo\u202efoo",
	} {
		if safeGitHubURL(bad) {
			t.Errorf("safeGitHubURL(%q) = true, want false", bad)
		}
		if out := osc8Link(bad, "display", style); strings.Contains(out, "\x1b]8;;") {
			t.Errorf("osc8Link(%q) unexpectedly emitted OSC-8: %q", bad, out)
		}
	}
}

func TestSetStatusClearsDiscoverStatusOwned(t *testing.T) {
	m := NewModel(Options{
		InitialTab:     TabDiscover,
		Catalog:        sampleDiscoverCatalog(),
		SearchDebounce: -1,
	})
	m.setDiscoverStatus("Temporary discover message", statusToneWarn)
	if !m.discoverStatusOwned {
		t.Fatal("expected discoverStatusOwned=true")
	}

	m.setStatus("✓ Saved 2 agents.", statusToneOk)
	if m.discoverStatusOwned {
		t.Fatal("expected setStatus to reset discoverStatusOwned=false")
	}

	// Clearing search triggers clearDiscoverStatus(), which must preserve the Agents message.
	m.searchInput.SetValue("react")
	m.onDiscoverQueryChanged()
	m.searchInput.SetValue("")
	m.onDiscoverQueryChanged()
	if m.status != "✓ Saved 2 agents." {
		t.Fatalf("status = %q, want Agents save message preserved", m.status)
	}
}

func TestDiscoverStacked80x24ShowsCompactAgents(t *testing.T) {
	home, cfgPath, statePath, all, dets, lookPath := testEnv(t)
	pgDir := filepath.Join(home, ".agents", "skills", "postgres-tuning")
	if err := os.MkdirAll(pgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pgDir, "SKILL.md"), []byte("---\nname: postgres-tuning\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	m := NewModel(Options{
		Home:        home,
		ConfigPath:  cfgPath,
		StatePath:   statePath,
		Config:      store.Config{Agents: []string{"codex", "claude"}},
		ConfigFound: true,
		State: store.State{
			Skills: []store.SkillRecord{
				{
					Name:   "postgres-tuning",
					Agents: []string{"codex"},
					Results: map[string]store.Result{
						"codex": {Installed: true, Path: pgDir},
					},
				},
			},
		},
		AllAgents:  all,
		Detections: dets,
		LookPath:   lookPath,
		Catalog:    sampleDiscoverCatalog(),
	})
	m, _ = updateModel(m, tea.WindowSizeMsg{Width: 80, Height: 24})
	view := m.View().Content
	assertBounds(t, "stacked-80x24-agents", view, 80, 24)
	if !strings.Contains(squeeze(view), "Agents ✓ Codex ○ Claude Code") {
		t.Errorf("expected compact per-agent status in 80x24 view:\n%s", view)
	}
}

func TestBrowseGitHubRepoOffline(t *testing.T) {
	origBase := github.BaseURL
	origRaw := github.RawBaseURL
	t.Cleanup(func() {
		github.BaseURL = origBase
		github.RawBaseURL = origRaw
	})

	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/acme/demo":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"owner":            map[string]string{"login": "acme"},
				"name":             "demo",
				"default_branch":   "main",
				"stargazers_count": 321,
				"description":      "Demo skills repo",
				"license":          map[string]string{"spdx_id": "MIT"},
				"topics":           []string{"frontend"},
			})
		case "/repos/acme/demo/git/trees/main":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"tree": []map[string]string{
					{"path": "skills/good/SKILL.md", "type": "blob"},
					{"path": "tests/fixture/SKILL.md", "type": "blob"},
				},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer apiSrv.Close()

	rawSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/acme/demo/main/skills/good/SKILL.md" {
			_, _ = w.Write([]byte("---\nname: good-skill\ndescription: Builds React components fast.\n---\n"))
			return
		}
		http.NotFound(w, r)
	}))
	defer rawSrv.Close()

	github.BaseURL = apiSrv.URL
	github.RawBaseURL = rawSrv.URL

	items, err := browseGitHubRepo(context.Background(), github.Repo{Owner: "acme", Name: "demo"})
	if err != nil {
		t.Fatalf("browseGitHubRepo failed: %v", err)
	}
	if len(items) != 1 {
		t.Fatalf("got %d items, want 1 (tests/fixture ignored)", len(items))
	}
	it := items[0]
	if it.Name != "good-skill" || it.Stars != 321 || it.License != "MIT" || it.Origin != "github" || !it.Enriched {
		t.Fatalf("unexpected item: %+v", it)
	}
	if !strings.Contains(it.Description, "React components") {
		t.Errorf("unexpected description: %q", it.Description)
	}
}

func TestDiscoverAgentStatusFromStateAndDisk(t *testing.T) {
	home, cfgPath, statePath, all, dets, lookPath := testEnv(t)

	// Create a disk skill in Claude Code's destination folder (~/.claude/skills/react-best-practices).
	var claudeDest string
	for _, a := range all {
		if a.Command == "claude" {
			claudeDest = agents.Destination(a, all)
		}
	}
	skillDir := filepath.Join(claudeDest, "react-best-practices")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("---\nname: react-best-practices\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	pgDir := filepath.Join(home, ".agents", "skills", "postgres-tuning")
	if err := os.MkdirAll(pgDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(pgDir, "SKILL.md"), []byte("---\nname: postgres-tuning\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	m := NewModel(Options{
		Home:        home,
		ConfigPath:  cfgPath,
		StatePath:   statePath,
		Config:      store.Config{Agents: []string{"codex", "claude"}},
		ConfigFound: true,
		State: store.State{
			Skills: []store.SkillRecord{
				{
					Name:   "postgres-tuning",
					Agents: []string{"codex"},
					Results: map[string]store.Result{
						"codex": {Installed: true, Path: pgDir},
					},
				},
			},
		},
		AllAgents:  all,
		Detections: dets,
		LookPath:   lookPath,
		Catalog:    sampleDiscoverCatalog(),
	})
	m, _ = updateModel(m, tea.WindowSizeMsg{Width: 130, Height: 34})

	// Cursor 0 = postgres-tuning: Codex installed (state), Claude not installed.
	view := m.View().Content
	if !strings.Contains(view, "✓ Codex") {
		t.Errorf("expected Codex installed in inspector:\n%s", view)
	}
	if !strings.Contains(view, "○ Claude Code") {
		t.Errorf("expected Claude Code not installed in inspector:\n%s", view)
	}

	// Cursor 1 = react-best-practices: Claude installed (disk), Codex not installed.
	m, _ = updateModel(m, keyPress('j', "j", 0))
	view = m.View().Content
	if !strings.Contains(view, "✓ Claude Code") {
		t.Errorf("expected Claude Code installed from disk:\n%s", view)
	}
	if !strings.Contains(view, "○ Codex") {
		t.Errorf("expected Codex not installed:\n%s", view)
	}
	if !strings.Contains(view, "✓") {
		t.Error("expected installed checkmark badge in list row")
	}

	// Unconfigured agents shows guidance message.
	emptyAgents := NewModel(Options{
		InitialTab: TabDiscover,
		Catalog:    sampleDiscoverCatalog(),
	})
	emptyAgents, _ = updateModel(emptyAgents, tea.WindowSizeMsg{Width: 130, Height: 34})
	if !strings.Contains(emptyAgents.View().Content, "No agents set. Press 3 to choose.") {
		t.Error("expected 'No agents set. Press 3 to choose.' in inspector")
	}
}

func TestOSC8Validation(t *testing.T) {
	style := lipgloss.NewStyle()
	valid := osc8Link("https://github.com/acme/repo/tree/main/skills/a", "github.com/acme/repo/...", style)
	if !strings.Contains(valid, "\x1b]8;;https://github.com/acme/repo/tree/main/skills/a\x1b\\") {
		t.Fatalf("expected OSC-8 hyperlink for valid URL, got %q", valid)
	}
	for _, bad := range []string{
		"http://github.com/acme/repo",
		"https://evil.example/acme/repo",
		"https://github.com/acme/repo\x1b[31m",
		"https://github.com/acme/repo\nfoo",
		"https://github.com/",
		"javascript:alert(1)",
	} {
		out := osc8Link(bad, "display", style)
		if strings.Contains(out, "\x1b]8;;") {
			t.Errorf("osc8Link(%q) unexpectedly emitted OSC-8: %q", bad, out)
		}
	}
}

func TestDiscoverLayoutBounds(t *testing.T) {
	sizes := []struct{ w, h int }{
		{40, 12},
		{80, 24},
		{100, 30},
		{140, 40},
	}

	home, cfgPath, statePath, all, dets, lookPath := testEnv(t)
	newBase := func() Model {
		return NewModel(Options{
			Home:        home,
			ConfigPath:  cfgPath,
			StatePath:   statePath,
			Config:      store.Config{Agents: []string{"codex", "claude"}},
			ConfigFound: true,
			AllAgents:   all,
			Detections:  dets,
			LookPath:    lookPath,
			Catalog:     sampleDiscoverCatalog(),
		})
	}

	for _, sz := range sizes {
		// List focused with OSC-8 link.
		m := newBase()
		m, _ = updateModel(m, tea.WindowSizeMsg{Width: sz.w, Height: sz.h})
		assertBounds(t, "list-focused", m.View().Content, sz.w, sz.h)

		// Search focused.
		m, _ = updateModel(m, keyPress('/', "/", 0))
		assertBounds(t, "search-focused", m.View().Content, sz.w, sz.h)

		// With live results.
		m = newBase()
		m.discoverLiveRaw = []registry.Result{
			{Source: "very-long-owner-name/extremely-long-repository-name", SkillID: "super-long-live-skill-name", Name: "super-long-live-skill-name", Installs: 12345},
		}
		m.rebuildDiscoverItems()
		m, _ = updateModel(m, tea.WindowSizeMsg{Width: sz.w, Height: sz.h})
		assertBounds(t, "live-results", m.View().Content, sz.w, sz.h)

		// Empty search results.
		m = newBase()
		m.searchInput.SetValue("zzzzzz-no-match")
		m.rebuildDiscoverItems()
		m, _ = updateModel(m, tea.WindowSizeMsg{Width: sz.w, Height: sz.h})
		assertBounds(t, "empty-results", m.View().Content, sz.w, sz.h)
	}
}

func TestDiscoverRowShowsRepoAndRespectsWidth(t *testing.T) {
	m := NewModel(Options{
		InitialTab: TabDiscover,
		Catalog:    sampleDiscoverCatalog(),
	})

	// Focused (idx 0: postgres-tuning from supabase/agent-skills) and unfocused (idx 1: react-best-practices from vercel-labs/agent-skills).
	for _, tc := range []struct {
		idx  int
		name string
		repo string
	}{
		{0, "postgres-tuning", "supabase/agent-skills"},
		{1, "react-best-practices", "vercel-labs/agent-skills"},
	} {
		row := m.renderDiscoverRow(tc.idx, 120)
		if got := lipgloss.Width(row); got > 120 {
			t.Fatalf("idx %d width 120: got width %d > 120: %q", tc.idx, got, row)
		}
		if !strings.Contains(row, tc.name) || !strings.Contains(row, tc.repo) {
			t.Errorf("idx %d width 120: expected %q and %q in row: %q", tc.idx, tc.name, tc.repo, row)
		}
	}

	// Ensure rendered row never exceeds width across narrow and wide sizes.
	for _, w := range []int{1, 5, 10, 20, 28, 44, 60, 80, 120, 160} {
		for idx := range m.discoverItems {
			row := m.renderDiscoverRow(idx, w)
			if got := lipgloss.Width(row); got > w {
				t.Errorf("idx %d width %d: got width %d > %d: %q", idx, w, got, w, row)
			}
		}
	}

	// Tight slack (< 10) omits repo label so skill name keeps priority.
	shortRow := m.renderDiscoverRow(0, 44)
	if strings.Contains(shortRow, "supabase/agent-skills") {
		t.Errorf("width 44 should omit repo when slack < 10: %q", shortRow)
	}
	if got := lipgloss.Width(shortRow); got > 44 {
		t.Errorf("width 44: got width %d > 44: %q", got, shortRow)
	}
}

func TestDiscoverRepoSelectAllToggle(t *testing.T) {
	m := NewModel(Options{
		InitialTab:     TabDiscover,
		Catalog:        sampleDiscoverCatalog(),
		SearchDebounce: -1,
		RepoBrowseFn: func(_ context.Context, repo github.Repo) ([]DiscoverItem, error) {
			return []DiscoverItem{
				{
					Key:      repoKey(repo.String(), "skills/one"),
					Name:     "skill-one",
					Repo:     repo.String(),
					Path:     "skills/one",
					Origin:   "github",
					Enriched: true,
				},
				{
					Key:      repoKey(repo.String(), "skills/two"),
					Name:     "skill-two",
					Repo:     repo.String(),
					Path:     "skills/two",
					Origin:   "github",
					Enriched: true,
				},
			}, nil
		},
	})

	// Outside repo mode, 'a' does not select catalog items.
	m, _ = updateModel(m, keyPress('a', "a", 0))
	if m.checkedCount() != 0 {
		t.Fatalf("outside repo mode: checkedCount = %d, want 0", m.checkedCount())
	}

	// Keep a catalog item checked to ensure repo select-all does not affect it.
	catItemKey := catalogKey("supabase/agent-skills", "skills/postgres-tuning")
	m.discoverChecked[catItemKey] = true

	// Enter repo browse mode.
	m.searchInput.SetValue("acme/pack")
	cmd := m.onDiscoverQueryChanged()
	m, _ = updateModel(m, cmd())

	k1 := repoKey("acme/pack", "skills/one")
	k2 := repoKey("acme/pack", "skills/two")

	// Partial check -> 'a' selects all repo skills.
	m.discoverChecked[k1] = true
	m, _ = updateModel(m, keyPress('a', "a", 0))
	if !m.discoverChecked[k1] || !m.discoverChecked[k2] {
		t.Fatalf("after first 'a': expected both repo skills checked, got %v", m.discoverChecked)
	}
	if !m.discoverChecked[catItemKey] {
		t.Fatal("expected unrelated catalog selection preserved")
	}
	if m.status != "Selected 2 skills from acme/pack." || m.statusTone != statusToneOk {
		t.Fatalf("unexpected status after select all: %q (tone %v)", m.status, m.statusTone)
	}

	// Second 'a' deselects all repo skills while keeping catalog item checked.
	m, _ = updateModel(m, keyPress('a', "a", 0))
	if m.discoverChecked[k1] || m.discoverChecked[k2] {
		t.Fatalf("after second 'a': expected repo skills deselected, got %v", m.discoverChecked)
	}
	if !m.discoverChecked[catItemKey] {
		t.Fatal("expected unrelated catalog selection preserved on deselect")
	}
	if m.status != "Deselected 2 skills from acme/pack." || m.statusTone != statusToneMuted {
		t.Fatalf("unexpected status after deselect all: %q (tone %v)", m.status, m.statusTone)
	}

	// Repo mode with zero github items does nothing.
	m.discoverRepoItems = nil
	m.rebuildDiscoverItems()
	m.status = "keep"
	m, _ = updateModel(m, keyPress('a', "a", 0))
	if m.status != "keep" {
		t.Fatalf("expected status unchanged with no github items, got %q", m.status)
	}
}

func TestDiscoverRepoFooterHints(t *testing.T) {
	m := NewModel(Options{
		InitialTab: TabDiscover,
		Catalog:    sampleDiscoverCatalog(),
	})
	m.discoverRepoMode = true
	m.discoverRepoQuery = "acme/pack"

	for _, w := range []int{1, 10, 20, 44, 72, 80, 102, 120, 160} {
		footer := m.renderFooter(w)
		if got := lipgloss.Width(footer); got > w {
			t.Errorf("width %d: footer width %d > %d: %q", w, got, w, footer)
		}
		if strings.Contains(footer, "category") || strings.Contains(footer, "cat") || strings.Contains(footer, "←→") {
			t.Errorf("width %d: repo footer advertised category: %q", w, footer)
		}
		if w >= 44 {
			if !strings.Contains(footer, "select all") {
				t.Errorf("width %d: repo footer missing 'select all': %q", w, footer)
			}
			if !strings.Contains(footer, "esc") {
				t.Errorf("width %d: repo footer missing 'esc': %q", w, footer)
			}
		}
	}
}

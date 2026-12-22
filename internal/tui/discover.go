package tui

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/zaki2993/skillparcel/internal/agents"
	"github.com/zaki2993/skillparcel/internal/catalog"
	"github.com/zaki2993/skillparcel/internal/github"
	"github.com/zaki2993/skillparcel/internal/registry"
	"github.com/zaki2993/skillparcel/internal/skills"
	"github.com/zaki2993/skillparcel/internal/update"
)

const (
	// DefaultSearchDebounce is the default delay before firing live skills.sh
	// lookups after typing in Discover. Direct owner/repo lookups use at least
	// repoBrowseMinDebounce to protect GitHub API quota while typing.
	DefaultSearchDebounce = 80 * time.Millisecond
	repoBrowseMinDebounce = 250 * time.Millisecond

	discoverSearchTimeout = 15 * time.Second
	discoverSearchLimit   = 20
	maxRepoBrowseSkills   = 50
	repoBrowseWorkers     = 16
	siblingPrefetchMax    = 6
	maxSearchCacheEntries = 64
	maxRepoCacheEntries   = 32
)

var discoverCategories = append([]string{"All"}, catalog.Categories...)

// DiscoverItem is one skill shown in the Discover tab from the offline catalog,
// live skills.sh search, or a direct GitHub repository lookup.
type DiscoverItem struct {
	Key         string
	Name        string
	Repo        string
	SkillID     string
	Path        string
	GitHubURL   string
	Description string
	License     string
	Stars       int
	Installs    int
	Official    bool
	Categories  []string
	Depends     []string
	Origin      string // "catalog", "live", "github"
	Enriched    bool
}

type discoverSearchTickMsg struct {
	seq         int
	query       string
	repoMode    bool
	repo        github.Repo
	explicitURL bool
}

type discoverSearchResultMsg struct {
	seq     int
	query   string
	results []registry.Result
	err     error
}

type discoverRepoResultMsg struct {
	seq         int
	repo        string
	rawQuery    string
	explicitURL bool
	items       []DiscoverItem
	err         error
}

type discoverLookupTickMsg struct {
	seq int
	key string
}

type discoverLookupResultMsg struct {
	key      string
	source   string
	detail   registry.Detail
	err      error
	prefetch bool
}

type discoverWarmUpDoneMsg struct{}

func newSearchInput(catalogCount int, isDark bool) textinput.Model {
	in := textinput.New()
	in.Placeholder = searchPlaceholder(catalogCount)
	in.CharLimit = 200
	in.Prompt = ""
	in.SetStyles(searchInputStyles(isDark))
	in.Blur()
	return in
}

func searchPlaceholder(catalogCount int) string {
	if catalogCount > 0 {
		return fmt.Sprintf("Search %s skills, or paste owner/repo...", formatComma(catalogCount))
	}
	return "Search skills, or paste owner/repo..."
}

func searchInputStyles(isDark bool) textinput.Styles {
	styles := textinput.DefaultStyles(isDark)
	ld := lipgloss.LightDark(isDark)
	styles.Focused.Text = lipgloss.NewStyle().Foreground(ld(lipgloss.Color("#1F2430"), lipgloss.Color("#E5E9F0")))
	styles.Focused.Placeholder = lipgloss.NewStyle().Foreground(ld(lipgloss.Color("#737D8F"), lipgloss.Color("#697387")))
	styles.Blurred.Text = lipgloss.NewStyle().Foreground(ld(lipgloss.Color("#364052"), lipgloss.Color("#C2CAD9")))
	styles.Blurred.Placeholder = lipgloss.NewStyle().Foreground(ld(lipgloss.Color("#737D8F"), lipgloss.Color("#697387")))
	return styles
}

func (m *Model) refreshSearchTheme() {
	m.searchInput.SetStyles(searchInputStyles(m.theme.isDark))
}

func catalogKey(repo, skillPath string) string {
	return "cat:" + strings.ToLower(repo) + ":" + skillPath
}

func liveKey(repo, skillID string) string {
	return "live:" + strings.ToLower(repo) + ":" + strings.ToLower(skillID)
}

func repoKey(repo, skillPath string) string {
	return "repo:" + strings.ToLower(repo) + ":" + skillPath
}

func entryToDiscoverItem(e catalog.Entry) DiscoverItem {
	skillID := e.Name
	if skillID == "" && e.Path != "" && e.Path != "." {
		skillID = path.Base(e.Path)
	}
	return DiscoverItem{
		Key:         catalogKey(e.Repo, e.Path),
		Name:        sanitizeOneLine(e.Name),
		Repo:        sanitizeOneLine(e.Repo),
		SkillID:     sanitizeOneLine(skillID),
		Path:        sanitizeOneLine(e.Path),
		GitHubURL:   e.GitHubURL,
		Description: catalog.CleanDescription(e.Description),
		License:     sanitizeOneLine(e.License),
		Stars:       e.Stars,
		Installs:    e.Installs,
		Official:    e.Official,
		Categories:  slices.Clone(e.Categories),
		Depends:     slices.Clone(e.Depends),
		Origin:      "catalog",
		Enriched:    true,
	}
}

func applyLookupDetail(item *DiscoverItem, d registry.Detail) {
	if clean := sanitizeOneLine(d.Name); clean != "" {
		item.Name = clean
	}
	if clean := sanitizeOneLine(d.Repo); clean != "" {
		item.Repo = clean
	}
	if clean := sanitizeOneLine(d.Path); clean != "" {
		item.Path = clean
	}
	if d.GitHubURL != "" {
		item.GitHubURL = d.GitHubURL
	}
	item.Description = catalog.CleanDescription(d.Description)
	item.Stars = d.Stars
	item.License = sanitizeOneLine(d.License)
	item.Categories = slices.Clone(d.Categories)
	if len(d.Depends) > 0 || len(item.Depends) == 0 {
		item.Depends = slices.Clone(d.Depends)
	}
	item.Enriched = true
}

func browseGitHubRepo(ctx context.Context, repo github.Repo) ([]DiscoverItem, error) {
	snap, err := registry.FetchRepoSnapshotSequential(ctx, repo)
	if err != nil {
		return nil, err
	}
	if snap.TreeErr != nil {
		return nil, snap.TreeErr
	}
	meta := snap.Meta
	canonical := github.Repo{Owner: meta.Owner, Name: meta.Name}
	filtered := snap.Files
	if len(filtered) == 0 {
		return nil, nil
	}
	if len(filtered) > maxRepoBrowseSkills {
		filtered = filtered[:maxRepoBrowseSkills]
	}

	repoDesc := catalog.CleanDescription(meta.Description)
	repoStr := canonical.String()
	items := make([]DiscoverItem, len(filtered))
	raws := make([][]byte, len(filtered))
	bases := make([]string, len(filtered))

	workers := min(repoBrowseWorkers, len(filtered))
	jobs := make(chan int, len(filtered))
	for i := range filtered {
		jobs <- i
	}
	close(jobs)

	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idx := range jobs {
				if ctx.Err() != nil {
					return
				}
				filePath := filtered[idx]
				dir := path.Dir(filePath)
				fallbackName := path.Base(dir)
				if dir == "." {
					fallbackName = canonical.Name
				}
				name := fallbackName
				desc := repoDesc
				if raw, err := github.FetchRawFile(ctx, canonical, meta.DefaultBranch, filePath); err == nil {
					raws[idx] = raw
					fmName, fmDesc := skills.ParseFrontmatter(raw)
					if clean := sanitizeOneLine(fmName); clean != "" {
						name = clean
					}
					if clean := catalog.CleanDescription(fmDesc); clean != "" {
						desc = clean
					}
				}
				name = sanitizeOneLine(name)
				bases[idx] = fallbackName
				items[idx] = DiscoverItem{
					Key:         repoKey(repoStr, dir),
					Name:        name,
					Repo:        repoStr,
					SkillID:     name,
					Path:        dir,
					GitHubURL:   canonical.Tree(meta.DefaultBranch, dir),
					Description: desc,
					License:     sanitizeOneLine(meta.License),
					Stars:       meta.Stars,
					Categories:  catalog.Classify(name, desc, repoStr, meta.Topics),
					Origin:      "github",
					Enriched:    true,
				}
			}
		}()
	}
	wg.Wait()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}

	// Extract sibling dependencies from already-fetched SKILL.md bodies with zero extra requests.
	var siblings []string
	baseToName := make(map[string]string, len(items))
	seenSib := make(map[string]bool, len(items)*2)
	addSib := func(s string) {
		low := strings.ToLower(strings.TrimSpace(s))
		if low == "" || seenSib[low] {
			return
		}
		seenSib[low] = true
		siblings = append(siblings, s)
	}
	for i, it := range items {
		addSib(it.Name)
		if bases[i] != "" {
			lowBase := strings.ToLower(bases[i])
			if _, exists := baseToName[lowBase]; !exists {
				baseToName[lowBase] = it.Name
			}
			addSib(bases[i])
		}
	}
	for i := range items {
		if len(raws[i]) == 0 {
			continue
		}
		rawDeps := skills.ResolveSkillDeps(items[i].Name, raws[i], siblings)
		var resolved []string
		for _, d := range rawDeps {
			if canon, ok := baseToName[strings.ToLower(d)]; ok {
				d = canon
			}
			if strings.EqualFold(d, items[i].Name) {
				continue
			}
			resolved = skills.MergeDepNames(resolved, []string{d})
		}
		items[i].Depends = resolved
	}
	return items, nil
}

func (m Model) updateDiscoverAsync(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case discoverSearchTickMsg:
		if msg.seq != m.discoverSearchSeq {
			return m, nil
		}
		m.discoverSearchPending = nil
		if msg.repoMode {
			cmd := m.runRepoBrowse(msg.seq, msg.repo, msg.query, msg.explicitURL)
			return m, cmd
		}
		cmd := m.runLiveSearch(msg.seq, msg.query)
		return m, cmd

	case discoverSearchResultMsg:
		if msg.seq != m.discoverSearchSeq {
			return m, nil
		}
		m.discoverSearching = false
		m.discoverSearchCancel = nil
		fallbackRepo, fallbackErr := m.discoverFallbackRepo, m.discoverFallbackErr
		m.discoverFallbackRepo = ""
		m.discoverFallbackErr = ""
		if msg.err != nil {
			m.discoverSearchErr = sanitizeOneLine(msg.err.Error())
			m.discoverLiveRaw = nil
			m.rebuildDiscoverItemsKeepCursor()
			m.setDiscoverStatus(fmt.Sprintf("Live search failed: %s", m.discoverSearchErr), statusToneWarn)
			return m, nil
		}
		m.discoverSearchErr = ""
		m.discoverLiveRaw = msg.results
		m.addToLivePool(msg.results)
		if m.searchCache != nil {
			evictOldestCache(m.searchCache, m.searchCacheAt, searchCacheTTL, maxSearchCacheEntries)
			cacheKey := strings.ToLower(strings.TrimSpace(msg.query))
			m.searchCache[cacheKey] = slices.Clone(msg.results)
			if m.searchCacheAt != nil {
				m.searchCacheAt[cacheKey] = time.Now()
			}
			m.saveDiscoverDiskCache()
		}
		m.rebuildDiscoverItemsKeepCursor()
		if fallbackErr != "" && len(m.discoverItems) == 0 {
			m.discoverSearchErr = fallbackErr
			m.setDiscoverStatus(fmt.Sprintf("Cannot load %s: %s", fallbackRepo, fallbackErr), statusToneWarn)
		} else {
			m.clearDiscoverStatus()
		}
		// Keep a short debounce while the user is still typing in the search box
		// so rapid typing does not fire unnecessary GitHub lookups.
		var cmd tea.Cmd
		if m.searchFocused {
			cmd = m.maybeLookupFocused()
		} else {
			cmd = m.maybeLookupFocusedNow()
		}
		return m, cmd

	case discoverRepoResultMsg:
		if msg.seq != m.discoverSearchSeq {
			return m, nil
		}
		m.discoverSearchCancel = nil
		if msg.err != nil {
			// Short slash text like "ui/ux" or "ci/cd" may not be a GitHub repo.
			// Fall back to live search only on 404, unless the user pasted an explicit GitHub URL.
			if !msg.explicitURL && m.searchFn != nil && errors.Is(msg.err, github.ErrNotFound) {
				m.discoverRepoMode = false
				m.discoverRepoQuery = ""
				m.discoverRepoItems = nil
				m.discoverSearchErr = ""
				m.discoverFallbackRepo = msg.repo
				m.discoverFallbackErr = sanitizeOneLine(msg.err.Error())
				m.discoverSearching = true
				m.rebuildDiscoverItemsKeepCursor()
				cmd := m.runLiveSearch(msg.seq, msg.rawQuery)
				return m, cmd
			}
			m.discoverSearching = false
			m.discoverSearchErr = sanitizeOneLine(msg.err.Error())
			m.discoverFallbackRepo = ""
			m.discoverFallbackErr = ""
			m.setDiscoverStatus(fmt.Sprintf("Cannot load %s: %s", msg.repo, m.discoverSearchErr), statusToneWarn)
			return m, nil
		}
		m.discoverSearching = false
		m.discoverSearchErr = ""
		m.discoverFallbackRepo = ""
		m.discoverFallbackErr = ""
		m.discoverRepoItems = msg.items
		if m.repoBrowseCache != nil {
			evictOldestCache(m.repoBrowseCache, m.repoBrowseCacheAt, repoBrowseCacheTTL, maxRepoCacheEntries)
			repoKeyStr := strings.ToLower(msg.repo)
			m.repoBrowseCache[repoKeyStr] = slices.Clone(msg.items)
			if m.repoBrowseCacheAt != nil {
				m.repoBrowseCacheAt[repoKeyStr] = time.Now()
			}
			m.saveDiscoverDiskCache()
		}
		m.applyRepoBrowseStatus(msg.repo, msg.items)
		m.rebuildDiscoverItemsKeepCursor()
		var cmd tea.Cmd
		if m.searchFocused {
			cmd = m.maybeLookupFocused()
		} else {
			cmd = m.maybeLookupFocusedNow()
		}
		return m, cmd

	case discoverLookupTickMsg:
		if msg.seq != m.discoverLookupSeq {
			return m, nil
		}
		if m.tab != TabDiscover || m.focusedDiscoverKey() != msg.key {
			return m, nil
		}
		cmd := m.runLookup(msg.key)
		return m, cmd

	case discoverLookupResultMsg:
		delete(m.lookupInFlight, msg.key)
		if msg.err != nil {
			if msg.prefetch {
				if m.tab == TabDiscover && m.focusedDiscoverKey() == msg.key {
					cmd := m.maybeLookupFocusedNow()
					return m, cmd
				}
				return m, nil
			}
			if m.focusedDiscoverKey() == msg.key {
				m.lookupFailed[msg.key] = sanitizeOneLine(msg.err.Error())
			}
			return m, nil
		}
		delete(m.lookupFailed, msg.key)
		if !msg.detail.Partial {
			m.storeLookupCache(msg.key, msg.detail)
		}
		for i := range m.discoverItems {
			if m.discoverItems[i].Key == msg.key {
				applyLookupDetail(&m.discoverItems[i], msg.detail)
			}
		}
		if !msg.detail.Partial && (!msg.prefetch || len(m.lookupInFlight) == 0) {
			m.saveDiscoverDiskCache()
		}
		if m.tab != TabDiscover || msg.prefetch || msg.detail.Partial {
			return m, nil
		}
		prefetchCmd := m.prefetchSameRepoSiblings(msg.source, msg.detail.Repo)
		return m, prefetchCmd

	case discoverWarmUpDoneMsg:
		return m, nil
	}
	return m, nil
}

func (m Model) updateDiscoverSearch(msg tea.Msg) (tea.Model, tea.Cmd) {
	if km, ok := msg.(tea.KeyPressMsg); ok {
		switch {
		case key.Matches(km, m.keys.ForceQ):
			m.cancelDiscoverSearch()
			m.cancelDiscoverPrefetch()
			return m, tea.Quit
		case km.Code == tea.KeyEnter, km.Code == tea.KeyDown:
			m.searchFocused = false
			m.searchInput.Blur()
			flushCmd := m.flushPendingDiscoverSearch()
			lookupCmd := m.maybeLookupFocusedNow()
			return m, tea.Batch(flushCmd, lookupCmd)
		case km.Code == tea.KeyEsc:
			m.searchFocused = false
			m.searchInput.Blur()
			cmd := m.maybeLookupFocused()
			return m, cmd
		}
	}

	before := m.searchInput.Value()
	var inputCmd tea.Cmd
	m.searchInput, inputCmd = m.searchInput.Update(msg)
	if m.searchInput.Value() != before {
		searchCmd := m.onDiscoverQueryChanged()
		return m, tea.Batch(inputCmd, searchCmd)
	}
	return m, inputCmd
}

func (m Model) updateDiscover(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch {
	case key.Matches(msg, m.keys.Search):
		m.searchFocused = true
		focusCmd := m.searchInput.Focus()
		warmCmd := m.maybeWarmUp()
		return m, tea.Batch(focusCmd, warmCmd)
	case key.Matches(msg, m.keys.Cancel):
		if strings.TrimSpace(m.searchInput.Value()) != "" {
			m.searchInput.SetValue("")
			cmd := m.onDiscoverQueryChanged()
			return m, cmd
		}
	case key.Matches(msg, m.keys.Up):
		if m.discoverCursor > 0 {
			m.discoverCursor--
			cmd := m.maybeLookupFocused()
			return m, cmd
		}
	case key.Matches(msg, m.keys.Down):
		if m.discoverCursor < len(m.discoverItems)-1 {
			m.discoverCursor++
			cmd := m.maybeLookupFocused()
			return m, cmd
		}
	case key.Matches(msg, m.keys.PgUp):
		step := m.discoverPageStep()
		if m.discoverCursor > 0 {
			m.discoverCursor = max(0, m.discoverCursor-step)
			cmd := m.maybeLookupFocused()
			return m, cmd
		}
	case key.Matches(msg, m.keys.PgDown):
		step := m.discoverPageStep()
		if len(m.discoverItems) > 0 && m.discoverCursor < len(m.discoverItems)-1 {
			m.discoverCursor = min(len(m.discoverItems)-1, m.discoverCursor+step)
			cmd := m.maybeLookupFocused()
			return m, cmd
		}
	case key.Matches(msg, m.keys.Left, m.keys.PrevCat):
		if m.discoverRepoMode {
			return m, nil
		}
		m.discoverCatIdx = (m.discoverCatIdx + len(discoverCategories) - 1) % len(discoverCategories)
		m.discoverCursor = 0
		m.rebuildDiscoverItems()
		cmd := m.maybeLookupFocused()
		return m, cmd
	case key.Matches(msg, m.keys.Right, m.keys.NextCat):
		if m.discoverRepoMode {
			return m, nil
		}
		m.discoverCatIdx = (m.discoverCatIdx + 1) % len(discoverCategories)
		m.discoverCursor = 0
		m.rebuildDiscoverItems()
		cmd := m.maybeLookupFocused()
		return m, cmd
	case key.Matches(msg, m.keys.Sort):
		m.discoverSort = nextDiscoverSort(m.discoverSort)
		m.discoverCursor = 0
		m.rebuildDiscoverItems()
		cmd := m.maybeLookupFocused()
		return m, cmd
	case key.Matches(msg, m.keys.Toggle):
		if len(m.discoverItems) > 0 && m.discoverCursor < len(m.discoverItems) {
			item := m.discoverItems[m.discoverCursor]
			if m.discoverChecked[item.Key] {
				delete(m.discoverChecked, item.Key)
				delete(m.discoverCheckedItems, item.Key)
			} else {
				m.discoverChecked[item.Key] = true
				m.discoverCheckedItems[item.Key] = item
			}
		}
	case key.Matches(msg, m.keys.SelectAll):
		if !m.discoverRepoMode {
			return m, nil
		}
		var repoItems []DiscoverItem
		allChecked := true
		for _, item := range m.discoverItems {
			if item.Origin != "github" {
				continue
			}
			repoItems = append(repoItems, item)
			if !m.discoverChecked[item.Key] {
				allChecked = false
			}
		}
		if len(repoItems) == 0 {
			return m, nil
		}
		repo := m.discoverRepoQuery
		if repo == "" {
			repo = "repo"
		}
		label := pluralize(len(repoItems), "skill", "skills")
		if allChecked {
			for _, item := range repoItems {
				delete(m.discoverChecked, item.Key)
				delete(m.discoverCheckedItems, item.Key)
			}
			m.setDiscoverStatus(fmt.Sprintf("Deselected %d %s from %s.", len(repoItems), label, repo), statusToneMuted)
		} else {
			for _, item := range repoItems {
				m.discoverChecked[item.Key] = true
				m.discoverCheckedItems[item.Key] = item
			}
			m.setDiscoverStatus(fmt.Sprintf("Selected %d %s from %s.", len(repoItems), label, repo), statusToneOk)
		}
	case key.Matches(msg, m.keys.View):
		return m, m.openDiscoverViewer()
	case key.Matches(msg, m.keys.Save):
		return m, m.startDiscoverInstall()
	}
	return m, nil
}

func (m *Model) setDiscoverStatus(text string, tone statusTone) {
	m.status = text
	m.statusTone = tone
	m.discoverStatusOwned = true
}

func (m *Model) clearDiscoverStatus() {
	if m.discoverStatusOwned {
		m.status = ""
		m.statusTone = statusToneMuted
		m.discoverStatusOwned = false
	}
}

func (m *Model) applyRepoBrowseStatus(repo string, items []DiscoverItem) {
	if len(items) == 0 {
		m.setDiscoverStatus(fmt.Sprintf("No SKILL.md files found in %s.", repo), statusToneWarn)
	} else if len(items) == maxRepoBrowseSkills {
		m.setDiscoverStatus(fmt.Sprintf("Showing first %d skills from %s.", maxRepoBrowseSkills, repo), statusToneMuted)
	} else {
		m.clearDiscoverStatus()
	}
}

func (m *Model) cancelDiscoverSearch() {
	if m.discoverSearchCancel != nil {
		m.discoverSearchCancel()
		m.discoverSearchCancel = nil
	}
	m.discoverSearchPending = nil
}

func (m *Model) cancelDiscoverPrefetch() {
	if m.discoverPrefetchCancel != nil {
		m.discoverPrefetchCancel()
		m.discoverPrefetchCancel = nil
	}
}

func (m *Model) flushPendingDiscoverSearch() tea.Cmd {
	pending := m.discoverSearchPending
	if pending == nil {
		return nil
	}
	m.discoverSearchPending = nil
	m.discoverSearchSeq++
	seq := m.discoverSearchSeq
	if pending.repoMode {
		return m.runRepoBrowse(seq, pending.repo, pending.query, pending.explicitURL)
	}
	return m.runLiveSearch(seq, pending.query)
}

func (m *Model) maybeWarmUp() tea.Cmd {
	if m.warmedUp || !m.useLiveDefaults {
		return nil
	}
	m.warmedUp = true
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		registry.WarmUp(ctx)
		return discoverWarmUpDoneMsg{}
	}
}

func evictOldestCache[V any](entries map[string]V, timestamps map[string]time.Time, ttl time.Duration, maxEntries int) {
	now := time.Now()
	for k := range entries {
		if at := timestamps[k]; !at.IsZero() && !isFreshTimestamp(now, at, ttl) {
			delete(entries, k)
			delete(timestamps, k)
		}
	}
	for len(entries) >= maxEntries {
		var oldestKey string
		var oldestAt time.Time
		for k := range entries {
			at := timestamps[k]
			if oldestKey == "" || at.Before(oldestAt) {
				oldestKey = k
				oldestAt = at
			}
		}
		if oldestKey == "" {
			break
		}
		delete(entries, oldestKey)
		delete(timestamps, oldestKey)
	}
}

func (m *Model) addToLivePool(results []registry.Result) {
	if m.discoverLivePool == nil || len(results) == 0 {
		return
	}
	for _, r := range results {
		source := sanitizeOneLine(r.Source)
		name := sanitizeOneLine(r.Name)
		skillID := sanitizeOneLine(r.SkillID)
		if source == "" || (name == "" && skillID == "") {
			continue
		}
		k := liveKey(source, cmp.Or(skillID, name))
		if existing, ok := m.discoverLivePool[k]; !ok {
			if len(m.discoverLivePool) >= maxLivePoolSize {
				var minKey string
				minInstalls := 0
				for pk, pv := range m.discoverLivePool {
					if minKey == "" || pv.Installs < minInstalls {
						minKey = pk
						minInstalls = pv.Installs
					}
				}
				if minKey != "" {
					delete(m.discoverLivePool, minKey)
				}
			}
			m.discoverLivePool[k] = r
		} else if r.Installs > existing.Installs {
			m.discoverLivePool[k] = r
		}
	}
}

func filterLivePool(pool map[string]registry.Result, query string, limit int) []registry.Result {
	if len(pool) == 0 {
		return nil
	}
	tokens := strings.Fields(strings.ToLower(strings.TrimSpace(query)))
	if len(tokens) == 0 {
		return nil
	}
	var out []registry.Result
	for _, r := range pool {
		haystack := strings.ToLower(r.Name + " " + r.SkillID + " " + r.Source)
		matched := true
		for _, tok := range tokens {
			if !strings.Contains(haystack, tok) {
				matched = false
				break
			}
		}
		if matched {
			out = append(out, r)
		}
	}
	if len(out) == 0 {
		return nil
	}
	slices.SortFunc(out, func(a, b registry.Result) int {
		if n := cmp.Compare(b.Installs, a.Installs); n != 0 {
			return n
		}
		return cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

func (m *Model) cachedSearch(q string) ([]registry.Result, bool) {
	if m.searchCache == nil {
		return nil, false
	}
	key := strings.ToLower(strings.TrimSpace(q))
	results, ok := m.searchCache[key]
	if !ok {
		return nil, false
	}
	if at := m.searchCacheAt[key]; !at.IsZero() && !isFreshTimestamp(time.Now(), at, searchCacheTTL) {
		delete(m.searchCache, key)
		delete(m.searchCacheAt, key)
		return nil, false
	}
	return results, true
}

func (m *Model) cachedRepoBrowse(repo string) ([]DiscoverItem, bool) {
	if m.repoBrowseCache == nil {
		return nil, false
	}
	key := strings.ToLower(strings.TrimSpace(repo))
	items, ok := m.repoBrowseCache[key]
	if !ok {
		return nil, false
	}
	if at := m.repoBrowseCacheAt[key]; !at.IsZero() && !isFreshTimestamp(time.Now(), at, repoBrowseCacheTTL) {
		delete(m.repoBrowseCache, key)
		delete(m.repoBrowseCacheAt, key)
		return nil, false
	}
	return items, true
}

func (m *Model) cachedLookup(key string) (registry.Detail, bool) {
	if m.lookupCache == nil {
		return registry.Detail{}, false
	}
	detail, ok := m.lookupCache[key]
	if !ok {
		return registry.Detail{}, false
	}
	if at := m.lookupCacheAt[key]; !at.IsZero() && !isFreshTimestamp(time.Now(), at, lookupCacheTTL) {
		delete(m.lookupCache, key)
		delete(m.lookupCacheAt, key)
		return registry.Detail{}, false
	}
	return detail, true
}

func (m *Model) storeLookupCache(key string, detail registry.Detail) {
	if m.lookupCache == nil {
		return
	}
	evictOldestCache(m.lookupCache, m.lookupCacheAt, lookupCacheTTL, maxLookupCacheSize)
	m.lookupCache[key] = detail
	if m.lookupCacheAt != nil {
		m.lookupCacheAt[key] = time.Now()
	}
}

// prefetchSameRepoSiblings enriches other visible live items from the same
// repository over raw.githubusercontent.com using only the cached RepoSnapshot
// (zero GitHub API calls, no frontmatter scans), emitting each item as soon as
// it finishes.
func (m *Model) prefetchSameRepoSiblings(origRepo, canonRepo string) tea.Cmd {
	if m.lookupFn == nil {
		return nil
	}
	cacheRepo := canonRepo
	if !registry.HasCachedRepoSnapshot(cacheRepo) {
		cacheRepo = origRepo
	}
	if strings.TrimSpace(cacheRepo) == "" || !registry.HasCachedRepoSnapshot(cacheRepo) {
		return nil
	}
	type target struct {
		key     string
		source  string
		skillID string
	}
	var targets []target
	for _, item := range m.discoverItems {
		if item.Origin != "live" || item.Enriched {
			continue
		}
		if !strings.EqualFold(item.Repo, origRepo) && !strings.EqualFold(item.Repo, canonRepo) {
			continue
		}
		if _, cached := m.cachedLookup(item.Key); cached {
			continue
		}
		if m.lookupInFlight[item.Key] {
			continue
		}
		if _, failed := m.lookupFailed[item.Key]; failed {
			continue
		}
		m.lookupInFlight[item.Key] = true
		targets = append(targets, target{key: item.Key, source: item.Repo, skillID: item.SkillID})
		if len(targets) >= siblingPrefetchMax {
			break
		}
	}
	if len(targets) == 0 {
		return nil
	}
	m.cancelDiscoverPrefetch()
	ctx, cancel := context.WithTimeout(context.Background(), discoverSearchTimeout)
	m.discoverPrefetchCancel = cancel

	cmds := make([]tea.Cmd, 0, len(targets))
	for _, t := range targets {
		tgt := t
		cmds = append(cmds, func() tea.Msg {
			detail, ok := registry.LookupCachedRepo(ctx, cacheRepo, tgt.skillID)
			if !ok {
				return discoverLookupResultMsg{key: tgt.key, source: tgt.source, err: errors.New("not prefetched"), prefetch: true}
			}
			return discoverLookupResultMsg{key: tgt.key, source: tgt.source, detail: detail, prefetch: true}
		})
	}
	return tea.Batch(cmds...)
}

func (m *Model) onDiscoverQueryChanged() tea.Cmd {
	q := strings.TrimSpace(m.searchInput.Value())
	m.cancelDiscoverSearch()
	m.cancelDiscoverPrefetch()
	m.discoverSearchSeq++
	seq := m.discoverSearchSeq
	m.discoverLookupSeq++
	clear(m.lookupFailed)
	m.discoverSearchErr = ""
	m.discoverFallbackRepo = ""
	m.discoverFallbackErr = ""
	m.discoverLiveRaw = nil
	m.discoverRepoItems = nil
	m.discoverSearching = false
	m.discoverRepoMode = false
	m.discoverRepoQuery = ""
	m.discoverCursor = 0
	m.clearDiscoverStatus()

	source := q
	if strings.HasPrefix(q, "github.com/") {
		source = "https://" + q
	}
	if repo, _, ok := update.ParseGitHubSource(source); ok {
		explicitURL := repo.String() != q
		m.discoverRepoMode = true
		m.discoverRepoQuery = repo.String()
		if cached, hit := m.cachedRepoBrowse(repo.String()); hit {
			m.discoverRepoItems = slices.Clone(cached)
			m.applyRepoBrowseStatus(repo.String(), cached)
			m.rebuildDiscoverItems()
			m.discoverFocusedKey = m.focusedDiscoverKey()
			return m.maybeLookupFocusedNow()
		}
		m.rebuildDiscoverItems()
		m.discoverFocusedKey = m.focusedDiscoverKey()
		m.discoverSearching = true
		return m.scheduleRepoBrowse(seq, repo, q, explicitURL)
	}
	if utf8.RuneCountInString(q) >= 2 {
		if cached, hit := m.cachedSearch(q); hit {
			m.discoverLiveRaw = slices.Clone(cached)
			m.rebuildDiscoverItems()
			m.discoverFocusedKey = m.focusedDiscoverKey()
			return m.maybeLookupFocusedNow()
		}
		// Keep matching live skills from earlier searches visible while skills.sh loads.
		m.discoverLiveRaw = filterLivePool(m.discoverLivePool, q, discoverSearchLimit)
		m.rebuildDiscoverItems()
		m.discoverFocusedKey = m.focusedDiscoverKey()
		m.discoverSearching = true
		return m.scheduleLiveSearch(seq, q)
	}
	m.rebuildDiscoverItems()
	m.discoverFocusedKey = m.focusedDiscoverKey()
	return m.maybeLookupFocused()
}

func (m *Model) scheduleLiveSearch(seq int, query string) tea.Cmd {
	if m.searchDebounce <= 0 {
		return m.runLiveSearch(seq, query)
	}
	tick := discoverSearchTickMsg{seq: seq, query: query}
	m.discoverSearchPending = &tick
	return tea.Tick(m.searchDebounce, func(time.Time) tea.Msg {
		return tick
	})
}

func (m *Model) scheduleRepoBrowse(seq int, repo github.Repo, rawQuery string, explicitURL bool) tea.Cmd {
	if m.searchDebounce <= 0 {
		return m.runRepoBrowse(seq, repo, rawQuery, explicitURL)
	}
	tick := discoverSearchTickMsg{seq: seq, query: rawQuery, repoMode: true, repo: repo, explicitURL: explicitURL}
	m.discoverSearchPending = &tick
	delay := max(m.searchDebounce, repoBrowseMinDebounce)
	return tea.Tick(delay, func(time.Time) tea.Msg {
		return tick
	})
}

func (m *Model) runLiveSearch(seq int, query string) tea.Cmd {
	fn := m.searchFn
	if fn == nil {
		return nil
	}
	m.cancelDiscoverSearch()
	ctx, cancel := context.WithTimeout(context.Background(), discoverSearchTimeout)
	m.discoverSearchCancel = cancel
	return func() tea.Msg {
		defer cancel()
		results, err := fn(ctx, query, discoverSearchLimit)
		return discoverSearchResultMsg{seq: seq, query: query, results: results, err: err}
	}
}

func (m *Model) runRepoBrowse(seq int, repo github.Repo, rawQuery string, explicitURL bool) tea.Cmd {
	fn := m.repoBrowseFn
	if fn == nil {
		return nil
	}
	m.cancelDiscoverSearch()
	ctx, cancel := context.WithTimeout(context.Background(), discoverSearchTimeout)
	m.discoverSearchCancel = cancel
	repoStr := repo.String()
	return func() tea.Msg {
		defer cancel()
		items, err := fn(ctx, repo)
		return discoverRepoResultMsg{seq: seq, repo: repoStr, rawQuery: rawQuery, explicitURL: explicitURL, items: items, err: err}
	}
}

func (m *Model) focusedDiscoverKey() string {
	if len(m.discoverItems) == 0 || m.discoverCursor < 0 || m.discoverCursor >= len(m.discoverItems) {
		return ""
	}
	return m.discoverItems[m.discoverCursor].Key
}

func (m *Model) syncDiscoverFocus() {
	curKey := m.focusedDiscoverKey()
	if m.discoverFocusedKey != "" && m.discoverFocusedKey != curKey {
		delete(m.lookupFailed, m.discoverFocusedKey)
		m.discoverLookupSeq++
	}
	m.discoverFocusedKey = curKey
}

func (m *Model) maybeLookupFocused() tea.Cmd {
	return m.maybeLookupFocusedMode(false)
}

func (m *Model) maybeLookupFocusedNow() tea.Cmd {
	return m.maybeLookupFocusedMode(true)
}

func (m *Model) maybeLookupFocusedMode(immediate bool) tea.Cmd {
	m.syncDiscoverFocus()
	if m.tab != TabDiscover || len(m.discoverItems) == 0 {
		return nil
	}
	if m.discoverCursor < 0 || m.discoverCursor >= len(m.discoverItems) {
		return nil
	}
	item := &m.discoverItems[m.discoverCursor]
	if item.Origin != "live" || item.Enriched {
		return nil
	}
	if detail, ok := m.cachedLookup(item.Key); ok {
		applyLookupDetail(item, detail)
		return nil
	}
	if m.lookupInFlight[item.Key] {
		return nil
	}
	if _, failed := m.lookupFailed[item.Key]; failed {
		return nil
	}
	if m.lookupFn == nil {
		return nil
	}
	if immediate || m.searchDebounce <= 0 {
		return m.runLookup(item.Key)
	}
	m.discoverLookupSeq++
	seq := m.discoverLookupSeq
	keyStr := item.Key
	delay := min(m.searchDebounce, 80*time.Millisecond)
	return tea.Tick(delay, func(time.Time) tea.Msg {
		return discoverLookupTickMsg{seq: seq, key: keyStr}
	})
}

func (m *Model) runLookup(keyStr string) tea.Cmd {
	fn := m.lookupFn
	if fn == nil || m.lookupInFlight[keyStr] {
		return nil
	}
	if _, failed := m.lookupFailed[keyStr]; failed {
		return nil
	}
	var source, skillID string
	found := false
	for i := range m.discoverItems {
		if m.discoverItems[i].Key != keyStr {
			continue
		}
		if m.discoverItems[i].Origin != "live" || m.discoverItems[i].Enriched {
			return nil
		}
		if detail, ok := m.cachedLookup(keyStr); ok {
			applyLookupDetail(&m.discoverItems[i], detail)
			return nil
		}
		source = m.discoverItems[i].Repo
		skillID = m.discoverItems[i].SkillID
		found = true
		break
	}
	if !found {
		return nil
	}
	m.lookupInFlight[keyStr] = true
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(context.Background(), discoverSearchTimeout)
		defer cancel()
		detail, err := fn(ctx, source, skillID)
		return discoverLookupResultMsg{key: keyStr, source: source, detail: detail, err: err}
	}
}

func (m *Model) rebuildDiscoverItemsKeepCursor() {
	var focusKey string
	if m.discoverCursor >= 0 && m.discoverCursor < len(m.discoverItems) {
		focusKey = m.discoverItems[m.discoverCursor].Key
	}
	m.rebuildDiscoverItems()
	if focusKey != "" {
		for i, item := range m.discoverItems {
			if item.Key == focusKey {
				m.discoverCursor = i
				return
			}
		}
	}
	if m.discoverCursor >= len(m.discoverItems) {
		m.discoverCursor = max(0, len(m.discoverItems)-1)
	}
}

func (m *Model) rebuildDiscoverItems() {
	cat := m.activeDiscoverCategory()
	query := strings.TrimSpace(m.searchInput.Value())

	items := make([]DiscoverItem, 0, len(m.discoverRepoItems)+len(m.discoverLiveRaw)+32)
	seenName := make(map[string]bool)
	seenPath := make(map[string]bool)
	repoSeenName := make(map[string]bool)
	repoSeenPath := make(map[string]bool)

	markIn := func(names, paths map[string]bool, item DiscoverItem) {
		repoLow := strings.ToLower(item.Repo)
		if item.Name != "" {
			names[repoLow+"\x00"+strings.ToLower(item.Name)] = true
		}
		if item.SkillID != "" {
			names[repoLow+"\x00"+strings.ToLower(item.SkillID)] = true
		}
		if item.Path != "" {
			paths[repoLow+"\x00"+item.Path] = true
		}
	}

	// Seed live-result dedupe sets with ALL catalog entries so a catalog skill
	// hidden by the active category chip never leaks in as a duplicate live: row.
	if !m.discoverRepoMode && len(m.discoverLiveRaw) > 0 {
		for _, e := range m.catalog.Entries {
			repoLow := strings.ToLower(e.Repo)
			if e.Name != "" {
				seenName[repoLow+"\x00"+strings.ToLower(e.Name)] = true
			}
			if e.Path != "" {
				seenPath[repoLow+"\x00"+e.Path] = true
			}
		}
	}

	// Prepend direct GitHub repository results when browsing owner/repo,
	// ignoring the active category chip so users see every skill in the repo.
	if m.discoverRepoMode && len(m.discoverRepoItems) > 0 {
		repoItems := slices.Clone(m.discoverRepoItems)
		slices.SortFunc(repoItems, func(a, b DiscoverItem) int {
			return compareDiscoverItems(a, b, m.discoverSort)
		})
		for _, item := range repoItems {
			items = append(items, item)
			markIn(repoSeenName, repoSeenPath, item)
			markIn(seenName, seenPath, item)
		}
	}

	// Offline embedded catalog matches.
	catEntries := m.catalog.Filter(catalog.Query{
		Category: cat,
		Text:     query,
		Sort:     m.discoverSort,
	})
	for _, e := range catEntries {
		item := entryToDiscoverItem(e)
		repoLow := strings.ToLower(item.Repo)
		if m.discoverRepoMode && (repoSeenPath[repoLow+"\x00"+item.Path] || repoSeenName[repoLow+"\x00"+strings.ToLower(item.Name)]) {
			continue
		}
		items = append(items, item)
		markIn(seenName, seenPath, item)
	}

	// Append deduplicated live skills.sh results below catalog matches.
	liveCount := 0
	if !m.discoverRepoMode && len(m.discoverLiveRaw) > 0 {
		for _, res := range m.discoverLiveRaw {
			source := sanitizeOneLine(res.Source)
			name := sanitizeOneLine(res.Name)
			skillID := sanitizeOneLine(res.SkillID)
			if source == "" || (name == "" && skillID == "") {
				continue
			}
			name = cmp.Or(name, skillID)
			skillID = cmp.Or(skillID, name)
			repoLow := strings.ToLower(source)
			if seenName[repoLow+"\x00"+strings.ToLower(name)] || seenName[repoLow+"\x00"+strings.ToLower(skillID)] {
				continue
			}
			keyStr := liveKey(source, skillID)
			item := DiscoverItem{
				Key:      keyStr,
				Name:     name,
				Repo:     source,
				SkillID:  skillID,
				Installs: res.Installs,
				Origin:   "live",
				Enriched: false,
			}
			if detail, ok := m.cachedLookup(keyStr); ok {
				applyLookupDetail(&item, detail)
			}
			items = append(items, item)
			markIn(seenName, seenPath, item)
			liveCount++
		}
	}

	m.discoverItems = items
	m.discoverLiveCount = liveCount
	if m.discoverCursor >= len(items) {
		m.discoverCursor = max(0, len(items)-1)
	}
	if m.discoverCursor < 0 {
		m.discoverCursor = 0
	}
}

func (m Model) activeDiscoverCategory() string {
	if m.discoverCatIdx < 0 || m.discoverCatIdx >= len(discoverCategories) {
		return "All"
	}
	return discoverCategories[m.discoverCatIdx]
}

func compareDiscoverItems(a, b DiscoverItem, mode catalog.SortBy) int {
	aName := strings.ToLower(a.Name)
	bName := strings.ToLower(b.Name)
	aRepo := strings.ToLower(a.Repo)
	bRepo := strings.ToLower(b.Repo)

	switch mode {
	case catalog.SortInstalls:
		if n := cmp.Compare(b.Installs, a.Installs); n != 0 {
			return n
		}
		if n := cmp.Compare(b.Stars, a.Stars); n != 0 {
			return n
		}
		if n := cmp.Compare(aName, bName); n != 0 {
			return n
		}
	case catalog.SortName:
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

func nextDiscoverSort(s catalog.SortBy) catalog.SortBy {
	switch s {
	case catalog.SortStars:
		return catalog.SortInstalls
	case catalog.SortInstalls:
		return catalog.SortName
	default:
		return catalog.SortStars
	}
}

func sortPillLabel(s catalog.SortBy, compact bool) string {
	if compact {
		switch s {
		case catalog.SortInstalls:
			return "↓ Inst"
		case catalog.SortName:
			return "A-Z"
		default:
			return "★ Stars"
		}
	}
	switch s {
	case catalog.SortInstalls:
		return "Sort: ↓ Installs"
	case catalog.SortName:
		return "Sort: A-Z Name"
	default:
		return "Sort: ★ Stars"
	}
}

func sortSummaryLabel(s catalog.SortBy) string {
	switch s {
	case catalog.SortInstalls:
		return "↓ Installs"
	case catalog.SortName:
		return "A-Z Name"
	default:
		return "★ Stars"
	}
}

func (m Model) checkedCount() int {
	return len(m.discoverChecked)
}

func (m Model) discoverPageStep() int {
	h := m.height
	if h <= 0 {
		h = defaultHeight
	}
	return max(5, h-10)
}

func (m *Model) refreshInstalledCache() {
	installedSkills := make(map[string]bool)
	installedByAgent := make(map[string]map[string]bool)
	installedPaths := make(map[string]map[string]string)

	configured := m.configuredAgents()
	selectedSet := make(map[string]bool, len(configured))
	for _, a := range configured {
		selectedSet[a.Command] = true
	}

	mark := func(agentID, skillName, skillPath string) {
		key := strings.ToLower(strings.TrimSpace(skillName))
		if key == "" {
			return
		}
		// Scope installedSkills to configured agents when agents are set so
		// Discover dependency checkmarks match Status, Installed, and list.
		if len(selectedSet) == 0 || selectedSet[agentID] || agentID == "" {
			installedSkills[key] = true
		}
		if agentID != "" {
			if installedByAgent[agentID] == nil {
				installedByAgent[agentID] = make(map[string]bool)
			}
			installedByAgent[agentID][key] = true
			if skillPath != "" {
				if installedPaths[agentID] == nil {
					installedPaths[agentID] = make(map[string]string)
				}
				if _, exists := installedPaths[agentID][key]; !exists {
					installedPaths[agentID][key] = skillPath
				}
			}
		}
	}

	agentByID := make(map[string]agents.Agent, len(m.allAgents))
	for _, a := range m.allAgents {
		agentByID[a.Command] = a
	}

	for _, rec := range m.state.Skills {
		name := strings.TrimSpace(rec.Name)
		if name == "" {
			continue
		}
		if len(rec.Results) > 0 {
			for agentID, res := range rec.Results {
				if res.Installed && skillDirExistsOnDisk(res.Path) {
					mark(agentID, name, res.Path)
				}
			}
		} else if len(rec.Agents) > 0 {
			for _, agentID := range rec.Agents {
				a, ok := agentByID[agentID]
				if !ok {
					continue
				}
				for _, folder := range a.Folders {
					candidate := filepath.Join(folder, name)
					if skillDirExistsOnDisk(candidate) {
						mark(agentID, name, candidate)
						break
					}
				}
			}
		} else {
			for _, p := range rec.Owned {
				if skillDirExistsOnDisk(p) {
					mark("", name, "")
					break
				}
			}
		}
	}

	for _, a := range m.configuredAgents() {
		for _, folder := range a.Folders {
			entries, err := os.ReadDir(folder)
			if err != nil {
				continue
			}
			for _, ent := range entries {
				if strings.HasPrefix(ent.Name(), ".") {
					continue
				}
				full := filepath.Join(folder, ent.Name())
				if skillDirExistsOnDisk(full) {
					mark(a.Command, ent.Name(), full)
				}
			}
		}
	}

	m.installedSkills = installedSkills
	m.installedByAgent = installedByAgent
	m.installedPaths = installedPaths
	m.refreshAgentSkillCounts()
}

func skillDirExistsOnDisk(dir string) bool {
	if dir == "" {
		return false
	}
	info, err := os.Stat(dir)
	if err != nil || !info.IsDir() {
		return false
	}
	mdInfo, err := os.Stat(filepath.Join(dir, "SKILL.md"))
	return err == nil && !mdInfo.IsDir()
}

func (m Model) configuredAgents() []agents.Agent {
	if len(m.savedAgents) == 0 || len(m.allAgents) == 0 {
		return nil
	}
	var out []agents.Agent
	for _, a := range m.allAgents {
		if slices.Contains(m.savedAgents, a.Command) {
			out = append(out, a)
		}
	}
	return out
}

func (m Model) isSkillInstalled(name string) bool {
	return m.installedSkills[strings.ToLower(strings.TrimSpace(name))]
}

func (m Model) isAgentSkillInstalled(agentID, name string) bool {
	if bySkill := m.installedByAgent[agentID]; bySkill != nil {
		return bySkill[strings.ToLower(strings.TrimSpace(name))]
	}
	return false
}

func (m Model) agentSkillPath(a agents.Agent, name string) string {
	if bySkill := m.installedPaths[a.Command]; bySkill != nil {
		if p := bySkill[strings.ToLower(strings.TrimSpace(name))]; p != "" {
			return p
		}
	}
	return filepath.Join(agents.Destination(a, m.allAgents), name)
}

func (m Model) renderDiscover(width, height int) string {
	if width <= 0 || height <= 0 {
		return ""
	}
	lines := make([]string, 0, height)
	lines = append(lines, m.renderDiscoverTopBar(width))
	used := 1

	if height >= 6 {
		lines = append(lines, m.renderCategoryChips(width))
		used++
	}
	if height >= 12 {
		lines = append(lines, "")
		used++
	}

	bodyH := max(1, height-used)
	var body string
	if m.width >= 90 && width >= 68 {
		body = m.renderDiscoverSplit(width, bodyH)
	} else {
		body = m.renderDiscoverStacked(width, bodyH)
	}
	lines = append(lines, strings.Split(body, "\n")...)
	return fitLines(lines, height)
}

// fitTextInput sets the visible width of a render copy and scrolls long text so
// the cursor stays in view.
func fitTextInput(in *textinput.Model, width int) {
	pos := in.Position()
	in.SetWidth(width)
	in.CursorEnd()
	in.SetCursor(pos)
}

func (m Model) renderDiscoverTopBar(width int) string {
	showSort := width >= 30
	compactSort := width < 58
	var sortPill string
	sortW := 0
	gap := 0
	if showSort {
		sortPill = m.theme.pill.Render(sortPillLabel(m.discoverSort, compactSort))
		sortW = lipgloss.Width(sortPill)
		gap = 1
		if width-sortW-gap < 10 {
			showSort = false
			sortPill = ""
			sortW = 0
			gap = 0
		}
	}

	searchW := max(1, width-sortW-gap)
	prefixPlain := "/ "
	if searchW < 8 {
		prefixPlain = "/"
	}
	prefixStyle := m.theme.muted
	if m.searchFocused {
		prefixStyle = m.theme.accent
	}
	prefix := prefixStyle.Render(prefixPlain)
	inputW := max(1, searchW-lipgloss.Width(prefixPlain))

	in := m.searchInput
	in.Placeholder = truncateWidth(searchPlaceholder(len(m.catalog.Entries)), inputW)
	fitTextInput(&in, max(1, inputW-1))
	inputView := truncateStyledLine(in.View(), inputW)
	if !showSort {
		return truncateStyledLine(prefix+inputView, width)
	}

	left := prefix + inputView
	pad := max(1, width-lipgloss.Width(left)-sortW)
	row := left + strings.Repeat(" ", pad) + sortPill
	return truncateStyledLine(row, width)
}

func (m Model) renderCategoryChips(width int) string {
	if width <= 0 || len(discoverCategories) == 0 {
		return ""
	}
	if m.discoverRepoMode {
		label := "Repo"
		if m.discoverRepoQuery != "" {
			label = "Repo: " + sanitizeOneLine(m.discoverRepoQuery)
		}
		label = truncateWidth(label, max(1, width-2))
		return truncateStyledLine(m.theme.chipActive.Render(label), width)
	}
	active := m.discoverCatIdx
	if active < 0 || active >= len(discoverCategories) {
		active = 0
	}

	chipStyle := func(idx int) lipgloss.Style {
		if idx == active {
			return m.theme.chipActive
		}
		return m.theme.chipInactive
	}
	chipWidth := func(idx int) int {
		return lipgloss.Width(chipStyle(idx).Render(discoverCategories[idx]))
	}

	// Expand symmetrically around active chip so it stays visible on one line.
	left, right := active, active
	used := chipWidth(active)
	if used > width {
		label := truncateWidth(discoverCategories[active], max(1, width-2))
		return truncateStyledLine(m.theme.chipActive.Render(label), width)
	}

	for {
		expanded := false
		if right+1 < len(discoverCategories) {
			nextW := chipWidth(right + 1)
			indicatorW := 0
			if left > 0 {
				indicatorW += 2
			}
			if right+2 < len(discoverCategories) {
				indicatorW += 2
			}
			if used+nextW+indicatorW <= width {
				right++
				used += nextW
				expanded = true
			}
		}
		if left-1 >= 0 {
			nextW := chipWidth(left - 1)
			indicatorW := 0
			if left-2 >= 0 {
				indicatorW += 2
			}
			if right+1 < len(discoverCategories) {
				indicatorW += 2
			}
			if used+nextW+indicatorW <= width {
				left--
				used += nextW
				expanded = true
			}
		}
		if !expanded {
			break
		}
	}

	var parts []string
	if left > 0 {
		parts = append(parts, m.theme.muted.Render("‹ "))
	}
	for i := left; i <= right; i++ {
		parts = append(parts, chipStyle(i).Render(discoverCategories[i]))
	}
	if right < len(discoverCategories)-1 {
		parts = append(parts, m.theme.muted.Render(" ›"))
	}
	return truncateStyledLine(strings.Join(parts, ""), width)
}

func (m Model) renderDiscoverSplit(width, height int) string {
	gap := 2
	leftW := max(30, (width-gap)*56/100)
	rightW := max(24, width-gap-leftW)

	left := m.renderDiscoverListPane(leftW, height)
	right := m.renderDiscoverInspector(rightW, height)
	return lipgloss.JoinHorizontal(lipgloss.Top, left, strings.Repeat(" ", gap), right)
}

func (m Model) renderDiscoverStacked(width, height int) string {
	if height <= 6 {
		return m.renderDiscoverListPane(width, height)
	}
	detailH := 4
	if height >= 16 {
		detailH = 5
	} else if height <= 9 {
		detailH = 3
	}
	listPaneH := max(2, height-detailH-1)
	listPane := m.renderDiscoverListPane(width, listPaneH)
	rule := m.theme.rule.Render(strings.Repeat("─", width))
	detail := m.renderDiscoverDetailCompact(width, detailH)
	return lipgloss.JoinVertical(lipgloss.Left, listPane, rule, detail)
}

func (m Model) renderDiscoverListPane(width, height int) string {
	if height <= 0 {
		return ""
	}
	lines := make([]string, 0, height)
	if height >= 2 {
		lines = append(lines, m.renderDiscoverSummary(width))
	}
	listH := max(1, height-len(lines))

	if len(m.discoverItems) == 0 {
		lines = append(lines, m.renderDiscoverEmptyLines(width, listH)...)
		return fitLines(lines, height)
	}

	start, end := visibleWindow(m.discoverCursor, len(m.discoverItems), listH)
	for i := start; i < end; i++ {
		lines = append(lines, m.renderDiscoverRow(i, width))
	}
	return fitLines(lines, height)
}

func (m Model) renderDiscoverSummary(width int) string {
	count := len(m.discoverItems)
	parts := make([]string, 0, 5)
	if m.width < 46 {
		parts = append(parts, "Discover")
		parts = append(parts, formatComma(count))
	} else {
		parts = append(parts, fmt.Sprintf("%s %s", formatComma(count), pluralize(count, "skill", "skills")))
		if m.discoverRepoMode && m.discoverRepoQuery != "" {
			parts = append(parts, m.discoverRepoQuery)
		} else {
			parts = append(parts, m.activeDiscoverCategory())
		}
		parts = append(parts, sortSummaryLabel(m.discoverSort))
	}
	if checked := m.checkedCount(); checked > 0 {
		parts = append(parts, fmt.Sprintf("%d checked", checked))
	}
	switch {
	case m.discoverSearching && m.discoverRepoMode:
		parts = append(parts, "loading "+m.discoverRepoQuery+"…")
	case m.discoverSearching:
		parts = append(parts, "searching skills.sh…")
	case m.discoverLiveCount > 0:
		parts = append(parts, fmt.Sprintf("+%d live", m.discoverLiveCount))
	case m.discoverRepoMode && len(m.discoverRepoItems) > 0:
		parts = append(parts, "repo")
	}
	return m.theme.muted.Render(truncateWidth(strings.Join(parts, " · "), width))
}

func (m Model) renderDiscoverEmptyLines(width, height int) []string {
	var msg, hint string
	switch {
	case m.discoverSearching && m.discoverRepoMode:
		msg = fmt.Sprintf("Loading %s…", m.discoverRepoQuery)
	case m.discoverSearching:
		msg = "Searching skills.sh…"
	case m.discoverRepoMode && m.discoverSearchErr != "":
		msg = fmt.Sprintf("Could not load %s.", m.discoverRepoQuery)
		hint = m.discoverSearchErr
	case m.discoverRepoMode:
		msg = fmt.Sprintf("No SKILL.md files found in %s.", m.discoverRepoQuery)
	default:
		msg = "No skills match your filter."
		if strings.TrimSpace(m.searchInput.Value()) != "" {
			hint = "Press Esc to clear search or ←→ to change category."
		} else {
			hint = "Press ←→ to change category or / to search."
		}
	}

	lines := make([]string, 0, height)
	if height >= 4 {
		lines = append(lines, "")
	}
	for _, w := range wrapWords(msg, width) {
		if len(lines) >= height {
			break
		}
		lines = append(lines, m.theme.muted.Render(truncateWidth(w, width)))
	}
	if hint != "" {
		for _, w := range wrapWords(hint, width) {
			if len(lines) >= height {
				break
			}
			lines = append(lines, m.theme.muted.Render(truncateWidth(w, width)))
		}
	}
	return lines
}

func (m Model) renderDiscoverRow(idx, width int) string {
	item := m.discoverItems[idx]
	focused := idx == m.discoverCursor

	pointer := "  "
	if focused {
		pointer = "▸ "
	}
	checkPlain := "[ ]"
	checkStyle := m.theme.checkOff
	if m.discoverChecked[item.Key] {
		checkPlain = "[x]"
		checkStyle = m.theme.checkOn
	}

	// Metric and installed checkmark.
	var metricPlain string
	var metricStyle lipgloss.Style
	switch {
	case item.Stars > 0:
		metricPlain = "★ " + formatCount(item.Stars)
		metricStyle = m.theme.star
	case item.Installs > 0:
		metricPlain = "↓ " + formatCount(item.Installs)
		metricStyle = m.theme.muted
	}
	instPlain := ""
	if m.isSkillInstalled(item.Name) {
		instPlain = " ✓"
	}

	// Origin / primary category badge.
	var badgePlain string
	var badgeStyle lipgloss.Style
	switch item.Origin {
	case "live":
		badgePlain = "live"
		badgeStyle = m.theme.badgeLive
	case "github":
		badgePlain = "repo"
		badgeStyle = m.theme.statusCustom
	default:
		if len(item.Categories) > 0 {
			badgePlain = item.Categories[0]
			badgeStyle = m.theme.muted
		}
	}

	prefixW := lipgloss.Width(pointer) + lipgloss.Width(checkPlain) + 1
	rightPlainW := lipgloss.Width(metricPlain) + lipgloss.Width(instPlain)
	showMetric := metricPlain != "" && width >= 28
	if !showMetric {
		metricPlain = ""
		rightPlainW = lipgloss.Width(instPlain)
	}

	showBadge := badgePlain != "" && width >= 44
	badgeGap := 0
	if showBadge {
		badgeGap = 2
		if width-prefixW-rightPlainW-lipgloss.Width(badgePlain)-badgeGap-1 < 10 {
			showBadge = false
			badgeGap = 0
		}
	}
	badgeW := 0
	if showBadge {
		badgeW = lipgloss.Width(badgePlain)
	}

	rightReserve := rightPlainW
	if rightReserve > 0 {
		rightReserve += 1
	}
	maxNameW := width - prefixW - rightReserve - badgeW - badgeGap
	if maxNameW < 1 {
		maxNameW = 1
	}
	namePlain := truncateWidth(item.Name, maxNameW)

	repoPlain := ""
	repoGap := 0
	if item.Repo != "" {
		if slack := maxNameW - lipgloss.Width(namePlain); slack >= 10 {
			repoPlain = truncateWidth(item.Repo, slack-2)
			repoGap = 2
		}
	}

	used := prefixW + lipgloss.Width(namePlain) + repoGap + lipgloss.Width(repoPlain) + badgeW + rightPlainW
	gap := max(0, width-used)
	leftGap := 0
	rightGap := gap
	if showBadge {
		rightGap = 1
		if rightPlainW == 0 {
			rightGap = 0
		}
		leftGap = max(1, width-prefixW-lipgloss.Width(namePlain)-repoGap-lipgloss.Width(repoPlain)-badgeW-rightPlainW-rightGap)
	}

	var b strings.Builder
	if focused {
		b.WriteString(m.theme.accent.Render(pointer))
		b.WriteString(checkStyle.Render(checkPlain))
		b.WriteString(m.theme.rowActive.Render(" "))
		b.WriteString(m.theme.bodyBold.Render(namePlain))
		if repoPlain != "" {
			b.WriteString(m.theme.rowActive.Render("  "))
			b.WriteString(m.theme.muted.Render(repoPlain))
		}
		if showBadge {
			b.WriteString(m.theme.rowActive.Render(strings.Repeat(" ", leftGap)))
			b.WriteString(badgeStyle.Render(badgePlain))
		}
		if rightGap > 0 {
			b.WriteString(m.theme.rowActive.Render(strings.Repeat(" ", rightGap)))
		}
		if metricPlain != "" {
			b.WriteString(metricStyle.Render(metricPlain))
		}
		if instPlain != "" {
			b.WriteString(m.theme.statusInstalled.Render(instPlain))
		}
		return truncateStyledLine(m.theme.rowActive.Width(width).Render(b.String()), width)
	}

	b.WriteString(pointer)
	b.WriteString(checkStyle.Render(checkPlain))
	b.WriteByte(' ')
	b.WriteString(m.theme.body.Render(namePlain))
	if repoPlain != "" {
		b.WriteString("  ")
		b.WriteString(m.theme.muted.Render(repoPlain))
	}
	if showBadge {
		b.WriteString(strings.Repeat(" ", leftGap))
		b.WriteString(badgeStyle.Render(badgePlain))
	}
	if rightGap > 0 {
		b.WriteString(strings.Repeat(" ", rightGap))
	}
	if metricPlain != "" {
		b.WriteString(metricStyle.Render(metricPlain))
	}
	if instPlain != "" {
		b.WriteString(m.theme.statusInstalled.Render(instPlain))
	}
	return truncateStyledLine(b.String(), width)
}

func (m Model) renderDiscoverInspector(width, height int) string {
	if width < 14 || height < 5 || len(m.discoverItems) == 0 {
		return m.theme.inspector.
			Width(width).
			Height(height).
			Render(m.renderDiscoverInspectorEmpty(max(1, width-2), max(1, height-2)))
	}
	padX, padY := 2, 1
	if width < 32 || height < 10 {
		padX, padY = 1, 0
	}
	innerW := max(1, width-2-2*padX)
	innerH := max(1, height-2-2*padY)

	item := m.discoverItems[m.discoverCursor]
	lines := make([]string, 0, innerH)

	// Header: skill name + origin/official badge.
	badgeText, badgeStyle := m.originBadge(item)
	badge := badgeStyle.Render(badgeText)
	titleSpace := max(1, innerW-lipgloss.Width(badge)-1)
	nameStr := m.theme.title.Render(truncateWidth(item.Name, titleSpace))
	gap := max(1, innerW-lipgloss.Width(nameStr)-lipgloss.Width(badge))
	if lipgloss.Width(nameStr)+gap+lipgloss.Width(badge) <= innerW {
		lines = append(lines, nameStr+strings.Repeat(" ", gap)+badge)
	} else {
		lines = append(lines, nameStr)
	}
	lines = append(lines, m.theme.rule.Render(strings.Repeat("─", innerW)))

	// Stats line.
	if item.Origin == "live" && !item.Enriched {
		if errMsg, failed := m.lookupFailed[item.Key]; failed {
			if item.Installs > 0 {
				lines = append(lines, m.theme.muted.Render(truncateWidth("↓ "+formatCountDetail(item.Installs)+" installs", innerW)))
			}
			lines = append(lines, m.theme.statusWarn.Render(truncateWidth("Could not load GitHub details.", innerW)))
			if errMsg != "" && len(lines) < innerH {
				lines = append(lines, m.theme.muted.Render(truncateWidth(errMsg, innerW)))
			}
		} else {
			stat := "Loading GitHub details…"
			if item.Installs > 0 {
				stat = "↓ " + formatCountDetail(item.Installs) + " installs · " + stat
			}
			lines = append(lines, m.theme.accent.Render(truncateWidth(stat, innerW)))
		}
	} else {
		var stats []string
		if item.Stars > 0 {
			stats = append(stats, m.theme.star.Render("★ "+formatCountDetail(item.Stars)+" stars"))
		}
		if item.Installs > 0 {
			stats = append(stats, m.theme.muted.Render("↓ "+formatCountDetail(item.Installs)+" installs"))
		}
		if item.License != "" {
			stats = append(stats, m.theme.muted.Render(item.License))
		}
		if len(stats) > 0 {
			sep := m.theme.footerSep.Render(" · ")
			lines = append(lines, truncateStyledLine(strings.Join(stats, sep), innerW))
		}
	}

	// Category pills.
	if len(item.Categories) > 0 && len(lines) < innerH {
		for _, pl := range m.renderCategoryPillLines(item.Categories, innerW) {
			if len(lines) >= innerH {
				break
			}
			lines = append(lines, pl)
		}
	}

	// Reserve space at bottom for GitHub link, Dependencies, and Status.
	linkLines := m.buildInspectorLinkLines(item, innerW)
	depLines := m.buildInspectorDepLines(item, innerW)
	agentLines := m.buildInspectorAgentLines(item, innerW)
	reserve := 0
	if len(linkLines) > 0 {
		reserve += len(linkLines)
		if innerH >= 14 {
			reserve++
		}
	}
	if len(depLines) > 0 {
		reserve += len(depLines)
		if innerH >= 14 {
			reserve++
		}
	}
	if len(agentLines) > 0 {
		reserve += len(agentLines)
		if innerH >= 14 {
			reserve++
		}
	}

	// Description.
	if len(lines) < innerH {
		if innerH >= 12 && len(lines)+1 < innerH-reserve {
			lines = append(lines, "")
		}
		desc := item.Description
		if desc == "" {
			if item.Origin == "live" && !item.Enriched {
				desc = "Loading SKILL.md description…"
			} else {
				desc = "No description available."
			}
		}
		avail := max(1, innerH-len(lines)-reserve)
		wrapped := wrapWordsHard(desc, innerW)
		if len(wrapped) > avail {
			wrapped = wrapped[:avail]
			wrapped[avail-1] = truncateWidth(wrapped[avail-1], max(1, innerW-1)) + "…"
		}
		descStyle := m.theme.body
		if item.Description == "" {
			descStyle = m.theme.muted
		}
		for _, w := range wrapped {
			if len(lines) >= innerH {
				break
			}
			lines = append(lines, descStyle.Render(truncateWidth(w, innerW)))
		}
	}

	// GitHub link section.
	if len(linkLines) > 0 && len(lines) < innerH {
		if innerH >= 14 && len(lines)+len(linkLines) < innerH {
			lines = append(lines, "")
		}
		for _, ll := range linkLines {
			if len(lines) >= innerH {
				break
			}
			lines = append(lines, ll)
		}
	}

	// Related skills / dependencies section.
	if len(depLines) > 0 && len(lines) < innerH {
		if innerH >= 14 && len(lines)+len(depLines) < innerH {
			lines = append(lines, "")
		}
		for _, dl := range depLines {
			if len(lines) >= innerH {
				break
			}
			lines = append(lines, dl)
		}
	}

	// Per-agent status section.
	if len(agentLines) > 0 && len(lines) < innerH {
		if innerH >= 14 && len(lines)+1 < innerH {
			lines = append(lines, "")
		}
		for _, al := range agentLines {
			if len(lines) >= innerH {
				break
			}
			lines = append(lines, al)
		}
	}

	body := fitLines(lines, innerH)
	return m.theme.inspector.
		Padding(padY, padX).
		Width(width).
		Height(height).
		Render(body)
}

func (m Model) renderDiscoverInspectorEmpty(width, height int) string {
	lines := []string{m.theme.muted.Render(truncateWidth("Select a skill to inspect details.", width))}
	return fitLines(lines, height)
}

func (m Model) renderDiscoverDetailCompact(width, height int) string {
	if height <= 0 || len(m.discoverItems) == 0 {
		return fitLines([]string{m.theme.muted.Render(truncateWidth("No skill selected.", width))}, height)
	}
	item := m.discoverItems[m.discoverCursor]
	lines := make([]string, 0, height)

	// Line 1: name + stats.
	var stat string
	if item.Origin == "live" && !item.Enriched {
		if _, failed := m.lookupFailed[item.Key]; failed {
			stat = "details unavailable"
		} else {
			stat = "loading details…"
		}
	} else {
		var parts []string
		if item.Stars > 0 {
			parts = append(parts, "★ "+formatCountDetail(item.Stars))
		}
		if item.Installs > 0 {
			parts = append(parts, "↓ "+formatCountDetail(item.Installs))
		}
		stat = strings.Join(parts, " · ")
	}
	if stat != "" {
		statW := lipgloss.Width(stat)
		nameMax := max(1, width-statW-2)
		namePart := m.theme.bodyBold.Render(truncateWidth(item.Name, nameMax))
		pad := max(1, width-lipgloss.Width(namePart)-statW)
		statStyle := m.theme.muted
		if item.Stars > 0 && item.Enriched {
			statStyle = m.theme.star
		}
		lines = append(lines, truncateStyledLine(namePart+strings.Repeat(" ", pad)+statStyle.Render(stat), width))
	} else {
		lines = append(lines, m.theme.bodyBold.Render(truncateWidth(item.Name, width)))
	}

	var linkLine string
	if item.GitHubURL != "" {
		display := formatGitHubDisplay(item.GitHubURL, width)
		linkLine = osc8Link(item.GitHubURL, display, m.theme.link)
	} else if item.Repo != "" {
		linkLine = m.theme.muted.Render(truncateWidth(item.Repo, width))
	}

	var depLine string
	if height >= 5 && len(item.Depends) > 0 {
		depLine = m.renderCompactDepLine(item.Depends, width)
	}

	var agentLine string
	if height >= 4 {
		agentLine = m.renderCompactAgentLine(item.Name, width)
	}

	reserveBottom := 0
	if linkLine != "" {
		reserveBottom++
	}
	if depLine != "" {
		reserveBottom++
	}
	if agentLine != "" {
		reserveBottom++
	}

	// Description fills remaining space (up to 2 lines).
	if availDesc := height - len(lines) - reserveBottom; availDesc > 0 {
		desc := item.Description
		if desc == "" {
			if item.Origin == "live" && !item.Enriched {
				desc = "Loading SKILL.md description…"
			} else {
				desc = "No description available."
			}
		}
		maxDescLines := min(availDesc, 2)
		wrapped := wrapWordsHard(desc, width)
		for i := 0; i < min(len(wrapped), maxDescLines); i++ {
			line := wrapped[i]
			if i == maxDescLines-1 && len(wrapped) > maxDescLines {
				line = truncateWidth(line, max(1, width-1)) + "…"
			}
			lines = append(lines, m.theme.body.Render(truncateWidth(line, width)))
		}
	}

	if linkLine != "" && len(lines) < height {
		lines = append(lines, linkLine)
	}
	if depLine != "" && len(lines) < height {
		lines = append(lines, depLine)
	}
	if agentLine != "" && len(lines) < height {
		lines = append(lines, agentLine)
	}
	return fitLines(lines, height)
}

func (m Model) renderCompactDepLine(deps []string, width int) string {
	label := m.theme.sectionLabel.Render("Deps: ")
	labelW := lipgloss.Width(label)
	if labelW >= width {
		return ""
	}
	sep := m.theme.footerSep.Render(" · ")
	var parts []string
	for _, d := range deps {
		if m.isSkillInstalled(d) {
			parts = append(parts, m.theme.statusInstalled.Render(d+" ✓"))
		} else {
			parts = append(parts, m.theme.statusWarn.Render(d+" ○"))
		}
	}
	return truncateStyledLine(label+strings.Join(parts, sep), width)
}

func (m Model) renderCompactAgentLine(skillName string, width int) string {
	label := m.theme.sectionLabel.Render("Agents: ")
	labelW := lipgloss.Width(label)
	if labelW >= width {
		return ""
	}
	configured := m.configuredAgents()
	if len(configured) == 0 {
		return truncateStyledLine(label+m.theme.muted.Render(truncateWidth("none (press 3)", width-labelW)), width)
	}
	sep := m.theme.footerSep.Render(" · ")
	parts := make([]string, 0, len(configured))
	for _, a := range configured {
		symbol := "○ "
		style := m.theme.statusAbsent
		if m.isAgentSkillInstalled(a.Command, skillName) {
			symbol = "● "
			style = m.theme.statusInstalled
		}
		parts = append(parts, style.Render(symbol+a.Name))
	}
	return truncateStyledLine(label+strings.Join(parts, sep), width)
}

func (m Model) originBadge(item DiscoverItem) (string, lipgloss.Style) {
	if item.Official {
		return "Official", m.theme.badgeOfficial
	}
	switch item.Origin {
	case "live":
		return "skills.sh", m.theme.badgeCustom
	case "github":
		return "GitHub", m.theme.badgeCustom
	default:
		return "Catalog", m.theme.badgeBuiltin
	}
}

func (m Model) renderCategoryPillLines(cats []string, maxW int) []string {
	if len(cats) == 0 {
		return nil
	}
	// Render flush-left with no stray pill padding so it aligns with the header and stats line.
	clean := make([]string, 0, len(cats))
	for _, c := range cats {
		if s := strings.TrimSpace(c); s != "" {
			clean = append(clean, s)
		}
	}
	if len(clean) == 0 {
		return nil
	}
	wrapped := wrapWordsHard(strings.Join(clean, " · "), maxW)
	lines := make([]string, 0, len(wrapped))
	for _, w := range wrapped {
		lines = append(lines, m.theme.muted.Render(truncateWidth(w, maxW)))
	}
	return lines
}

func (m Model) buildInspectorLinkLines(item DiscoverItem, innerW int) []string {
	var lines []string
	if item.GitHubURL != "" {
		lines = append(lines, m.theme.sectionLabel.Render("GitHub"))
		display := formatGitHubDisplay(item.GitHubURL, innerW)
		lines = append(lines, osc8Link(item.GitHubURL, display, m.theme.link))
		return lines
	}
	if item.Repo != "" {
		lines = append(lines, m.theme.sectionLabel.Render("Repository"))
		lines = append(lines, m.theme.muted.Render(truncateWidth(item.Repo, innerW)))
	}
	return lines
}

func (m Model) buildInspectorDepLines(item DiscoverItem, innerW int) []string {
	if len(item.Depends) == 0 {
		return nil
	}
	lines := []string{m.theme.sectionLabel.Render("Dependencies")}
	sepPlain := " · "
	sep := m.theme.footerSep.Render(sepPlain)

	var curParts []string
	curW := 0
	rows := 0
	const maxRows = 2
	for i, d := range item.Depends {
		installed := m.isSkillInstalled(d)
		tokenPlain := d + " ○"
		tokenStyled := m.theme.statusWarn.Render(tokenPlain)
		if installed {
			tokenPlain = d + " ✓"
			tokenStyled = m.theme.statusInstalled.Render(tokenPlain)
		}
		tw := lipgloss.Width(tokenPlain)
		need := tw
		if curW > 0 {
			need += lipgloss.Width(sepPlain)
		}
		if len(curParts) > 0 && curW+need > innerW {
			lines = append(lines, strings.Join(curParts, sep))
			rows++
			if rows >= maxRows {
				rem := len(item.Depends) - i
				if rem > 0 {
					lines[len(lines)-1] = truncateStyledLine(lines[len(lines)-1]+m.theme.muted.Render(fmt.Sprintf(" +%d more", rem)), innerW)
				}
				return lines
			}
			curParts = nil
			curW = 0
		}
		curParts = append(curParts, tokenStyled)
		if curW > 0 {
			curW += lipgloss.Width(sepPlain) + tw
		} else {
			curW = tw
		}
	}
	if len(curParts) > 0 {
		lines = append(lines, truncateStyledLine(strings.Join(curParts, sep), innerW))
	}
	return lines
}

func (m Model) buildInspectorAgentLines(item DiscoverItem, innerW int) []string {
	configured := m.configuredAgents()
	if len(configured) == 0 {
		lines := []string{m.theme.sectionLabel.Render("Status")}
		for _, w := range wrapWords("No agents set · press 3 to choose", innerW) {
			lines = append(lines, m.theme.muted.Render(truncateWidth(w, innerW)))
		}
		return lines
	}

	var installedAgents []agents.Agent
	for _, a := range configured {
		if m.isAgentSkillInstalled(a.Command, item.Name) {
			installedAgents = append(installedAgents, a)
		}
	}

	// Clean summary when none or all agents have this skill — no repetitive path wall.
	if len(installedAgents) == 0 {
		lines := []string{
			m.theme.sectionLabel.Render("Status"),
			m.theme.statusAbsent.Render(truncateWidth("○ Not installed", innerW)),
		}
		target := fmt.Sprintf("Enter installs to %d agents", len(configured))
		if len(configured) == 1 {
			target = "Enter installs to " + configured[0].Name
		}
		lines = append(lines, m.theme.muted.Render(truncateWidth(target, innerW)))
		return lines
	}
	if len(installedAgents) == len(configured) {
		summary := fmt.Sprintf("✓ Installed for all %d agents", len(configured))
		if len(configured) == 1 {
			summary = "✓ Installed for " + configured[0].Name
		}
		lines := []string{
			m.theme.sectionLabel.Render("Status"),
			m.theme.statusInstalled.Render(truncateWidth(summary, innerW)),
		}
		if hints := collectReloadHints(installedAgents); hints != "" {
			lines = append(lines, m.theme.muted.Render(truncateWidth("Reload: "+hints, innerW)))
		}
		return lines
	}

	// Partial install: compact wrapped badges without repeating every folder path.
	lines := []string{m.theme.sectionLabel.Render(fmt.Sprintf("Status (%d/%d installed)", len(installedAgents), len(configured)))}
	sepPlain := " · "
	sep := m.theme.footerSep.Render(sepPlain)
	var curParts []string
	curW := 0
	for _, a := range configured {
		installed := m.isAgentSkillInstalled(a.Command, item.Name)
		plain := "○ " + a.Name
		styled := m.theme.statusAbsent.Render(plain)
		if installed {
			plain = "✓ " + a.Name
			styled = m.theme.statusInstalled.Render(plain)
		}
		pw := lipgloss.Width(plain)
		need := pw
		if curW > 0 {
			need += lipgloss.Width(sepPlain)
		}
		if len(curParts) > 0 && curW+need > innerW {
			lines = append(lines, strings.Join(curParts, sep))
			curParts = nil
			curW = 0
		}
		curParts = append(curParts, styled)
		if curW > 0 {
			curW += lipgloss.Width(sepPlain) + pw
		} else {
			curW = pw
		}
	}
	if len(curParts) > 0 {
		lines = append(lines, truncateStyledLine(strings.Join(curParts, sep), innerW))
	}
	if hints := collectReloadHints(installedAgents); hints != "" {
		lines = append(lines, m.theme.muted.Render(truncateWidth("Reload: "+hints, innerW)))
	}
	return lines
}

func safeGitHubURL(raw string) bool {
	if raw == "" {
		return false
	}
	for _, r := range raw {
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == ' ' || r == '\\' {
			return false
		}
	}
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	return u.Scheme == "https" &&
		strings.EqualFold(u.Host, "github.com") &&
		u.User == nil &&
		u.Path != "" &&
		u.Path != "/"
}

func formatGitHubDisplay(rawURL string, maxW int) string {
	display := strings.TrimPrefix(sanitizeOneLine(rawURL), "https://")
	return truncateWidth(display, maxW)
}

func osc8Link(rawURL, display string, style lipgloss.Style) string {
	styled := style.Render(display)
	if !safeGitHubURL(rawURL) {
		return styled
	}
	return "\x1b]8;;" + rawURL + "\x1b\\" + styled + "\x1b]8;;\x1b\\"
}

func sanitizeOneLine(s string) string {
	if s == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		if s[i] == 0x1b {
			i = skipEscapeSeq(s, i)
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		i += size
		if r == utf8.RuneError && size == 1 {
			continue
		}
		if r == '\r' || r == '\n' || r == '\t' {
			b.WriteByte(' ')
		} else if unicode.IsControl(r) || skills.IsHiddenUnicode(r) {
			continue
		} else {
			b.WriteRune(r)
		}
	}
	return strings.TrimSpace(b.String())
}

func formatCount(n int) string {
	switch {
	case n < 1000:
		return fmt.Sprintf("%d", n)
	case n < 10000:
		return trimDotZero(fmt.Sprintf("%.1f", float64(n)/1000)) + "k"
	case n < 1000000:
		return fmt.Sprintf("%dk", n/1000)
	default:
		return trimDotZero(fmt.Sprintf("%.1f", float64(n)/1000000)) + "M"
	}
}

func formatCountDetail(n int) string {
	switch {
	case n < 1000:
		return fmt.Sprintf("%d", n)
	case n < 1000000:
		return trimDotZero(fmt.Sprintf("%.1f", float64(n)/1000)) + "k"
	default:
		return trimDotZero(fmt.Sprintf("%.1f", float64(n)/1000000)) + "M"
	}
}

func trimDotZero(s string) string {
	return strings.TrimSuffix(s, ".0")
}

func formatComma(n int) string {
	s := fmt.Sprintf("%d", n)
	if len(s) <= 3 {
		return s
	}
	var b strings.Builder
	rem := len(s) % 3
	if rem > 0 {
		b.WriteString(s[:rem])
		b.WriteByte(',')
	}
	for i := rem; i < len(s); i += 3 {
		if i > rem {
			b.WriteByte(',')
		}
		b.WriteString(s[i : i+3])
	}
	return b.String()
}

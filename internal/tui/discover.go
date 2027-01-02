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
	"github.com/zaki2993/skillparcel/internal/project"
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

// The folder category comes before "All". Its index is -1, so index 0 is
// always "All".
const (
	folderCategory = "For this folder"
	folderCatIdx   = -1
)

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
	Copies      int    // Other repositories with this skill.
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

// suggestedMsg holds the skills for the folder. It is sent once.
type suggestedMsg []project.Suggestion

func (m Model) suggestCmd() tea.Cmd {
	dir, home, cat := m.projectDir, m.home, m.catalog
	if dir == "" {
		return nil
	}
	return func() tea.Msg { return suggestedMsg(project.Suggest(project.Detect(dir, home), cat)) }
}

func newSearchInput(catalogCount int, t theme) textinput.Model {
	in := textinput.New()
	in.Placeholder = searchPlaceholder(catalogCount)
	in.CharLimit = 200
	in.Prompt = ""
	in.SetStyles(inputStyles(t))
	in.Blur()
	return in
}

func searchPlaceholder(catalogCount int) string {
	if catalogCount > 0 {
		return fmt.Sprintf("Search %s skills, or paste owner/repo", formatComma(catalogCount))
	}
	return "Search skills, or paste owner/repo"
}

// inputStyles makes every text field use the theme colors.
func inputStyles(t theme) textinput.Styles {
	styles := textinput.DefaultStyles(t.isDark)
	styles.Focused.Text = t.title.Bold(false)
	styles.Focused.Placeholder = t.muted
	styles.Blurred.Text = t.body
	styles.Blurred.Placeholder = t.muted
	styles.Cursor.Color = t.accent.GetForeground()
	return styles
}

func (m *Model) refreshSearchTheme() {
	m.searchInput.SetStyles(inputStyles(m.theme))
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
		Copies:      e.Copies,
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
		m.discoverCatIdx = m.stepCategory(-1)
		m.discoverCursor = 0
		m.rebuildDiscoverItems()
		cmd := m.maybeLookupFocused()
		return m, cmd
	case key.Matches(msg, m.keys.Right, m.keys.NextCat):
		if m.discoverRepoMode {
			return m, nil
		}
		m.discoverCatIdx = m.stepCategory(1)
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

func (m Model) firstCatIdx() int {
	if len(m.suggestions) > 0 {
		return folderCatIdx
	}
	return 0
}

// stepCategory returns the category that is delta places away, around the end.
func (m Model) stepCategory(delta int) int {
	first := m.firstCatIdx()
	n := len(discoverCategories) - first
	return first + (m.discoverCatIdx-first+delta+n)%n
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

	if repo, _, ok := update.ParseGitHubSource(update.NormalizeGitHubLink(q)); ok {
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
	var catEntries []catalog.Entry
	if cat == folderCategory {
		for _, s := range m.suggestions {
			if catalog.Matches(s.Entry, query) {
				catEntries = append(catEntries, s.Entry)
			}
		}
		// The popular order of this list is the order of the suggestions.
		if m.discoverSort != catalog.SortPopular {
			slices.SortStableFunc(catEntries, func(a, b catalog.Entry) int {
				return compareDiscoverItems(entryToDiscoverItem(a), entryToDiscoverItem(b), m.discoverSort)
			})
		}
	} else {
		catEntries = m.catalog.Filter(catalog.Query{Category: cat, Text: query, Sort: m.discoverSort})
	}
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
	if m.discoverCatIdx == folderCatIdx && len(m.suggestions) > 0 {
		return folderCategory
	}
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
	case catalog.SortPopular:
		if n := cmp.Compare(float64(b.Installs)*float64(b.Stars), float64(a.Installs)*float64(a.Stars)); n != 0 {
			return n
		}
		return compareDiscoverItems(a, b, catalog.SortStars)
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
	case catalog.SortPopular:
		return catalog.SortStars
	case catalog.SortStars:
		return catalog.SortInstalls
	case catalog.SortInstalls:
		return catalog.SortName
	default:
		return catalog.SortPopular
	}
}

func sortSummaryLabel(s catalog.SortBy) string {
	switch s {
	case catalog.SortInstalls:
		return "most installs first"
	case catalog.SortName:
		return "sorted by name"
	case catalog.SortPopular:
		return "popular first"
	default:
		return "most stars first"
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
	m.health.stale = true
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
	lines := []string{m.renderDiscoverSearchLine(width)}
	if height >= 6 {
		if height >= 16 {
			lines = append(lines, "")
		}
		lines = append(lines, m.renderCategoryChips(width))
	}
	if height >= 10 {
		lines = append(lines, "")
	}

	bodyH := max(1, height-len(lines))
	var body string
	if m.width >= 90 && width >= 68 && len(m.discoverItems) > 0 {
		leftW := min(96, (width-paneGap)*58/100)
		body = m.joinPanes(m.renderDiscoverListPane(leftW, bodyH), m.renderDiscoverInspector(width-paneGap-leftW, bodyH), leftW, bodyH)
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

func (m Model) renderDiscoverSearchLine(width int) string {
	style := m.theme.muted
	if m.searchFocused {
		style = m.theme.accent.Bold(true)
	}
	inputW := max(1, width-2)
	in := m.searchInput
	in.Placeholder = truncateWidth(searchPlaceholder(len(m.catalog.Entries)), inputW)
	fitTextInput(&in, max(1, inputW-1))
	return truncateStyledLine(style.Render("/ ")+in.View(), width)
}

func (m Model) renderCategoryChips(width int) string {
	if width <= 0 {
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
	labels := discoverCategories
	if len(m.suggestions) > 0 {
		labels = append([]string{folderCategory}, labels...)
	}
	active := m.discoverCatIdx - m.firstCatIdx()
	if active < 0 || active >= len(labels) {
		active = 0
	}

	chipStyle := func(idx int) lipgloss.Style {
		if idx == active {
			return m.theme.chipActive
		}
		return m.theme.chipInactive
	}
	chipWidth := func(idx int) int {
		return lipgloss.Width(chipStyle(idx).Render(labels[idx]))
	}

	// Expand symmetrically around active chip so it stays visible on one line.
	left, right := active, active
	used := chipWidth(active)
	if used > width {
		label := truncateWidth(labels[active], max(1, width-2))
		return truncateStyledLine(m.theme.chipActive.Render(label), width)
	}

	for {
		expanded := false
		if right+1 < len(labels) {
			nextW := chipWidth(right + 1)
			indicatorW := 0
			if left > 0 {
				indicatorW += 2
			}
			if right+2 < len(labels) {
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
			if right+1 < len(labels) {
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
		parts = append(parts, chipStyle(i).Render(labels[i]))
	}
	if right < len(labels)-1 {
		parts = append(parts, m.theme.muted.Render(" ›"))
	}
	return truncateStyledLine(strings.Join(parts, ""), width)
}

func (m Model) renderDiscoverStacked(width, height int) string {
	if height <= 6 || len(m.discoverItems) == 0 {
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
	detail := m.renderDiscoverDetailCompact(width, detailH)
	return lipgloss.JoinVertical(lipgloss.Left, listPane, m.hairline(width), detail)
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
	title := fmt.Sprintf("%s %s", formatComma(count), pluralize(count, "skill", "skills"))
	if m.discoverRepoMode && m.discoverRepoQuery != "" {
		title += " in " + sanitizeOneLine(m.discoverRepoQuery)
	}
	var parts []string
	if checked := m.checkedCount(); checked > 0 {
		parts = append(parts, fmt.Sprintf("%d checked", checked))
	}
	parts = append(parts, sortSummaryLabel(m.discoverSort))
	switch {
	case m.discoverSearching && m.discoverRepoMode:
		parts = append(parts, "loading…")
	case m.discoverSearching:
		parts = append(parts, "searching skills.sh…")
	case m.discoverLiveCount > 0:
		parts = append(parts, fmt.Sprintf("%d from skills.sh", m.discoverLiveCount))
	}
	return m.heading(title, strings.Join(parts, " · "), width)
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

// itemMetric is the popularity number of a skill.
func itemMetric(item DiscoverItem) string {
	switch {
	case item.Stars > 0:
		return "★ " + formatCount(item.Stars)
	case item.Installs > 0:
		return "↓ " + formatCount(item.Installs)
	default:
		return ""
	}
}

func (m Model) renderDiscoverRow(idx, width int) string {
	item := m.discoverItems[idx]
	r := m.theme.newRow(width, idx == m.discoverCursor)

	const metricW, markW, groupW = 6, 2, 9
	nameW := width - 6 - markW
	showMetric := width >= 28
	if showMetric {
		nameW -= metricW + 2
	}
	showGroup := width >= 84
	if showGroup {
		nameW -= groupW + 2
	}
	repoW := 0
	if nameW >= 36 {
		full := nameW - 2
		nameW = min(36, full*54/100)
		repoW = full - nameW
	}

	r.checkbox(m.discoverChecked[item.Key])
	r.name(item.Name, max(1, nameW))
	if repoW > 0 {
		r.space(2)
		r.cell(r.quiet(), item.Repo, repoW)
	}
	if showGroup {
		group := ""
		switch {
		case item.Origin == "live":
			group = "skills.sh"
		case item.Origin == "github":
			group = "GitHub"
		case len(item.Categories) > 0:
			group = item.Categories[0]
		}
		r.space(2)
		r.cell(r.quiet(), group, groupW)
	}
	if showMetric {
		r.space(2)
		r.cellRight(r.quiet(), itemMetric(item), metricW)
	}
	if m.isSkillInstalled(item.Name) {
		r.cellRight(m.theme.statusInstalled, "✓", markW)
	} else {
		r.space(markW)
	}
	return r.String()
}

func (m Model) renderDiscoverInspector(width, height int) string {
	d := m.newDetail(width, height)
	if len(m.discoverItems) == 0 {
		return d.String()
	}
	item := m.discoverItems[m.discoverCursor]
	d.add(m.theme.title.Render(truncateWidth(item.Name, d.w)))

	// Popularity and license, or the state of the live lookup.
	var stats []string
	if item.Stars > 0 {
		stats = append(stats, "★ "+formatCountDetail(item.Stars)+" stars")
	}
	if item.Installs > 0 {
		stats = append(stats, "↓ "+formatCountDetail(item.Installs)+" installs")
	}
	if item.License != "" {
		stats = append(stats, sanitizeOneLine(item.License))
	}
	if len(stats) > 0 {
		d.add(m.theme.body.Render(truncateWidth(strings.Join(stats, "   "), d.w)))
	}
	if item.Origin == "live" && !item.Enriched {
		if errMsg, failed := m.lookupFailed[item.Key]; failed {
			d.text(m.theme.statusWarn, "Could not load GitHub details.")
			if errMsg != "" {
				d.text(m.theme.muted, errMsg)
			}
		} else {
			d.text(m.theme.accent, "Loading GitHub details…")
		}
	}
	origin, originStyle := m.originLabel(item)
	groups := originStyle.Render(origin)
	if cats := strings.Join(item.Categories, ", "); cats != "" {
		groups += m.theme.muted.Render("   " + sanitizeOneLine(cats))
	}
	d.add(groups)
	for _, note := range m.discoverNotes(item) {
		d.text(m.theme.muted, note)
	}

	blocks := [][]string{
		m.buildInspectorAgentLines(item, d.w),
		m.buildInspectorDepLines(item, d.w),
		m.buildInspectorLinkLines(item, d.w),
	}
	gap := 0
	if d.h >= roomyH {
		gap = 1
	}
	reserve := gap
	for _, block := range blocks {
		if len(block) > 0 {
			reserve += len(block) + gap
		}
	}

	desc, descStyle := sanitizeOneLine(item.Description), m.theme.body
	if desc == "" {
		desc, descStyle = "No description available.", m.theme.muted
		if item.Origin == "live" && !item.Enriched {
			desc = "Loading SKILL.md description…"
		}
	}
	avail := max(1, d.room()-reserve)
	wrapped := wrapWordsHard(desc, d.w)
	if len(wrapped) > avail {
		wrapped = wrapped[:avail]
		wrapped[avail-1] = cutLine(wrapped[avail-1], d.w)
	}
	if gap == 1 {
		d.add("")
	}
	d.add(styledLines(descStyle, wrapped)...)

	for _, block := range blocks {
		if len(block) > 0 {
			d.section(block[0], block[1:]...)
		}
	}
	return d.String()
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
		stat = strings.Join(parts, "   ")
	}
	if stat != "" {
		statW := lipgloss.Width(stat)
		nameMax := max(1, width-statW-2)
		namePart := m.theme.bodyBold.Render(truncateWidth(item.Name, nameMax))
		pad := max(1, width-lipgloss.Width(namePart)-statW)
		lines = append(lines, truncateStyledLine(namePart+strings.Repeat(" ", pad)+m.theme.muted.Render(stat), width))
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

	// On a short screen a note matters more than the link.
	notes := m.discoverNotes(item)
	if len(notes) > 0 && height < 5 {
		linkLine = ""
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

	// The notes come before the description, and leave it at least one line.
	for _, note := range notes {
		if len(lines)+reserveBottom+1 < height {
			lines = append(lines, m.theme.muted.Render(truncateWidth(note, width)))
		}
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
				line = cutLine(line, width)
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
	return m.compactLine("Needs ", m.depTokens(deps), width)
}

func (m Model) renderCompactAgentLine(skillName string, width int) string {
	configured := m.configuredAgents()
	if len(configured) == 0 {
		return m.theme.muted.Render(truncateWidth("No agents set. Press 3 to choose.", width))
	}
	return m.compactLine("Agents ", m.agentTokens(configured, skillName), width)
}

func (m Model) compactLine(label string, tokens []string, width int) string {
	line := m.theme.muted.Render(label) + strings.Join(tokens, "  ")
	for shown := len(tokens) - 1; shown > 0 && lipgloss.Width(line) > width; shown-- {
		line = m.theme.muted.Render(label) + strings.Join(tokens[:shown], "  ") +
			m.theme.muted.Render(fmt.Sprintf("  +%d more", len(tokens)-shown))
	}
	return truncateStyledLine(line, width)
}

// mark shows a check for present items and a hollow dot for the rest.
func (m Model) mark(on bool, off lipgloss.Style, name string) string {
	if on {
		return m.theme.statusInstalled.Render("✓ " + name)
	}
	return off.Render("○ " + name)
}

func (m Model) depTokens(deps []string) []string {
	out := make([]string, len(deps))
	for i, name := range deps {
		out[i] = m.mark(m.isSkillInstalled(name), m.theme.statusWarn, name)
	}
	return out
}

func (m Model) agentTokens(list []agents.Agent, skillName string) []string {
	out := make([]string, len(list))
	for i, a := range list {
		out[i] = m.mark(m.isAgentSkillInstalled(a.Command, skillName), m.theme.muted, a.Name)
	}
	return out
}

// flowTokens puts styled tokens on as few lines as possible.
func flowTokens(tokens []string, width int) []string {
	var lines []string
	cur := ""
	for _, token := range tokens {
		if cur != "" && lipgloss.Width(cur)+2+lipgloss.Width(token) > width {
			lines = append(lines, cur)
			cur = ""
		}
		if cur != "" {
			cur += "  "
		}
		cur += token
	}
	if cur != "" {
		lines = append(lines, cur)
	}
	return lines
}

func (m Model) originLabel(item DiscoverItem) (string, lipgloss.Style) {
	if item.Official {
		return "Official", m.theme.statusInstalled
	}
	switch item.Origin {
	case "live":
		return "From skills.sh", m.theme.muted
	case "github":
		return "From GitHub", m.theme.muted
	default:
		return "Catalog", m.theme.muted
	}
}

// discoverNotes says why a skill is suggested and where else it is.
func (m Model) discoverNotes(item DiscoverItem) []string {
	var notes []string
	if m.activeDiscoverCategory() == folderCategory {
		for _, s := range m.suggestions {
			if catalogKey(s.Entry.Repo, s.Entry.Path) == item.Key {
				notes = append(notes, sanitizeOneLine(s.Tech.Reason()))
				break
			}
		}
	}
	if item.Copies > 0 {
		notes = append(notes, fmt.Sprintf("Also in %d other %s.", item.Copies, pluralize(item.Copies, "repository", "repositories")))
	}
	return notes
}

// The inspector blocks below return a label followed by its lines.

func (m Model) buildInspectorLinkLines(item DiscoverItem, innerW int) []string {
	if item.GitHubURL != "" {
		return []string{"GitHub", osc8Link(item.GitHubURL, formatGitHubDisplay(item.GitHubURL, innerW), m.theme.link)}
	}
	if item.Repo != "" {
		return []string{"Repository", m.theme.body.Render(truncateWidth(item.Repo, innerW))}
	}
	return nil
}

func (m Model) buildInspectorDepLines(item DiscoverItem, innerW int) []string {
	if len(item.Depends) == 0 {
		return nil
	}
	const maxRows = 3
	tokens := m.depTokens(item.Depends)
	rows := flowTokens(tokens, innerW)
	if len(rows) > maxRows {
		shown := len(tokens)
		for shown > 1 && len(flowTokens(tokens[:shown], innerW)) >= maxRows {
			shown--
		}
		rows = append(flowTokens(tokens[:shown], innerW), m.theme.muted.Render(fmt.Sprintf("and %d more", len(tokens)-shown)))
	}
	return append([]string{"Dependencies"}, rows...)
}

func (m Model) buildInspectorAgentLines(item DiscoverItem, innerW int) []string {
	configured := m.configuredAgents()
	if len(configured) == 0 {
		return append([]string{"Status"}, styledLines(m.theme.body, wrapWords("No agents set. Press 3 to choose.", innerW))...)
	}

	var installed []agents.Agent
	for _, a := range configured {
		if m.isAgentSkillInstalled(a.Command, item.Name) {
			installed = append(installed, a)
		}
	}
	target := fmt.Sprintf("all %d agents", len(configured))
	if len(configured) == 1 {
		target = configured[0].Name
	}

	var lines []string
	switch len(installed) {
	case 0:
		return []string{"Status",
			m.theme.body.Render(truncateWidth("○ Not installed", innerW)),
			m.theme.muted.Render(truncateWidth("Press enter to install for "+target+".", innerW)),
		}
	case len(configured):
		lines = []string{"Status", m.theme.statusInstalled.Render(truncateWidth("✓ Installed for "+target, innerW))}
	default:
		label := fmt.Sprintf("Status (%d/%d installed)", len(installed), len(configured))
		lines = append([]string{label}, flowTokens(m.agentTokens(configured, item.Name), innerW)...)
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
	display := strings.TrimPrefix(sanitizeOneLine(rawURL), "https://github.com/")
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

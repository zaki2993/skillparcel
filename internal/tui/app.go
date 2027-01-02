package tui

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/zaki2993/skillparcel/internal/agents"
	"github.com/zaki2993/skillparcel/internal/catalog"
	"github.com/zaki2993/skillparcel/internal/github"
	"github.com/zaki2993/skillparcel/internal/health"
	"github.com/zaki2993/skillparcel/internal/project"
	"github.com/zaki2993/skillparcel/internal/registry"
	"github.com/zaki2993/skillparcel/internal/store"
)

const (
	defaultWidth  = 80
	defaultHeight = 24
	brandName     = "skillparcel"
)

// Tab identifies one top-level screen in the interface.
type Tab int

const (
	TabDiscover Tab = iota
	TabInstalled
	TabAgents
	TabHealth
	TabParcels
	tabCount
)

// Title returns the display name of t.
func (t Tab) Title() string {
	switch t {
	case TabDiscover:
		return "Discover"
	case TabInstalled:
		return "Installed"
	case TabAgents:
		return "Agents"
	case TabHealth:
		return "Health"
	case TabParcels:
		return "Parcels"
	default:
		return "Discover"
	}
}

func normalizeTab(t Tab) Tab {
	if t < 0 || t >= tabCount {
		return TabDiscover
	}
	return t
}

// Options configures a TUI session.
type Options struct {
	Home         string
	ConfigPath   string
	StatePath    string
	Config       store.Config
	ConfigFound  bool
	State        store.State
	AllAgents    []agents.Agent
	Detections   []agents.Detection
	LookPath     func(string) (string, error)
	ActiveAgents []string
	InitialTab   Tab
	In           io.Reader
	Out          io.Writer

	// Optional Discover tab dependencies and tuning (all nil-safe).
	CacheDir         string
	ProjectDir       string // The folder to suggest skills for. Empty for none.
	ClaudeDir        string // Default Home/.claude. The Health tab reads it.
	CodexDir         string // Default Home/.codex.
	Catalog          *catalog.Catalog
	SearchFn         func(ctx context.Context, query string, limit int) ([]registry.Result, error)
	LookupFn         func(ctx context.Context, source, skillID string) (registry.Detail, error)
	RepoBrowseFn     func(ctx context.Context, repo github.Repo) ([]DiscoverItem, error)
	PrepareInstallFn func(ctx context.Context, items []DiscoverItem) ([]PreparedSkill, error)
	SearchDebounce   time.Duration // Defaults to DefaultSearchDebounce via CLI; <= 0 disables delay for instant unit tests.
}

// Run starts the full-screen Bubble Tea program until the user quits.
func Run(opts Options) error {
	m := NewModel(opts)
	var progOpts []tea.ProgramOption
	if opts.In != nil {
		progOpts = append(progOpts, tea.WithInput(opts.In))
	}
	if opts.Out != nil {
		progOpts = append(progOpts, tea.WithOutput(opts.Out))
	}
	_, err := tea.NewProgram(m, progOpts...).Run()
	return normalizeRunError(err)
}

func normalizeRunError(err error) error {
	if errors.Is(err, tea.ErrInterrupted) {
		return nil
	}
	return err
}

// Model is the root Bubble Tea v2 model for the Skillparcel shell.
type Model struct {
	tab          Tab
	activeAgents []string
	width        int
	height       int
	theme        theme
	keys         keyMap

	home             string
	configPath       string
	statePath        string
	cacheDir         string
	config           store.Config
	savedAgents      []string
	savedSelected    map[string]bool
	savedAllAgents   []agents.Agent
	savedDetections  []agents.Detection
	preservedCustom  []store.CustomAgent
	firstRun         bool
	quitArmed        bool
	state            store.State
	allAgents        []agents.Agent
	detections       []agents.Detection
	agentSkillCounts map[string]int
	lookPath         func(string) (string, error)
	selected         map[string]bool
	agentCursor      int

	status       string
	statusTone   statusTone
	modal        modalState
	viewer       *viewerState
	viewerSeq    int
	viewerCancel context.CancelFunc

	// Discover tab state.
	catalog                catalog.Catalog
	searchFn               func(ctx context.Context, query string, limit int) ([]registry.Result, error)
	lookupFn               func(ctx context.Context, source, skillID string) (registry.Detail, error)
	repoBrowseFn           func(ctx context.Context, repo github.Repo) ([]DiscoverItem, error)
	useLiveDefaults        bool
	warmedUp               bool
	searchDebounce         time.Duration
	searchInput            textinput.Model
	searchFocused          bool
	discoverCatIdx         int
	discoverSort           catalog.SortBy
	projectDir             string
	suggestions            []project.Suggestion
	discoverCursor         int
	discoverChecked        map[string]bool
	discoverCheckedItems   map[string]DiscoverItem
	discoverSearchSeq      int
	discoverLookupSeq      int
	discoverSearchCancel   context.CancelFunc
	discoverPrefetchCancel context.CancelFunc
	discoverSearchPending  *discoverSearchTickMsg
	discoverFocusedKey     string
	discoverSearching      bool
	discoverSearchErr      string
	discoverFallbackRepo   string
	discoverFallbackErr    string
	discoverStatusOwned    bool
	discoverLiveRaw        []registry.Result
	discoverLivePool       map[string]registry.Result
	discoverRepoMode       bool
	discoverRepoQuery      string
	discoverRepoItems      []DiscoverItem
	discoverItems          []DiscoverItem
	discoverLiveCount      int
	searchCache            map[string][]registry.Result
	searchCacheAt          map[string]time.Time
	repoBrowseCache        map[string][]DiscoverItem
	repoBrowseCacheAt      map[string]time.Time
	lookupCache            map[string]registry.Detail
	lookupCacheAt          map[string]time.Time
	lookupInFlight         map[string]bool
	lookupFailed           map[string]string
	installedSkills        map[string]bool
	installedByAgent       map[string]map[string]bool
	installedPaths         map[string]map[string]string

	// Install flow state.
	prepareInstallFn func(ctx context.Context, items []DiscoverItem) ([]PreparedSkill, error)
	packSeq          int
	installSeq       int
	installCancel    context.CancelFunc
	// installFallbackQuery is the Discover search to open when a missing-dependency fetch fails.
	installFallbackQuery string

	// Installed tab state.
	installedItems  []installedSkillItem
	installedCursor int

	// Parcels tab state.
	parcelRows   []parcelRow
	parcelCursor int

	// Health tab state.
	health healthState

	// Update flow state.
	updateSeq       int
	updateCancel    context.CancelFunc
	checkingUpdates bool
	updateAvailable map[string]bool
}

// NewModel returns an initialized shell model from opts.
func NewModel(opts Options) Model {
	lookPath := opts.LookPath
	if lookPath == nil {
		lookPath = exec.LookPath
	}

	all := slices.Clone(opts.AllAgents)
	dets := slices.Clone(opts.Detections)
	if len(all) == 0 && len(dets) > 0 {
		all = make([]agents.Agent, len(dets))
		for i, d := range dets {
			all[i] = d.Agent
		}
	}
	if len(all) > 0 && len(dets) == 0 {
		dets = agents.Detect(all, lookPath)
	}

	hasSetupContext := opts.ConfigPath != "" || opts.ConfigFound || len(opts.Config.Agents) > 0 || len(all) > 0
	firstRun := hasSetupContext && (!opts.ConfigFound || len(opts.Config.Agents) == 0)

	selected := make(map[string]bool, len(all))
	if firstRun {
		for _, d := range dets {
			if d.State == agents.Installed {
				selected[d.Agent.Command] = true
			}
		}
	} else {
		for _, id := range opts.Config.Agents {
			selected[id] = true
		}
	}

	tab := normalizeTab(opts.InitialTab)
	if firstRun {
		tab = TabAgents
	}

	active := sanitizeAgents(opts.ActiveAgents)
	if len(all) > 0 && !firstRun {
		active = resolveAgentNames(all, opts.Config.Agents)
	} else if firstRun {
		active = nil
	}

	var cat catalog.Catalog
	var initStatus string
	var initTone statusTone
	if opts.Catalog != nil {
		cat = *opts.Catalog
	} else {
		loaded, err := catalog.Load()
		if err != nil {
			initStatus = fmt.Sprintf("Cannot load built-in catalog: %v", err)
			initTone = statusToneWarn
		} else {
			cat = loaded
		}
	}

	useLiveDefaults := opts.SearchFn == nil && opts.LookupFn == nil && opts.RepoBrowseFn == nil
	searchFn := opts.SearchFn
	if searchFn == nil {
		searchFn = registry.Search
	}
	lookupFn := opts.LookupFn
	if lookupFn == nil {
		lookupFn = registry.Lookup
	}
	repoBrowseFn := opts.RepoBrowseFn
	if repoBrowseFn == nil {
		repoBrowseFn = browseGitHubRepo
	}
	prepareInstallFn := opts.PrepareInstallFn
	if prepareInstallFn == nil {
		prepareInstallFn = prepareInstall
	}
	debounce := opts.SearchDebounce
	if debounce < 0 {
		debounce = 0
	}

	theme := newTheme(true)
	searchInput := newSearchInput(len(cat.Entries), theme)

	m := Model{
		tab:                  tab,
		activeAgents:         active,
		width:                defaultWidth,
		height:               defaultHeight,
		theme:                theme,
		keys:                 newKeyMap(),
		home:                 opts.Home,
		configPath:           opts.ConfigPath,
		statePath:            opts.StatePath,
		cacheDir:             opts.CacheDir,
		projectDir:           opts.ProjectDir,
		config:               opts.Config,
		savedAgents:          slices.Clone(opts.Config.Agents),
		preservedCustom:      findPreservedCustom(opts.Home, opts.Config.Custom, all),
		firstRun:             firstRun,
		state:                cloneState(opts.State),
		allAgents:            all,
		detections:           dets,
		lookPath:             lookPath,
		selected:             selected,
		status:               initStatus,
		statusTone:           initTone,
		catalog:              cat,
		searchFn:             searchFn,
		lookupFn:             lookupFn,
		repoBrowseFn:         repoBrowseFn,
		useLiveDefaults:      useLiveDefaults,
		prepareInstallFn:     prepareInstallFn,
		searchDebounce:       debounce,
		searchInput:          searchInput,
		discoverSort:         catalog.SortPopular,
		discoverChecked:      make(map[string]bool),
		discoverCheckedItems: make(map[string]DiscoverItem),
		discoverLivePool:     make(map[string]registry.Result),
		searchCache:          make(map[string][]registry.Result),
		searchCacheAt:        make(map[string]time.Time),
		repoBrowseCache:      make(map[string][]DiscoverItem),
		repoBrowseCacheAt:    make(map[string]time.Time),
		lookupCache:          make(map[string]registry.Detail),
		lookupCacheAt:        make(map[string]time.Time),
		lookupInFlight:       make(map[string]bool),
		lookupFailed:         make(map[string]string),
	}
	m.health = healthState{
		claudeDir: cmp.Or(opts.ClaudeDir, filepath.Join(opts.Home, ".claude")),
		codexDir:  cmp.Or(opts.CodexDir, filepath.Join(opts.Home, ".codex")),
		counts:    health.CountsUse(opts.ConfigPath),
	}
	m.loadDiscoverDiskCache()
	m.syncAgentsSnapshot()
	m.refreshInstalledCache()
	m.refreshInstalledTab()
	m.rebuildDiscoverItems()
	return m
}

// Init requests the terminal background color so the theme adapts to light or dark terminals.
func (m Model) Init() tea.Cmd {
	return tea.Batch(tea.RequestBackgroundColor, m.suggestCmd())
}

// Update handles resize, theme detection, modals, and navigation key events.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	next, cmd := m.update(msg)
	// The Health tab scans when it opens and after the skills changed.
	if nm, ok := next.(Model); ok && nm.tab == TabHealth && nm.health.stale {
		scan := nm.startHealthScan()
		return nm, tea.Batch(cmd, scan)
	}
	return next, cmd
}

func (m Model) update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.BackgroundColorMsg:
		m.theme = newTheme(msg.IsDark())
		m.refreshModalTheme()
		m.refreshSearchTheme()
		return m, nil
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		return m, nil
	case discoverSearchTickMsg, discoverSearchResultMsg, discoverRepoResultMsg, discoverLookupTickMsg, discoverLookupResultMsg, discoverWarmUpDoneMsg:
		return m.updateDiscoverAsync(msg)
	case suggestedMsg:
		m.suggestions = msg
		return m, nil
	case healthScannedMsg:
		return m.updateHealthScanned(msg)
	case packedMsg:
		return m.updatePacked(msg)
	case installPreparedMsg:
		return m.updateInstallAsync(msg)
	case updateCheckedOneMsg, updateCheckedAllMsg:
		return m.updateCheckAsync(msg)
	case viewerDiscoverLoadedMsg, viewerFileLoadedMsg:
		return m.updateViewerAsync(msg)
	}

	if m.viewer != nil {
		if _, ok := msg.(tea.KeyPressMsg); ok {
			m.disarmQuit()
		}
		return m.updateViewer(msg)
	}

	if m.modal.kind != modalNone {
		if _, ok := msg.(tea.KeyPressMsg); ok {
			m.disarmQuit()
		}
		return m.updateModal(msg)
	}

	if m.tab == TabDiscover && m.searchFocused {
		return m.updateDiscoverSearch(msg)
	}

	if km, ok := msg.(tea.KeyPressMsg); ok {
		if key.Matches(km, m.keys.ForceQ) {
			m.cancelDiscoverSearch()
			m.cancelDiscoverPrefetch()
			m.cancelUpdateCheck()
			return m, tea.Quit
		}
		if key.Matches(km, m.keys.Quit) {
			if m.agentsDirty() && !m.quitArmed {
				m.quitArmed = true
				m.setStatus(m.quitGuardMsg(), statusToneWarn)
				return m, nil
			}
			m.cancelDiscoverSearch()
			m.cancelDiscoverPrefetch()
			m.cancelUpdateCheck()
			return m, tea.Quit
		}
		m.disarmQuit()
		switch {
		case key.Matches(km, m.keys.Tab1):
			return m.switchTab(TabDiscover)
		case key.Matches(km, m.keys.Tab2):
			return m.switchTab(TabInstalled)
		case key.Matches(km, m.keys.Tab3):
			return m.switchTab(TabAgents)
		case key.Matches(km, m.keys.Tab4):
			return m.switchTab(TabHealth)
		case key.Matches(km, m.keys.Tab5):
			return m.switchTab(TabParcels)
		case key.Matches(km, m.keys.NextTab):
			return m.switchTab((m.tab + 1) % tabCount)
		case key.Matches(km, m.keys.PrevTab):
			return m.switchTab((m.tab + tabCount - 1) % tabCount)
		}
		if m.tab == TabAgents {
			return m.updateAgents(km)
		}
		if m.tab == TabInstalled {
			return m.updateInstalled(km)
		}
		if m.tab == TabDiscover {
			return m.updateDiscover(km)
		}
		if m.tab == TabHealth {
			return m.updateHealth(km)
		}
		if m.tab == TabParcels {
			return m.updateParcels(km)
		}
	}
	return m, nil
}

// View renders the full-screen shell using the alternate screen buffer.
func (m Model) View() tea.View {
	v := tea.NewView(m.render())
	v.AltScreen = true
	return v
}

func (m Model) render() string {
	f := m.screenFrame()
	h := m.height
	if h <= 0 {
		h = defaultHeight
	}

	lines := []string{m.renderHeader(f.innerW)}
	if f.rule {
		lines = append(lines, m.hairline(f.innerW))
	}
	if f.gap {
		lines = append(lines, "")
	}
	if h >= 3 {
		lines = append(lines, strings.Split(m.renderBody(f.innerW, f.bodyH), "\n")...)
	}
	if f.status {
		lines = append(lines, m.renderStatusLine(f.innerW))
	}
	if h >= 2 {
		lines = append(lines, m.renderFooter(f.innerW))
	}

	prefix := strings.Repeat(" ", f.padX)
	for i, line := range lines {
		lines[i] = prefix + line
	}
	return strings.Join(lines, "\n")
}

func (m Model) renderStatusLine(width int) string {
	// An old neutral message must not look like a part of an open dialog or file.
	if m.statusTone == statusToneMuted && (m.modal.kind != modalNone || m.viewer != nil) {
		return ""
	}
	var style lipgloss.Style
	switch m.statusTone {
	case statusToneOk:
		style = m.theme.statusOk
	case statusToneWarn:
		style = m.theme.statusWarn
	case statusToneErr:
		style = m.theme.statusErr
	default:
		style = m.theme.muted
	}
	return style.Render(truncateWidth(m.status, width))
}

func (m Model) renderHeader(width int) string {
	brand := m.theme.brand.Render(brandName)
	fullTabs := m.renderTabs(tabModeFull)

	left := brand + "   " + fullTabs
	if room := width - lipgloss.Width(left) - 3; room >= 8 {
		text := m.agentsLabel()
		if lipgloss.Width(text) > room && len(m.activeAgents) > 0 {
			text = strings.Join(m.activeAgents, ", ")
		}
		text = truncateWidth(text, room)
		gap := width - lipgloss.Width(left) - lipgloss.Width(text)
		return left + strings.Repeat(" ", gap) + m.theme.muted.Render(text)
	}
	if lipgloss.Width(left) <= width {
		return left
	}
	// Narrow screens lose the brand first, then the names of the other tabs.
	for _, line := range []string{fullTabs, m.renderTabs(tabModeActive), m.renderTabs(tabModeNumeric), brand} {
		if lipgloss.Width(line) <= width {
			return line
		}
	}
	return m.theme.brand.Render(truncateWidth(brandName, width))
}

type tabMode int

const (
	tabModeFull   tabMode = iota
	tabModeActive         // only the open tab shows its name
	tabModeNumeric
)

func (m Model) renderTabs(mode tabMode) string {
	parts := make([]string, 0, tabCount)
	for i := range tabCount {
		label := tabLabel(i, mode, i == m.tab)
		if i == m.tab {
			parts = append(parts, m.theme.chipActive.Render(label))
		} else if mode == tabModeActive {
			parts = append(parts, m.theme.chipInactive.PaddingLeft(0).Render(label))
		} else {
			parts = append(parts, m.theme.chipInactive.Render(label))
		}
	}
	sep := " "
	if mode != tabModeFull {
		sep = ""
	}
	return strings.Join(parts, sep)
}

func tabLabel(t Tab, mode tabMode, active bool) string {
	if mode == tabModeFull || (mode == tabModeActive && active) {
		return fmt.Sprintf("%d %s", int(t)+1, t.Title())
	}
	return fmt.Sprintf("%d", int(t)+1)
}

func (m Model) agentsLabel() string {
	if len(m.activeAgents) == 0 {
		return "No agents set"
	}
	return "Installs to " + strings.Join(m.activeAgents, ", ")
}

func (m Model) panelContentSize() (contentW, contentH int) {
	f := m.screenFrame()
	return f.innerW, f.bodyH
}

func (m Model) renderBody(width, height int) string {
	switch {
	case m.viewer != nil:
		return m.renderViewer(width, height)
	case m.modal.kind != modalNone:
		return m.renderModal(width, height)
	default:
		return m.renderTab(width, height)
	}
}

func (m Model) renderTab(width, height int) string {
	switch m.tab {
	case TabAgents:
		return m.renderAgents(width, height)
	case TabInstalled:
		return m.renderInstalled(width, height)
	case TabHealth:
		return m.renderHealth(width, height)
	case TabParcels:
		return m.renderParcels(width, height)
	default:
		return m.renderDiscover(width, height)
	}
}

func (m Model) renderFooter(width int) string {
	return m.renderHints(m.footerHints(), width)
}

func (m Model) footerHints() []keyHint {
	choose := keyHint{"←→", "choose", 3}
	confirm := keyHint{"enter", "confirm", 0}
	cancel := keyHint{"esc", "cancel", 1}
	tabs := keyHint{"1-5", "tabs", 7}
	quit := keyHint{"q", "quit", 2}
	move := keyHint{"↑↓", "move", 6}
	view := keyHint{"v", "view", 3}

	switch {
	case m.viewer != nil:
		hints := []keyHint{{"tab", "next file", 1}, {"↑↓", "scroll", 2}, {"g/G", "top/end", 4}, {"esc", "close", 0}}
		if len(m.viewer.skills) > 1 {
			hints = append([]keyHint{{"[/]", "skill", 3}}, hints...)
		}
		return hints
	case m.modal.kind == modalParcelName:
		return []keyHint{{"enter", "next", 0}, cancel}
	case m.modal.kind == modalParcelOpen:
		return []keyHint{{"enter", "open", 0}, cancel}
	case m.modal.kind == modalParcelPick:
		if m.modal.filtering {
			return []keyHint{{"enter", "back to list", 0}, {"esc", "clear filter", 1}}
		}
		return []keyHint{{"↑↓", "move", 5}, {"space", "toggle", 1}, {"/", "filter", 2}, {"←→", "choose", 4}, confirm, cancel}
	case m.modal.kind == modalAddCustom:
		action := "add"
		if m.modal.editAgentID != "" {
			action = "save"
		}
		return []keyHint{{"tab", "next field", 2}, {"enter", action, 0}, cancel}
	case m.modal.kind == modalDeleteCustom, m.modal.kind == modalSyncSkills:
		return []keyHint{choose, confirm, cancel}
	case m.modal.kind == modalInstallLoading, m.modal.kind == modalUpdateLoading:
		return []keyHint{{"esc", "cancel", 0}, {"ctrl+c", "quit", 1}}
	case m.modal.kind == modalInstallPreview && len(m.installDepIndices()) > 0:
		return []keyHint{
			{"↑↓", "move", 5}, {"space", "toggle", 2}, {"a", "all or none", 2}, view,
			{"←→", "choose", 5}, confirm, cancel,
		}
	case m.modal.kind == modalInstallPreview, m.modal.kind == modalUpdatePreview:
		return []keyHint{choose, {"↑↓", "scroll", 4}, view, confirm, cancel}
	case m.modal.kind != modalNone:
		return []keyHint{choose, {"↑↓", "scroll", 4}, confirm, cancel}
	case m.tab == TabDiscover && m.searchFocused:
		return []keyHint{{"enter", "go to list", 0}, {"esc", "leave search", 1}, {"ctrl+c", "quit", 2}}
	case m.tab == TabDiscover && m.discoverRepoMode:
		return []keyHint{
			move, {"space", "select", 3}, {"a", "select all", 0}, {"enter", "install", 2}, view,
			{"s", "sort", 5}, {"/", "search", 4}, {"esc", "clear", 1}, tabs, quit,
		}
	case m.tab == TabDiscover:
		hints := []keyHint{
			move, {"←→", "category", 5}, {"/", "search", 1}, {"s", "sort", 4}, view,
			{"space", "select", 2}, {"enter", "install", 0},
		}
		if strings.TrimSpace(m.searchInput.Value()) != "" {
			hints = append(hints, keyHint{"esc", "clear search", 3})
		}
		return append(hints, tabs, quit)
	case m.tab == TabInstalled:
		hints := []keyHint{move, view}
		if i := m.installedCursor; i >= 0 && i < len(m.installedItems) {
			if m.installedItems[i].Off {
				// The other keys need a skill that is on.
				return append(hints, keyHint{"o", "turn on", 0}, keyHint{"U", "update all", 4}, keyHint{"z", "undo", 5}, tabs, quit)
			}
			hints = append(hints, keyHint{"o", "turn off", 2})
		}
		if m.focusedHasMissingDeps() {
			hints = append(hints, keyHint{"i", "install deps", 0}, keyHint{"u/U", "update/all", 1})
		} else {
			hints = append(hints, keyHint{"u/U", "update/all", 0})
		}
		return append(hints,
			keyHint{"s", "share", 3}, keyHint{"r", "repair", 4}, keyHint{"d", "remove", 1}, keyHint{"z", "undo", 5}, tabs, quit)
	case m.tab == TabParcels:
		return append(m.parcelHints(), tabs, quit)
	case m.tab == TabHealth:
		return append(m.healthHints(), tabs, quit)
	default:
		hints := []keyHint{move, {"space", "check", 1}, {"enter", "save", 0}}
		if m.agentsDirty() {
			desc := "discard"
			if m.firstRun {
				desc = "reset"
			}
			hints = append(hints, keyHint{"esc", desc, 1})
		}
		hints = append(hints, keyHint{"a", "add custom", 3})
		if a := m.agentCursor; a >= 0 && a < len(m.allAgents) && m.allAgents[a].Custom {
			hints = append(hints, keyHint{"e", "edit", 4}, keyHint{"d", "delete", 4})
		}
		return append(hints, tabs, quit)
	}
}

func fitLines(lines []string, height int) string {
	if height <= 0 {
		return ""
	}
	out := make([]string, 0, height)
	for _, line := range lines {
		if len(out) >= height {
			break
		}
		out = append(out, line)
	}
	for len(out) < height {
		out = append(out, "")
	}
	return strings.Join(out, "\n")
}

func wrapWords(text string, maxWidth int) []string {
	if maxWidth <= 0 {
		return []string{""}
	}
	words := strings.Fields(text)
	if len(words) == 0 {
		return []string{""}
	}

	lines := make([]string, 0, 2)
	cur := words[0]
	for _, word := range words[1:] {
		candidate := cur + " " + word
		if lipgloss.Width(candidate) <= maxWidth {
			cur = candidate
			continue
		}
		lines = append(lines, truncateWidth(cur, maxWidth))
		cur = word
	}
	lines = append(lines, truncateWidth(cur, maxWidth))
	return lines
}

func truncateWidth(s string, maxWidth int) string {
	if maxWidth <= 0 {
		return ""
	}
	if lipgloss.Width(s) <= maxWidth {
		return s
	}
	if maxWidth == 1 {
		return "…"
	}
	var b strings.Builder
	w := 0
	for _, r := range s {
		rw := lipgloss.Width(string(r))
		if w+rw > maxWidth-1 {
			break
		}
		b.WriteRune(r)
		w += rw
	}
	b.WriteRune('…')
	return b.String()
}

// cutLine ends s with "…" to show that more text follows.
func cutLine(s string, maxWidth int) string {
	if lipgloss.Width(s) >= maxWidth {
		return truncateWidth(s+" ", maxWidth)
	}
	return s + "…"
}

func sanitizeAgents(in []string) []string {
	out := make([]string, 0, len(in))
	for _, name := range in {
		clean := strings.TrimSpace(strings.NewReplacer("\r", " ", "\n", " ", "\t", " ").Replace(name))
		if clean != "" {
			out = append(out, clean)
		}
	}
	return slices.Clip(out)
}

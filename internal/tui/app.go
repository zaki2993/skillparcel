package tui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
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
	default:
		return "Discover"
	}
}

func (t Tab) shortTitle() string {
	switch t {
	case TabDiscover:
		return "Disc"
	case TabInstalled:
		return "Inst"
	case TabAgents:
		return "Agts"
	default:
		return "Disc"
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
	installSeq       int
	installCancel    context.CancelFunc
	// installFallbackQuery is the Discover search to open when a missing-dependency fetch fails.
	installFallbackQuery string

	// Installed tab state.
	installedItems  []installedSkillItem
	installedCursor int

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
	searchInput := newSearchInput(len(cat.Entries), theme.isDark)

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
		discoverSort:         catalog.SortStars,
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
	m.loadDiscoverDiskCache()
	m.syncAgentsSnapshot()
	m.refreshInstalledCache()
	m.refreshInstalledTab()
	m.rebuildDiscoverItems()
	return m
}

// Init requests the terminal background color so the theme adapts to light or dark terminals.
func (m Model) Init() tea.Cmd {
	return tea.RequestBackgroundColor
}

// Update handles resize, theme detection, modals, and navigation key events.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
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
	w := m.width
	if w <= 0 {
		w = defaultWidth
	}
	h := m.height
	if h <= 0 {
		h = defaultHeight
	}

	padX := 0
	if w >= 60 {
		padX = 1
	}
	innerW := max(1, w-2*padX)
	prefix := strings.Repeat(" ", padX)

	if h == 1 {
		return prefix + m.renderHeader(innerW)
	}
	if h == 2 {
		return prefix + m.renderHeader(innerW) + "\n" + prefix + m.renderFooter(innerW)
	}

	header := m.renderHeader(innerW)
	footer := m.renderFooter(innerW)
	showStatus := m.status != "" && h >= 5
	panelH := h - 2
	if showStatus {
		panelH = h - 3
	}
	panel := m.renderPanel(innerW, panelH)

	parts := []string{header, panel}
	if showStatus {
		parts = append(parts, m.renderStatusLine(innerW))
	}
	parts = append(parts, footer)

	raw := lipgloss.JoinVertical(lipgloss.Left, parts...)
	if padX == 0 {
		return raw
	}
	lines := strings.Split(raw, "\n")
	for i, line := range lines {
		lines[i] = prefix + line
	}
	return strings.Join(lines, "\n")
}

func (m Model) renderStatusLine(width int) string {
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
	brandW := lipgloss.Width(brand)

	// Try progressive levels of detail so the header stays on one line within width.
	fullTabs := m.renderTabs(tabModeFull)
	shortTabs := m.renderTabs(tabModeShort)
	numTabs := m.renderTabs(tabModeNumeric)

	pillLabel := m.agentsPillText()
	pillStyle := m.theme.pill
	if len(m.activeAgents) == 0 {
		pillStyle = m.theme.pillEmpty
	}

	left := brand + "  " + fullTabs
	leftW := lipgloss.Width(left)
	minPillSpace := width - leftW - 2
	if minPillSpace >= 8 {
		pillText := truncateWidth(pillLabel, minPillSpace-2) // Account for pill padding.
		pill := pillStyle.Render(pillText)
		gap := width - leftW - lipgloss.Width(pill)
		if gap >= 1 {
			return left + strings.Repeat(" ", gap) + pill
		}
	}

	if leftW <= width {
		return left
	}

	compactLeft := brand + " " + shortTabs
	if lipgloss.Width(compactLeft) <= width {
		return compactLeft
	}

	if lipgloss.Width(shortTabs) <= width {
		return shortTabs
	}

	if lipgloss.Width(numTabs) <= width {
		return numTabs
	}

	if brandW <= width {
		return brand
	}
	return m.theme.brand.Render(truncateWidth(brandName, width))
}

type tabMode int

const (
	tabModeFull tabMode = iota
	tabModeShort
	tabModeNumeric
)

func (m Model) renderTabs(mode tabMode) string {
	parts := make([]string, 0, tabCount)
	for i := range tabCount {
		label := tabLabel(i, mode)
		if i == m.tab {
			parts = append(parts, m.theme.tabActive.Render(label))
		} else {
			parts = append(parts, m.theme.tabInactive.Render(label))
		}
	}
	sep := " "
	if mode == tabModeNumeric {
		sep = ""
	}
	return strings.Join(parts, sep)
}

func tabLabel(t Tab, mode tabMode) string {
	num := int(t) + 1
	switch mode {
	case tabModeFull:
		return fmt.Sprintf("%d %s", num, t.Title())
	case tabModeShort:
		return fmt.Sprintf("%d %s", num, t.shortTitle())
	default:
		return fmt.Sprintf("%d", num)
	}
}

func (m Model) agentsPillText() string {
	if len(m.activeAgents) == 0 {
		return "No agents set"
	}
	return strings.Join(m.activeAgents, ", ")
}

func (m Model) panelContentSize() (contentW, contentH int) {
	w := m.width
	if w <= 0 {
		w = defaultWidth
	}
	h := m.height
	if h <= 0 {
		h = defaultHeight
	}
	padX := 0
	if w >= 60 {
		padX = 1
	}
	innerW := max(1, w-2*padX)
	if h <= 2 {
		return innerW, 1
	}
	showStatus := m.status != "" && h >= 5
	panelH := h - 2
	if showStatus {
		panelH = h - 3
	}
	if innerW < 6 || panelH < 3 {
		return innerW, panelH
	}
	pPadX, pPadY := 2, 1
	if innerW < 52 || panelH < 9 {
		pPadX, pPadY = 1, 0
	}
	return max(1, innerW-2-2*pPadX), max(1, panelH-2-2*pPadY)
}

func (m Model) renderPanel(width, height int) string {
	// Drop the frame when the terminal is too small for borders plus a body line.
	if width < 6 || height < 3 {
		if m.viewer != nil {
			return m.renderViewer(width, height)
		}
		if m.modal.kind != modalNone {
			return m.renderModal(width, height)
		}
		if m.tab == TabAgents {
			return m.renderAgents(width, height)
		}
		if m.tab == TabInstalled {
			return m.renderInstalled(width, height)
		}
		if m.tab == TabDiscover {
			return m.renderDiscover(width, height)
		}
		lines := m.placeholderLines(width, height)
		return fitLines(lines, height)
	}

	padX, padY := 2, 1
	if width < 52 || height < 9 {
		padX, padY = 1, 0
	}

	contentW := max(1, width-2-2*padX)
	contentH := max(1, height-2-2*padY)

	var body string
	switch {
	case m.viewer != nil:
		body = m.renderViewer(contentW, contentH)
	case m.modal.kind != modalNone:
		body = m.renderModal(contentW, contentH)
	case m.tab == TabAgents:
		body = m.renderAgents(contentW, contentH)
	case m.tab == TabInstalled:
		body = m.renderInstalled(contentW, contentH)
	case m.tab == TabDiscover:
		body = m.renderDiscover(contentW, contentH)
	default:
		body = fitLines(m.placeholderLines(contentW, contentH), contentH)
	}

	// Lip Gloss v2 Width and Height include border and padding.
	return m.theme.panel.
		Padding(padY, padX).
		Width(width).
		Height(height).
		Render(body)
}

type tabContent struct {
	title   string
	summary string
	detail  string
	status  string
}

func (m Model) currentContent() tabContent {
	switch m.tab {
	case TabInstalled:
		return tabContent{
			title:   "Installed",
			summary: "Your managed and pre-existing agent skills appear here.",
			detail:  "Inspect per-agent status, destination folders, and reload hints.",
			status:  "Skill listing, sharing, repair, and removal arrive in Phase 5.",
		}
	case TabAgents:
		summary := "Choose the coding agents that receive your skills."
		if len(m.activeAgents) > 0 {
			summary = "Active agents: " + strings.Join(m.activeAgents, ", ") + "."
		}
		return tabContent{
			title:   "Agents",
			summary: summary,
			detail:  "Manage built-in agents and custom skill folders from one view.",
			status:  "Use ↑↓ to move, Space to toggle, and Enter to save.",
		}
	default:
		return tabContent{
			title:   "Discover",
			summary: "Browse skills by category, GitHub stars, and keyword.",
			detail:  "Search unlisted skills live from skills.sh or paste an owner/repo link.",
			status:  "Catalog search arrives in Phase 2. The full browser arrives in Phase 4.",
		}
	}
}

func (m Model) placeholderLines(width, height int) []string {
	c := m.currentContent()
	lines := make([]string, 0, height)

	push := func(text string, style lipgloss.Style) {
		for _, wrapped := range wrapWords(text, width) {
			lines = append(lines, style.Render(truncateWidth(wrapped, width)))
		}
	}

	push(c.title, m.theme.title)
	if height >= 4 {
		ruleLen := min(width, max(12, min(48, width/2)))
		lines = append(lines, m.theme.rule.Render(strings.Repeat("─", ruleLen)))
	}
	if height >= 6 {
		lines = append(lines, "")
	}
	push(c.summary, m.theme.body)
	if height >= 7 {
		push(c.detail, m.theme.muted)
	}
	if height >= 9 {
		lines = append(lines, "")
		push(c.status, m.theme.accent)
	}

	return lines
}

func (m Model) renderFooter(width int) string {
	type hint struct {
		key  string
		desc string
	}

	var hints []hint
	var fallback string
	switch {
	case m.viewer != nil:
		multiSkill := len(m.viewer.skills) > 1
		switch {
		case width >= 92 && multiSkill:
			hints = []hint{
				{"[/]", "skill"},
				{"←→/tab", "file"},
				{"↑↓/j/k", "scroll"},
				{"g/G", "top/end"},
				{"v/esc", "close"},
			}
		case width >= 72:
			hints = []hint{
				{"←→/tab", "file"},
				{"↑↓/j/k", "scroll"},
				{"g/G", "top/end"},
				{"v/esc", "close"},
			}
		case width >= 46:
			hints = []hint{
				{"tab", "file"},
				{"↑↓", "scroll"},
				{"v/esc", "close"},
			}
		default:
			hints = []hint{
				{"tab", ""},
				{"↑↓", ""},
				{"esc", ""},
			}
		}
		fallback = "tab ↑↓ v esc"
	case m.modal.kind == modalAddCustom:
		action := "add"
		if m.modal.editAgentID != "" {
			action = "save"
		}
		if width >= 40 {
			hints = []hint{
				{"tab", "switch"},
				{"enter", action},
				{"esc", "cancel"},
			}
		} else {
			hints = []hint{
				{"tab", ""},
				{"enter", ""},
				{"esc", ""},
			}
		}
		fallback = "tab enter esc"
	case m.modal.kind == modalDeleteCustom:
		if width >= 42 {
			hints = []hint{
				{"←→", "choose"},
				{"enter", "confirm"},
				{"esc", "cancel"},
			}
		} else {
			hints = []hint{
				{"←→", ""},
				{"enter", ""},
				{"esc", ""},
			}
		}
		fallback = "←→ enter esc"
	case m.modal.kind == modalSyncSkills:
		if width >= 42 {
			hints = []hint{
				{"←→", "choose"},
				{"enter", "confirm"},
				{"esc", "cancel"},
			}
		} else {
			hints = []hint{
				{"←→", ""},
				{"enter", ""},
				{"esc", ""},
			}
		}
		fallback = "←→ enter esc"
	case m.modal.kind == modalInstallLoading, m.modal.kind == modalUpdateLoading:
		if width >= 30 {
			hints = []hint{
				{"esc", "cancel"},
				{"ctrl+c", "quit"},
			}
		} else {
			hints = []hint{
				{"esc", ""},
				{"^c", ""},
			}
		}
		fallback = "esc ^c"
	case m.modal.kind == modalInstallPreview && len(m.installDepIndices()) > 0:
		switch {
		case width >= 104:
			hints = []hint{
				{"↑↓", "deps"},
				{"space", "toggle"},
				{"a", "all"},
				{"v", "view"},
				{"←→", "choose"},
				{"enter", "confirm"},
				{"esc", "cancel"},
			}
		case width >= 72:
			hints = []hint{
				{"↑↓", ""},
				{"space", "toggle"},
				{"a", "all"},
				{"v", "view"},
				{"←→", ""},
				{"enter", "confirm"},
				{"esc", ""},
			}
		case width >= 42:
			hints = []hint{
				{"↑↓", ""},
				{"space", ""},
				{"a", ""},
				{"v", ""},
				{"enter", ""},
				{"esc", ""},
			}
		default:
			hints = []hint{
				{"space", ""},
				{"v", ""},
				{"enter", ""},
				{"esc", ""},
			}
		}
		fallback = "space a v enter esc"
	case m.modal.kind == modalInstallPreview, m.modal.kind == modalUpdatePreview:
		if width >= 64 {
			hints = []hint{
				{"←→", "choose"},
				{"↑↓", "scroll"},
				{"v", "view"},
				{"enter", "confirm"},
				{"esc", "cancel"},
			}
		} else if width >= 40 {
			hints = []hint{
				{"←→", ""},
				{"↑↓", ""},
				{"v", ""},
				{"enter", ""},
				{"esc", ""},
			}
		} else {
			hints = []hint{
				{"v", ""},
				{"enter", ""},
				{"esc", ""},
			}
		}
		fallback = "←→ v enter esc"
	case m.modal.kind == modalShareConfirm, m.modal.kind == modalRepairConfirm, m.modal.kind == modalRemoveConfirm:
		if width >= 54 {
			hints = []hint{
				{"←→", "choose"},
				{"↑↓", "scroll"},
				{"enter", "confirm"},
				{"esc", "cancel"},
			}
		} else if width >= 36 {
			hints = []hint{
				{"←→", ""},
				{"↑↓", ""},
				{"enter", ""},
				{"esc", ""},
			}
		} else {
			hints = []hint{
				{"←→", ""},
				{"enter", ""},
				{"esc", ""},
			}
		}
		fallback = "←→ enter esc"
	case m.tab == TabDiscover && m.searchFocused:
		switch {
		case width >= 46:
			hints = []hint{
				{"enter/↓", "list"},
				{"esc", "done"},
				{"ctrl+c", "quit"},
			}
		case width >= 28:
			hints = []hint{
				{"enter/↓", ""},
				{"esc", ""},
				{"ctrl+c", ""},
			}
		default:
			hints = []hint{
				{"enter", ""},
				{"esc", ""},
				{"^c", ""},
			}
		}
		fallback = "enter esc ^c"
	case m.tab == TabDiscover && m.discoverRepoMode:
		switch {
		case width >= 102:
			hints = []hint{
				{"↑↓", "move"},
				{"a", "select all"},
				{"space", "select"},
				{"s", "sort"},
				{"/", "search"},
				{"esc", "clear"},
				{"1-3", "tabs"},
				{"q", "quit"},
			}
		case width >= 72:
			hints = []hint{
				{"↑↓", "move"},
				{"a", "select all"},
				{"space", "sel"},
				{"s", "sort"},
				{"esc", "clear"},
				{"1-3", ""},
				{"q", "quit"},
			}
		case width >= 44:
			hints = []hint{
				{"a", "select all"},
				{"esc", "clear"},
				{"space", ""},
				{"s", ""},
				{"q", ""},
			}
		default:
			hints = []hint{
				{"↑↓", ""},
				{"a", ""},
				{"esc", ""},
				{"q", ""},
			}
		}
		fallback = "a esc q"
	case m.tab == TabDiscover:
		switch {
		case width >= 112:
			hints = []hint{
				{"↑↓", "move"},
				{"←→", "category"},
				{"/", "search"},
				{"s", "sort"},
				{"v", "view"},
				{"space", "select"},
				{"enter", "install"},
				{"1-3", "tabs"},
				{"q", "quit"},
			}
		case width >= 72:
			hints = []hint{
				{"↑↓", "move"},
				{"←→", "cat"},
				{"/", "search"},
				{"v", "view"},
				{"space", "sel"},
				{"enter", "inst"},
				{"1-3", ""},
				{"q", "quit"},
			}
		case width >= 44:
			hints = []hint{
				{"↑↓", ""},
				{"/", "find"},
				{"s", "sort"},
				{"v", "view"},
				{"space", ""},
				{"enter", ""},
				{"q", ""},
			}
		default:
			hints = []hint{
				{"↑↓", ""},
				{"/", ""},
				{"v", ""},
				{"s", ""},
				{"q", ""},
			}
		}
		fallback = "↑↓ / v s q"
	case m.tab == TabInstalled && m.focusedHasMissingDeps():
		switch {
		case width >= 116:
			hints = []hint{
				{"↑↓", "move"},
				{"v", "view"},
				{"u/U", "upd"},
				{"i", "install deps"},
				{"s", "share"},
				{"r", "repair"},
				{"d", "remove"},
				{"1-3", "tabs"},
				{"q", "quit"},
			}
		case width >= 88:
			hints = []hint{
				{"↑↓", "move"},
				{"v", "view"},
				{"u/U", "upd"},
				{"i", "deps"},
				{"s", "share"},
				{"r", "repair"},
				{"d", "del"},
				{"1-3", "tabs"},
				{"q", "quit"},
			}
		case width >= 46:
			hints = []hint{
				{"↑↓", ""},
				{"v", ""},
				{"u/U", ""},
				{"i", "deps"},
				{"s", ""},
				{"r", ""},
				{"d", ""},
				{"q", ""},
			}
		default:
			hints = []hint{
				{"v", ""},
				{"u/U", ""},
				{"i", ""},
				{"d", ""},
				{"q", ""},
			}
		}
		fallback = "v u/U i s r d q"
	case m.tab == TabInstalled:
		switch {
		case width >= 114:
			hints = []hint{
				{"↑↓", "move"},
				{"v", "view"},
				{"u", "update"},
				{"U", "check all"},
				{"s", "share"},
				{"r", "repair"},
				{"d", "remove"},
				{"1-3", "tabs"},
				{"q", "quit"},
			}
		case width >= 80:
			hints = []hint{
				{"↑↓", "move"},
				{"v", "view"},
				{"u/U", "update"},
				{"s", "share"},
				{"r", "repair"},
				{"d", "del"},
				{"1-3", "tabs"},
				{"q", "quit"},
			}
		case width >= 42:
			hints = []hint{
				{"↑↓", ""},
				{"v", ""},
				{"u", ""},
				{"s", ""},
				{"r", ""},
				{"d", ""},
				{"q", ""},
			}
		default:
			hints = []hint{
				{"v", ""},
				{"u", ""},
				{"s", ""},
				{"d", ""},
				{"q", ""},
			}
		}
		fallback = "v u s r d q"
	case m.tab == TabAgents:
		dirty := m.agentsDirty()
		escDesc := "discard"
		if m.firstRun {
			escDesc = "reset"
		}
		switch {
		case width >= 104 && dirty:
			hints = []hint{
				{"↑↓", "move"},
				{"space", "toggle"},
				{"enter", "save"},
				{"esc", escDesc},
				{"a", "add"},
				{"e", "edit"},
				{"d", "del"},
				{"1-3", "tabs"},
				{"q", "quit"},
			}
		case width >= 94 && dirty:
			hints = []hint{
				{"space", "toggle"},
				{"enter", "save"},
				{"esc", escDesc},
				{"a", "add"},
				{"e", "edit"},
				{"d", "del"},
				{"1-3", "tabs"},
				{"q", "quit"},
			}
		case width >= 94:
			hints = []hint{
				{"↑↓", "move"},
				{"space", "toggle"},
				{"enter", "save"},
				{"a", "add"},
				{"e", "edit"},
				{"d", "del"},
				{"1-3", "tabs"},
				{"q", "quit"},
			}
		case width >= 68 && dirty:
			hints = []hint{
				{"space", "toggle"},
				{"enter", "save"},
				{"esc", escDesc},
				{"a/e/d", "custom"},
				{"q", "quit"},
			}
		case width >= 68:
			hints = []hint{
				{"↑↓", "move"},
				{"space", "toggle"},
				{"enter", "save"},
				{"a", "add"},
				{"e", "edit"},
				{"d", "del"},
				{"q", "quit"},
			}
		case width >= 40:
			hints = []hint{
				{"↑↓", ""},
				{"space", ""},
				{"enter", ""},
				{"a/e/d", ""},
				{"1-3", ""},
				{"q", ""},
			}
		default:
			hints = []hint{
				{"space", ""},
				{"enter", ""},
				{"a", ""},
				{"e", ""},
				{"d", ""},
				{"q", ""},
			}
		}
		fallback = "space enter a e d q"
	default:
		switch {
		case width >= 56:
			hints = []hint{
				{"1-3", "tabs"},
				{"tab", "next"},
				{"shift+tab", "prev"},
				{"q", "quit"},
			}
		case width >= 34:
			hints = []hint{
				{"1-3", "tabs"},
				{"tab", "next"},
				{"q", "quit"},
			}
		default:
			hints = []hint{
				{"1-3", ""},
				{"tab", ""},
				{"q", ""},
			}
		}
		fallback = "1-3 tab q"
	}

	sep := m.theme.footerSep.Render(" · ")
	parts := make([]string, 0, len(hints))
	for _, h := range hints {
		part := m.theme.footerKey.Render(h.key)
		if h.desc != "" {
			part += " " + m.theme.footerText.Render(h.desc)
		}
		parts = append(parts, part)
	}
	line := strings.Join(parts, sep)
	if lipgloss.Width(line) <= width {
		return line
	}
	return m.theme.footerText.Render(truncateWidth(fallback, width))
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

package tui

import (
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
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
	ActiveAgents []string
	InitialTab   Tab
	In           io.Reader
	Out          io.Writer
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
	hasDark      bool
	theme        theme
	keys         keyMap
}

// NewModel returns an initialized shell model from opts.
func NewModel(opts Options) Model {
	return Model{
		tab:          normalizeTab(opts.InitialTab),
		activeAgents: sanitizeAgents(opts.ActiveAgents),
		width:        defaultWidth,
		height:       defaultHeight,
		hasDark:      true,
		theme:        newTheme(true),
		keys:         newKeyMap(),
	}
}

// Init requests the terminal background color so the theme adapts to light or dark terminals.
func (m Model) Init() tea.Cmd {
	return tea.RequestBackgroundColor
}

// Update handles resize, theme detection, and navigation key events.
func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.BackgroundColorMsg:
		m.hasDark = msg.IsDark()
		m.theme = newTheme(m.hasDark)
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
	case tea.KeyPressMsg:
		switch {
		case key.Matches(msg, m.keys.Quit):
			return m, tea.Quit
		case key.Matches(msg, m.keys.Tab1):
			m.tab = TabDiscover
		case key.Matches(msg, m.keys.Tab2):
			m.tab = TabInstalled
		case key.Matches(msg, m.keys.Tab3):
			m.tab = TabAgents
		case key.Matches(msg, m.keys.NextTab):
			m.tab = (m.tab + 1) % tabCount
		case key.Matches(msg, m.keys.PrevTab):
			m.tab = (m.tab + tabCount - 1) % tabCount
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
	panelH := h - 2
	panel := m.renderPanel(innerW, panelH)

	raw := lipgloss.JoinVertical(lipgloss.Left, header, panel, footer)
	if padX == 0 {
		return raw
	}
	lines := strings.Split(raw, "\n")
	for i, line := range lines {
		lines[i] = prefix + line
	}
	return strings.Join(lines, "\n")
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

func (m Model) renderPanel(width, height int) string {
	// Drop the frame when the terminal is too small for borders plus a body line.
	if width < 6 || height < 3 {
		lines := m.placeholderLines(width, height)
		return fitLines(lines, height)
	}

	padX, padY := 2, 1
	if width < 52 || height < 9 {
		padX, padY = 1, 0
	}

	contentW := max(1, width-2-2*padX)
	contentH := max(1, height-2-2*padY)
	body := fitLines(m.placeholderLines(contentW, contentH), contentH)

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
		status := "Agent detection and editing arrive in Phase 3."
		summary := "Choose the coding agents that receive your skills."
		if len(m.activeAgents) > 0 {
			summary = "Active agents: " + strings.Join(m.activeAgents, ", ") + "."
		}
		return tabContent{
			title:   "Agents",
			summary: summary,
			detail:  "Manage built-in agents and custom skill folders from one view.",
			status:  status,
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
	return m.theme.footerText.Render(truncateWidth("1-3 tab q", width))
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

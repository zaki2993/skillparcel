package tui

import (
	"context"
	"fmt"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/zaki2993/skillparcel/internal/agents"
	"github.com/zaki2993/skillparcel/internal/health"
	"github.com/zaki2993/skillparcel/internal/skills"
	"github.com/zaki2993/skillparcel/internal/usage"
)

const (
	healthCheckText = "Scan in progress…"
	healthBarW      = 20
)

type healthState struct {
	claudeDir, codexDir string

	report  *health.Report // The last result. It stays on screen during a new scan.
	loading bool
	stale   bool // The skills changed since the last scan.
	seq     int
	cancel  context.CancelFunc
	counts  bool // The user chose to count skill use.
	cursor  int  // The issues, then the use row.
	scroll  int  // First line of the details.
}

type healthScannedMsg struct {
	seq    int
	report health.Report
}

// healthAgents returns the active agents, or all installed agents if none is set.
func (m Model) healthAgents() []agents.Agent {
	if list := m.configuredAgents(); len(list) > 0 {
		return cloneAgents(list)
	}
	var list []agents.Agent
	for _, d := range m.detections {
		if d.State == agents.Installed {
			list = append(list, d.Agent)
		}
	}
	return cloneAgents(list)
}

func (m *Model) startHealthScan() tea.Cmd {
	if m.health.cancel != nil {
		m.health.cancel()
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.health.cancel = cancel
	m.health.seq++
	m.health.stale = false
	m.health.loading = true

	seq, list := m.health.seq, m.healthAgents()
	opts := health.Options{ClaudeSettings: filepath.Join(m.health.claudeDir, "settings.json")}
	var logs *usage.Options
	if m.health.counts {
		logs = &usage.Options{ClaudeDir: m.health.claudeDir, CodexDir: m.health.codexDir}
		if m.cacheDir != "" {
			logs.CachePath = filepath.Join(m.cacheDir, "usage.json")
		}
	}
	return func() tea.Msg {
		defer cancel()
		return healthScannedMsg{seq: seq, report: health.Scan(ctx, list, opts, logs)}
	}
}

func (m Model) updateHealthScanned(msg healthScannedMsg) (tea.Model, tea.Cmd) {
	if msg.seq != m.health.seq {
		return m, nil
	}
	old, had := m.focusedIssue()
	onUseRow := m.health.report != nil && !had
	m.health.loading = false
	m.health.report = &msg.report
	// Keep the focus on the same row.
	issues := msg.report.Issues
	at := slices.IndexFunc(issues, func(i health.Issue) bool {
		return had && i.Kind == old.Kind && i.Skill == old.Skill && slices.Equal(i.Paths, old.Paths)
	})
	switch {
	case onUseRow:
		m.health.cursor = len(issues)
	case at >= 0:
		m.health.cursor = at
	default:
		m.health.cursor = min(m.health.cursor, len(issues))
		m.health.scroll = 0
	}
	return m, nil
}

// focusedIssue returns false when the focus is on the use row.
func (m Model) focusedIssue() (health.Issue, bool) {
	if r := m.health.report; r != nil && m.health.cursor >= 0 && m.health.cursor < len(r.Issues) {
		return r.Issues[m.health.cursor], true
	}
	return health.Issue{}, false
}

// installedIndex returns the row of the issue's skill in the Installed tab, or -1.
func (m Model) installedIndex(issue health.Issue) int {
	if issue.Skill == "" {
		return -1
	}
	names := []string{issue.Skill}
	for _, p := range issue.Paths {
		names = append(names, filepath.Base(p))
	}
	return slices.IndexFunc(m.installedItems, func(item installedSkillItem) bool {
		return slices.ContainsFunc(names, func(n string) bool { return strings.EqualFold(n, item.Name) })
	})
}

func (m Model) updateHealth(km tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	if key.Matches(km, m.keys.Repair) { // r scans again.
		m.health.stale = true
		return m, nil
	}
	report := m.health.report
	if report == nil {
		return m, nil
	}
	issue, ok := m.focusedIssue()
	move := func(delta int) {
		m.health.cursor = max(0, min(len(report.Issues), m.health.cursor+delta))
		m.health.scroll = 0
	}
	switch {
	case key.Matches(km, m.keys.Up):
		move(-1)
	case key.Matches(km, m.keys.Down):
		move(1)
	case key.Matches(km, m.keys.PgUp):
		m.scrollHealth(-1)
	case key.Matches(km, m.keys.PgDown):
		m.scrollHealth(1)
	case key.Matches(km, m.keys.View):
		if ok {
			m.openHealthViewer(issue)
		}
	case km.Code == tea.KeyEnter:
		if !ok {
			m.modal = modalState{kind: modalCount, countChoice: 1}
			return m, nil
		}
		switch issue.Kind {
		case health.KindBrokenLink:
			m.openUnlinkDialog(issue)
			return m, nil
		case health.KindUnused:
			m.openOffUnusedDialog(issue)
			return m, nil
		}
		if issue.Skill == "" {
			return m, nil
		}
		// The skill can be gone since the last look at the Installed tab.
		m.refreshInstalledTab()
		if m.installedIndex(issue) < 0 {
			m.setStatus(fmt.Sprintf("%s is not in the Installed tab.", sanitizeOneLine(issue.Skill)), statusToneWarn)
			return m, nil
		}
		next, cmd := m.switchTab(TabInstalled)
		nm := next.(Model)
		nm.installedCursor = max(0, nm.installedIndex(issue))
		return nm, cmd
	}
	return m, nil
}

func (m *Model) openHealthViewer(issue health.Issue) {
	if issue.Skill == "" {
		return
	}
	var list []viewerSkill
	seen := map[string]bool{}
	for _, path := range issue.Paths {
		dir := agents.ResolvePath(path)
		if seen[dir] {
			continue
		}
		seen[dir] = true
		entries, truncated, err := skills.ReadForView(dir)
		if err != nil {
			continue
		}
		vs := viewerSkill{
			Name:     issue.Skill,
			Subtitle: shortPath(m.home, path),
			Source:   viewerFromDisk,
			Files:    viewerFilesFromViewEntries(entries),
			Dir:      dir,
		}
		if truncated {
			vs.Note = fmt.Sprintf("Showing first %d files.", skills.MaxViewFiles)
		}
		list = append(list, vs)
	}
	if len(list) == 0 {
		m.setStatus(fmt.Sprintf("No readable copy of %s found on disk.", sanitizeOneLine(issue.Skill)), statusToneWarn)
		return
	}
	m.cancelViewerFetch()
	m.viewerSeq++
	m.viewer = &viewerState{seq: m.viewerSeq, skills: list}
}

// setUseCount saves the choice and scans again.
func (m *Model) setUseCount(on bool) {
	if err := health.SetCountsUse(m.configPath, on); err != nil {
		m.setStatus(fmt.Sprintf("Cannot save the choice: %v", err), statusToneErr)
		return
	}
	m.health.counts = on
	m.health.stale = true
	m.health.scroll = 0
	if !on && m.health.report != nil {
		m.health.report.Use = nil
	}
}

// healthLayout is the place of the list and the details below the agent lines.
type healthLayout struct {
	top                                   []string
	wide                                  bool
	bodyH, leftW, detailW, listH, detailH int
}

func (m Model) healthLayout(width, height int) healthLayout {
	meta := ""
	switch r := m.health.report; {
	case m.health.loading || m.health.stale:
		meta = healthCheckText
	case r != nil && len(r.Issues) > 0:
		meta = fmt.Sprintf("%d %s", len(r.Issues), pluralize(len(r.Issues), "issue", "issues"))
	}
	l := healthLayout{top: []string{m.heading("Health", meta, width)}}
	if height >= 14 {
		l.top = append(l.top, "")
	}
	l.top = append(l.top, m.healthAgentLines(width, max(1, height/3))...)
	if height >= 10 {
		l.top = append(l.top, m.hairline(width))
	}
	l.bodyH = max(1, height-len(l.top))

	rows := 1
	if r := m.health.report; r != nil {
		rows += len(r.Issues)
		if len(r.Issues) == 0 {
			rows++
		}
	}
	l.wide = m.width >= 84 && width >= 62
	switch {
	case l.wide:
		l.leftW = (width - paneGap) * 52 / 100
		l.detailW, l.listH, l.detailH = width-paneGap-l.leftW, l.bodyH, l.bodyH
	case l.bodyH <= 3:
		l.listH, l.leftW = l.bodyH, width
	default:
		l.leftW, l.detailW = width, width
		l.listH = max(1, min(rows, l.bodyH*2/5))
		l.detailH = l.bodyH - l.listH - 1
	}
	l.detailW = min(l.detailW, maxDetailW)
	return l
}

func (m Model) renderHealth(width, height int) string {
	if width <= 0 || height <= 0 {
		return ""
	}
	l := m.healthLayout(width, height)
	lines := l.top
	var body string
	switch {
	case m.health.report == nil:
		body = ""
	case l.wide:
		body = m.joinPanes(m.renderHealthList(l.leftW, l.listH), m.renderHealthDetail(l.detailW, l.detailH), l.leftW, l.bodyH)
	case l.detailH <= 0:
		body = m.renderHealthList(l.leftW, l.listH)
	default:
		body = lipgloss.JoinVertical(lipgloss.Left,
			m.renderHealthList(l.leftW, l.listH), m.hairline(width), m.renderHealthDetail(l.detailW, l.detailH))
	}
	if body != "" {
		lines = append(lines, strings.Split(body, "\n")...)
	}
	return fitLines(lines, height)
}

// healthAgentLines shows how full the skill list of each agent is. Before the
// first result it shows the names only, so the layout does not move later.
func (m Model) healthAgentLines(width, maxLines int) []string {
	var views []health.View
	if r := m.health.report; r != nil {
		views = r.Agents
	} else {
		for _, a := range m.healthAgents() {
			views = append(views, health.View{Agent: a})
		}
	}
	if len(views) == 0 {
		return []string{m.theme.muted.Render(truncateWidth("No agents set. Press 3 to set your agents.", width))}
	}

	nameW, numbersW, countW := 0, 0, 0
	numbers := make([]string, len(views))
	counts := make([]string, len(views))
	for i, v := range views {
		nameW = max(nameW, lipgloss.Width(v.Agent.Name))
		l := v.Listing
		counts[i] = fmt.Sprintf("%d %s", l.Skills, pluralize(l.Skills, "skill", "skills"))
		countW = max(countW, len(counts[i]))
		if l.Known {
			numbers[i] = commas(l.Chars) + " of " + commas(l.Limit)
			numbersW = max(numbersW, len(numbers[i]))
		}
	}
	nameW = min(nameW, 18)
	unit := " characters"
	showBar := numbersW > 0
	full := func() int {
		w := nameW + 2 + countW
		if numbersW > 0 {
			w += numbersW + len(unit) + 2
		}
		if showBar {
			w += healthBarW + 2
		}
		return w
	}
	if full() > width {
		unit = ""
	}
	if full() > width {
		showBar = false
	}
	nameW = max(6, nameW-max(0, full()-width))

	hidden := 0
	if len(views) > maxLines {
		hidden = len(views) - max(0, maxLines-1)
		views = views[:len(views)-hidden]
	}
	var out []string
	for i, v := range views {
		name := truncateWidth(v.Agent.Name, nameW)
		line := m.theme.body.Render(name) + strings.Repeat(" ", nameW-lipgloss.Width(name)+2)
		switch l := v.Listing; {
		case m.health.report == nil:
		case !l.Known:
			line += m.theme.muted.Render(counts[i] + ", limit not known")
		default:
			style := m.theme.accent
			if l.Chars > l.Limit {
				style = m.theme.statusErr
			} else if l.Chars*5 >= l.Limit*4 {
				style = m.theme.statusWarn
			}
			if showBar {
				filled := 0
				if l.Limit > 0 && l.Chars > 0 {
					filled = max(1, min(healthBarW, l.Chars*healthBarW/l.Limit))
				}
				line += style.Render(strings.Repeat("━", filled)) + m.theme.rule.Render(strings.Repeat("━", healthBarW-filled)) + "  "
			}
			text := m.theme.body
			if l.Chars*5 >= l.Limit*4 {
				text = style
			}
			line += text.Render(fmt.Sprintf("%*s%s", numbersW, numbers[i], unit)) + "  " + m.theme.muted.Render(fmt.Sprintf("%*s", countW, counts[i]))
		}
		out = append(out, truncateStyledLine(line, width))
	}
	if hidden > 0 {
		out = append(out, m.theme.muted.Render(truncateWidth(fmt.Sprintf("and %d more %s", hidden, pluralize(hidden, "agent", "agents")), width)))
	}
	return out
}

func commas(n int) string {
	s := strconv.Itoa(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

func (m Model) severityMark(s health.Severity) (string, lipgloss.Style) {
	switch s {
	case health.High:
		return "✗", m.theme.statusErr
	case health.Medium:
		return "!", m.theme.statusWarn
	}
	return "·", m.theme.muted
}

func (m Model) renderHealthList(width, height int) string {
	issues := m.health.report.Issues
	var rows []string
	focus := m.health.cursor
	for i, issue := range issues {
		r := m.theme.newRow(width, i == m.health.cursor)
		mark, style := m.severityMark(issue.Severity)
		r.cell(style, mark, 2)
		side := sanitizeOneLine(issue.Skill)
		if side == "" {
			side = sanitizeOneLine(strings.Join(issue.Agents, ", "))
		}
		// The title comes first. The skill or agents get the room that is left.
		room := width - r.used
		sideW := min(lipgloss.Width(side), max(0, room-2-lipgloss.Width(issue.Title)), 24)
		if sideW < 8 && sideW < lipgloss.Width(side) {
			sideW = 0
		}
		if sideW == 0 && issue.Skill != "" && room >= 30 {
			sideW = min(lipgloss.Width(side), 14)
		}
		if sideW > 0 {
			r.name(issue.Title, room-2-sideW)
			r.space(2)
			r.cellRight(r.quiet(), side, sideW)
		} else {
			r.name(issue.Title, room)
		}
		rows = append(rows, r.String())
	}
	if len(issues) == 0 {
		rows = append(rows, m.theme.statusOk.Render(truncateWidth("  No problems found.", width)))
		if height > 2 {
			rows = append(rows, "")
			focus++
		}
		focus++
	}

	r := m.theme.newRow(width, m.health.cursor == len(issues))
	r.cell(m.theme.accent, "→", 2)
	title := "Find skills that you do not use"
	if m.health.counts {
		title = "Use of your skills"
	}
	r.name(title, width-r.used)
	rows = append(rows, r.String())

	start, end := visibleWindow(focus, len(rows), height)
	return fitLines(rows[start:end], height)
}

// healthDetailLines builds all lines of the details. A short pane puts the fix
// first, so that it is on screen without a scroll.
func (m Model) healthDetailLines(width, height int) []string {
	var out []string
	add := func(style lipgloss.Style, text string) {
		out = append(out, styledLines(style, wrapWordsHard(sanitizeOneLine(text), width))...)
	}
	section := func(label string) {
		if height >= roomyH {
			out = append(out, "")
		}
		out = append(out, m.theme.sectionLabel.Render(truncateWidth(label, width)))
	}

	issue, ok := m.focusedIssue()
	if !ok {
		return m.healthUseLines(width, height)
	}
	fixText := func() {
		for _, line := range wrapWordsHard(sanitizeOneLine(m.healthFix(issue)), max(1, width-2)) {
			out = append(out, m.theme.accent.Render("▌ ")+m.theme.bodyBold.Render(line))
		}
	}
	// A very small pane has room for the fix only. The list shows the title.
	tiny := height < 4
	if tiny {
		fixText()
	}
	add(m.theme.title, issue.Title)
	_, style := m.severityMark(issue.Severity)
	meta := style.Render(string(issue.Severity))
	if issue.Skill != "" {
		meta += m.theme.muted.Render("  " + sanitizeOneLine(issue.Skill))
	}
	out = append(out, truncateStyledLine(meta, width))

	fix := func() {
		section("Fix")
		fixText()
	}
	short := height < 12
	if short && !tiny {
		fix()
	}
	section("What is wrong")
	add(m.theme.body, issue.Detail)
	if !short {
		fix()
	}
	section("Agents")
	add(m.theme.body, strings.Join(issue.Agents, ", "))
	section(pluralize(len(issue.Paths), "Path", "Paths"))
	for _, p := range issue.Paths {
		out = append(out, styledLines(m.theme.muted, wrapPath(sanitizeOneLine(shortPath(m.home, p)), width))...)
	}
	if issue.Kind == health.KindListFull {
		section("About the numbers")
		for _, v := range m.health.report.Agents {
			if slices.Contains(issue.Agents, v.Agent.Name) {
				add(m.theme.muted, v.Listing.Note)
			}
		}
	}
	return out
}

func (m Model) healthUseLines(width, height int) []string {
	var out []string
	add := func(style lipgloss.Style, text string) {
		out = append(out, styledLines(style, wrapWordsHard(sanitizeOneLine(text), width))...)
	}
	gap := func() {
		if height >= roomyH {
			out = append(out, "")
		}
	}
	report := m.health.report
	switch {
	case !m.health.counts:
		add(m.theme.title, "Find skills that you do not use")
		gap()
		add(m.theme.body, "Skillparcel can count how often you use each skill.")
		add(m.theme.accent, "Press enter to start.")
	case report.Use == nil:
		add(m.theme.title, "Use of your skills")
		gap()
		if m.health.loading || m.health.stale {
			add(m.theme.muted, healthCheckText)
		} else {
			add(m.theme.body, "There is no use to show yet. Skillparcel can read only the session logs of Claude Code and Codex.")
		}
	default:
		add(m.theme.title, "Use of your skills")
		add(m.theme.muted, "The least used skill is first.")
		gap()
		nameW := 0
		for _, u := range report.Use {
			nameW = max(nameW, lipgloss.Width(sanitizeOneLine(u.Name)))
		}
		nameW = min(nameW, max(8, width/2))
		for _, u := range report.Use {
			name := truncateWidth(sanitizeOneLine(u.Name), nameW)
			line := m.theme.body.Render(name) + strings.Repeat(" ", nameW-lipgloss.Width(name)+2) +
				m.theme.muted.Render(useText(u, time.Now()))
			out = append(out, truncateStyledLine(line, width))
		}
	}
	gap()
	out = append(out, m.theme.sectionLabel.Render(truncateWidth("About the numbers", width)))
	for _, v := range report.Agents {
		if v.Listing.Known {
			add(m.theme.muted, v.Agent.Name+": "+v.Listing.Note)
		}
	}
	return out
}

func useText(u health.SkillUse, now time.Time) string {
	if u.Count == 0 {
		return u.NoUse()
	}
	age := "today"
	if days := int(now.Sub(u.Last).Hours() / 24); days > 0 {
		age = fmt.Sprintf("%d %s ago", days, pluralize(days, "day", "days"))
	}
	return fmt.Sprintf("%d %s, last %s", u.Count, pluralize(u.Count, "time", "times"), age)
}

// healthScrollMax returns the last scroll position of the details and the
// number of lines that one page shows.
func (m Model) healthScrollMax() (maxScroll, page int) {
	if m.health.report == nil {
		return 0, 0
	}
	width, height := m.panelContentSize()
	l := m.healthLayout(width, height)
	if l.detailH < 2 {
		return 0, 0
	}
	n := len(m.healthDetailLines(l.detailW, l.detailH))
	if n <= l.detailH {
		return 0, 0
	}
	page = detailPage(l.detailH)
	return n - page, page
}

// detailPage is how many lines fit when the details scroll. The last line is the
// scroll hint, but a very small pane needs all its lines for the fix.
func detailPage(height int) int {
	if height < 4 {
		return max(1, height)
	}
	return height - 1
}

func (m *Model) scrollHealth(pages int) {
	maxScroll, page := m.healthScrollMax()
	m.health.scroll = max(0, min(maxScroll, min(maxScroll, m.health.scroll)+pages*page))
}

func (m Model) renderHealthDetail(width, height int) string {
	lines := m.healthDetailLines(width, height)
	if len(lines) <= height {
		return fitLines(lines, height)
	}
	show := detailPage(height)
	start := min(m.health.scroll, len(lines)-show)
	out := slices.Clone(lines[start : start+show])
	if show < height {
		out = append(out, m.theme.muted.Render(truncateWidth(
			fmt.Sprintf("lines %d–%d of %d, pgup/pgdn", start+1, start+show, len(lines)), width)))
	}
	return fitLines(out, height)
}

// fixablePaths returns the paths of the issue that Skillparcel can change: the
// ones directly in an agent folder. A dead link can also be the agent folder
// itself, and a skill can be in a group folder.
func (m Model) fixablePaths(issue health.Issue) []string {
	var out []string
	for _, p := range issue.Paths {
		if skills.ValidName(filepath.Base(p)) &&
			slices.ContainsFunc(m.allAgents, func(a agents.Agent) bool { return slices.Contains(a.Folders, filepath.Dir(p)) }) {
			out = append(out, p)
		}
	}
	return out
}

func (m Model) healthHints() []keyHint {
	hints := []keyHint{{"↑↓", "move", 6}}
	if issue, ok := m.focusedIssue(); ok {
		if issue.Skill != "" {
			hints = append(hints, keyHint{"v", "view", 2})
		}
		switch {
		case issue.Kind == health.KindBrokenLink:
			if len(m.fixablePaths(issue)) > 0 {
				hints = append(hints, keyHint{"enter", "remove links", 1})
			}
		case issue.Kind == health.KindUnused:
			if len(m.fixablePaths(issue)) > 0 {
				hints = append(hints, keyHint{"enter", "turn off", 1})
			}
		case m.installedIndex(issue) >= 0:
			hints = append(hints, keyHint{"enter", "open skill", 1})
		}
	} else if m.health.report != nil {
		desc := "count use"
		if m.health.counts {
			desc = "stop count"
		}
		hints = append(hints, keyHint{"enter", desc, 0})
	}
	hints = append(hints, keyHint{"r", "scan again", 3})
	if maxScroll, _ := m.healthScrollMax(); maxScroll > 0 {
		hints = append(hints, keyHint{"pgdn", "more", 4})
	}
	return hints
}

func (m Model) countDialog() dialog {
	d := dialog{maxW: 62, title: "Count how often you use each skill?", choice: m.modal.countChoice,
		buttons: []string{"Count", "Not now"}}
	text := "Skillparcel reads the session logs of Claude Code and Codex on this computer. Nothing leaves this computer."
	if m.health.counts {
		d.title, d.buttons = "Stop the count?", []string{"Stop", "Keep on"}
		text = "Skillparcel will not read the session logs again."
	}
	d.content = func(innerW int) []string { return styledLines(m.theme.body, wrapWords(text, innerW)) }
	return d
}

func (m Model) updateCountModal(msg tea.Msg) (tea.Model, tea.Cmd) {
	km, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return m, nil
	}
	switch {
	case key.Matches(km, m.keys.ForceQ):
		return m, tea.Quit
	case key.Matches(km, m.keys.Cancel):
		m.closeModal()
	case key.Matches(km, m.keys.Left), key.Matches(km, m.keys.Right), key.Matches(km, m.keys.NextTab), key.Matches(km, m.keys.PrevTab):
		m.modal.countChoice = 1 - m.modal.countChoice
	case km.Code == tea.KeyEnter:
		yes := m.modal.countChoice == 0
		m.closeModal()
		if yes {
			m.setUseCount(!m.health.counts)
		}
	}
	return m, nil
}

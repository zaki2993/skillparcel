package tui

import (
	"fmt"
	"path/filepath"
	"slices"
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/zaki2993/skillparcel/internal/agents"
	"github.com/zaki2993/skillparcel/internal/store"
)

type statusTone int

const (
	statusToneMuted statusTone = iota
	statusToneOk
	statusToneWarn
	statusToneErr
)

func (m *Model) setStatus(text string, tone statusTone) {
	m.status = text
	m.statusTone = tone
	m.discoverStatusOwned = false
}

func (m Model) updateAgents(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch {
	case key.Matches(msg, m.keys.Up):
		if m.agentCursor > 0 {
			m.agentCursor--
		}
	case key.Matches(msg, m.keys.Down):
		if m.agentCursor < len(m.allAgents)-1 {
			m.agentCursor++
		}
	case key.Matches(msg, m.keys.Toggle):
		if len(m.allAgents) > 0 {
			id := m.allAgents[m.agentCursor].Command
			m.selected[id] = !m.selected[id]
		}
	case key.Matches(msg, m.keys.Add):
		return m, m.openAddCustomModal()
	case key.Matches(msg, m.keys.Delete):
		m.deleteFocusedAgent()
	case key.Matches(msg, m.keys.Save):
		m.saveAgents()
	}
	return m, nil
}

func (m *Model) submitCustomAgent() {
	name := strings.TrimSpace(m.modal.nameInput.Value())
	if name == "" {
		m.modal.errMsg = "Enter an agent name."
		return
	}
	if containsControlChars(name) {
		m.modal.errMsg = "Name cannot contain control characters."
		return
	}
	for _, a := range m.allAgents {
		if strings.EqualFold(a.Name, name) {
			m.modal.errMsg = fmt.Sprintf("An agent named %q already exists.", a.Name)
			return
		}
	}

	folder, err := agents.ExpandFolder(m.home, m.modal.folderInput.Value())
	if err != nil {
		m.modal.errMsg = err.Error()
		return
	}
	cleanFolder := filepath.Clean(folder)
	if m.configPath != "" {
		cfgDir := filepath.Dir(m.configPath)
		if isSameOrInside(cleanFolder, cfgDir) || isSameOrInside(cfgDir, cleanFolder) {
			m.modal.errMsg = "Skills folder cannot contain or be inside Skillparcel's config folder."
			return
		}
	}
	for _, a := range m.allAgents {
		if agents.Reads(a, cleanFolder) {
			m.modal.errMsg = fmt.Sprintf("Folder already used by %s.", a.Name)
			return
		}
	}

	existingIDs := make([]string, 0, len(m.allAgents)+len(m.savedAgents)+len(m.preservedCustom)+len(m.state.Skills))
	for _, a := range m.allAgents {
		existingIDs = append(existingIDs, a.Command)
	}
	existingIDs = append(existingIDs, m.savedAgents...)
	for _, c := range m.preservedCustom {
		if id := strings.TrimSpace(c.ID); id != "" {
			existingIDs = append(existingIDs, id)
		}
	}
	for _, skill := range m.state.Skills {
		existingIDs = append(existingIDs, skill.Agents...)
		for id := range skill.Results {
			existingIDs = append(existingIDs, id)
		}
	}
	id := agents.CustomID(name, existingIDs)
	agent := agents.Agent{
		Name:      name,
		Command:   id,
		ConfigDir: cleanFolder,
		Folders:   []string{cleanFolder},
		Custom:    true,
		Reload:    "Restart the agent if a new skill does not appear.",
	}
	det := agents.Detect([]agents.Agent{agent}, m.lookPath)
	m.allAgents = append(m.allAgents, agent)
	m.detections = append(m.detections, det[0])
	m.selected[id] = true
	m.agentCursor = len(m.allAgents) - 1
	m.closeModal()
	m.setStatus(fmt.Sprintf("Added custom agent %q. Press Enter to save.", name), statusToneOk)
}

func (m *Model) deleteFocusedAgent() {
	if len(m.allAgents) == 0 {
		return
	}
	a := m.allAgents[m.agentCursor]
	if !a.Custom {
		m.setStatus("Built-in agents cannot be deleted. Press Space to toggle off.", statusToneWarn)
		return
	}
	m.allAgents = slices.Delete(m.allAgents, m.agentCursor, m.agentCursor+1)
	if m.agentCursor < len(m.detections) {
		m.detections = slices.Delete(m.detections, m.agentCursor, m.agentCursor+1)
	}
	delete(m.selected, a.Command)
	if m.agentCursor >= len(m.allAgents) && len(m.allAgents) > 0 {
		m.agentCursor = len(m.allAgents) - 1
	}
	m.setStatus(fmt.Sprintf("Removed custom agent %q. Press Enter to save.", a.Name), statusToneWarn)
}

func (m *Model) saveAgents() {
	selectedIDs := make([]string, 0, len(m.allAgents))
	var customSpecs []store.CustomAgent
	for _, a := range m.allAgents {
		if m.selected[a.Command] {
			selectedIDs = append(selectedIDs, a.Command)
		}
		if a.Custom && len(a.Folders) > 0 {
			customSpecs = append(customSpecs, store.CustomAgent{
				ID:     a.Command,
				Name:   a.Name,
				Folder: a.Folders[0],
			})
		}
	}
	if len(selectedIDs) == 0 {
		m.setStatus("Select at least one agent with Space before saving.", statusToneErr)
		return
	}

	customSpecs = append(customSpecs, m.preservedCustom...)
	newCfg := store.Config{
		Agents: selectedIDs,
		Custom: customSpecs,
	}
	if m.configPath != "" {
		if err := store.Save(m.configPath, newCfg); err != nil {
			m.setStatus(fmt.Sprintf("Cannot save config: %v", err), statusToneErr)
			return
		}
	}

	var newlyAdded []string
	for _, id := range selectedIDs {
		if !slices.Contains(m.savedAgents, id) {
			newlyAdded = append(newlyAdded, id)
		}
	}

	wasFirstRun := m.firstRun
	m.config = newCfg
	m.savedAgents = slices.Clone(selectedIDs)
	m.activeAgents = resolveAgentNames(m.allAgents, selectedIDs)
	m.refreshInstalledCache()
	m.refreshInstalledTab()

	count := len(selectedIDs)
	label := pluralize(count, "agent", "agents")
	if wasFirstRun {
		m.firstRun = false
		m.tab = TabDiscover
		m.setStatus(fmt.Sprintf("✓ Saved %d %s. Browse Discover or edit Agents anytime.", count, label), statusToneOk)
		return
	}
	if len(newlyAdded) > 0 && len(m.state.Skills) > 0 {
		m.openSyncModal(newlyAdded, resolveAgentNames(m.allAgents, newlyAdded))
		return
	}
	m.setStatus(fmt.Sprintf("✓ Saved %d %s.", count, label), statusToneOk)
}

func (m *Model) applySyncToExistingSkills() {
	next := cloneState(m.state)
	if m.statePath != "" {
		fresh, err := store.LoadState(m.statePath)
		if err != nil {
			m.setStatus(fmt.Sprintf("✓ Saved agents, but cannot read state: %v", err), statusToneErr)
			return
		}
		if len(fresh.Skills) == 0 {
			m.state = fresh
			m.closeModal()
			m.setStatus("✓ Saved agents. No saved skills remain.", statusToneOk)
			return
		}
		next = fresh
	}
	for i := range next.Skills {
		for _, id := range m.modal.syncIDs {
			if !slices.Contains(next.Skills[i].Agents, id) {
				next.Skills[i].Agents = append(next.Skills[i].Agents, id)
			}
		}
	}
	if m.statePath != "" {
		if err := store.SaveState(m.statePath, next); err != nil {
			m.setStatus(fmt.Sprintf("✓ Saved agents, but cannot update state: %v", err), statusToneErr)
			return
		}
	}
	m.state = next
	m.refreshInstalledCache()
	m.refreshInstalledTab()
	skillCount := len(next.Skills)
	m.closeModal()
	m.setStatus(
		fmt.Sprintf("✓ Saved agents and marked %d %s for sync.", skillCount, pluralize(skillCount, "skill", "skills")),
		statusToneOk,
	)
}

func (m Model) renderAgents(width, height int) string {
	lines := make([]string, 0, height)

	headerText := "Agents"
	if m.firstRun {
		headerText = "Agents — First-run setup"
	}
	lines = append(lines, m.theme.title.Render(truncateWidth(headerText, width)))

	used := 1
	if m.firstRun && height >= 4 {
		bannerText := "Choose the agents that receive your skills, then press Enter to save."
		bannerLine := " " + truncateWidth(bannerText, max(1, width-2)) + " "
		lines = append(lines, m.theme.banner.Width(width).Render(bannerLine))
		used++
	} else if height >= 5 {
		ruleLen := min(width, max(12, min(48, width/2)))
		lines = append(lines, m.theme.rule.Render(strings.Repeat("─", ruleLen)))
		used++
	}

	if height-used >= 6 {
		lines = append(lines, "")
		used++
	}

	bodyH := max(1, height-used)
	if len(m.allAgents) == 0 {
		msg := "No agents available yet."
		if m.modal.kind == modalNone {
			msg = "No agents configured. Press a to add a custom folder."
		}
		lines = append(lines, m.theme.muted.Render(truncateWidth(msg, width)))
		return fitLines(lines, height)
	}

	var body string
	if m.width >= 90 && width >= 60 {
		body = m.renderAgentsSplit(width, bodyH)
	} else {
		body = m.renderAgentsStacked(width, bodyH)
	}
	lines = append(lines, strings.Split(body, "\n")...)
	return fitLines(lines, height)
}

func (m Model) renderAgentsSplit(width, height int) string {
	gap := 2
	leftW := max(28, (width-gap)*54/100)
	rightW := max(20, width-gap-leftW)

	left := m.renderAgentList(leftW, height)
	right := m.renderAgentInspector(rightW, height)
	return lipgloss.JoinHorizontal(lipgloss.Top, left, strings.Repeat(" ", gap), right)
}

func (m Model) renderAgentsStacked(width, height int) string {
	if height <= 3 {
		return m.renderAgentList(width, height)
	}
	// Reserve room below the list for compact selected-agent details.
	detailH := 3
	if height >= 12 {
		detailH = 5
	} else if height >= 9 {
		detailH = 4
	}
	listH := max(1, height-detailH-1)
	if len(m.allAgents) < listH {
		listH = max(1, len(m.allAgents))
		detailH = max(1, height-listH-1)
	}

	list := m.renderAgentList(width, listH)
	rule := m.theme.rule.Render(strings.Repeat("─", width))
	detail := m.renderAgentDetailCompact(width, detailH)
	return lipgloss.JoinVertical(lipgloss.Left, list, rule, detail)
}

func (m Model) renderAgentList(width, height int) string {
	if height <= 0 {
		return ""
	}
	start, end := visibleWindow(m.agentCursor, len(m.allAgents), height)
	rows := make([]string, 0, height)
	for i := start; i < end; i++ {
		rows = append(rows, m.renderAgentRow(i, width))
	}
	return fitLines(rows, height)
}

func (m Model) renderAgentRow(idx, width int) string {
	a := m.allAgents[idx]
	det := m.detectionFor(idx)
	focused := idx == m.agentCursor

	pointer := "  "
	if focused {
		pointer = "▸ "
	}
	checkPlain := "[ ]"
	checkStyle := m.theme.checkOff
	if m.selected[a.Command] {
		checkPlain = "[x]"
		checkStyle = m.theme.checkOn
	}

	badgePlain, badgeStyle := m.agentRowBadge(a, det)
	prefixPlain := pointer + checkPlain + " "

	showBadge := width >= 34
	badgeW := lipgloss.Width(badgePlain)
	if showBadge && width-lipgloss.Width(prefixPlain)-badgeW-2 < 8 {
		showBadge = false
	}

	maxNameW := width - lipgloss.Width(prefixPlain)
	if showBadge {
		maxNameW -= badgeW + 2
	}
	namePlain := truncateWidth(a.Name, max(1, maxNameW))

	var row string
	if showBadge {
		pad := max(1, width-lipgloss.Width(prefixPlain)-lipgloss.Width(namePlain)-badgeW)
		if focused {
			row = m.theme.rowActive.Width(width).Render(
				m.theme.accent.Render(pointer) +
					checkStyle.Render(checkPlain) +
					m.theme.rowActive.Render(" ") +
					m.theme.bodyBold.Render(namePlain) +
					m.theme.rowActive.Render(strings.Repeat(" ", pad)) +
					badgeStyle.Render(badgePlain),
			)
		} else {
			row = pointer +
				checkStyle.Render(checkPlain) + " " +
				m.theme.body.Render(namePlain) +
				strings.Repeat(" ", pad) +
				badgeStyle.Render(badgePlain)
		}
	} else {
		if focused {
			row = m.theme.rowActive.Width(width).Render(
				m.theme.accent.Render(pointer) +
					checkStyle.Render(checkPlain) +
					m.theme.rowActive.Render(" ") +
					m.theme.bodyBold.Render(namePlain),
			)
		} else {
			row = pointer +
				checkStyle.Render(checkPlain) + " " +
				m.theme.body.Render(namePlain)
		}
	}
	return truncateStyledLine(row, width)
}

func (m Model) agentRowBadge(a agents.Agent, det agents.Detection) (string, lipgloss.Style) {
	if a.Custom {
		return "◆ custom", m.theme.statusCustom
	}
	switch det.State {
	case agents.Installed:
		return "● installed", m.theme.statusInstalled
	case agents.Unknown:
		return "◐ detected", m.theme.statusDetected
	default:
		return "○ not found", m.theme.statusAbsent
	}
}

func (m Model) renderAgentInspector(width, height int) string {
	if width < 10 || height < 4 {
		return m.renderAgentDetailCompact(width, height)
	}
	padX, padY := 2, 1
	if width < 30 || height < 10 {
		padX, padY = 1, 0
	}
	innerW := max(1, width-2-2*padX)
	innerH := max(1, height-2-2*padY)

	a := m.allAgents[m.agentCursor]
	det := m.detectionFor(m.agentCursor)
	dest := agents.Destination(a, m.allAgents)
	shortDest := shortPath(m.home, dest)
	readers := agents.Readers(dest, a.Name, m.allAgents)

	lines := make([]string, 0, innerH)

	// Title + type badge.
	typeBadge := m.theme.badgeBuiltin.Render("Built-in")
	if a.Custom {
		typeBadge = m.theme.badgeCustom.Render("Custom")
	}
	titleSpace := max(1, innerW-lipgloss.Width(typeBadge)-1)
	nameStr := m.theme.title.Render(truncateWidth(a.Name, titleSpace))
	gap := max(1, innerW-lipgloss.Width(nameStr)-lipgloss.Width(typeBadge))
	if lipgloss.Width(nameStr)+gap+lipgloss.Width(typeBadge) <= innerW {
		lines = append(lines, nameStr+strings.Repeat(" ", gap)+typeBadge)
	} else {
		lines = append(lines, nameStr)
	}
	lines = append(lines, m.theme.rule.Render(strings.Repeat("─", innerW)))

	pushSection := func(label, value string, style lipgloss.Style) {
		if len(lines) >= innerH {
			return
		}
		if len(lines) > 2 && innerH >= 12 {
			lines = append(lines, "")
		}
		lines = append(lines, m.theme.sectionLabel.Render(truncateWidth(label, innerW)))
		for _, w := range wrapWordsHard(value, innerW) {
			lines = append(lines, style.Render(w))
		}
	}

	pushSection("Skills folder", shortDest, m.theme.bodyBold)

	statusText, statusStyle := m.detailStatus(det)
	pushSection("Detection", statusText, statusStyle)

	if len(readers) > 0 {
		pushSection("Shared access", "Also read by "+strings.Join(readers, ", ")+".", m.theme.statusWarn)
	}

	if a.Reload != "" {
		pushSection("Reload hint", a.Reload, m.theme.muted)
	}

	body := fitLines(lines, innerH)
	return m.theme.inspector.
		Padding(padY, padX).
		Width(width).
		Height(height).
		Render(body)
}

func (m Model) renderAgentDetailCompact(width, height int) string {
	a := m.allAgents[m.agentCursor]
	det := m.detectionFor(m.agentCursor)
	dest := agents.Destination(a, m.allAgents)
	shortDest := shortPath(m.home, dest)
	readers := agents.Readers(dest, a.Name, m.allAgents)

	lines := make([]string, 0, height)
	kind := "Built-in"
	kindStyle := m.theme.muted
	if a.Custom {
		kind = "Custom"
		kindStyle = m.theme.statusCustom
	}
	head := m.theme.bodyBold.Render(truncateWidth(a.Name, max(1, width-len(kind)-2))) + "  " + kindStyle.Render(kind)
	lines = append(lines, truncateStyledLine(head, width))

	lines = append(lines, truncateStyledLine(
		m.theme.sectionLabel.Render("Folder: ")+m.theme.body.Render(truncateWidth(shortDest, max(1, width-8))),
		width,
	))

	if height >= 3 {
		statusText, statusStyle := m.detailStatus(det)
		lines = append(lines, truncateStyledLine(
			m.theme.sectionLabel.Render("Status: ")+statusStyle.Render(truncateWidth(statusText, max(1, width-8))),
			width,
		))
	}
	if height >= 4 {
		if len(readers) > 0 {
			warn := "Shared with " + strings.Join(readers, ", ")
			lines = append(lines, m.theme.statusWarn.Render(truncateWidth(warn, width)))
		} else if a.Reload != "" {
			lines = append(lines, m.theme.muted.Render(truncateWidth("Reload: "+a.Reload, width)))
		}
	}
	if height >= 5 && len(readers) > 0 && a.Reload != "" {
		lines = append(lines, m.theme.muted.Render(truncateWidth("Reload: "+a.Reload, width)))
	}
	return fitLines(lines, height)
}

func (m Model) detailStatus(det agents.Detection) (string, lipgloss.Style) {
	detail := shortPath(m.home, det.Detail)
	switch det.State {
	case agents.Installed:
		if detail != "" {
			return "● installed — " + detail, m.theme.statusInstalled
		}
		return "● installed", m.theme.statusInstalled
	case agents.Unknown:
		if detail != "" {
			return "◐ detected — " + detail, m.theme.statusDetected
		}
		return "◐ detected", m.theme.statusDetected
	default:
		if detail != "" {
			return "○ not found — " + detail, m.theme.statusAbsent
		}
		return "○ not found", m.theme.statusAbsent
	}
}

func (m Model) detectionFor(idx int) agents.Detection {
	if idx >= 0 && idx < len(m.detections) {
		return m.detections[idx]
	}
	if idx >= 0 && idx < len(m.allAgents) {
		return agents.Detection{Agent: m.allAgents[idx], State: agents.Absent}
	}
	return agents.Detection{}
}

func visibleWindow(cursor, total, height int) (start, end int) {
	if total <= 0 || height <= 0 {
		return 0, 0
	}
	if total <= height {
		return 0, total
	}
	start = cursor - height/2
	if start < 0 {
		start = 0
	}
	end = start + height
	if end > total {
		end = total
		start = end - height
	}
	return start, end
}

func resolveAgentNames(all []agents.Agent, ids []string) []string {
	var names []string
	for _, a := range all {
		if slices.Contains(ids, a.Command) {
			names = append(names, a.Name)
		}
	}
	return names
}

func shortPath(home, s string) string {
	if home == "" {
		return s
	}
	cleanHome := filepath.Clean(home)
	s = shortenHomePrefix(cleanHome, s)
	if resolved := agents.ResolvePath(cleanHome); resolved != "" && resolved != cleanHome {
		s = shortenHomePrefix(resolved, s)
	}
	return s
}

func shortenHomePrefix(home, s string) string {
	prefix := home + string(filepath.Separator)
	tilde := "~" + string(filepath.Separator)
	if strings.HasPrefix(s, prefix) {
		s = tilde + s[len(prefix):]
	}
	return strings.ReplaceAll(s, " "+prefix, " "+tilde)
}

func containsControlChars(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

func pluralize(n int, singular, plural string) string {
	if n == 1 {
		return singular
	}
	return plural
}

func cloneState(s store.State) store.State {
	out := store.State{
		Skills: make([]store.SkillRecord, len(s.Skills)),
	}
	for i, r := range s.Skills {
		r.Agents = slices.Clone(r.Agents)
		r.Owned = slices.Clone(r.Owned)
		if r.Results != nil {
			res := make(map[string]store.Result, len(r.Results))
			for k, v := range r.Results {
				res[k] = v
			}
			r.Results = res
		}
		out.Skills[i] = r
	}
	return out
}

func truncateStyledLine(s string, maxWidth int) string {
	if maxWidth <= 0 {
		return ""
	}
	if lipgloss.Width(s) <= maxWidth {
		return s
	}
	return lipgloss.NewStyle().MaxWidth(maxWidth).Render(s)
}

func findPreservedCustom(home string, raw []store.CustomAgent, loaded []agents.Agent) []store.CustomAgent {
	if len(raw) == 0 {
		return nil
	}
	used := make([]bool, len(loaded))
	var preserved []store.CustomAgent
	for _, c := range raw {
		name := strings.TrimSpace(c.Name)
		expanded, err := agents.ExpandFolder(home, c.Folder)
		if name == "" || containsControlChars(name) || err != nil {
			preserved = append(preserved, c)
			continue
		}
		id := strings.TrimSpace(c.ID)
		matched := false
		for i, a := range loaded {
			if !a.Custom || used[i] || len(a.Folders) == 0 {
				continue
			}
			if a.Name != name || a.Folders[0] != expanded {
				continue
			}
			if id != "" && !strings.EqualFold(a.Command, id) {
				continue
			}
			used[i] = true
			matched = true
			break
		}
		if !matched {
			preserved = append(preserved, c)
		}
	}
	return preserved
}

func isSameOrInside(target, base string) bool {
	if isRelInside(filepath.Clean(target), filepath.Clean(base)) {
		return true
	}
	return isRelInside(agents.ResolvePath(target), agents.ResolvePath(base))
}

func isRelInside(target, base string) bool {
	rel, err := filepath.Rel(base, target)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

func wrapWordsHard(text string, maxWidth int) []string {
	if maxWidth <= 0 {
		return []string{""}
	}
	words := strings.Fields(text)
	if len(words) == 0 {
		return []string{""}
	}
	var lines []string
	cur := ""
	flush := func() {
		if cur != "" {
			lines = append(lines, cur)
			cur = ""
		}
	}
	for _, word := range words {
		if lipgloss.Width(word) <= maxWidth {
			if cur == "" {
				cur = word
			} else if lipgloss.Width(cur+" "+word) <= maxWidth {
				cur += " " + word
			} else {
				lines = append(lines, cur)
				cur = word
			}
			continue
		}
		flush()
		var chunk strings.Builder
		w := 0
		for _, r := range word {
			rw := lipgloss.Width(string(r))
			if w > 0 && w+rw > maxWidth {
				lines = append(lines, chunk.String())
				chunk.Reset()
				w = 0
			}
			chunk.WriteRune(r)
			w += rw
		}
		cur = chunk.String()
	}
	flush()
	return lines
}

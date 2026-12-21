package tui

import (
	"fmt"
	"os"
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

const (
	unsavedAgentsKeptMsg = "Unsaved agent changes kept. Open Agents (3) to save or discard."
	quitGuardPrefix      = "Unsaved agent changes. Press q again to quit"
)

func (m *Model) disarmQuit() {
	if !m.quitArmed {
		return
	}
	m.quitArmed = false
	if strings.HasPrefix(m.status, quitGuardPrefix) {
		m.setStatus("", statusToneMuted)
	}
}

func (m Model) quitGuardMsg() string {
	switch {
	case m.tab == TabAgents && m.firstRun:
		return quitGuardPrefix + ", Enter to save, or Esc to reset."
	case m.tab == TabAgents:
		return quitGuardPrefix + ", Enter to save, or Esc to discard."
	case m.firstRun:
		return quitGuardPrefix + ", or open Agents (3) to save or reset."
	default:
		return quitGuardPrefix + ", or open Agents (3) to save or discard."
	}
}

func (m *Model) setStatus(text string, tone statusTone) {
	m.status = text
	m.statusTone = tone
	m.discoverStatusOwned = false
}

func (m Model) switchTab(target Tab) (tea.Model, tea.Cmd) {
	if m.tab == TabDiscover && target != TabDiscover {
		m.cancelDiscoverPrefetch()
	}
	leavingAgentsDirty := m.tab == TabAgents && target != TabAgents && m.agentsDirty()
	m.tab = target
	if target == TabAgents {
		m.refreshAgentSkillCounts()
		if m.status == unsavedAgentsKeptMsg {
			m.setStatus("", statusToneMuted)
		}
		return m, nil
	}
	var cmd tea.Cmd
	if target == TabDiscover {
		cmd = m.maybeLookupFocused()
	} else if target == TabInstalled {
		m.refreshInstalledTab()
	}
	if leavingAgentsDirty {
		m.setStatus(unsavedAgentsKeptMsg, statusToneWarn)
	}
	return m, cmd
}

func (m *Model) syncAgentsSnapshot() {
	m.savedAllAgents = cloneAgents(m.allAgents)
	m.savedDetections = slices.Clone(m.detections)
	m.savedSelected = make(map[string]bool, len(m.selected))
	for id, on := range m.selected {
		if on {
			m.savedSelected[id] = true
		}
	}
}

func (m Model) agentsDirty() bool {
	if len(m.allAgents) != len(m.savedAllAgents) {
		return true
	}
	for i, a := range m.allAgents {
		s := m.savedAllAgents[i]
		if a.Command != s.Command || a.Name != s.Name || a.Custom != s.Custom {
			return true
		}
		if !slices.Equal(a.Folders, s.Folders) {
			return true
		}
		if m.selected[a.Command] != m.savedSelected[a.Command] {
			return true
		}
	}
	return false
}

func (m *Model) revertAgents() {
	m.allAgents = cloneAgents(m.savedAllAgents)
	m.detections = slices.Clone(m.savedDetections)
	m.selected = make(map[string]bool, len(m.savedSelected))
	for id, on := range m.savedSelected {
		if on {
			m.selected[id] = true
		}
	}
	if len(m.allAgents) == 0 {
		m.agentCursor = 0
	} else if m.agentCursor >= len(m.allAgents) {
		m.agentCursor = len(m.allAgents) - 1
	}
	m.refreshAgentSkillCounts()
	if m.firstRun {
		m.setStatus("Reset agents to detected defaults.", statusToneMuted)
	} else {
		m.setStatus("Discarded unsaved agent changes.", statusToneMuted)
	}
}

func (m *Model) refreshAgentSkillCounts() {
	m.agentSkillCounts = computeAgentSkillCounts(m.allAgents)
}

func computeAgentSkillCounts(all []agents.Agent) map[string]int {
	counts := make(map[string]int, len(all))
	folderEntries := make(map[string][]string)

	readFolder := func(folder string) []string {
		key := agents.ResolvePath(folder)
		if cached, ok := folderEntries[key]; ok {
			return cached
		}
		entries, err := os.ReadDir(folder)
		if err != nil {
			folderEntries[key] = nil
			return nil
		}
		names := make([]string, 0, len(entries))
		for _, ent := range entries {
			if strings.HasPrefix(ent.Name(), ".") {
				continue
			}
			if skillDirExistsOnDisk(filepath.Join(folder, ent.Name())) {
				names = append(names, strings.ToLower(ent.Name()))
			}
		}
		folderEntries[key] = names
		return names
	}

	for _, a := range all {
		seen := make(map[string]bool)
		for _, folder := range a.Folders {
			if folder == "" {
				continue
			}
			for _, name := range readFolder(folder) {
				seen[name] = true
			}
		}
		counts[a.Command] = len(seen)
	}
	return counts
}

func cloneAgents(in []agents.Agent) []agents.Agent {
	out := make([]agents.Agent, len(in))
	for i, a := range in {
		a.Folders = slices.Clone(a.Folders)
		out[i] = a
	}
	return out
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
	case key.Matches(msg, m.keys.Edit):
		return m, m.openEditFocusedCustom()
	case key.Matches(msg, m.keys.Delete):
		m.deleteFocusedAgent()
	case key.Matches(msg, m.keys.Cancel):
		if m.agentsDirty() {
			m.revertAgents()
		}
	case key.Matches(msg, m.keys.Save):
		m.saveAgents()
	}
	return m, nil
}

func (m *Model) openEditFocusedCustom() tea.Cmd {
	if len(m.allAgents) == 0 {
		return nil
	}
	a := m.allAgents[m.agentCursor]
	if !a.Custom {
		m.setStatus("Built-in agents cannot be edited.", statusToneWarn)
		return nil
	}
	return m.openEditCustomModal(a)
}

func (m *Model) submitCustomAgent() {
	editID := m.modal.editAgentID
	editIdx := -1
	if editID != "" {
		editIdx = slices.IndexFunc(m.allAgents, func(a agents.Agent) bool {
			return a.Command == editID
		})
		if editIdx < 0 {
			m.closeModal()
			return
		}
	}

	name := strings.TrimSpace(m.modal.nameInput.Value())
	if name == "" {
		m.modal.errMsg = "Enter an agent name."
		return
	}
	if containsControlChars(name) {
		m.modal.errMsg = "Name cannot contain control characters."
		return
	}
	for i, a := range m.allAgents {
		if i == editIdx {
			continue
		}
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
	for i, a := range m.allAgents {
		if i == editIdx {
			continue
		}
		if agents.Reads(a, cleanFolder) {
			m.modal.errMsg = fmt.Sprintf("Folder already used by %s.", a.Name)
			return
		}
	}

	if editIdx >= 0 {
		old := m.allAgents[editIdx]
		oldFolder := ""
		if len(old.Folders) > 0 {
			oldFolder = filepath.Clean(old.Folders[0])
		}
		if name == old.Name && cleanFolder == oldFolder {
			m.closeModal()
			m.setStatus("No changes to custom agent.", statusToneMuted)
			return
		}
		updated := old
		updated.Name = name
		updated.ConfigDir = cleanFolder
		updated.Folders = []string{cleanFolder}
		det := agents.Detect([]agents.Agent{updated}, m.lookPath)
		m.allAgents[editIdx] = updated
		if editIdx < len(m.detections) {
			m.detections[editIdx] = det[0]
		}
		m.agentCursor = editIdx
		m.refreshAgentSkillCounts()
		m.closeModal()
		m.setStatus(fmt.Sprintf("Updated custom agent %q. Press Enter to save.", name), statusToneOk)
		return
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
	m.refreshAgentSkillCounts()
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
	m.openDeleteCustomModal(a)
}

func (m *Model) confirmDeleteCustomAgent() {
	id := m.modal.deleteAgentID
	m.closeModal()
	idx := slices.IndexFunc(m.allAgents, func(a agents.Agent) bool {
		return a.Command == id && a.Custom
	})
	if idx < 0 {
		return
	}
	a := m.allAgents[idx]
	m.allAgents = slices.Delete(m.allAgents, idx, idx+1)
	if idx < len(m.detections) {
		m.detections = slices.Delete(m.detections, idx, idx+1)
	}
	delete(m.selected, a.Command)
	delete(m.agentSkillCounts, a.Command)
	if m.agentCursor >= len(m.allAgents) && len(m.allAgents) > 0 {
		m.agentCursor = len(m.allAgents) - 1
	} else if len(m.allAgents) == 0 {
		m.agentCursor = 0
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
	var repointed []string
	repointedHasSkills := false
	for _, a := range m.allAgents {
		if !a.Custom || len(a.Folders) == 0 || !slices.Contains(m.savedAgents, a.Command) {
			continue
		}
		prevIdx := slices.IndexFunc(m.savedAllAgents, func(s agents.Agent) bool { return s.Command == a.Command })
		if prevIdx >= 0 && len(m.savedAllAgents[prevIdx].Folders) > 0 &&
			filepath.Clean(m.savedAllAgents[prevIdx].Folders[0]) != filepath.Clean(a.Folders[0]) {
			repointed = append(repointed, a.Name)
			if slices.Contains(selectedIDs, a.Command) && slices.ContainsFunc(m.state.Skills, func(sk store.SkillRecord) bool {
				return slices.Contains(sk.Agents, a.Command)
			}) {
				repointedHasSkills = true
			}
		}
	}

	wasFirstRun := m.firstRun
	m.config = newCfg
	m.savedAgents = slices.Clone(selectedIDs)
	m.activeAgents = resolveAgentNames(m.allAgents, selectedIDs)
	m.syncAgentsSnapshot()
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
	repointedNote := ""
	if len(repointed) > 0 {
		joined := strings.Join(repointed, ", ")
		if repointedHasSkills {
			repointedNote = fmt.Sprintf("Old files for %s stay; press 2 to repair.", joined)
		} else {
			repointedNote = fmt.Sprintf("Old files for %s stay in old folder.", joined)
		}
	}
	if len(newlyAdded) > 0 && len(m.state.Skills) > 0 {
		syncNote := repointedNote
		if repointedHasSkills {
			syncNote = "Old files stay; press 2 to repair."
		} else if len(repointed) > 0 {
			syncNote = "Old files stay in old folder."
		}
		m.openSyncModal(newlyAdded, resolveAgentNames(m.allAgents, newlyAdded), syncNote, repointedHasSkills)
		return
	}
	if repointedNote != "" {
		tone := statusToneOk
		if repointedHasSkills {
			tone = statusToneWarn
		}
		m.setStatus(fmt.Sprintf("✓ Saved %d %s. %s", count, label, repointedNote), tone)
		return
	}
	m.setStatus(fmt.Sprintf("✓ Saved %d %s.", count, label), statusToneOk)
}

func (m *Model) applySyncToExistingSkills() {
	note := m.modal.syncNote
	warn := m.modal.syncWarn
	tone := statusToneOk
	if warn {
		tone = statusToneWarn
	}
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
			m.setStatus(appendNote("✓ Saved agents. No saved skills remain.", note), tone)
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
	msg := fmt.Sprintf("✓ Saved agents and marked %d %s for sync.", skillCount, pluralize(skillCount, "skill", "skills"))
	if note != "" {
		msg = appendNote(fmt.Sprintf("✓ Saved; synced %d %s.", skillCount, pluralize(skillCount, "skill", "skills")), note)
	}
	m.setStatus(msg, tone)
}

func appendNote(base, note string) string {
	if note == "" {
		return base
	}
	return base + " " + note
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
	} else if !m.firstRun && m.agentsDirty() && height >= 4 {
		bannerText := "Unsaved changes — press Enter to save, Esc to discard"
		bannerLine := " " + truncateWidth(bannerText, max(1, width-2)) + " "
		lines = append(lines, m.theme.bannerWarn.Width(width).Render(bannerLine))
		used++
	} else if height >= 5 {
		summaryText := "Selected agents receive skills you install."
		lines = append(lines, m.theme.muted.Render(truncateWidth(summaryText, width)))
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
	leftW := max(32, (width-gap)*68/100)
	if width-gap-leftW < 30 {
		leftW = max(28, width-gap-30)
	}
	rightW := max(20, width-gap-leftW)

	left := m.renderAgentListPane(leftW, height)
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
	sharedLines := m.sharedFolderLines(width)
	// Include shared-folder summary below list rows only when it fits comfortably.
	if len(sharedLines) > 0 && listH >= len(m.allAgents)+1+len(sharedLines) {
		list := m.renderAgentListPane(width, listH)
		rule := m.theme.rule.Render(strings.Repeat("─", width))
		detail := m.renderAgentDetailCompact(width, detailH)
		return lipgloss.JoinVertical(lipgloss.Left, list, rule, detail)
	}
	if len(m.allAgents) < listH {
		listH = max(1, len(m.allAgents))
		detailH = max(1, height-listH-1)
	}

	list := m.renderAgentList(width, listH)
	rule := m.theme.rule.Render(strings.Repeat("─", width))
	detail := m.renderAgentDetailCompact(width, detailH)
	return lipgloss.JoinVertical(lipgloss.Left, list, rule, detail)
}

func (m Model) renderAgentListPane(width, height int) string {
	shared := m.sharedFolderLines(width)
	listH := height
	showShared := false
	if len(shared) > 0 && height >= len(m.allAgents)+1+len(shared) {
		showShared = true
		listH = len(m.allAgents)
	}

	rows := strings.Split(m.renderAgentList(width, listH), "\n")
	if showShared {
		if len(rows)+1+len(shared) <= height {
			rows = append(rows, "")
		}
		rows = append(rows, shared...)
	}
	return fitLines(rows, height)
}

func (m Model) sharedFolderLines(width int) []string {
	type group struct {
		folder  string
		readers []string
	}
	var groups []group
	idxByResolved := make(map[string]int)
	for _, a := range m.allAgents {
		for _, f := range a.Folders {
			if f == "" {
				continue
			}
			key := agents.ResolvePath(f)
			if i, ok := idxByResolved[key]; ok {
				if !slices.Contains(groups[i].readers, a.Name) {
					groups[i].readers = append(groups[i].readers, a.Name)
				}
				continue
			}
			idxByResolved[key] = len(groups)
			groups = append(groups, group{folder: f, readers: []string{a.Name}})
		}
	}

	var lines []string
	for _, g := range groups {
		if len(g.readers) < 2 {
			continue
		}
		if len(lines) == 0 {
			lines = append(lines, m.theme.sectionLabel.Render(truncateWidth("Shared folders", width)))
		}
		p := shortPath(m.home, g.folder)
		text := p + ": " + strings.Join(g.readers, ", ")
		lines = append(lines, m.theme.muted.Render(truncateWidth(text, width)))
	}
	return lines
}

type agentRowLayout struct {
	prefixW   int
	nameColW  int
	pathColW  int
	countColW int
	badgeColW int
	showBadge bool
	showPath  bool
	showCount bool
}

func (m Model) computeAgentRowLayout(width int) agentRowLayout {
	l := agentRowLayout{prefixW: 6} // "▸ [x] "
	for i, a := range m.allAgents {
		l.nameColW = max(l.nameColW, lipgloss.Width(a.Name))
		badge, _ := m.agentRowBadge(a, m.detectionFor(i))
		l.badgeColW = max(l.badgeColW, lipgloss.Width(badge))
		cnt := m.agentSkillCounts[a.Command]
		cntStr := fmt.Sprintf("%d %s", cnt, pluralize(cnt, "skill", "skills"))
		l.countColW = max(l.countColW, lipgloss.Width(cntStr))
	}
	l.nameColW = min(l.nameColW, 18)
	l.showBadge = width >= 34 && width-l.prefixW-l.badgeColW-2 >= 8
	if !l.showBadge {
		l.nameColW = min(l.nameColW, max(1, width-l.prefixW))
		return l
	}
	maxName := width - l.prefixW - l.badgeColW - 2
	if l.nameColW > maxName {
		l.nameColW = max(8, maxName)
	}
	remaining := width - l.prefixW - l.nameColW - l.badgeColW - 2
	if remaining >= 14 {
		l.showPath = true
		if remaining-l.countColW-4 >= 16 {
			l.showCount = true
			l.pathColW = remaining - l.countColW - 4
		} else {
			l.pathColW = remaining - 2
		}
	}
	return l
}

func (m Model) renderAgentList(width, height int) string {
	if height <= 0 {
		return ""
	}
	layout := m.computeAgentRowLayout(width)
	start, end := visibleWindow(m.agentCursor, len(m.allAgents), height)
	rows := make([]string, 0, height)
	for i := start; i < end; i++ {
		rows = append(rows, m.renderAgentRow(i, width, layout))
	}
	return fitLines(rows, height)
}

func (m Model) renderAgentRow(idx, width int, layout agentRowLayout) string {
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
	namePlain := truncateWidth(a.Name, max(1, layout.nameColW))
	namePad := max(0, layout.nameColW-lipgloss.Width(namePlain))

	var b strings.Builder
	if focused {
		b.WriteString(m.theme.accent.Render(pointer))
		b.WriteString(checkStyle.Render(checkPlain))
		b.WriteString(m.theme.rowActive.Render(" "))
		b.WriteString(m.theme.bodyBold.Render(namePlain))
		if namePad > 0 {
			b.WriteString(m.theme.rowActive.Render(strings.Repeat(" ", namePad)))
		}
	} else {
		b.WriteString(pointer)
		b.WriteString(checkStyle.Render(checkPlain))
		b.WriteString(" ")
		b.WriteString(m.theme.body.Render(namePlain))
		if namePad > 0 {
			b.WriteString(strings.Repeat(" ", namePad))
		}
	}

	used := layout.prefixW + layout.nameColW
	if layout.showPath {
		dest := agents.Destination(a, m.allAgents)
		pathText := shortPath(m.home, dest)
		if len(agents.Readers(dest, a.Name, m.allAgents)) > 0 {
			withShared := pathText + " (shared)"
			if lipgloss.Width(withShared) <= layout.pathColW {
				pathText = withShared
			}
		}
		pathText = truncateLeft(pathText, layout.pathColW)
		pathPad := max(0, layout.pathColW-lipgloss.Width(pathText))
		if focused {
			b.WriteString(m.theme.rowActive.Render("  "))
			b.WriteString(m.theme.muted.Render(pathText))
			if pathPad > 0 {
				b.WriteString(m.theme.rowActive.Render(strings.Repeat(" ", pathPad)))
			}
		} else {
			b.WriteString("  ")
			b.WriteString(m.theme.muted.Render(pathText))
			if pathPad > 0 {
				b.WriteString(strings.Repeat(" ", pathPad))
			}
		}
		used += 2 + layout.pathColW
	}

	if layout.showCount {
		cnt := m.agentSkillCounts[a.Command]
		cntPlain := fmt.Sprintf("%d %s", cnt, pluralize(cnt, "skill", "skills"))
		cntLead := max(0, layout.countColW-lipgloss.Width(cntPlain))
		if focused {
			b.WriteString(m.theme.rowActive.Render("  " + strings.Repeat(" ", cntLead)))
			b.WriteString(m.theme.body.Render(cntPlain))
		} else {
			b.WriteString("  " + strings.Repeat(" ", cntLead))
			b.WriteString(m.theme.muted.Render(cntPlain))
		}
		used += 2 + layout.countColW
	}

	if layout.showBadge {
		badgeW := lipgloss.Width(badgePlain)
		gap := max(2, width-used-badgeW)
		if focused {
			b.WriteString(m.theme.rowActive.Render(strings.Repeat(" ", gap)))
			b.WriteString(badgeStyle.Render(badgePlain))
		} else {
			b.WriteString(strings.Repeat(" ", gap))
			b.WriteString(badgeStyle.Render(badgePlain))
		}
	}

	row := b.String()
	if focused {
		row = m.theme.rowActive.Width(width).Render(row)
	}
	return truncateStyledLine(row, width)
}

func (m Model) agentRowBadge(a agents.Agent, det agents.Detection) (string, lipgloss.Style) {
	if a.Custom {
		return "◆ custom", m.theme.statusCustom
	}
	switch det.State {
	case agents.Installed:
		return "● found", m.theme.statusInstalled
	case agents.Unknown:
		return "◐ folder only", m.theme.statusDetected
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
	sharedNotes := m.agentSharedNotes(a, dest, readers)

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

	cnt := m.agentSkillCounts[a.Command]
	skillSummary := fmt.Sprintf("%d %s readable", cnt, pluralize(cnt, "skill", "skills"))
	if len(a.Folders) > 1 {
		skillSummary += fmt.Sprintf(" across %d folders", len(a.Folders))
	}
	pushSection("Skills", skillSummary+".", m.theme.body)

	statusText, statusStyle := m.detailStatus(det)
	pushSection("Detection", statusText, statusStyle)

	if len(sharedNotes) > 0 {
		pushSection("Shared access", strings.Join(sharedNotes, " "), m.theme.statusWarn)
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

func (m Model) agentSharedNotes(a agents.Agent, dest string, readers []string) []string {
	var notes []string
	if len(readers) > 0 {
		notes = append(notes, "Also read by "+strings.Join(readers, ", ")+".")
	}
	destResolved := agents.ResolvePath(dest)
	for _, f := range a.Folders {
		if f == "" || agents.ResolvePath(f) == destResolved {
			continue
		}
		other := agents.Readers(f, a.Name, m.allAgents)
		if len(other) == 0 {
			continue
		}
		notes = append(notes, "Also reads "+shortPath(m.home, f)+" with "+strings.Join(other, ", ")+".")
	}
	return notes
}

func (m Model) renderAgentDetailCompact(width, height int) string {
	a := m.allAgents[m.agentCursor]
	det := m.detectionFor(m.agentCursor)
	dest := agents.Destination(a, m.allAgents)
	shortDest := shortPath(m.home, dest)
	readers := agents.Readers(dest, a.Name, m.allAgents)
	sharedNotes := m.agentSharedNotes(a, dest, readers)
	cnt := m.agentSkillCounts[a.Command]

	lines := make([]string, 0, height)
	kind := "Built-in"
	kindStyle := m.theme.muted
	if a.Custom {
		kind = "Custom"
		kindStyle = m.theme.statusCustom
	}
	countText := fmt.Sprintf("%d %s", cnt, pluralize(cnt, "skill", "skills"))
	rightMeta := countText + " · " + kind
	head := m.theme.bodyBold.Render(truncateWidth(a.Name, max(1, width-lipgloss.Width(rightMeta)-2))) +
		"  " + m.theme.muted.Render(countText+" · ") + kindStyle.Render(kind)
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
		if len(sharedNotes) > 0 {
			lines = append(lines, m.theme.statusWarn.Render(truncateWidth(strings.Join(sharedNotes, " "), width)))
		} else if a.Reload != "" {
			lines = append(lines, m.theme.muted.Render(truncateWidth("Reload: "+a.Reload, width)))
		}
	}
	if height >= 5 && len(sharedNotes) > 0 && a.Reload != "" {
		lines = append(lines, m.theme.muted.Render(truncateWidth("Reload: "+a.Reload, width)))
	}
	return fitLines(lines, height)
}

func (m Model) detailStatus(det agents.Detection) (string, lipgloss.Style) {
	detail := shortPath(m.home, det.Detail)
	switch det.State {
	case agents.Installed:
		if detail != "" {
			return "● found — " + detail, m.theme.statusInstalled
		}
		return "● found", m.theme.statusInstalled
	case agents.Unknown:
		if detail != "" {
			return "◐ folder only — " + detail, m.theme.statusDetected
		}
		return "◐ folder only", m.theme.statusDetected
	default:
		if detail != "" {
			return "○ not found — " + detail, m.theme.statusAbsent
		}
		return "○ not found", m.theme.statusAbsent
	}
}

func truncateLeft(s string, maxWidth int) string {
	if maxWidth <= 0 {
		return ""
	}
	if lipgloss.Width(s) <= maxWidth {
		return s
	}
	if maxWidth == 1 {
		return "…"
	}
	runes := []rune(s)
	w := 0
	start := len(runes)
	for i := len(runes) - 1; i >= 0; i-- {
		rw := lipgloss.Width(string(runes[i]))
		if w+rw > maxWidth-1 {
			break
		}
		w += rw
		start = i
	}
	return "…" + string(runes[start:])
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

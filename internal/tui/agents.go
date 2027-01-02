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
	"github.com/zaki2993/skillparcel/internal/history"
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
	// A neutral message such as "Install canceled." belongs to the tab it came from.
	if target != m.tab && m.statusTone == statusToneMuted && !m.discoverStatusOwned {
		m.setStatus("", statusToneMuted)
	}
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
	} else if target == TabInstalled || target == TabParcels {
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
	syncNote := m.modal.syncNote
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
			m.setStatus(appendNote("✓ Saved agents. No saved skills remain.", syncNote), tone)
			return
		}
		next = fresh
	}
	before := history.Clone(next)
	tx := history.Begin(m.statePath, "Sync saved skills to agents")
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
	note := commitHistory(tx, before, next)
	m.state = next
	m.refreshInstalledCache()
	m.refreshInstalledTab()
	skillCount := len(next.Skills)
	m.closeModal()
	msg := fmt.Sprintf("✓ Saved agents and marked %d %s for sync.", skillCount, pluralize(skillCount, "skill", "skills"))
	if syncNote != "" {
		msg = appendNote(fmt.Sprintf("✓ Saved; synced %d %s.", skillCount, pluralize(skillCount, "skill", "skills")), syncNote)
	}
	m.setDone(msg, tone, tx, note)
}

func appendNote(base, note string) string {
	if note == "" {
		return base
	}
	return base + " " + note
}

func (m Model) renderAgents(width, height int) string {
	title := "Agents"
	if m.firstRun {
		title = "Choose your agents"
	}
	checked := 0
	for _, a := range m.allAgents {
		if m.selected[a.Command] {
			checked++
		}
	}
	meta := ""
	if len(m.allAgents) > 0 {
		meta = fmt.Sprintf("%d of %d checked", checked, len(m.allAgents))
	}
	lines := []string{m.heading(title, meta, width)}

	// On a short screen the agents matter more than the general note.
	short := height-2 < len(m.allAgents) && !m.firstRun && !m.agentsDirty()
	if height >= 4 && !short {
		note, style := "Skills you install go to every checked agent.", m.theme.body
		if width < lipgloss.Width(note) {
			note = "Skills go to every checked agent."
		}
		switch {
		case m.firstRun:
			if save := note + " Press enter to save."; lipgloss.Width(save) <= width {
				note = save
			}
		case m.agentsDirty():
			note, style = "Unsaved changes. Press enter to save or esc to discard.", m.theme.statusWarn
			if width < lipgloss.Width(note) {
				note = "Unsaved changes."
			}
		}
		lines = append(lines, style.Render(truncateWidth(note, width)))
	}
	if height-len(lines) >= 6 && !short {
		lines = append(lines, "")
	}

	bodyH := max(1, height-len(lines))
	var body string
	switch {
	case len(m.allAgents) == 0:
		body = m.theme.muted.Render(truncateWidth("No agents yet. Press a to add one.", width))
	case m.width >= 100 && width >= 60:
		leftW := min(m.agentRowNaturalWidth(), width-paneGap-34)
		body = m.joinPanes(m.renderAgentList(leftW, bodyH), m.renderAgentInspector(width-paneGap-leftW, bodyH), leftW, bodyH)
	default:
		body = m.renderAgentsStacked(width, bodyH)
	}
	lines = append(lines, strings.Split(body, "\n")...)
	return fitLines(lines, height)
}

func (m Model) renderAgentsStacked(width, height int) string {
	if height < min(len(m.allAgents), 5)+5 {
		return m.renderAgentList(width, height)
	}
	listH := min(len(m.allAgents), max(1, height-6))
	return lipgloss.JoinVertical(lipgloss.Left,
		m.renderAgentList(width, listH),
		m.hairline(width),
		m.renderAgentInspector(width, height-listH-1),
	)
}

type agentRowLayout struct {
	nameW   int
	pathW   int
	countW  int
	statusW int
}

const (
	agentRowPrefixW = 6 // focus bar and checkbox
	agentColGap     = 3
)

func (m Model) agentRowContent() agentRowLayout {
	var l agentRowLayout
	for i, a := range m.allAgents {
		status, _ := m.agentStatus(i)
		l.nameW = max(l.nameW, lipgloss.Width(a.Name))
		l.pathW = max(l.pathW, lipgloss.Width(m.agentFolder(a)))
		l.countW = max(l.countW, lipgloss.Width(m.agentCountText(a)))
		l.statusW = max(l.statusW, lipgloss.Width(status))
	}
	l.nameW = min(l.nameW, 20)
	return l
}

func (m Model) agentRowNaturalWidth() int {
	l := m.agentRowContent()
	return agentRowPrefixW + l.nameW + l.pathW + l.countW + l.statusW + 3*agentColGap
}

// computeAgentRowLayout drops the skill count first, then the path, then the status.
func (m Model) computeAgentRowLayout(width int) agentRowLayout {
	l := m.agentRowContent()
	room := width - agentRowPrefixW - l.nameW
	if room < agentColGap+l.statusW {
		l.pathW, l.countW, l.statusW = 0, 0, 0
		l.nameW = min(l.nameW, max(1, width-agentRowPrefixW))
		return l
	}
	room -= agentColGap + l.statusW
	switch {
	case room >= agentColGap*2+l.countW+min(l.pathW, 16):
		l.pathW = min(l.pathW, room-agentColGap*2-l.countW)
	case room >= agentColGap+min(l.pathW, 12):
		l.countW = 0
		l.pathW = min(l.pathW, room-agentColGap)
	default:
		l.pathW, l.countW = 0, 0
	}
	return l
}

func (m Model) agentFolder(a agents.Agent) string {
	return shortPath(m.home, agents.Destination(a, m.allAgents))
}

func (m Model) agentCountText(a agents.Agent) string {
	n := m.agentSkillCounts[a.Command]
	return fmt.Sprintf("%d %s", n, pluralize(n, "skill", "skills"))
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

func (m Model) renderAgentRow(idx, width int, l agentRowLayout) string {
	a := m.allAgents[idx]
	r := m.theme.newRow(width, idx == m.agentCursor)
	r.checkbox(m.selected[a.Command])
	r.name(a.Name, l.nameW)
	if l.pathW > 0 {
		r.space(agentColGap)
		r.cell(r.quiet(), truncateLeft(m.agentFolder(a), l.pathW), l.pathW)
	}
	if l.countW > 0 {
		r.space(agentColGap)
		r.cellRight(r.quiet(), m.agentCountText(a), l.countW)
	}
	if l.statusW > 0 {
		status, style := m.agentStatus(idx)
		r.space(agentColGap)
		r.cell(style, status, l.statusW)
	}
	return r.String()
}

func (m Model) agentStatus(idx int) (string, lipgloss.Style) {
	if m.allAgents[idx].Custom {
		return "◆ custom", m.theme.statusCustom
	}
	switch m.detectionFor(idx).State {
	case agents.Installed:
		return "● found", m.theme.statusInstalled
	case agents.Unknown:
		return "○ folder only", m.theme.statusDetected
	default:
		return "○ not found", m.theme.statusAbsent
	}
}

func (m Model) renderAgentInspector(width, height int) string {
	a := m.allAgents[m.agentCursor]
	dest := agents.Destination(a, m.allAgents)
	status, statusStyle := m.agentStatus(m.agentCursor)

	d := m.newDetail(width, height)
	d.add(m.theme.title.Render(truncateWidth(a.Name, d.w)))
	d.add(statusStyle.Render(status) + m.theme.muted.Render("  "+m.agentCountText(a)))

	d.section("Skills folder", styledLines(m.theme.body, wrapPath(shortPath(m.home, dest), d.w))...)
	if readers := agents.Readers(dest, a.Name, m.allAgents); len(readers) > 0 {
		d.section("Shared with", styledLines(m.theme.body, wrapWordsHard(strings.Join(readers, ", "), d.w))...)
	}
	var extra []string
	for _, f := range a.Folders {
		if f == "" || agents.ResolvePath(f) == agents.ResolvePath(dest) {
			continue
		}
		extra = append(extra, styledLines(m.theme.body, wrapPath(shortPath(m.home, f), d.w))...)
		if readers := agents.Readers(f, a.Name, m.allAgents); len(readers) > 0 {
			extra = append(extra, styledLines(m.theme.muted, wrapWordsHard("with "+strings.Join(readers, ", "), d.w))...)
		}
	}
	d.section("Also reads", extra...)

	if det := m.detectionFor(m.agentCursor); det.Detail != "" {
		detail := shortPath(m.home, det.Detail)
		if det.State == agents.Installed && !a.Custom {
			d.section("Program", styledLines(m.theme.body, wrapPath(detail, d.w))...)
		} else {
			d.section("Check result", styledLines(m.theme.body, wrapWordsHard(detail, d.w))...)
		}
	}
	if a.Reload != "" {
		d.section("After an install", styledLines(m.theme.body, wrapWordsHard(a.Reload, d.w))...)
	}
	return d.String()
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

package tui

import (
	"fmt"
	"slices"
	"strings"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/zaki2993/skillparcel/internal/agents"
	"github.com/zaki2993/skillparcel/internal/skills"
	"github.com/zaki2993/skillparcel/internal/update"
)

type modalKind int

const (
	modalNone modalKind = iota
	modalAddCustom
	modalDeleteCustom
	modalSyncSkills
	modalInstallLoading
	modalInstallPreview
	modalShareConfirm
	modalRepairConfirm
	modalRemoveConfirm
	modalUpdateLoading
	modalUpdatePreview
)

type modalState struct {
	kind        modalKind
	nameInput   textinput.Model
	folderInput textinput.Model
	focusField  int // 0 = name, 1 = folder
	errMsg      string
	editAgentID string // Empty when adding a new custom agent.

	// Delete custom agent confirmation modal state.
	deleteAgentID     string
	deleteAgentName   string
	deleteAgentFolder string
	deleteChoice      int // 0 = Delete, 1 = Cancel (default)

	// Sync existing skills modal state.
	syncIDs    []string
	syncNames  []string
	syncNote   string // Optional repointed-folder notice preserved through sync modal close.
	syncWarn   bool
	syncChoice int // 0 = Yes (default), 1 = No

	// Install loading modal state.
	loadingSeq   int
	loadingNames []string

	// Install preview modal state.
	installEntries []installPreviewEntry
	installChoice  int // 0 = Install (default), 1 = Cancel
	previewScroll  int
	depCursor      int // Index among optional dependency entries in installEntries.
	installNotes   []string

	// Share confirmation modal state.
	shareItem        installedSkillItem
	shareSkill       *skills.Skill
	shareTargets     []installPreviewTarget
	shareMissingDeps []string
	shareChoice      int // 0 = Share (default), 1 = Cancel
	shareScroll      int

	// Repair confirmation modal state.
	repairPlan   repairPlan
	repairChoice int // 0 = Repair (default), 1 = Cancel
	repairScroll int

	// Remove confirmation modal state.
	removePlan   removePlan
	removeChoice int // 0 = Remove, 1 = Cancel (default)
	removeScroll int

	// Update loading & preview modal state.
	updateLoadingName string
	updatePlan        update.Plan
	updateChoice      int // 0 = Update, 1 = Cancel
	updateScroll      int
}

func (m *Model) openAddCustomModal() tea.Cmd {
	name := textinput.New()
	name.Placeholder = "e.g. Cursor"
	name.CharLimit = 64
	name.Prompt = ""
	name.SetStyles(textinput.DefaultStyles(m.theme.isDark))

	folder := textinput.New()
	folder.Placeholder = "e.g. ~/.cursor/skills"
	folder.CharLimit = 256
	folder.Prompt = ""
	folder.SetStyles(textinput.DefaultStyles(m.theme.isDark))

	cmd := name.Focus()
	folder.Blur()

	m.modal = modalState{
		kind:        modalAddCustom,
		nameInput:   name,
		folderInput: folder,
		focusField:  0,
	}
	return cmd
}

func (m *Model) openEditCustomModal(a agents.Agent) tea.Cmd {
	cmd := m.openAddCustomModal()
	m.modal.editAgentID = a.Command
	m.modal.nameInput.SetValue(a.Name)
	m.modal.nameInput.CursorEnd()
	if len(a.Folders) > 0 {
		m.modal.folderInput.SetValue(shortPath(m.home, a.Folders[0]))
		m.modal.folderInput.CursorEnd()
	}
	return cmd
}

func (m *Model) openDeleteCustomModal(a agents.Agent) {
	folder := ""
	if len(a.Folders) > 0 {
		folder = shortPath(m.home, a.Folders[0])
	}
	m.modal = modalState{
		kind:              modalDeleteCustom,
		deleteAgentID:     a.Command,
		deleteAgentName:   a.Name,
		deleteAgentFolder: folder,
		deleteChoice:      1, // Default to Cancel.
	}
}

func (m *Model) openSyncModal(ids, names []string, note string, warn bool) {
	m.modal = modalState{
		kind:       modalSyncSkills,
		syncIDs:    ids,
		syncNames:  names,
		syncNote:   note,
		syncWarn:   warn,
		syncChoice: 0,
	}
}

func (m *Model) openInstallLoadingModal(seq int, names []string) {
	m.modal = modalState{
		kind:         modalInstallLoading,
		loadingSeq:   seq,
		loadingNames: names,
	}
}

func (m *Model) openInstallPreviewModal(entries []installPreviewEntry) {
	m.modal = modalState{
		kind:           modalInstallPreview,
		installEntries: entries,
		installChoice:  0, // Default to Install.
		previewScroll:  0,
		depCursor:      0,
	}
}

func (m *Model) openShareModal(item installedSkillItem, s *skills.Skill, targets []installPreviewTarget, missingDeps []string) {
	m.modal = modalState{
		kind:             modalShareConfirm,
		shareItem:        item,
		shareSkill:       s,
		shareTargets:     targets,
		shareMissingDeps: missingDeps,
		shareChoice:      0, // Default to Share.
		shareScroll:      0,
	}
}

func (m *Model) openRepairModal(plan repairPlan) {
	m.modal = modalState{
		kind:         modalRepairConfirm,
		repairPlan:   plan,
		repairChoice: 0, // Default to Repair.
		repairScroll: 0,
	}
}

func (m *Model) openRemoveModal(plan removePlan) {
	m.modal = modalState{
		kind:         modalRemoveConfirm,
		removePlan:   plan,
		removeChoice: 1, // Default to Cancel.
		removeScroll: 0,
	}
}

func (m *Model) openUpdateLoadingModal(name string) {
	m.modal = modalState{
		kind:              modalUpdateLoading,
		updateLoadingName: name,
	}
}

func (m *Model) openUpdatePreviewModal(plan update.Plan) {
	choice := 0 // Default to Update when clean.
	if plan.Diff.HasHighNewRisk() || plan.UpdatableCount() == 0 {
		choice = 1 // Default to Cancel when new High safety alerts appear or nothing can update.
	}
	m.modal = modalState{
		kind:         modalUpdatePreview,
		updatePlan:   plan,
		updateChoice: choice,
		updateScroll: 0,
	}
}

func (m *Model) closeModal() {
	m.modal = modalState{}
}

func (m *Model) refreshModalTheme() {
	if m.modal.kind != modalAddCustom {
		return
	}
	styles := textinput.DefaultStyles(m.theme.isDark)
	m.modal.nameInput.SetStyles(styles)
	m.modal.folderInput.SetStyles(styles)
}

func (m Model) updateModal(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch m.modal.kind {
	case modalAddCustom:
		return m.updateAddCustomModal(msg)
	case modalDeleteCustom:
		return m.updateDeleteCustomModal(msg)
	case modalSyncSkills:
		return m.updateSyncModal(msg)
	case modalInstallLoading:
		return m.updateInstallLoadingModal(msg)
	case modalInstallPreview:
		return m.updateInstallPreviewModal(msg)
	case modalShareConfirm:
		return m.updateShareConfirmModal(msg)
	case modalRepairConfirm:
		return m.updateRepairConfirmModal(msg)
	case modalRemoveConfirm:
		return m.updateRemoveConfirmModal(msg)
	case modalUpdateLoading:
		return m.updateUpdateLoadingModal(msg)
	case modalUpdatePreview:
		return m.updateUpdatePreviewModal(msg)
	default:
		return m, nil
	}
}

func (m Model) updateAddCustomModal(msg tea.Msg) (tea.Model, tea.Cmd) {
	if km, ok := msg.(tea.KeyPressMsg); ok {
		switch {
		case key.Matches(km, m.keys.ForceQ):
			return m, tea.Quit
		case key.Matches(km, m.keys.Cancel):
			m.closeModal()
			return m, nil
		case km.Code == tea.KeyEnter:
			m.submitCustomAgent()
			return m, nil
		case km.Code == tea.KeyTab, km.Code == tea.KeyUp, km.Code == tea.KeyDown:
			if m.modal.focusField == 0 {
				m.modal.focusField = 1
				m.modal.nameInput.Blur()
				return m, m.modal.folderInput.Focus()
			}
			m.modal.focusField = 0
			m.modal.folderInput.Blur()
			return m, m.modal.nameInput.Focus()
		}
	}

	var cmd tea.Cmd
	if m.modal.focusField == 0 {
		before := m.modal.nameInput.Value()
		m.modal.nameInput, cmd = m.modal.nameInput.Update(msg)
		if m.modal.nameInput.Value() != before {
			m.modal.errMsg = ""
		}
	} else {
		before := m.modal.folderInput.Value()
		m.modal.folderInput, cmd = m.modal.folderInput.Update(msg)
		if m.modal.folderInput.Value() != before {
			m.modal.errMsg = ""
		}
	}
	return m, cmd
}

func (m Model) updateSyncModal(msg tea.Msg) (tea.Model, tea.Cmd) {
	km, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return m, nil
	}
	switch {
	case key.Matches(km, m.keys.ForceQ):
		return m, tea.Quit
	case key.Matches(km, m.keys.Cancel):
		note, warn := m.modal.syncNote, m.modal.syncWarn
		m.closeModal()
		tone := statusToneOk
		base := "✓ Saved agents. Existing skills unchanged."
		if note != "" {
			base = "✓ Saved."
		}
		if warn {
			tone = statusToneWarn
		}
		m.setStatus(appendNote(base, note), tone)
		return m, nil
	case key.Matches(km, m.keys.Left), key.Matches(km, m.keys.Right), key.Matches(km, m.keys.NextTab), key.Matches(km, m.keys.PrevTab):
		if m.modal.syncChoice == 0 {
			m.modal.syncChoice = 1
		} else {
			m.modal.syncChoice = 0
		}
		return m, nil
	case km.Code == tea.KeyEnter:
		if m.modal.syncChoice == 0 {
			m.applySyncToExistingSkills()
		} else {
			note, warn := m.modal.syncNote, m.modal.syncWarn
			m.closeModal()
			tone := statusToneOk
			base := "✓ Saved agents. Existing skills unchanged."
			if note != "" {
				base = "✓ Saved."
			}
			if warn {
				tone = statusToneWarn
			}
			m.setStatus(appendNote(base, note), tone)
		}
		return m, nil
	}
	return m, nil
}

func (m Model) updateInstallLoadingModal(msg tea.Msg) (tea.Model, tea.Cmd) {
	km, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return m, nil
	}
	switch {
	case key.Matches(km, m.keys.ForceQ):
		if m.installCancel != nil {
			m.installCancel()
			m.installCancel = nil
		}
		return m, tea.Quit
	case key.Matches(km, m.keys.Cancel):
		m.cancelInstallLoading()
		return m, nil
	}
	return m, nil
}

func (m Model) installDepIndices() []int {
	var out []int
	for i, e := range m.modal.installEntries {
		if e.Prepared.IsDep {
			out = append(out, i)
		}
	}
	return out
}

func (m *Model) keepInstallDepVisible() {
	deps := m.installDepIndices()
	if len(deps) == 0 {
		return
	}
	if m.modal.depCursor < 0 {
		m.modal.depCursor = 0
	}
	if m.modal.depCursor >= len(deps) {
		m.modal.depCursor = len(deps) - 1
	}
	targetIdx := deps[m.modal.depCursor]
	contentW, contentH := m.panelContentSize()
	lay := computeChoiceModalLayout(contentW, contentH, 84)
	_, depLines := m.installPreviewLinesWithOffsets(lay.innerW)
	lineIdx, ok := depLines[targetIdx]
	if !ok {
		return
	}
	headerLines := 1
	if lay.innerH >= 6 {
		headerLines++
	}
	if lay.innerH >= 9 {
		headerLines++
	}
	btnLines := m.choiceButtonLines(lay.innerW, "Install", "Cancel", m.modal.installChoice)
	reserveBottom := len(btnLines)
	if lay.innerH >= 7 && headerLines+1+reserveBottom < lay.innerH {
		reserveBottom++
	}
	avail := max(1, lay.innerH-headerLines-reserveBottom)
	winH := avail
	if avail >= 3 {
		winH = max(1, avail-1)
	}
	if lineIdx < m.modal.previewScroll {
		m.modal.previewScroll = lineIdx
	} else if lineIdx >= m.modal.previewScroll+winH {
		m.modal.previewScroll = lineIdx - winH + 1
	}
	maxScroll := m.currentModalMaxScroll()
	if m.modal.previewScroll > maxScroll {
		m.modal.previewScroll = maxScroll
	}
}

func (m Model) updateInstallPreviewModal(msg tea.Msg) (tea.Model, tea.Cmd) {
	km, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return m, nil
	}
	depIndices := m.installDepIndices()
	switch {
	case key.Matches(km, m.keys.ForceQ):
		return m, tea.Quit
	case key.Matches(km, m.keys.Cancel):
		m.closeModal()
		m.setStatus("Install canceled.", statusToneMuted)
		return m, nil
	case key.Matches(km, m.keys.Left), key.Matches(km, m.keys.Right), key.Matches(km, m.keys.NextTab), key.Matches(km, m.keys.PrevTab):
		m.modal.installChoice = 1 - m.modal.installChoice
		return m, nil
	case key.Matches(km, m.keys.Toggle):
		if len(depIndices) > 0 && m.modal.depCursor >= 0 && m.modal.depCursor < len(depIndices) {
			idx := depIndices[m.modal.depCursor]
			e := &m.modal.installEntries[idx]
			if allTargetsBlocked(e.Targets) {
				m.setStatus(fmt.Sprintf("%s conflicts with an existing copy for every agent, so it cannot install.", e.Prepared.Skill.Name), statusToneWarn)
				return m, nil
			}
			e.Selected = !e.Selected
			// Helpers follow the dependency that needs them.
			toggleHelpersOf(m.modal.installEntries, e.Prepared.Skill.Name, e.Selected)
		}
		return m, nil
	case key.Matches(km, m.keys.SelectAll):
		// Select every dependency that can install. Dependencies that conflict
		// for every agent, and their helpers, stay unchecked. If that changes
		// nothing, clear them all instead.
		all := slices.Clone(m.modal.installEntries)
		for _, idx := range depIndices {
			all[idx].Selected = !allTargetsBlocked(all[idx].Targets)
		}
		uncheckOrphanDeps(all)
		changed := false
		for _, idx := range depIndices {
			if all[idx].Selected != m.modal.installEntries[idx].Selected {
				changed = true
				break
			}
		}
		if !changed {
			for _, idx := range depIndices {
				all[idx].Selected = false
			}
		}
		m.modal.installEntries = all
		return m, nil
	case key.Matches(km, m.keys.Up):
		if len(depIndices) > 0 {
			if m.modal.depCursor > 0 {
				m.modal.depCursor--
			}
			m.keepInstallDepVisible()
		} else {
			m.scrollModal(&m.modal.previewScroll, -1)
		}
		return m, nil
	case key.Matches(km, m.keys.Down):
		if len(depIndices) > 0 {
			if m.modal.depCursor < len(depIndices)-1 {
				m.modal.depCursor++
			}
			m.keepInstallDepVisible()
		} else {
			m.scrollModal(&m.modal.previewScroll, 1)
		}
		return m, nil
	case key.Matches(km, m.keys.View):
		m.openInstallPreviewViewer()
		return m, nil
	case key.Matches(km, m.keys.PgUp):
		m.scrollModal(&m.modal.previewScroll, -5)
		return m, nil
	case key.Matches(km, m.keys.PgDown):
		m.scrollModal(&m.modal.previewScroll, 5)
		return m, nil
	case km.Code == tea.KeyEnter:
		if m.modal.installChoice == 0 && !m.installHasSelection() {
			m.setStatus("Nothing selected. Press Space or a to select, or Esc to cancel.", statusToneWarn)
			return m, nil
		}
		if m.modal.installChoice == 0 {
			m.confirmInstall()
		} else {
			m.closeModal()
			m.setStatus("Install canceled.", statusToneMuted)
		}
		return m, nil
	}
	return m, nil
}

func (m Model) installHasSelection() bool {
	for _, e := range m.modal.installEntries {
		if e.Selected {
			return true
		}
	}
	return false
}

func (m Model) updateShareConfirmModal(msg tea.Msg) (tea.Model, tea.Cmd) {
	km, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return m, nil
	}
	switch {
	case key.Matches(km, m.keys.ForceQ):
		return m, tea.Quit
	case key.Matches(km, m.keys.Cancel):
		m.closeModal()
		m.setStatus("Share canceled.", statusToneMuted)
		return m, nil
	case key.Matches(km, m.keys.Left), key.Matches(km, m.keys.Right), key.Matches(km, m.keys.NextTab), key.Matches(km, m.keys.PrevTab):
		m.modal.shareChoice = 1 - m.modal.shareChoice
		return m, nil
	case key.Matches(km, m.keys.Up):
		m.scrollModal(&m.modal.shareScroll, -1)
		return m, nil
	case key.Matches(km, m.keys.Down):
		m.scrollModal(&m.modal.shareScroll, 1)
		return m, nil
	case key.Matches(km, m.keys.PgUp):
		m.scrollModal(&m.modal.shareScroll, -5)
		return m, nil
	case key.Matches(km, m.keys.PgDown):
		m.scrollModal(&m.modal.shareScroll, 5)
		return m, nil
	case km.Code == tea.KeyEnter:
		if m.modal.shareChoice == 0 {
			m.confirmShare()
		} else {
			m.closeModal()
			m.setStatus("Share canceled.", statusToneMuted)
		}
		return m, nil
	}
	return m, nil
}

func (m Model) updateRepairConfirmModal(msg tea.Msg) (tea.Model, tea.Cmd) {
	km, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return m, nil
	}
	switch {
	case key.Matches(km, m.keys.ForceQ):
		return m, tea.Quit
	case key.Matches(km, m.keys.Cancel):
		m.closeModal()
		m.setStatus("Repair canceled.", statusToneMuted)
		return m, nil
	case key.Matches(km, m.keys.Left), key.Matches(km, m.keys.Right), key.Matches(km, m.keys.NextTab), key.Matches(km, m.keys.PrevTab):
		m.modal.repairChoice = 1 - m.modal.repairChoice
		return m, nil
	case key.Matches(km, m.keys.Up):
		m.scrollModal(&m.modal.repairScroll, -1)
		return m, nil
	case key.Matches(km, m.keys.Down):
		m.scrollModal(&m.modal.repairScroll, 1)
		return m, nil
	case key.Matches(km, m.keys.PgUp):
		m.scrollModal(&m.modal.repairScroll, -5)
		return m, nil
	case key.Matches(km, m.keys.PgDown):
		m.scrollModal(&m.modal.repairScroll, 5)
		return m, nil
	case km.Code == tea.KeyEnter:
		if m.modal.repairChoice == 0 {
			m.confirmRepair()
		} else {
			m.closeModal()
			m.setStatus("Repair canceled.", statusToneMuted)
		}
		return m, nil
	}
	return m, nil
}

func (m Model) updateRemoveConfirmModal(msg tea.Msg) (tea.Model, tea.Cmd) {
	km, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return m, nil
	}
	switch {
	case key.Matches(km, m.keys.ForceQ):
		return m, tea.Quit
	case key.Matches(km, m.keys.Cancel):
		m.closeModal()
		m.setStatus("Removal canceled.", statusToneMuted)
		return m, nil
	case key.Matches(km, m.keys.Left), key.Matches(km, m.keys.Right), key.Matches(km, m.keys.NextTab), key.Matches(km, m.keys.PrevTab):
		m.modal.removeChoice = 1 - m.modal.removeChoice
		return m, nil
	case key.Matches(km, m.keys.Up):
		m.scrollModal(&m.modal.removeScroll, -1)
		return m, nil
	case key.Matches(km, m.keys.Down):
		m.scrollModal(&m.modal.removeScroll, 1)
		return m, nil
	case key.Matches(km, m.keys.PgUp):
		m.scrollModal(&m.modal.removeScroll, -5)
		return m, nil
	case key.Matches(km, m.keys.PgDown):
		m.scrollModal(&m.modal.removeScroll, 5)
		return m, nil
	case km.Code == tea.KeyEnter:
		if m.modal.removeChoice == 0 {
			m.confirmRemove()
		} else {
			m.closeModal()
			m.setStatus("Removal canceled.", statusToneMuted)
		}
		return m, nil
	}
	return m, nil
}

func (m Model) updateDeleteCustomModal(msg tea.Msg) (tea.Model, tea.Cmd) {
	km, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return m, nil
	}
	switch {
	case key.Matches(km, m.keys.ForceQ):
		return m, tea.Quit
	case key.Matches(km, m.keys.Cancel):
		m.closeModal()
		m.setStatus("Custom agent removal canceled.", statusToneMuted)
		return m, nil
	case key.Matches(km, m.keys.Left), key.Matches(km, m.keys.Right), key.Matches(km, m.keys.NextTab), key.Matches(km, m.keys.PrevTab):
		m.modal.deleteChoice = 1 - m.modal.deleteChoice
		return m, nil
	case km.Code == tea.KeyEnter:
		if m.modal.deleteChoice == 0 {
			m.confirmDeleteCustomAgent()
		} else {
			m.closeModal()
			m.setStatus("Custom agent removal canceled.", statusToneMuted)
		}
		return m, nil
	}
	return m, nil
}

func (m Model) updateUpdateLoadingModal(msg tea.Msg) (tea.Model, tea.Cmd) {
	km, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return m, nil
	}
	switch {
	case key.Matches(km, m.keys.ForceQ):
		m.cancelUpdateCheck()
		return m, tea.Quit
	case key.Matches(km, m.keys.Cancel):
		m.cancelUpdateCheck()
		m.closeModal()
		m.setStatus("Update check canceled.", statusToneMuted)
		return m, nil
	}
	return m, nil
}

func (m Model) updateUpdatePreviewModal(msg tea.Msg) (tea.Model, tea.Cmd) {
	km, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return m, nil
	}
	switch {
	case key.Matches(km, m.keys.ForceQ):
		return m, tea.Quit
	case key.Matches(km, m.keys.Cancel):
		m.closeModal()
		m.setStatus("Update canceled.", statusToneMuted)
		return m, nil
	case key.Matches(km, m.keys.Left), key.Matches(km, m.keys.Right), key.Matches(km, m.keys.NextTab), key.Matches(km, m.keys.PrevTab):
		m.modal.updateChoice = 1 - m.modal.updateChoice
		return m, nil
	case key.Matches(km, m.keys.Up):
		m.scrollModal(&m.modal.updateScroll, -1)
		return m, nil
	case key.Matches(km, m.keys.Down):
		m.scrollModal(&m.modal.updateScroll, 1)
		return m, nil
	case key.Matches(km, m.keys.PgUp):
		m.scrollModal(&m.modal.updateScroll, -6)
		return m, nil
	case key.Matches(km, m.keys.PgDown):
		m.scrollModal(&m.modal.updateScroll, 6)
		return m, nil
	case key.Matches(km, m.keys.View):
		m.openUpdatePreviewViewer()
		return m, nil
	case km.Code == tea.KeyEnter:
		if m.modal.updateChoice == 0 {
			m.confirmUpdate()
		} else {
			m.closeModal()
			m.setStatus("Update canceled.", statusToneMuted)
		}
		return m, nil
	}
	return m, nil
}

func (m Model) renderModal(width, height int) string {
	switch m.modal.kind {
	case modalAddCustom:
		return m.renderAddCustomModal(width, height)
	case modalDeleteCustom:
		return m.renderDeleteCustomModal(width, height)
	case modalSyncSkills:
		return m.renderSyncModal(width, height)
	case modalInstallLoading:
		return m.renderInstallLoadingModal(width, height)
	case modalInstallPreview:
		return m.renderInstallPreviewModal(width, height)
	case modalShareConfirm:
		return m.renderShareConfirmModal(width, height)
	case modalRepairConfirm:
		return m.renderRepairConfirmModal(width, height)
	case modalRemoveConfirm:
		return m.renderRemoveConfirmModal(width, height)
	case modalUpdateLoading:
		return m.renderUpdateLoadingModal(width, height)
	case modalUpdatePreview:
		return m.renderUpdatePreviewModal(width, height)
	default:
		return ""
	}
}

func (m Model) renderAddCustomModal(width, height int) string {
	boxW := min(width, 58)
	if boxW < 24 {
		boxW = width
	}
	padX, padY := 2, 1
	if boxW < 36 || height < 10 {
		padX, padY = 1, 0
	}
	hasBorder := boxW >= 10 && height >= 6
	borderSize := 0
	if hasBorder {
		borderSize = 2
	}
	innerW := max(1, boxW-borderSize-2*padX)
	innerH := max(1, height-borderSize-2*padY)

	nameInput := m.modal.nameInput
	folderInput := m.modal.folderInput
	inputW := max(1, innerW-1)
	fitTextInput(&nameInput, inputW)
	fitTextInput(&folderInput, inputW)

	modalTitle := "Add custom agent"
	modalHint := "Press Enter to add or Esc to cancel."
	if m.modal.editAgentID != "" {
		modalTitle = "Edit custom agent"
		modalHint = "Enter updates (folder changes never move files). Esc cancels."
	}
	lines := make([]string, 0, innerH)
	lines = append(lines, m.theme.title.Render(truncateWidth(modalTitle, innerW)))
	if innerH >= 8 {
		lines = append(lines, m.theme.rule.Render(strings.Repeat("─", min(innerW, 48))))
	}
	if innerH >= 10 {
		lines = append(lines, "")
	}

	nameLabel := "Name"
	folderLabel := "Skills folder"
	if m.modal.focusField == 0 {
		nameLabel = "▸ Name"
	} else {
		folderLabel = "▸ Skills folder"
	}
	lines = append(lines, m.theme.inputLabel.Render(truncateWidth(nameLabel, innerW)))
	lines = append(lines, truncateStyledLine(nameInput.View(), innerW))
	if innerH >= 7 {
		lines = append(lines, "")
	}
	lines = append(lines, m.theme.inputLabel.Render(truncateWidth(folderLabel, innerW)))
	lines = append(lines, truncateStyledLine(folderInput.View(), innerW))

	if m.modal.errMsg != "" {
		if innerH >= 9 {
			lines = append(lines, "")
		}
		for _, wrapped := range wrapWords(m.modal.errMsg, innerW) {
			lines = append(lines, m.theme.statusErr.Render(truncateWidth(wrapped, innerW)))
		}
	} else if innerH >= 11 {
		lines = append(lines, "")
		for _, wrapped := range wrapWords(modalHint, innerW) {
			if len(lines) >= innerH {
				break
			}
			lines = append(lines, m.theme.muted.Render(truncateWidth(wrapped, innerW)))
		}
	}

	body := fitLines(lines, min(len(lines), innerH))
	if !hasBorder {
		return lipgloss.Place(width, height, lipgloss.Center, lipgloss.Center, body)
	}
	box := m.theme.modalBox.
		Padding(padY, padX).
		Width(boxW).
		Render(body)
	return lipgloss.Place(width, height, lipgloss.Center, lipgloss.Center, box)
}

func (m Model) renderDeleteCustomModal(width, height int) string {
	boxW := min(width, 60)
	if boxW < 24 {
		boxW = width
	}
	padX, padY := 2, 1
	if boxW < 36 || height < 10 {
		padX, padY = 1, 0
	}
	hasBorder := boxW >= 10 && height >= 6
	borderSize := 0
	if hasBorder {
		borderSize = 2
	}
	innerW := max(1, boxW-borderSize-2*padX)
	innerH := max(1, height-borderSize-2*padY)

	delLabel := "Delete agent"
	cancelLabel := "Cancel"
	if innerW < 32 {
		delLabel = "Delete"
	}
	delStyle, cancelStyle := m.theme.btnInactive, m.theme.btnInactive
	if m.modal.deleteChoice == 0 {
		delStyle = m.theme.btnActive
	} else {
		cancelStyle = m.theme.btnActive
	}
	buttonsRow := delStyle.Render(delLabel) + "  " + cancelStyle.Render(cancelLabel)
	var btnLines []string
	if lipgloss.Width(buttonsRow) <= innerW {
		btnLines = []string{buttonsRow}
	} else {
		btnLines = []string{
			delStyle.Render(truncateWidth(delLabel, max(1, innerW-2))),
			cancelStyle.Render(truncateWidth(cancelLabel, max(1, innerW-2))),
		}
	}

	lines := make([]string, 0, innerH)
	lines = append(lines, m.theme.title.Render(truncateWidth("Delete custom agent?", innerW)))
	if innerH >= 6 {
		lines = append(lines, m.theme.rule.Render(strings.Repeat("─", min(innerW, 48))))
	}
	if innerH >= 8 {
		lines = append(lines, "")
	}

	reserveBottom := len(btnLines)
	if innerH >= 7 && len(lines)+1+reserveBottom < innerH {
		reserveBottom++
	}
	prompt := fmt.Sprintf("Remove %q from your agents list? Skill files on disk stay untouched.", m.modal.deleteAgentName)
	maxPromptLines := max(0, innerH-len(lines)-reserveBottom)
	for _, wrapped := range wrapWords(prompt, innerW) {
		if maxPromptLines <= 0 {
			break
		}
		lines = append(lines, m.theme.body.Render(truncateWidth(wrapped, innerW)))
		maxPromptLines--
	}
	if m.modal.deleteAgentFolder != "" && maxPromptLines > 0 {
		for _, wrapped := range wrapWordsHard("Folder: "+m.modal.deleteAgentFolder, innerW) {
			if maxPromptLines <= 0 {
				break
			}
			lines = append(lines, m.theme.muted.Render(wrapped))
			maxPromptLines--
		}
	}
	if innerH >= 7 && len(lines)+len(btnLines) < innerH {
		lines = append(lines, "")
	}
	lines = append(lines, btnLines...)

	body := fitLines(lines, min(len(lines), innerH))
	if !hasBorder {
		return lipgloss.Place(width, height, lipgloss.Center, lipgloss.Center, body)
	}
	box := m.theme.modalBox.
		Padding(padY, padX).
		Width(boxW).
		Render(body)
	return lipgloss.Place(width, height, lipgloss.Center, lipgloss.Center, box)
}

func (m Model) renderSyncModal(width, height int) string {
	boxW := min(width, 60)
	if boxW < 24 {
		boxW = width
	}
	padX, padY := 2, 1
	if boxW < 36 || height < 10 {
		padX, padY = 1, 0
	}
	hasBorder := boxW >= 10 && height >= 6
	borderSize := 0
	if hasBorder {
		borderSize = 2
	}
	innerW := max(1, boxW-borderSize-2*padX)
	innerH := max(1, height-borderSize-2*padY)

	names := strings.Join(m.modal.syncNames, ", ")
	count := len(m.state.Skills)
	pronoun := "it"
	if len(m.modal.syncIDs) > 1 {
		pronoun = "them"
	}
	prompt := fmt.Sprintf(
		"Add %s to %d existing saved %s so Sync/Repair includes %s?",
		names,
		count,
		pluralize(count, "skill", "skills"),
		pronoun,
	)

	yesLabel := "Yes, include existing"
	noLabel := "No, future only"
	if innerW < 44 {
		yesLabel = "Yes"
		noLabel = "No"
	}
	yesStyle, noStyle := m.theme.btnInactive, m.theme.btnInactive
	if m.modal.syncChoice == 0 {
		yesStyle = m.theme.btnActive
	} else {
		noStyle = m.theme.btnActive
	}
	buttonsRow := yesStyle.Render(yesLabel) + "  " + noStyle.Render(noLabel)
	var btnLines []string
	if lipgloss.Width(buttonsRow) <= innerW {
		btnLines = []string{buttonsRow}
	} else {
		btnLines = []string{
			yesStyle.Render(truncateWidth(yesLabel, max(1, innerW-2))),
			noStyle.Render(truncateWidth(noLabel, max(1, innerW-2))),
		}
	}

	lines := make([]string, 0, innerH)
	lines = append(lines, m.theme.title.Render(truncateWidth("Sync existing skills?", innerW)))
	if innerH >= 6 {
		lines = append(lines, m.theme.rule.Render(strings.Repeat("─", min(innerW, 48))))
	}
	if innerH >= 8 {
		lines = append(lines, "")
	}

	reserveBottom := len(btnLines)
	if innerH >= 7 && len(lines)+1+reserveBottom < innerH {
		reserveBottom++
	}
	maxPromptLines := max(0, innerH-len(lines)-reserveBottom)
	for i, wrapped := range wrapWords(prompt, innerW) {
		if i >= maxPromptLines {
			break
		}
		lines = append(lines, m.theme.body.Render(truncateWidth(wrapped, innerW)))
	}
	if innerH >= 7 && len(lines)+len(btnLines) < innerH {
		lines = append(lines, "")
	}
	lines = append(lines, btnLines...)

	body := fitLines(lines, min(len(lines), innerH))
	if !hasBorder {
		return lipgloss.Place(width, height, lipgloss.Center, lipgloss.Center, body)
	}
	box := m.theme.modalBox.
		Padding(padY, padX).
		Width(boxW).
		Render(body)
	return lipgloss.Place(width, height, lipgloss.Center, lipgloss.Center, box)
}

func (m Model) renderInstallLoadingModal(width, height int) string {
	boxW := min(width, 58)
	if boxW < 24 {
		boxW = width
	}
	padX, padY := 2, 1
	if boxW < 36 || height < 10 {
		padX, padY = 1, 0
	}
	hasBorder := boxW >= 10 && height >= 6
	borderSize := 0
	if hasBorder {
		borderSize = 2
	}
	innerW := max(1, boxW-borderSize-2*padX)
	innerH := max(1, height-borderSize-2*padY)

	lines := make([]string, 0, innerH)
	lines = append(lines, m.theme.title.Render(truncateWidth("Preparing install…", innerW)))
	if innerH >= 6 {
		lines = append(lines, m.theme.rule.Render(strings.Repeat("─", min(innerW, 48))))
	}
	if innerH >= 8 {
		lines = append(lines, "")
	}
	count := len(m.modal.loadingNames)
	summary := fmt.Sprintf("Fetching and validating %d %s…", count, pluralize(count, "skill", "skills"))
	for _, w := range wrapWords(summary, innerW) {
		if len(lines) >= innerH-1 {
			break
		}
		lines = append(lines, m.theme.body.Render(truncateWidth(w, innerW)))
	}
	if count > 0 && len(lines) < innerH-1 {
		joined := strings.Join(m.modal.loadingNames, ", ")
		for _, w := range wrapWords(joined, innerW) {
			if len(lines) >= innerH-1 {
				break
			}
			lines = append(lines, m.theme.muted.Render(truncateWidth(w, innerW)))
		}
	}
	if len(lines) < innerH {
		if innerH >= 8 && len(lines)+1 < innerH {
			lines = append(lines, "")
		}
		lines = append(lines, m.theme.muted.Render(truncateWidth("Press Esc to cancel.", innerW)))
	}

	body := fitLines(lines, min(len(lines), innerH))
	if !hasBorder {
		return lipgloss.Place(width, height, lipgloss.Center, lipgloss.Center, body)
	}
	box := m.theme.modalBox.
		Padding(padY, padX).
		Width(boxW).
		Render(body)
	return lipgloss.Place(width, height, lipgloss.Center, lipgloss.Center, box)
}

type choiceModalLayout struct {
	boxW      int
	padX      int
	padY      int
	hasBorder bool
	innerW    int
	innerH    int
}

func computeChoiceModalLayout(width, height, maxBoxW int) choiceModalLayout {
	boxW := min(width, maxBoxW)
	if boxW < 24 {
		boxW = width
	}
	padX, padY := 2, 1
	if boxW < 40 || height < 10 {
		padX, padY = 1, 0
	}
	hasBorder := boxW >= 10 && height >= 6
	borderSize := 0
	if hasBorder {
		borderSize = 2
	}
	return choiceModalLayout{
		boxW:      boxW,
		padX:      padX,
		padY:      padY,
		hasBorder: hasBorder,
		innerW:    max(1, boxW-borderSize-2*padX),
		innerH:    max(1, height-borderSize-2*padY),
	}
}

func (m Model) choiceButtonLines(innerW int, primaryLabel, secondaryLabel string, choice int) []string {
	primaryStyle, secondaryStyle := m.theme.btnInactive, m.theme.btnInactive
	if choice == 0 {
		primaryStyle = m.theme.btnActive
	} else {
		secondaryStyle = m.theme.btnActive
	}
	buttonsRow := primaryStyle.Render(primaryLabel) + "  " + secondaryStyle.Render(secondaryLabel)
	if lipgloss.Width(buttonsRow) <= innerW {
		return []string{buttonsRow}
	}
	return []string{
		primaryStyle.Render(truncateWidth(primaryLabel, max(1, innerW-2))),
		secondaryStyle.Render(truncateWidth(secondaryLabel, max(1, innerW-2))),
	}
}

func scrollableModalMaxScroll(innerH, contentLen, btnLineCount int) int {
	headerLines := 1 // title
	if innerH >= 6 {
		headerLines++ // rule
	}
	if innerH >= 9 {
		headerLines++ // blank line
	}
	reserveBottom := btnLineCount
	if innerH >= 7 && headerLines+1+reserveBottom < innerH {
		reserveBottom++
	}
	avail := max(0, innerH-headerLines-reserveBottom)
	if avail <= 0 || contentLen <= avail {
		return 0
	}
	indicatorReserve := 0
	if avail >= 3 {
		indicatorReserve = 1
	}
	winH := max(1, avail-indicatorReserve)
	return max(0, contentLen-winH)
}

func (m Model) currentModalMaxScroll() int {
	contentW, contentH := m.panelContentSize()
	switch m.modal.kind {
	case modalInstallPreview:
		lay := computeChoiceModalLayout(contentW, contentH, 84)
		content := m.installPreviewLines(lay.innerW)
		btnLines := m.choiceButtonLines(lay.innerW, "Install", "Cancel", m.modal.installChoice)
		return scrollableModalMaxScroll(lay.innerH, len(content), len(btnLines))
	case modalShareConfirm:
		lay := computeChoiceModalLayout(contentW, contentH, 72)
		content := m.shareConfirmLines(lay.innerW)
		btnLines := m.choiceButtonLines(lay.innerW, "Share", "Cancel", m.modal.shareChoice)
		return scrollableModalMaxScroll(lay.innerH, len(content), len(btnLines))
	case modalRepairConfirm:
		lay := computeChoiceModalLayout(contentW, contentH, 72)
		content := m.repairConfirmLines(lay.innerW)
		btnLines := m.choiceButtonLines(lay.innerW, "Repair", "Cancel", m.modal.repairChoice)
		return scrollableModalMaxScroll(lay.innerH, len(content), len(btnLines))
	case modalRemoveConfirm:
		lay := computeChoiceModalLayout(contentW, contentH, 72)
		content := m.removeConfirmLines(lay.innerW)
		btnLines := m.choiceButtonLines(lay.innerW, "Remove", "Cancel", m.modal.removeChoice)
		return scrollableModalMaxScroll(lay.innerH, len(content), len(btnLines))
	case modalUpdatePreview:
		lay := computeChoiceModalLayout(contentW, contentH, 92)
		content := m.updatePreviewLines(lay.innerW)
		btnLines := m.choiceButtonLines(lay.innerW, "Update", "Cancel", m.modal.updateChoice)
		return scrollableModalMaxScroll(lay.innerH, len(content), len(btnLines))
	default:
		return 0
	}
}

func (m *Model) scrollModal(offset *int, delta int) {
	maxScroll := m.currentModalMaxScroll()
	cur := min(maxScroll, max(0, *offset))
	*offset = min(maxScroll, max(0, cur+delta))
}

func (m Model) installPreviewLines(innerW int) []string {
	lines, _ := m.installPreviewLinesWithOffsets(innerW)
	return lines
}

func (m Model) installPreviewLinesWithOffsets(innerW int) ([]string, map[int]int) {
	var content []string
	depLines := make(map[int]int)
	depIndices := m.installDepIndices()
	focusedEntryIdx := -1
	if len(depIndices) > 0 && m.modal.depCursor >= 0 && m.modal.depCursor < len(depIndices) {
		focusedEntryIdx = depIndices[m.modal.depCursor]
	}

	appendWrapped := func(indent, text string, style lipgloss.Style) {
		indentW := lipgloss.Width(indent)
		for _, w := range wrapWords(text, max(1, innerW-indentW)) {
			content = append(content, style.Render(truncateWidth(indent+w, innerW)))
		}
	}

	renderExceptions := func(entry installPreviewEntry, indent string) {
		for _, t := range entry.Targets {
			pathStr := shortPath(m.home, t.Dest)
			switch t.Status {
			case skills.Blocked:
				appendWrapped(indent, "! Blocked: "+pathStr, m.theme.statusWarn)
				if t.Reason != "" {
					appendWrapped(indent+"  ", sanitizeOneLine(t.Reason), m.theme.statusWarn)
				}
			case skills.Present:
				appendWrapped(indent, "✓ Already in "+pathStr, m.theme.muted)
			}
		}
	}

	appendAuditLines := func(entry installPreviewEntry, indent string) {
		if entry.Scripts > 0 {
			shown := min(len(entry.ScriptPaths), 3)
			names := make([]string, shown)
			for i := range shown {
				names[i] = sanitizeOneLine(entry.ScriptPaths[i])
			}
			line := "Scripts: " + strings.Join(names, ", ")
			if extra := len(entry.ScriptPaths) - shown; extra > 0 {
				line += fmt.Sprintf(" (+%d more)", extra)
			}
			appendWrapped(indent, line, m.theme.muted)
		}
		if len(entry.BinaryPaths) > 0 {
			shown := min(len(entry.BinaryPaths), 3)
			names := make([]string, shown)
			for i := range shown {
				names[i] = sanitizeOneLine(entry.BinaryPaths[i])
			}
			label := "Binary: " + strings.Join(names, ", ")
			if extra := len(entry.BinaryPaths) - shown; extra > 0 {
				label += fmt.Sprintf(" (+%d more)", extra)
			}
			appendWrapped(indent, label, m.theme.muted)
		}
		risks := skills.RiskFindings(entry.Findings)
		shown := min(len(risks), 3)
		for _, f := range risks[:shown] {
			loc := sanitizeOneLine(f.Path)
			if f.Line > 0 {
				loc = fmt.Sprintf("%s:%d", loc, f.Line)
			}
			style := m.theme.statusWarn
			if f.Severity == skills.SeverityHigh {
				style = m.theme.statusErr
			}
			appendWrapped(indent, fmt.Sprintf("! %s · %s · %s", f.Severity, loc, sanitizeOneLine(f.Message)), style)
		}
		if extra := len(risks) - shown; extra > 0 {
			appendWrapped(indent, fmt.Sprintf("  +%d more alerts (press v to read files)", extra), m.theme.muted)
		}
	}

	renderedPrimary := 0
	for _, entry := range m.modal.installEntries {
		if entry.Prepared.IsDep {
			continue
		}
		s := entry.Prepared.Skill
		if s == nil {
			continue
		}
		if renderedPrimary > 0 {
			content = append(content, "")
		}
		renderedPrimary++
		parts := []string{s.Name, fmt.Sprintf("%d %s", countRegularFiles(s), pluralize(countRegularFiles(s), "file", "files"))}
		src := entry.Prepared.Item.Repo
		if entry.Prepared.ShortSHA != "" {
			src += " @ " + entry.Prepared.ShortSHA
		}
		if strings.TrimSpace(src) != "" {
			parts = append(parts, src)
		}
		content = append(content, m.theme.bodyBold.Render(truncateWidth(parts[0], innerW)))
		if len(parts) > 1 {
			content = append(content, m.theme.muted.Render(truncateWidth(strings.Join(parts[1:], " · "), innerW)))
		}
		if entry.Scripts > 0 {
			warn := fmt.Sprintf("! Contains %d script %s (never executed by Skillparcel)", entry.Scripts, pluralize(entry.Scripts, "file", "files"))
			appendWrapped("  ", warn, m.theme.statusWarn)
		}
		appendAuditLines(entry, "  ")
		renderExceptions(entry, "  ")
		for _, miss := range entry.Prepared.MissingDeps {
			label := sanitizeOneLine(miss.Name)
			if label == "" {
				label = sanitizeOneLine(miss.Raw)
			}
			appendWrapped("  ", fmt.Sprintf("! Unresolved dependency: %s (not fetched automatically)", label), m.theme.statusWarn)
		}
		if entry.Prepared.DepCapped {
			appendWrapped("  ", fmt.Sprintf("! Dependency limit (%d) reached; extra dependencies skipped.", skills.MaxResolvedDeps), m.theme.statusWarn)
		}
	}

	if len(depIndices) > 0 {
		if len(content) > 0 {
			content = append(content, "")
		}
		selectedDeps := 0
		for _, idx := range depIndices {
			if m.modal.installEntries[idx].Selected {
				selectedDeps++
			}
		}
		heading := fmt.Sprintf("Dependencies (%d of %d selected)", selectedDeps, len(depIndices))
		content = append(content, m.theme.sectionLabel.Render(truncateWidth(heading, innerW)))
		for _, note := range m.modal.installNotes {
			appendWrapped("", note, m.theme.statusWarn)
		}

		maxDepNameW := 0
		for _, idx := range depIndices {
			if s := m.modal.installEntries[idx].Prepared.Skill; s != nil {
				if w := lipgloss.Width(s.Name); w > maxDepNameW {
					maxDepNameW = w
				}
			}
		}
		if maxDepNameW > 24 {
			maxDepNameW = 24
		}

		for _, idx := range depIndices {
			entry := m.modal.installEntries[idx]
			s := entry.Prepared.Skill
			if s == nil {
				continue
			}
			depLines[idx] = len(content)
			focused := idx == focusedEntryIdx
			pointer := "  "
			if focused {
				pointer = "▸ "
			}
			box := "[ ]"
			boxStyle := m.theme.checkOff
			if entry.Selected {
				box = "[x]"
				boxStyle = m.theme.checkOn
			}
			pad := max(2, maxDepNameW-lipgloss.Width(s.Name)+2)
			var metaParts []string
			if len(entry.Prepared.RequiredBy) > 0 {
				metaParts = append(metaParts, "needed by "+strings.Join(entry.Prepared.RequiredBy, ", "))
			}
			metaParts = append(metaParts, fmt.Sprintf("%d %s", countRegularFiles(s), pluralize(countRegularFiles(s), "file", "files")))

			leftPlain := fmt.Sprintf("%s%s %s", pointer, box, s.Name)
			meta := strings.Join(metaParts, " · ")
			nameStyle := m.theme.bodyBold
			if focused {
				nameStyle = m.theme.accent
			} else if !entry.Selected {
				nameStyle = m.theme.body
			}
			ptrStyle := m.theme.body
			if focused {
				ptrStyle = m.theme.accent
			}
			styledLeft := ptrStyle.Render(pointer) + boxStyle.Render(box) + " " + nameStyle.Render(s.Name)
			if lipgloss.Width(leftPlain)+pad+lipgloss.Width(meta) <= innerW {
				content = append(content, styledLeft+strings.Repeat(" ", pad)+m.theme.muted.Render(meta))
			} else if lipgloss.Width(leftPlain) <= innerW {
				content = append(content, styledLeft)
				appendWrapped("      ", meta, m.theme.muted)
			} else {
				content = append(content, nameStyle.Render(truncateWidth(leftPlain, innerW)))
				appendWrapped("      ", meta, m.theme.muted)
			}

			if entry.Scripts > 0 {
				warn := fmt.Sprintf("! %d %s — opt-in (never executed)", entry.Scripts, pluralize(entry.Scripts, "script", "scripts"))
				appendWrapped("      ", warn, m.theme.statusWarn)
			}
			if entry.HighRisk {
				appendWrapped("      ", "! high risk — opt-in", m.theme.statusErr)
			}
			if slicesHasBlocked(entry.Targets) {
				appendWrapped("      ", "! conflict — opt-in", m.theme.statusWarn)
			}
			appendAuditLines(entry, "      ")
			renderExceptions(entry, "      ")
			for _, miss := range entry.Prepared.MissingDeps {
				label := sanitizeOneLine(miss.Name)
				if label == "" {
					label = sanitizeOneLine(miss.Raw)
				}
				appendWrapped("      ", fmt.Sprintf("! Unresolved dependency: %s (not fetched automatically)", label), m.theme.statusWarn)
			}
		}
	}

	type folderSummary struct {
		path   string
		agents string
	}
	var folders []folderSummary
	seenFolder := make(map[string]bool)
	singleEntry := len(m.modal.installEntries) == 1
	for _, entry := range m.modal.installEntries {
		for _, t := range entry.Targets {
			if seenFolder[t.Folder] {
				continue
			}
			seenFolder[t.Folder] = true
			p := shortPath(m.home, t.Folder) + "/<skill>"
			if singleEntry {
				p = shortPath(m.home, t.Dest)
			}
			agentNames := make([]string, len(t.Agents))
			for i, a := range t.Agents {
				agentNames[i] = a.Name
			}
			ag := strings.Join(agentNames, ", ")
			if len(t.Others) > 0 {
				ag += " (also read by " + strings.Join(t.Others, ", ") + ")"
			}
			folders = append(folders, folderSummary{path: p, agents: ag})
		}
	}
	if len(folders) > 0 {
		if len(content) > 0 {
			content = append(content, "")
		}
		content = append(content, m.theme.sectionLabel.Render(truncateWidth("Folders", innerW)))
		maxPathW := 0
		for _, f := range folders {
			if w := lipgloss.Width(f.path); w > maxPathW {
				maxPathW = w
			}
		}
		if maxPathW > 34 {
			maxPathW = 34
		}
		for _, f := range folders {
			pad := max(2, maxPathW-lipgloss.Width(f.path)+2)
			if 2+lipgloss.Width(f.path)+pad+lipgloss.Width(f.agents) <= innerW {
				content = append(content, "  "+m.theme.body.Render(f.path)+strings.Repeat(" ", pad)+m.theme.muted.Render(f.agents))
			} else {
				content = append(content, m.theme.body.Render(truncateWidth("  "+f.path, innerW)))
				appendWrapped("    ", f.agents, m.theme.muted)
			}
		}
	}
	return content, depLines
}

func allTargetsBlocked(targets []installPreviewTarget) bool {
	if len(targets) == 0 {
		return false
	}
	for _, t := range targets {
		if t.Status != skills.Blocked {
			return false
		}
	}
	return true
}

func slicesHasBlocked(targets []installPreviewTarget) bool {
	for _, t := range targets {
		if t.Status == skills.Blocked {
			return true
		}
	}
	return false
}

func (m Model) renderInstallPreviewModal(width, height int) string {
	lay := computeChoiceModalLayout(width, height, 84)
	content := m.installPreviewLines(lay.innerW)
	primary := 0
	selectedDeps := 0
	for _, e := range m.modal.installEntries {
		if e.Prepared.IsDep {
			if e.Selected {
				selectedDeps++
			}
		} else {
			primary++
		}
	}
	title := fmt.Sprintf("Install %d %s?", primary, pluralize(primary, "skill", "skills"))
	if primary == 0 && selectedDeps == 0 {
		title = "Choose dependencies to install"
	} else if primary == 0 {
		title = fmt.Sprintf("Install %d %s?", selectedDeps, pluralize(selectedDeps, "dependency", "dependencies"))
	} else if selectedDeps > 0 {
		title = fmt.Sprintf("Install %d %s + %d %s?", primary, pluralize(primary, "skill", "skills"), selectedDeps, pluralize(selectedDeps, "dep", "deps"))
	}
	return m.renderScrollableChoiceModal(
		width, height, lay.boxW, lay.padX, lay.padY, lay.hasBorder, lay.innerW, lay.innerH,
		title, content, m.modal.previewScroll,
		"Install", "Cancel", m.modal.installChoice,
	)
}

func (m Model) shareConfirmLines(innerW int) []string {
	item := m.modal.shareItem
	var content []string
	intro := fmt.Sprintf("Copy %q to remaining selected agents:", item.Name)
	for _, w := range wrapWords(intro, innerW) {
		content = append(content, m.theme.body.Render(truncateWidth(w, innerW)))
	}
	if !item.Managed {
		note := "Your original personal copy stays untouched and unowned."
		for _, w := range wrapWords(note, innerW) {
			content = append(content, m.theme.muted.Render(truncateWidth(w, innerW)))
		}
	}
	if len(m.modal.shareMissingDeps) > 0 {
		warn := "! Missing dependencies: " + strings.Join(m.modal.shareMissingDeps, ", ")
		for _, w := range wrapWords(warn, innerW) {
			content = append(content, m.theme.statusWarn.Render(truncateWidth(w, innerW)))
		}
	}
	content = append(content, "")
	for _, t := range m.modal.shareTargets {
		agentNames := make([]string, len(t.Agents))
		for i, a := range t.Agents {
			agentNames[i] = a.Name
		}
		statusLabel := "new"
		style := m.theme.statusInstalled
		if t.Status == skills.Present {
			statusLabel = "already installed"
			style = m.theme.muted
		} else if t.Status == skills.Blocked {
			statusLabel = "blocked"
			style = m.theme.statusWarn
		}
		content = append(content, style.Render(truncateWidth(fmt.Sprintf("  %s: %s", strings.Join(agentNames, ", "), statusLabel), innerW)))
		content = append(content, m.theme.body.Render(truncateWidth("    "+shortPath(m.home, t.Dest), innerW)))
		if len(t.Others) > 0 {
			content = append(content, m.theme.muted.Render(truncateWidth("    also read by "+strings.Join(t.Others, ", "), innerW)))
		}
		if t.Status == skills.Blocked && t.Reason != "" {
			for _, w := range wrapWords(sanitizeOneLine(t.Reason), max(1, innerW-4)) {
				content = append(content, m.theme.statusWarn.Render(truncateWidth("    "+w, innerW)))
			}
		}
	}
	return content
}

func (m Model) renderShareConfirmModal(width, height int) string {
	lay := computeChoiceModalLayout(width, height, 72)
	content := m.shareConfirmLines(lay.innerW)
	title := fmt.Sprintf("Share %s?", m.modal.shareItem.Name)
	return m.renderScrollableChoiceModal(
		width, height, lay.boxW, lay.padX, lay.padY, lay.hasBorder, lay.innerW, lay.innerH,
		title, content, m.modal.shareScroll,
		"Share", "Cancel", m.modal.shareChoice,
	)
}

func (m Model) repairConfirmLines(innerW int) []string {
	plan := m.modal.repairPlan
	var content []string
	intro := fmt.Sprintf("Restore missing approved copies of %q:", plan.Record.Name)
	for _, w := range wrapWords(intro, innerW) {
		content = append(content, m.theme.body.Render(truncateWidth(w, innerW)))
	}
	content = append(content, "")
	for _, t := range plan.Targets {
		agentNames := make([]string, len(t.Agents))
		for i, a := range t.Agents {
			agentNames[i] = a.Name
		}
		statusLabel := "restore"
		style := m.theme.statusInstalled
		if t.Status == skills.Present {
			statusLabel = "already installed"
			style = m.theme.muted
		} else if t.Status == skills.Blocked {
			statusLabel = "blocked"
			style = m.theme.statusWarn
		}
		content = append(content, style.Render(truncateWidth(fmt.Sprintf("  %s: %s", strings.Join(agentNames, ", "), statusLabel), innerW)))
		content = append(content, m.theme.body.Render(truncateWidth("    "+shortPath(m.home, t.Dest), innerW)))
		if len(t.Others) > 0 {
			content = append(content, m.theme.muted.Render(truncateWidth("    also read by "+strings.Join(t.Others, ", "), innerW)))
		}
		if t.Status == skills.Blocked && t.Reason != "" {
			for _, w := range wrapWords(sanitizeOneLine(t.Reason), max(1, innerW-4)) {
				content = append(content, m.theme.statusWarn.Render(truncateWidth("    "+w, innerW)))
			}
		}
	}
	return content
}

func (m Model) renderRepairConfirmModal(width, height int) string {
	lay := computeChoiceModalLayout(width, height, 72)
	content := m.repairConfirmLines(lay.innerW)
	title := fmt.Sprintf("Repair %s?", m.modal.repairPlan.Record.Name)
	return m.renderScrollableChoiceModal(
		width, height, lay.boxW, lay.padX, lay.padY, lay.hasBorder, lay.innerW, lay.innerH,
		title, content, m.modal.repairScroll,
		"Repair", "Cancel", m.modal.repairChoice,
	)
}

func (m Model) removeConfirmLines(innerW int) []string {
	plan := m.modal.removePlan
	var content []string
	if len(plan.Dependents) > 0 {
		warn := fmt.Sprintf("! Required by installed %s: %s", pluralize(len(plan.Dependents), "skill", "skills"), strings.Join(plan.Dependents, ", "))
		for _, w := range wrapWords(warn, innerW) {
			content = append(content, m.theme.statusWarn.Render(truncateWidth(w, innerW)))
		}
		note := fmt.Sprintf("  Removing %s does not remove %s.", plan.Name, pluralize(len(plan.Dependents), "that skill", "those skills"))
		for _, w := range wrapWords(note, innerW) {
			content = append(content, m.theme.muted.Render(truncateWidth(w, innerW)))
		}
		content = append(content, "")
	}
	if len(plan.Removable) > 0 {
		content = append(content, m.theme.statusWarn.Render(truncateWidth(
			fmt.Sprintf("Will remove %d unchanged owned %s:", len(plan.Removable), pluralize(len(plan.Removable), "copy", "copies")),
			innerW,
		)))
		for _, c := range plan.Removable {
			content = append(content, m.theme.body.Render(truncateWidth("  - "+shortPath(m.home, c.Path), innerW)))
		}
	} else {
		content = append(content, m.theme.muted.Render(truncateWidth("No unchanged owned copies to remove.", innerW)))
	}

	if len(plan.Kept) > 0 {
		if len(content) > 0 {
			content = append(content, "")
		}
		content = append(content, m.theme.muted.Render(truncateWidth("Left untouched:", innerW)))
		for _, c := range plan.Kept {
			line := fmt.Sprintf("  · %s (%s)", shortPath(m.home, c.Path), c.Reason)
			content = append(content, m.theme.muted.Render(truncateWidth(line, innerW)))
		}
	}
	return content
}

func (m Model) renderRemoveConfirmModal(width, height int) string {
	lay := computeChoiceModalLayout(width, height, 72)
	content := m.removeConfirmLines(lay.innerW)
	title := fmt.Sprintf("Remove %s?", m.modal.removePlan.Name)
	return m.renderScrollableChoiceModal(
		width, height, lay.boxW, lay.padX, lay.padY, lay.hasBorder, lay.innerW, lay.innerH,
		title, content, m.modal.removeScroll,
		"Remove", "Cancel", m.modal.removeChoice,
	)
}

func (m Model) renderUpdateLoadingModal(width, height int) string {
	boxW := min(width, 58)
	if boxW < 24 {
		boxW = width
	}
	padX, padY := 2, 1
	if boxW < 36 || height < 10 {
		padX, padY = 1, 0
	}
	hasBorder := boxW >= 10 && height >= 6
	borderSize := 0
	if hasBorder {
		borderSize = 2
	}
	innerW := max(1, boxW-borderSize-2*padX)
	innerH := max(1, height-borderSize-2*padY)

	lines := make([]string, 0, innerH)
	lines = append(lines, m.theme.title.Render(truncateWidth("Checking for updates…", innerW)))
	if innerH >= 6 {
		lines = append(lines, m.theme.rule.Render(strings.Repeat("─", min(innerW, 48))))
	}
	if innerH >= 8 {
		lines = append(lines, "")
	}
	msg := fmt.Sprintf("Checking %s against its source…", sanitizeOneLine(m.modal.updateLoadingName))
	for _, w := range wrapWords(msg, innerW) {
		if len(lines) >= innerH-1 {
			break
		}
		lines = append(lines, m.theme.body.Render(truncateWidth(w, innerW)))
	}
	if len(lines) < innerH {
		if innerH >= 8 && len(lines)+1 < innerH {
			lines = append(lines, "")
		}
		lines = append(lines, m.theme.muted.Render(truncateWidth("Press Esc to cancel.", innerW)))
	}
	body := fitLines(lines, min(len(lines), innerH))
	if !hasBorder {
		return lipgloss.Place(width, height, lipgloss.Center, lipgloss.Center, body)
	}
	box := m.theme.modalBox.Padding(padY, padX).Width(boxW).Render(body)
	return lipgloss.Place(width, height, lipgloss.Center, lipgloss.Center, box)
}

func (m Model) updatePreviewLines(innerW int) []string {
	plan := m.modal.updatePlan
	var content []string

	appendWrapped := func(indent, text string, style lipgloss.Style) {
		indentW := lipgloss.Width(indent)
		for _, w := range wrapWords(text, max(1, innerW-indentW)) {
			content = append(content, style.Render(truncateWidth(indent+w, innerW)))
		}
	}

	// Version and summary header.
	var meta string
	if plan.SourceKind == "github" && plan.OldRevision != "" && plan.NewRevision != "" {
		meta = fmt.Sprintf("Commit %s → %s", sanitizeOneLine(shortSHA(plan.OldRevision)), sanitizeOneLine(shortSHA(plan.NewRevision)))
	} else {
		meta = "Source: " + sanitizeOneLine(shortPath(m.home, plan.Record.Source))
	}
	content = append(content, m.theme.muted.Render(truncateWidth(meta, innerW)))

	var counts []string
	if plan.Diff.Added > 0 {
		counts = append(counts, fmt.Sprintf("+%d added", plan.Diff.Added))
	}
	if plan.Diff.Modified > 0 {
		counts = append(counts, fmt.Sprintf("~%d modified", plan.Diff.Modified))
	}
	if plan.Diff.Removed > 0 {
		counts = append(counts, fmt.Sprintf("-%d removed", plan.Diff.Removed))
	}
	if plan.Diff.ExecChanged > 0 {
		counts = append(counts, fmt.Sprintf("%d mode changed", plan.Diff.ExecChanged))
	}
	if len(counts) > 0 {
		content = append(content, m.theme.bodyBold.Render(truncateWidth(strings.Join(counts, " · "), innerW)))
	}
	if plan.OldSkill == nil {
		appendWrapped("", "Note: previous approved copy unavailable; showing all files as added.", m.theme.muted)
	}

	// Safety alerts for new scripts and new static risks.
	if len(plan.Diff.NewScripts) > 0 || len(plan.Diff.NewRisks) > 0 {
		content = append(content, "")
		content = append(content, m.theme.sectionLabel.Render("Safety"))
		if len(plan.Diff.NewScripts) > 0 {
			shown := min(len(plan.Diff.NewScripts), 4)
			names := make([]string, shown)
			for i := range shown {
				names[i] = sanitizeOneLine(plan.Diff.NewScripts[i])
			}
			line := "! New scripts: " + strings.Join(names, ", ")
			if extra := len(plan.Diff.NewScripts) - shown; extra > 0 {
				line += fmt.Sprintf(" (+%d more)", extra)
			}
			appendWrapped("  ", line, m.theme.statusWarn)
		}
		shown := min(len(plan.Diff.NewRisks), 4)
		for _, f := range plan.Diff.NewRisks[:shown] {
			loc := sanitizeOneLine(f.Path)
			if f.Line > 0 {
				loc = fmt.Sprintf("%s:%d", loc, f.Line)
			}
			style := m.theme.statusWarn
			if f.Severity == skills.SeverityHigh {
				style = m.theme.statusErr
			}
			appendWrapped("  ", fmt.Sprintf("! %s · %s · %s", f.Severity, loc, sanitizeOneLine(f.Message)), style)
		}
		if extra := len(plan.Diff.NewRisks) - shown; extra > 0 {
			appendWrapped("  ", fmt.Sprintf("+%d more new alerts (press v to read files)", extra), m.theme.muted)
		}
	}

	if len(plan.NewMissingDeps) > 0 {
		content = append(content, "")
		cleanDeps := make([]string, len(plan.NewMissingDeps))
		for i, d := range plan.NewMissingDeps {
			cleanDeps[i] = sanitizeOneLine(d)
		}
		appendWrapped("", "! New missing dependencies: "+strings.Join(cleanDeps, ", "), m.theme.statusWarn)
	}

	// Target folders.
	if len(plan.Targets) > 0 {
		content = append(content, "")
		content = append(content, m.theme.sectionLabel.Render("Folders"))
		for _, t := range plan.Targets {
			p := sanitizeOneLine(shortPath(m.home, t.Path))
			switch t.Action {
			case update.ActionUpdate:
				ag := make([]string, len(t.Agents))
				for i, a := range t.Agents {
					ag[i] = sanitizeOneLine(a.Name)
				}
				label := "  update   " + p
				if len(ag) > 0 {
					label += "  (" + strings.Join(ag, ", ") + ")"
				}
				content = append(content, m.theme.statusOk.Render(truncateWidth(label, innerW)))
			default:
				label := fmt.Sprintf("  skipped  %s  (%s)", p, sanitizeOneLine(t.Reason))
				content = append(content, m.theme.statusWarn.Render(truncateWidth(label, innerW)))
			}
		}
	}

	// Color-coded unified diff.
	if len(plan.Diff.Files) > 0 {
		content = append(content, "")
		content = append(content, m.theme.sectionLabel.Render("Changes (press v to read full files)"))
		for _, fd := range plan.Diff.Files {
			hdr := fmt.Sprintf("%s %s", fileChangeSymbol(fd.Kind), sanitizeOneLine(fd.Path))
			content = append(content, m.theme.bodyBold.Render(truncateWidth(hdr, innerW)))
			if fd.OldExec != fd.NewExec {
				content = append(content, m.theme.muted.Render(truncateWidth(fmt.Sprintf("  mode: exec %t → %t", fd.OldExec, fd.NewExec), innerW)))
			}
			switch {
			case fd.Kind == skills.FileExecChanged:
			case fd.Binary:
				content = append(content, m.theme.muted.Render(truncateWidth(fmt.Sprintf("  binary file (%d → %d bytes)", fd.OldSize, fd.NewSize), innerW)))
			case fd.Truncated:
				content = append(content, m.theme.muted.Render(truncateWidth("  diff too large for inline view (press v to inspect)", innerW)))
			case len(fd.Hunks) == 0 && fd.Kind == skills.FileModified:
				content = append(content, m.theme.muted.Render(truncateWidth("  no line-level changes (encoding or line endings)", innerW)))
			case len(fd.Hunks) == 0:
				content = append(content, m.theme.muted.Render(truncateWidth("  empty file", innerW)))
			default:
				for _, h := range fd.Hunks {
					hunkHdr := fmt.Sprintf("@@ -%d,%d +%d,%d @@", h.OldStart, h.OldCount, h.NewStart, h.NewCount)
					content = append(content, m.theme.muted.Render(truncateWidth(hunkHdr, innerW)))
					for _, dl := range h.Lines {
						clean := sanitizeViewerLine(dl.Text)
						switch dl.Kind {
						case skills.DiffAdded:
							content = append(content, m.theme.statusOk.Render(truncateWidth("+"+clean, innerW)))
						case skills.DiffRemoved:
							content = append(content, m.theme.statusErr.Render(truncateWidth("-"+clean, innerW)))
						default:
							content = append(content, m.theme.body.Render(truncateWidth(" "+clean, innerW)))
						}
					}
				}
			}
		}
	}
	return content
}

func fileChangeSymbol(k skills.FileChangeKind) string {
	switch k {
	case skills.FileAdded:
		return "+"
	case skills.FileRemoved:
		return "-"
	case skills.FileExecChanged:
		return "chmod"
	default:
		return "~"
	}
}

func (m Model) renderUpdatePreviewModal(width, height int) string {
	lay := computeChoiceModalLayout(width, height, 92)
	content := m.updatePreviewLines(lay.innerW)
	title := fmt.Sprintf("Update %s?", sanitizeOneLine(m.modal.updatePlan.Record.Name))
	if m.modal.updatePlan.Diff.HasHighNewRisk() {
		title += " (new high-risk alerts)"
	}
	return m.renderScrollableChoiceModal(
		width, height, lay.boxW, lay.padX, lay.padY, lay.hasBorder, lay.innerW, lay.innerH,
		title, content, m.modal.updateScroll,
		"Update", "Cancel", m.modal.updateChoice,
	)
}

func (m Model) renderScrollableChoiceModal(
	width, height, boxW, padX, padY int,
	hasBorder bool,
	innerW, innerH int,
	title string,
	content []string,
	scroll int,
	primaryLabel, secondaryLabel string,
	choice int,
) string {
	btnLines := m.choiceButtonLines(innerW, primaryLabel, secondaryLabel, choice)

	lines := make([]string, 0, innerH)
	lines = append(lines, m.theme.title.Render(truncateWidth(title, innerW)))
	if innerH >= 6 {
		lines = append(lines, m.theme.rule.Render(strings.Repeat("─", innerW)))
	}
	if innerH >= 9 {
		lines = append(lines, "")
	}

	reserveBottom := len(btnLines)
	if innerH >= 7 && len(lines)+1+reserveBottom < innerH {
		reserveBottom++
	}
	avail := max(0, innerH-len(lines)-reserveBottom)
	if avail > 0 && len(content) > 0 {
		if len(content) <= avail {
			lines = append(lines, content...)
		} else {
			indicatorReserve := 0
			if avail >= 3 {
				indicatorReserve = 1
			}
			winH := max(1, avail-indicatorReserve)
			maxScroll := max(0, len(content)-winH)
			if scroll > maxScroll {
				scroll = maxScroll
			}
			if scroll < 0 {
				scroll = 0
			}
			lines = append(lines, content[scroll:scroll+winH]...)
			if indicatorReserve == 1 {
				ind := fmt.Sprintf("↑↓ scroll (%d–%d of %d)", scroll+1, scroll+winH, len(content))
				lines = append(lines, m.theme.muted.Render(truncateWidth(ind, innerW)))
			}
		}
	}

	if innerH >= 7 && len(lines)+len(btnLines) < innerH {
		lines = append(lines, "")
	}
	lines = append(lines, btnLines...)

	body := fitLines(lines, min(len(lines), innerH))
	if !hasBorder {
		return lipgloss.Place(width, height, lipgloss.Center, lipgloss.Center, body)
	}
	box := m.theme.modalBox.
		Padding(padY, padX).
		Width(boxW).
		Render(body)
	return lipgloss.Place(width, height, lipgloss.Center, lipgloss.Center, box)
}

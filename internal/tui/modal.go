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
	"github.com/zaki2993/skillparcel/internal/history"
	"github.com/zaki2993/skillparcel/internal/parcel"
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
	modalUndoConfirm
	modalCount
	modalParcelName
	modalParcelPick
	modalParcelUse
	modalParcelDelete
	modalUnlink
	modalOffUnused
	modalParcelPack
	modalParcelOpen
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

	// Undo confirmation modal state.
	undoPlan   history.UndoPlan
	undoChoice int // 0 = Undo, 1 = Cancel
	undoScroll int

	countChoice int // Count skill use: 0 = yes, 1 = no (default).

	// Parcel and Health dialogs. The name and error fields above are shared.
	parcelName string // The parcel of the dialog.
	parcelOld  string // The name before the edit, empty for a new parcel.
	picks      []pickRow
	pickCursor int // Index among the rows that the filter shows.
	filtering  bool
	filter     string
	turnOff    []string
	turnOn     []string
	paths      []string // Broken links to remove.
	listChoice int      // 0 = the action, 1 = Cancel.
	listScroll int

	// Pack dialog, and the parcel behind an opened preview.
	shared     parcel.Shared
	left       []parcel.LeftOut
	packFile   string
	packExists bool
	opened     *openedParcel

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
	name.SetStyles(inputStyles(m.theme))

	folder := textinput.New()
	folder.Placeholder = "e.g. ~/.cursor/skills"
	folder.CharLimit = 256
	folder.Prompt = ""
	folder.SetStyles(inputStyles(m.theme))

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
	if m.modal.kind == modalParcelName || m.modal.kind == modalParcelOpen {
		m.modal.nameInput.SetStyles(inputStyles(m.theme))
	}
	if m.modal.kind != modalAddCustom {
		return
	}
	styles := inputStyles(m.theme)
	m.modal.nameInput.SetStyles(styles)
	m.modal.folderInput.SetStyles(styles)
}

func (m Model) updateModal(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch m.modal.kind {
	case modalCount:
		return m.updateCountModal(msg)
	case modalParcelName:
		return m.updateParcelName(msg)
	case modalParcelPick:
		return m.updateParcelPick(msg)
	case modalParcelOpen:
		return m.updateParcelOpen(msg)
	case modalParcelUse, modalParcelDelete, modalUnlink, modalOffUnused, modalParcelPack:
		return m.updateListModal(msg)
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
	case modalUndoConfirm:
		return m.updateUndoModal(msg)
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
	d := m.choiceDialog()
	lay := d.layout(contentW, contentH)
	_, depLines := m.installPreviewLinesWithOffsets(lay.innerW)
	lineIdx, ok := depLines[targetIdx]
	if !ok {
		return
	}
	winH := lay.contentH
	if winH >= 3 {
		winH-- // the scroll position line
	}
	winH = max(1, winH)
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
		// To open a parcel also saves it, so it needs no skill to install.
		if m.modal.installChoice == 0 && !m.installHasSelection() && m.modal.opened == nil {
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

// dialog describes a centered box: a title, text, and up to two buttons.
type dialog struct {
	maxW    int
	title   string
	content func(innerW int) []string
	buttons []string
	short   []string // shorter button labels for narrow boxes
	choice  int
	scroll  int
}

type dialogLayout struct {
	boxW, padX, padY int
	border           bool
	innerW, innerH   int
	contentH         int
	titleGap         bool
	buttonGap        bool
	labels           []string
	buttonRows       int
}

func (d dialog) layout(width, height int) dialogLayout {
	l := dialogLayout{boxW: min(width, d.maxW), padX: 2, padY: 1}
	if l.boxW < 24 {
		l.boxW = width
	}
	if l.boxW < 40 || height < 12 {
		l.padX, l.padY = 1, 0
	}
	l.border = l.boxW >= 10 && height >= 6
	borderW := 0
	if l.border {
		borderW = 2
	}
	l.innerW = max(1, l.boxW-borderW-2*l.padX)
	l.innerH = max(1, height-borderW-2*l.padY)

	l.labels = d.buttons
	if len(d.short) > 0 && buttonsWidth(l.labels) > l.innerW {
		l.labels = d.short
	}
	if len(l.labels) > 0 {
		l.buttonRows = 1
		if buttonsWidth(l.labels) > l.innerW {
			l.buttonRows = len(l.labels)
		}
	}

	rest := l.innerH - 1 - l.buttonRows
	if rest >= 4 {
		l.titleGap = true
		rest--
	}
	if rest >= 4 && l.buttonRows > 0 {
		l.buttonGap = true
		rest--
	}
	l.contentH = max(0, rest)
	return l
}

func buttonsWidth(labels []string) int {
	w := 2 * (len(labels) - 1)
	for _, label := range labels {
		w += lipgloss.Width(label) + 4
	}
	return w
}

func (l dialogLayout) maxScroll(contentLen int) int {
	if l.contentH <= 0 || contentLen <= l.contentH {
		return 0
	}
	winH := l.contentH
	if winH >= 3 {
		winH--
	}
	return contentLen - winH
}

func (m Model) buttonLines(l dialogLayout, choice int) []string {
	out := make([]string, len(l.labels))
	for i, label := range l.labels {
		style := m.theme.btnInactive
		if i == choice {
			style = m.theme.btnActive
		}
		if l.innerW < lipgloss.Width(label)+4 {
			style = style.Padding(0)
		}
		out[i] = style.Render(truncateWidth(label, l.innerW))
	}
	if l.buttonRows == 1 {
		return []string{strings.Join(out, "  ")}
	}
	return out
}

func (m Model) renderDialog(width, height int, d dialog) string {
	l := d.layout(width, height)
	lines := []string{m.theme.title.Render(truncateWidth(d.title, l.innerW))}
	if l.titleGap {
		lines = append(lines, "")
	}
	content := d.content(l.innerW)
	if len(content) <= l.contentH {
		lines = append(lines, content...)
	} else if l.contentH > 0 {
		maxScroll := l.maxScroll(len(content))
		scroll := min(maxScroll, max(0, d.scroll))
		end := len(content) - (maxScroll - scroll)
		lines = append(lines, content[scroll:end]...)
		if l.contentH >= 3 {
			pos := fmt.Sprintf("lines %d–%d of %d, ↑↓ to scroll", scroll+1, end, len(content))
			lines = append(lines, m.theme.muted.Render(truncateWidth(pos, l.innerW)))
		}
	}
	if l.buttonRows > 0 {
		if l.buttonGap {
			lines = append(lines, "")
		}
		lines = append(lines, m.buttonLines(l, d.choice)...)
	}

	box := fitLines(lines, min(len(lines), l.innerH))
	if l.border {
		box = m.theme.modalBox.Padding(l.padY, l.padX).Width(l.boxW).Render(box)
	}
	return m.placeOverTab(box, width, height)
}

// placeOverTab centers the box over a dimmed copy of the tab below it.
func (m Model) placeOverTab(box string, width, height int) string {
	if width < 70 || height < 14 {
		return lipgloss.Place(width, height, lipgloss.Center, lipgloss.Center, box)
	}
	below := m
	below.modal = modalState{}
	below.theme = backdropTheme(m.theme.isDark)
	below.refreshSearchTheme()
	x := max(0, (width-lipgloss.Width(box))/2)
	y := max(0, (height-lipgloss.Height(box))/2)
	return lipgloss.NewCompositor(
		lipgloss.NewLayer(below.renderTab(width, height)),
		lipgloss.NewLayer(box).X(x).Y(y).Z(1),
	).Render()
}

func (m Model) renderModal(width, height int) string {
	switch m.modal.kind {
	case modalAddCustom:
		return m.renderDialog(width, height, m.customAgentDialog(height))
	case modalDeleteCustom:
		return m.renderDialog(width, height, m.deleteCustomDialog())
	case modalSyncSkills:
		return m.renderDialog(width, height, m.syncDialog())
	case modalInstallLoading:
		count := len(m.modal.loadingNames)
		text := fmt.Sprintf("Downloading and checking %d %s.", count, pluralize(count, "skill", "skills"))
		if m.modal.opened != nil {
			text = "Downloading and checking the parcel."
		}
		return m.renderDialog(width, height, m.loadingDialog("Preparing install…", text,
			strings.Join(m.modal.loadingNames, ", ")))
	case modalUpdateLoading:
		return m.renderDialog(width, height, m.loadingDialog("Checking for updates…",
			fmt.Sprintf("Comparing %s with its source.", sanitizeOneLine(m.modal.updateLoadingName)), ""))
	case modalNone:
		return ""
	default:
		return m.renderDialog(width, height, m.choiceDialog())
	}
}

func (m Model) customAgentDialog(height int) dialog {
	title := "Add custom agent"
	note := "Skills you install will also go to this folder."
	if m.modal.editAgentID != "" {
		title = "Edit custom agent"
		note = "A new folder does not move files that are already installed."
	}
	return dialog{maxW: 62, title: title, content: func(innerW int) []string {
		field := func(label string, in textinput.Model, focused bool) []string {
			bar, labelStyle := "  ", m.theme.body
			if focused {
				bar, labelStyle = m.theme.accent.Render("▌ "), m.theme.bodyBold
			}
			fitTextInput(&in, max(1, innerW-3))
			return []string{
				truncateStyledLine(bar+labelStyle.Render(label), innerW),
				truncateStyledLine(bar+in.View(), innerW),
			}
		}
		lines := field("Name", m.modal.nameInput, m.modal.focusField == 0)
		if height >= 12 {
			lines = append(lines, "")
		}
		lines = append(lines, field("Skills folder", m.modal.folderInput, m.modal.focusField == 1)...)
		if height >= 14 {
			lines = append(lines, "")
		}
		if m.modal.errMsg != "" {
			// The error stays first in view when the box is too small for everything.
			errLines := styledLines(m.theme.statusErr, wrapWords(m.modal.errMsg, innerW))
			if height < 12 {
				return append(errLines, lines...)
			}
			return append(lines, errLines...)
		}
		if height >= 14 {
			lines = append(lines, styledLines(m.theme.muted, wrapWords(note, innerW))...)
		}
		return lines
	}}
}

func (m Model) deleteCustomDialog() dialog {
	return dialog{
		maxW: 62, title: fmt.Sprintf("Delete %s?", m.modal.deleteAgentName),
		buttons: []string{"Delete agent", "Cancel"}, short: []string{"Delete", "Cancel"},
		choice: m.modal.deleteChoice,
		content: func(innerW int) []string {
			lines := styledLines(m.theme.body, wrapWords("This removes the agent from your list. Skill files stay on disk.", innerW))
			if m.modal.deleteAgentFolder != "" {
				lines = append(lines, styledLines(m.theme.muted, wrapPath(m.modal.deleteAgentFolder, innerW))...)
			}
			return lines
		},
	}
}

func (m Model) syncDialog() dialog {
	count := len(m.state.Skills)
	prompt := fmt.Sprintf("You already have %d installed %s. Include %s for %s too?",
		count, pluralize(count, "skill", "skills"), pluralize(count, "it", "them"), strings.Join(m.modal.syncNames, ", "))
	return dialog{
		maxW: 62, title: "Sync existing skills?",
		buttons: []string{"Yes, include existing", "No, future only"}, short: []string{"Yes", "No"},
		choice: m.modal.syncChoice,
		content: func(innerW int) []string {
			return styledLines(m.theme.body, wrapWords(prompt, innerW))
		},
	}
}

func (m Model) loadingDialog(title, text, names string) dialog {
	return dialog{maxW: 62, title: title, content: func(innerW int) []string {
		lines := styledLines(m.theme.body, wrapWords(text, innerW))
		if names != "" {
			wrapped := wrapWords(names, innerW)
			if len(wrapped) > 4 {
				wrapped = append(wrapped[:3], "…")
			}
			lines = append(lines, styledLines(m.theme.muted, wrapped)...)
		}
		return lines
	}}
}

// choiceDialog returns the dialog for the open confirm or preview step.
func (m Model) choiceDialog() dialog {
	switch m.modal.kind {
	case modalCount:
		return m.countDialog()
	case modalParcelName:
		return m.parcelNameDialog()
	case modalParcelPick:
		return m.parcelPickDialog()
	case modalParcelUse, modalParcelDelete, modalUnlink, modalOffUnused:
		return m.listDialog()
	case modalParcelPack:
		return m.packDialog()
	case modalParcelOpen:
		return m.parcelOpenDialog()
	case modalInstallPreview:
		return dialog{maxW: 88, title: m.installPreviewTitle(), content: m.installPreviewLines,
			buttons: []string{"Install", "Cancel"}, choice: m.modal.installChoice, scroll: m.modal.previewScroll}
	case modalShareConfirm:
		return dialog{maxW: 76, title: fmt.Sprintf("Share %s?", m.modal.shareItem.Name), content: m.shareConfirmLines,
			buttons: []string{"Share", "Cancel"}, choice: m.modal.shareChoice, scroll: m.modal.shareScroll}
	case modalRepairConfirm:
		return dialog{maxW: 76, title: fmt.Sprintf("Repair %s?", m.modal.repairPlan.Record.Name), content: m.repairConfirmLines,
			buttons: []string{"Repair", "Cancel"}, choice: m.modal.repairChoice, scroll: m.modal.repairScroll}
	case modalRemoveConfirm:
		return dialog{maxW: 76, title: fmt.Sprintf("Remove %s?", m.modal.removePlan.Name), content: m.removeConfirmLines,
			buttons: []string{"Remove", "Cancel"}, choice: m.modal.removeChoice, scroll: m.modal.removeScroll}
	case modalUndoConfirm:
		action := "Undo"
		if m.modal.undoPlan.Stuck() {
			action = "Forget"
		}
		return dialog{maxW: 76, title: fmt.Sprintf("Undo: %s?", sanitizeOneLine(m.modal.undoPlan.Entry.Title)), content: m.undoConfirmLines,
			buttons: []string{action, "Cancel"}, choice: m.modal.undoChoice, scroll: m.modal.undoScroll}
	default:
		title := fmt.Sprintf("Update %s?", sanitizeOneLine(m.modal.updatePlan.Record.Name))
		if m.modal.updatePlan.Diff.HasHighNewRisk() {
			title += " (new high-risk alerts)"
		}
		return dialog{maxW: 100, title: title, content: m.updatePreviewLines,
			buttons: []string{"Update", "Cancel"}, choice: m.modal.updateChoice, scroll: m.modal.updateScroll}
	}
}

func (m Model) currentModalMaxScroll() int {
	switch m.modal.kind {
	case modalInstallPreview, modalShareConfirm, modalRepairConfirm, modalRemoveConfirm, modalUpdatePreview, modalUndoConfirm,
		modalParcelPick, modalParcelUse, modalParcelDelete, modalUnlink, modalOffUnused, modalParcelPack:
	default:
		return 0
	}
	width, height := m.panelContentSize()
	d := m.choiceDialog()
	l := d.layout(width, height)
	return l.maxScroll(len(d.content(l.innerW)))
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
			line := fmt.Sprintf("! %d %s", entry.Scripts, pluralize(entry.Scripts, "script", "scripts"))
			if entry.Prepared.IsDep {
				line += ", off by default"
			}
			line += ": " + strings.Join(names, ", ")
			if extra := len(entry.ScriptPaths) - shown; extra > 0 {
				line += fmt.Sprintf(" and %d more", extra)
			}
			appendWrapped(indent, line, m.theme.statusWarn)
		}
		if len(entry.BinaryPaths) > 0 {
			shown := min(len(entry.BinaryPaths), 3)
			names := make([]string, shown)
			for i := range shown {
				names[i] = sanitizeOneLine(entry.BinaryPaths[i])
			}
			label := "Binary: " + strings.Join(names, ", ")
			if extra := len(entry.BinaryPaths) - shown; extra > 0 {
				label += fmt.Sprintf(" and %d more", extra)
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
			appendWrapped(indent, fmt.Sprintf("%d more alerts. Press v to read the files.", extra), m.theme.muted)
		}
	}

	// With dependencies, the notes show in their section.
	if len(depIndices) == 0 {
		for _, note := range m.modal.installNotes {
			appendWrapped("", note, m.theme.statusWarn)
		}
		if len(m.modal.installNotes) > 0 {
			content = append(content, "")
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
		appendAuditLines(entry, "  ")
		if entry.Prepared.Keep != "" {
			appendWrapped("  ", "! "+sanitizeOneLine(entry.Prepared.Keep), m.theme.statusWarn)
		} else {
			renderExceptions(entry, "  ")
		}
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
			var metaParts []string
			if len(entry.Prepared.RequiredBy) > 0 {
				metaParts = append(metaParts, "needed by "+strings.Join(entry.Prepared.RequiredBy, ", "))
			}
			metaParts = append(metaParts, fmt.Sprintf("%d %s", countRegularFiles(s), pluralize(countRegularFiles(s), "file", "files")))

			meta := strings.Join(metaParts, ", ")
			row := m.theme.newRow(innerW, focused)
			row.checkbox(entry.Selected)
			nameW := max(maxDepNameW, lipgloss.Width(s.Name))
			if 6+nameW+2+lipgloss.Width(meta) <= innerW {
				row.name(s.Name, nameW)
				row.space(2)
				row.add(row.quiet(), meta)
				content = append(content, row.String())
			} else {
				row.name(s.Name, max(1, innerW-6))
				content = append(content, row.String())
				appendWrapped("      ", meta, m.theme.muted)
			}

			if entry.HighRisk {
				appendWrapped("      ", "! High risk, off by default", m.theme.statusErr)
			}
			if slicesHasBlocked(entry.Targets) {
				appendWrapped("      ", "! Conflict, off by default", m.theme.statusWarn)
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

func (m Model) installPreviewTitle() string {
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
	if m.modal.opened != nil {
		return fmt.Sprintf("Open parcel %s?", sanitizeOneLine(m.modal.opened.shared.Name))
	}
	title := fmt.Sprintf("Install %d %s?", primary, pluralize(primary, "skill", "skills"))
	if primary == 0 && selectedDeps == 0 {
		title = "Choose dependencies to install"
	} else if primary == 0 {
		title = fmt.Sprintf("Install %d %s?", selectedDeps, pluralize(selectedDeps, "dependency", "dependencies"))
	} else if selectedDeps > 0 {
		title = fmt.Sprintf("Install %d %s + %d %s?", primary, pluralize(primary, "skill", "skills"), selectedDeps, pluralize(selectedDeps, "dependency", "dependencies"))
	}
	return title
}

func (m Model) shareConfirmLines(innerW int) []string {
	item := m.modal.shareItem
	var content []string
	intro := fmt.Sprintf("Copy %s to the other checked agents.", item.Name)
	for _, w := range wrapWords(intro, innerW) {
		content = append(content, m.theme.body.Render(truncateWidth(w, innerW)))
	}
	if !item.Managed {
		note := "Your own copy stays as it is."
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
		content = append(content, m.targetLines(t.Status, "new copy", t.Agents, t.Others, t.Dest, t.Reason, innerW)...)
	}
	return content
}

// targetLines shows one destination folder with its agents and what will happen there.
func (m Model) targetLines(status skills.Status, action string, list []agents.Agent, others []string, dest, reason string, innerW int) []string {
	style := m.theme.statusInstalled
	switch status {
	case skills.Present:
		action, style = "already installed", m.theme.muted
	case skills.Blocked:
		action, style = "blocked", m.theme.statusWarn
	}
	names := make([]string, len(list))
	for i, a := range list {
		names[i] = a.Name
	}
	who := strings.Join(names, ", ")
	if len(others) > 0 {
		who += " (also read by " + strings.Join(others, ", ") + ")"
	}
	path := truncateLeft(shortPath(m.home, dest), max(1, innerW-lipgloss.Width(action)-2))
	lines := []string{truncateStyledLine(m.theme.bodyBold.Render(path)+"  "+style.Render(action), innerW)}
	indent := func(style lipgloss.Style, text string) {
		for _, w := range wrapWords(text, max(1, innerW-2)) {
			lines = append(lines, truncateStyledLine("  "+style.Render(w), innerW))
		}
	}
	indent(m.theme.muted, who)
	if status == skills.Blocked && reason != "" {
		indent(m.theme.statusWarn, sanitizeOneLine(reason))
	}
	return lines
}

func (m Model) repairConfirmLines(innerW int) []string {
	plan := m.modal.repairPlan
	var content []string
	intro := fmt.Sprintf("Put back the missing copies of %s.", plan.Record.Name)
	for _, w := range wrapWords(intro, innerW) {
		content = append(content, m.theme.body.Render(truncateWidth(w, innerW)))
	}
	content = append(content, "")
	for _, t := range plan.Targets {
		content = append(content, m.targetLines(t.Status, "restore", t.Agents, t.Others, t.Dest, t.Reason, innerW)...)
	}
	return content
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
	list := func(label string, lines []string) {
		if len(content) > 0 && content[len(content)-1] != "" {
			content = append(content, "")
		}
		content = append(content, m.theme.sectionLabel.Render(truncateWidth(label, innerW)))
		content = append(content, lines...)
	}
	if n := len(plan.Removable); n > 0 {
		var lines []string
		for _, c := range plan.Removable {
			lines = append(lines, m.theme.body.Render(truncateLeft(shortPath(m.home, c.Path), innerW)))
		}
		list(fmt.Sprintf("Deletes %d %s", n, pluralize(n, "copy", "copies")), lines)
	} else {
		content = append(content, m.theme.body.Render(truncateWidth("There are no unchanged copies to delete.", innerW)))
	}
	if n := len(plan.Kept); n > 0 {
		var lines []string
		for _, c := range plan.Kept {
			lines = append(lines, m.theme.body.Render(truncateLeft(shortPath(m.home, c.Path), innerW)))
			lines = append(lines, truncateStyledLine("  "+m.theme.muted.Render(c.Reason), innerW))
		}
		list(fmt.Sprintf("Keeps %d %s", n, pluralize(n, "copy", "copies")), lines)
	}
	return content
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
				line += fmt.Sprintf(" and %d more", extra)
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
			appendWrapped("  ", fmt.Sprintf("%d more new alerts. Press v to read the files.", extra), m.theme.muted)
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
		content = append(content, m.theme.sectionLabel.Render("Changes"))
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

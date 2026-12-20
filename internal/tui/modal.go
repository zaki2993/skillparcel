package tui

import (
	"fmt"
	"strings"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

type modalKind int

const (
	modalNone modalKind = iota
	modalAddCustom
	modalSyncSkills
)

type modalState struct {
	kind        modalKind
	nameInput   textinput.Model
	folderInput textinput.Model
	focusField  int // 0 = name, 1 = folder
	errMsg      string

	// Sync existing skills modal state.
	syncIDs    []string
	syncNames  []string
	syncChoice int // 0 = Yes (default), 1 = No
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

func (m *Model) openSyncModal(ids, names []string) {
	m.modal = modalState{
		kind:       modalSyncSkills,
		syncIDs:    ids,
		syncNames:  names,
		syncChoice: 0,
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
	case modalSyncSkills:
		return m.updateSyncModal(msg)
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
		m.closeModal()
		m.setStatus("✓ Saved agents. Existing skills unchanged.", statusToneOk)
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
			m.closeModal()
			m.setStatus("✓ Saved agents. Existing skills unchanged.", statusToneOk)
		}
		return m, nil
	}
	return m, nil
}

func (m Model) renderModal(width, height int) string {
	switch m.modal.kind {
	case modalAddCustom:
		return m.renderAddCustomModal(width, height)
	case modalSyncSkills:
		return m.renderSyncModal(width, height)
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
	nameInput.SetWidth(inputW)
	folderInput.SetWidth(inputW)

	lines := make([]string, 0, innerH)
	lines = append(lines, m.theme.title.Render(truncateWidth("Add custom agent", innerW)))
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
		lines = append(lines, m.theme.muted.Render(truncateWidth("Press Enter to add or Esc to cancel.", innerW)))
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

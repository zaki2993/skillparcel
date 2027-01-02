package tui

import (
	"fmt"
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/zaki2993/skillparcel/internal/history"
	"github.com/zaki2993/skillparcel/internal/store"
)

const undoHint = "Press z in Installed to undo."

// commitHistory saves the undo entry. It returns a note for the status line
// when that fails. The action itself stays successful.
func commitHistory(tx *history.Txn, before, after store.State) string {
	if err := tx.Commit(before, after); err != nil {
		return "Undo is not available for this change."
	}
	return ""
}

// setDone sets the status after an action that changes skills. The undo hint
// shows only when the whole message fits on one line at 80 columns.
func (m *Model) setDone(msg string, tone statusTone, tx *history.Txn, note string) {
	switch {
	case note != "":
		msg += " " + note
		if tone != statusToneErr {
			tone = statusToneWarn
		}
	case tx.Saved():
		narrow := *m
		narrow.width = 80
		if m.width > 0 {
			narrow.width = min(m.width, 80)
		}
		if lipgloss.Width(msg+" "+undoHint) <= narrow.screenFrame().innerW {
			msg += " " + undoHint
		}
	}
	m.setStatus(msg, tone)
}

func (m *Model) startUndo() {
	entries := history.List(m.statePath)
	if m.statePath == "" || len(entries) == 0 {
		m.setStatus("Nothing to undo.", statusToneMuted)
		return
	}
	state, err := store.LoadState(m.statePath)
	if err != nil {
		m.setStatus(fmt.Sprintf("Cannot read state: %s", sanitizeOneLine(err.Error())), statusToneErr)
		return
	}
	plan := history.Plan(m.statePath, entries[0], state, m.allAgents)
	choice := 0
	if plan.Deletes() || plan.Stuck() {
		choice = 1 // Default to Cancel when copies or the undo entry get deleted.
	}
	m.modal = modalState{kind: modalUndoConfirm, undoPlan: plan, undoChoice: choice}
}

func (m Model) updateUndoModal(msg tea.Msg) (tea.Model, tea.Cmd) {
	km, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return m, nil
	}
	switch {
	case key.Matches(km, m.keys.ForceQ):
		return m, tea.Quit
	case key.Matches(km, m.keys.Cancel):
		m.closeModal()
		m.setStatus("Undo canceled.", statusToneMuted)
	case key.Matches(km, m.keys.Left), key.Matches(km, m.keys.Right), key.Matches(km, m.keys.NextTab), key.Matches(km, m.keys.PrevTab):
		m.modal.undoChoice = 1 - m.modal.undoChoice
	case key.Matches(km, m.keys.Up):
		m.scrollModal(&m.modal.undoScroll, -1)
	case key.Matches(km, m.keys.Down):
		m.scrollModal(&m.modal.undoScroll, 1)
	case key.Matches(km, m.keys.PgUp):
		m.scrollModal(&m.modal.undoScroll, -5)
	case key.Matches(km, m.keys.PgDown):
		m.scrollModal(&m.modal.undoScroll, 5)
	case km.Code == tea.KeyEnter:
		if m.modal.undoChoice == 0 {
			m.confirmUndo()
		} else {
			m.closeModal()
			m.setStatus("Undo canceled.", statusToneMuted)
		}
	}
	return m, nil
}

func (m Model) undoConfirmLines(innerW int) []string {
	plan := m.modal.undoPlan
	var content []string
	for _, s := range plan.Steps {
		content = append(content, m.theme.body.Render(truncateLeft(shortPath(m.home, s.Change.Path), innerW)))
		for _, w := range wrapWords(sanitizeOneLine(s.Describe()), max(1, innerW-2)) {
			content = append(content, truncateStyledLine("  "+m.theme.muted.Render(w), innerW))
		}
	}
	note := func(text string) {
		if len(content) > 0 {
			content = append(content, "")
		}
		content = append(content, styledLines(m.theme.body, wrapWords(sanitizeOneLine(text), innerW))...)
	}
	if plan.Stuck() {
		note("No part of this change can be undone now. Forget it to reach the change before it. " + plan.StuckNote())
	} else if len(plan.Steps) == 0 {
		note("Only saved records change. No files change.")
	}
	if len(plan.Conflicts) > 0 {
		note("Changed after the action, so left alone: " + strings.Join(plan.Conflicts, ", "))
	}
	return content
}

func (m *Model) confirmUndo() {
	plan := m.modal.undoPlan
	title := sanitizeOneLine(plan.Entry.Title)
	if plan.Stuck() {
		err := history.Forget(m.statePath, plan.Entry.ID, m.allAgents)
		m.closeModal()
		if err != nil {
			m.setStatus(sanitizeOneLine(err.Error()), statusToneErr)
			return
		}
		m.setStatus(fmt.Sprintf("Took %q off the undo list.", title), statusToneOk)
		return
	}
	res, err := history.Undo(m.statePath, plan.Entry.ID, m.allAgents)

	if next, lerr := store.LoadState(m.statePath); lerr == nil {
		m.dropOldUpdateBadges(next)
		m.state = next
	}
	m.refreshInstalledCache()
	m.refreshInstalledTab()
	m.closeModal()

	switch {
	case err != nil:
		m.setStatus(fmt.Sprintf("Undo failed: %s", sanitizeOneLine(err.Error())), statusToneErr)
	case res.Complete():
		m.setStatus(fmt.Sprintf("✓ Undone: %s.", title), statusToneOk)
	default:
		reason := "a record changed after the action"
		for _, s := range res.Steps {
			if s.Action == history.Keep {
				reason = s.Reason
				break
			}
		}
		m.setStatus(fmt.Sprintf("Could not undo all of %s: %s.", title, sanitizeOneLine(reason)), statusToneWarn)
	}
}

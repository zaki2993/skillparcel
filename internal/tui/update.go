package tui

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/zaki2993/skillparcel/internal/history"
	"github.com/zaki2993/skillparcel/internal/off"
	"github.com/zaki2993/skillparcel/internal/store"
	"github.com/zaki2993/skillparcel/internal/update"
)

const updateCheckTimeout = 2 * time.Minute

type updateCheckedOneMsg struct {
	seq  int
	plan update.Plan
}

type updateCheckedAllMsg struct {
	seq   int
	plans []update.Plan
}

func (m *Model) cancelUpdateCheck() {
	m.updateSeq++
	if m.updateCancel != nil {
		m.updateCancel()
		m.updateCancel = nil
	}
	m.checkingUpdates = false
}

func (m *Model) startUpdateFocused() tea.Cmd {
	if len(m.installedItems) == 0 || m.installedCursor < 0 || m.installedCursor >= len(m.installedItems) {
		m.setStatus("No skills installed yet.", statusToneWarn)
		return nil
	}
	item := m.installedItems[m.installedCursor]
	if item.Off {
		m.setStatus(sanitizeOneLine(off.Message(item.Name)), statusToneWarn)
		return nil
	}
	if !item.Managed || item.Record == nil {
		m.setStatus("Personal skills have no tracked source to update.", statusToneWarn)
		return nil
	}
	rec := *item.Record
	m.cancelUpdateCheck()
	seq := m.updateSeq
	ctx, cancel := context.WithTimeout(context.Background(), updateCheckTimeout)
	m.updateCancel = cancel
	m.openUpdateLoadingModal(item.Name)

	all := slices.Clone(m.allAgents)
	sel := m.configuredAgents()
	cacheDir := m.cacheDir
	home := m.home
	return func() tea.Msg {
		plan := update.CheckOne(ctx, rec, all, sel, cacheDir, home)
		return updateCheckedOneMsg{seq: seq, plan: plan}
	}
}

func (m *Model) startCheckAllUpdates() tea.Cmd {
	if len(m.state.Skills) == 0 {
		m.setStatus("No managed skills to check for updates.", statusToneWarn)
		return nil
	}
	records := m.onRecords()
	if len(records) == 0 {
		text := "All managed skills are off."
		if _, err := off.Load(m.statePath); err != nil {
			text = sanitizeOneLine(err.Error())
		}
		m.setStatus(text, statusToneWarn)
		return nil
	}
	m.cancelUpdateCheck()
	seq := m.updateSeq
	ctx, cancel := context.WithTimeout(context.Background(), updateCheckTimeout)
	m.updateCancel = cancel
	m.checkingUpdates = true
	m.setStatus(fmt.Sprintf("Checking %d managed %s for updates…", len(records), pluralize(len(records), "skill", "skills")), statusToneMuted)

	all := slices.Clone(m.allAgents)
	sel := m.configuredAgents()
	cacheDir := m.cacheDir
	home := m.home
	return func() tea.Msg {
		plans := update.CheckAll(ctx, records, all, sel, cacheDir, home)
		return updateCheckedAllMsg{seq: seq, plans: plans}
	}
}

func (m Model) updateCheckAsync(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case updateCheckedOneMsg:
		if msg.seq != m.updateSeq {
			return m, nil
		}
		if m.updateCancel != nil {
			m.updateCancel()
			m.updateCancel = nil
		}
		if m.modal.kind == modalUpdateLoading {
			m.closeModal()
		}
		plan := msg.plan
		nameKey := strings.ToLower(plan.Record.Name)
		if !tracksRecord(m.state, plan.Record) {
			delete(m.updateAvailable, nameKey)
			m.setStatus(fmt.Sprintf("%s changed during the check. Try again.", sanitizeOneLine(plan.Record.Name)), statusToneWarn)
			return m, nil
		}
		if m.updateAvailable == nil {
			m.updateAvailable = make(map[string]bool)
		}
		switch plan.Status {
		case update.StatusUpToDate:
			delete(m.updateAvailable, nameKey)
			m.setStatus(fmt.Sprintf("✓ %s is up to date.", sanitizeOneLine(plan.Record.Name)), statusToneOk)
		case update.StatusNoSkillChanges:
			delete(m.updateAvailable, nameKey)
			if err := m.refreshNoChangeRevisions([]update.Plan{plan}); err != nil {
				m.setStatus(fmt.Sprintf("No skill changes, but cannot save state: %s", sanitizeOneLine(err.Error())), statusToneWarn)
			} else {
				m.setStatus(fmt.Sprintf("✓ %s has no skill changes.", sanitizeOneLine(plan.Record.Name)), statusToneOk)
			}
		case update.StatusUnsupported, update.StatusError:
			errMsg := "cannot check for updates"
			if plan.Err != nil {
				errMsg = sanitizeOneLine(plan.Err.Error())
			}
			m.setStatus(fmt.Sprintf("Update check failed for %s: %s", sanitizeOneLine(plan.Record.Name), errMsg), statusToneErr)
		case update.StatusUpdateAvailable:
			m.updateAvailable[nameKey] = true
			m.openUpdatePreviewModal(plan)
		}
		return m, nil

	case updateCheckedAllMsg:
		if msg.seq != m.updateSeq {
			return m, nil
		}
		if m.updateCancel != nil {
			m.updateCancel()
			m.updateCancel = nil
		}
		m.checkingUpdates = false
		if m.updateAvailable == nil {
			m.updateAvailable = make(map[string]bool)
		}
		// Drop results for skills removed or replaced while the check ran.
		plans := slices.DeleteFunc(slices.Clone(msg.plans), func(p update.Plan) bool {
			stale := !tracksRecord(m.state, p.Record)
			if stale {
				delete(m.updateAvailable, strings.ToLower(p.Record.Name))
			}
			return stale
		})
		if len(plans) == 0 {
			m.setStatus("Your skills changed during the check. Press U to try again.", statusToneWarn)
			return m, nil
		}
		outdated := 0
		failed := 0
		var noChangePlans []update.Plan
		for _, p := range plans {
			k := strings.ToLower(p.Record.Name)
			switch p.Status {
			case update.StatusUpdateAvailable:
				m.updateAvailable[k] = true
				outdated++
			case update.StatusNoSkillChanges:
				delete(m.updateAvailable, k)
				noChangePlans = append(noChangePlans, p)
			case update.StatusUpToDate:
				delete(m.updateAvailable, k)
			default:
				failed++
			}
		}
		var saveErr error
		if len(noChangePlans) > 0 {
			saveErr = m.refreshNoChangeRevisions(noChangePlans)
		}
		switch {
		case saveErr != nil:
			m.setStatus(fmt.Sprintf("Checked updates, but cannot save state: %s", sanitizeOneLine(saveErr.Error())), statusToneWarn)
		case outdated > 0:
			extra := ""
			if failed > 0 {
				extra = fmt.Sprintf(" · %d failed", failed)
			}
			m.setStatus(fmt.Sprintf("↑ %d %s available%s. Press u on a highlighted skill to preview.", outdated, pluralize(outdated, "update", "updates"), extra), statusToneWarn)
		case failed > 0:
			m.setStatus(fmt.Sprintf("Checked %d skills: %d failed.", len(plans), failed), statusToneWarn)
		default:
			m.setStatus(fmt.Sprintf("✓ All %d managed %s are up to date.", len(plans), pluralize(len(plans), "skill", "skills")), statusToneOk)
		}
		return m, nil
	}
	return m, nil
}

// tracksRecord reports whether st still holds the version of the skill in rec.
func tracksRecord(st store.State, rec store.SkillRecord) bool {
	return slices.ContainsFunc(st.Skills, func(r store.SkillRecord) bool {
		return r.Name == rec.Name && r.Hash == rec.Hash && r.Source == rec.Source
	})
}

// dropOldUpdateBadges clears update badges of skills that next no longer tracks
// in the same version. Call it after next is saved.
func (m *Model) dropOldUpdateBadges(next store.State) {
	for _, r := range m.state.Skills {
		if !tracksRecord(next, r) {
			delete(m.updateAvailable, strings.ToLower(r.Name))
		}
	}
}

func (m *Model) refreshNoChangeRevisions(plans []update.Plan) error {
	if len(plans) == 0 {
		return nil
	}
	fresh := cloneState(m.state)
	if m.statePath != "" {
		loaded, err := store.LoadState(m.statePath)
		if err != nil {
			return err
		}
		fresh = loaded
	}
	changed := false
	var firstErr error
	for _, p := range plans {
		if !tracksRecord(fresh, p.Record) || off.Check(m.statePath, p.Record.Name) != nil {
			continue
		}
		res := update.Apply(p, &fresh, m.cacheDir, nil)
		if res.Failed > 0 && firstErr == nil {
			if len(res.Details) > 0 {
				firstErr = fmt.Errorf("%s", res.Details[0])
			} else {
				firstErr = fmt.Errorf("failed to update state for %s", p.Record.Name)
			}
		}
		if res.StateChanged {
			changed = true
		}
	}
	if changed {
		if m.statePath != "" {
			if err := store.SaveState(m.statePath, fresh); err != nil {
				return err
			}
		}
		m.state = fresh
		m.refreshInstalledTab()
	}
	return firstErr
}

func (m *Model) openUpdatePreviewViewer() {
	if m.modal.kind != modalUpdatePreview || m.modal.updatePlan.NewSkill == nil {
		return
	}
	s := m.modal.updatePlan.NewSkill
	m.cancelViewerFetch()
	m.viewerSeq++
	m.viewer = &viewerState{
		seq: m.viewerSeq,
		skills: []viewerSkill{{
			Name:     s.Name,
			Subtitle: "updated version · in-memory preview",
			Source:   viewerFromMemory,
			Files:    viewerFilesFromSkill(s),
		}},
	}
}

func (m *Model) confirmUpdate() {
	if m.refuseOff(m.modal.updatePlan.Record.Name) {
		return
	}
	plan := m.modal.updatePlan
	if plan.NewSkill == nil {
		m.closeModal()
		return
	}
	fresh := cloneState(m.state)
	if m.statePath != "" {
		loaded, err := store.LoadState(m.statePath)
		if err != nil {
			m.closeModal()
			m.setStatus(fmt.Sprintf("Cannot read state: %s", sanitizeOneLine(err.Error())), statusToneErr)
			return
		}
		fresh = loaded
	}

	before := history.Clone(fresh)
	tx := history.Begin(m.statePath, "Update "+plan.Record.Name)
	res := update.Apply(plan, &fresh, m.cacheDir, tx)
	var saveErr error
	if res.StateChanged && m.statePath != "" {
		saveErr = store.SaveState(m.statePath, fresh)
	}
	after := before
	if res.StateChanged && saveErr == nil {
		after = fresh
	}
	note := commitHistory(tx, before, after)
	if res.StateChanged && saveErr == nil {
		m.state = fresh
		delete(m.updateAvailable, strings.ToLower(plan.Record.Name))
	}

	m.refreshInstalledCache()
	m.refreshInstalledTab()
	m.closeModal()

	if saveErr != nil {
		m.setDone(fmt.Sprintf("Updated files, but cannot save state: %s", sanitizeOneLine(saveErr.Error())), statusToneErr, tx, note)
		return
	}

	var parts []string
	if res.Updated > 0 {
		parts = append(parts, fmt.Sprintf("✓ Updated %d %s of %s", res.Updated, pluralize(res.Updated, "copy", "copies"), sanitizeOneLine(plan.Record.Name)))
	}
	if res.Skipped > 0 {
		parts = append(parts, fmt.Sprintf("%d skipped", res.Skipped))
	}
	if res.Failed > 0 {
		parts = append(parts, fmt.Sprintf("%d failed", res.Failed))
	}
	msg := strings.Join(parts, " · ")
	if msg == "" {
		msg = fmt.Sprintf("No unchanged copies of %s to update.", sanitizeOneLine(plan.Record.Name))
	} else {
		msg += "."
	}
	if res.Failed > 0 && len(res.Details) > 0 {
		msg += " " + sanitizeOneLine(res.Details[0])
	}
	if hints := collectReloadHints(res.UpdatedAgents); hints != "" {
		msg += " " + hints
	}

	tone := statusToneOk
	if res.Failed > 0 {
		tone = statusToneErr
	} else if res.Updated == 0 || res.Skipped > 0 {
		tone = statusToneWarn
	}
	m.setDone(msg, tone, tx, note)
}

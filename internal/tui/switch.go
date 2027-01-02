package tui

import (
	"fmt"
	"os"
	"slices"
	"strings"

	"github.com/zaki2993/skillparcel/internal/history"
	"github.com/zaki2993/skillparcel/internal/off"
	"github.com/zaki2993/skillparcel/internal/skills"
	"github.com/zaki2993/skillparcel/internal/store"
)

// switchSkills turns skills off and on, records one undo entry, and reads the
// disk again.
func (m *Model) switchSkills(title string, turnOff, turnOn []string) history.SwitchResult {
	res := history.Switch(m.statePath, title, m.allAgents, turnOff, turnOn)
	m.refreshInstalledCache()
	m.refreshInstalledTab()
	return res
}

// setSwitched shows the result of switchSkills. With a problem, it shows done
// only when more than the one skill of the problem changed.
func (m *Model) setSwitched(res history.SwitchResult, done string, many bool) {
	tone := statusToneOk
	if len(res.Problems) > 0 {
		problem := sanitizeOneLine(res.Problems[0])
		if n := len(res.Problems) - 1; n > 0 {
			problem += fmt.Sprintf(" (%d more)", n)
		}
		if many && res.Saved {
			done += " " + problem
		} else {
			done = problem
		}
		tone = statusToneWarn
	}
	if res.Err != nil {
		done, tone = done+" Undo is not available for this change.", statusToneWarn
	}
	m.setStatus(done, tone)
}

// toggleFocused turns the focused skill of Installed off or on.
func (m *Model) toggleFocused() {
	if m.installedCursor < 0 || m.installedCursor >= len(m.installedItems) {
		m.setStatus("No skills installed yet.", statusToneWarn)
		return
	}
	item := m.installedItems[m.installedCursor]
	name := sanitizeOneLine(item.Name)
	if item.Off {
		m.setSwitched(m.switchSkills("Turn on "+item.Name, nil, []string{item.Name}),
			fmt.Sprintf("Turned on %s. Press o to turn it off.", name), false)
		return
	}
	m.setSwitched(m.switchSkills("Turn off "+item.Name, []string{item.Name}, nil),
		fmt.Sprintf("Turned off %s. Press o to turn it on.", name), false)
}

// refuseOff stops an action on a skill that is off. Each write checks again,
// because another program can turn a skill off while a dialog is open.
func (m *Model) refuseOff(name string) bool {
	err := off.Check(m.statePath, name)
	if err == nil {
		return false
	}
	m.closeModal()
	m.refreshInstalledCache()
	m.refreshInstalledTab()
	m.setStatus(sanitizeOneLine(err.Error()), statusToneWarn)
	return true
}

// onRecords returns the managed skills that are not off. When the index cannot
// be read, it returns none.
func (m Model) onRecords() []store.SkillRecord {
	ix, err := off.Load(m.statePath)
	if err != nil {
		return nil
	}
	return slices.DeleteFunc(slices.Clone(m.state.Skills), func(r store.SkillRecord) bool { return ix.Has(r.Name) })
}

// offItem builds the Installed row of a skill that is off. rec is nil for a
// personal skill.
func (m Model) offItem(s off.Skill, rec *store.SkillRecord) installedSkillItem {
	item := installedSkillItem{Name: s.Name, Off: true, Health: "off", OnPaths: off.Present(m.allAgents, s.Name)}
	if rec != nil {
		item.Name, item.Managed = rec.Name, true
		copied := *rec
		item.Record = &copied
		item.Source, item.Revision, item.Hash = rec.Source, rec.Revision, rec.Hash
	}
	for _, e := range s.Entries {
		item.OffPaths = append(item.OffPaths, e.Path)
		dir := m.offDir(s.Name, e)
		if item.ReadableDir != "" || dir == "" {
			continue
		}
		item.ReadableDir = dir
		if sk, err := skills.Read(dir); err == nil {
			item.Description = strings.TrimSpace(sk.Description)
		}
	}
	return item
}

// offDir returns the folder with the files of an off entry. It is empty for a
// link to a folder that is off too, and for an entry that cannot be trusted.
func (m Model) offDir(name string, e off.Entry) string {
	if off.Refuse(m.statePath, m.allAgents, name, e) != "" {
		return ""
	}
	dir := off.Readable(m.statePath, e)
	if info, err := os.Stat(dir); err != nil || !info.IsDir() {
		return ""
	}
	return dir
}

package tui

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/zaki2993/skillparcel/internal/health"
	"github.com/zaki2993/skillparcel/internal/history"
	"github.com/zaki2993/skillparcel/internal/off"
	"github.com/zaki2993/skillparcel/internal/parcel"
)

const parcelAbout = "A parcel is a named group of skills that you turn on together."

// parcelRow is one parcel as it was at the last read of the disk.
type parcelRow struct {
	parcel.Parcel
	Status []parcel.Status // One for each skill.
	On     int
	Chars  int // The space in the skill list of Claude Code, with all skills on.
}

func (m *Model) refreshParcels() {
	var focus string
	if row, ok := m.focusedParcel(); ok {
		focus = row.Name
	}
	m.parcelRows = nil
	f, err := parcel.Load(m.statePath)
	if err == nil {
		var ix off.Index
		ix, err = off.Load(m.statePath)
		if err == nil {
			settings := filepath.Join(m.health.claudeDir, "settings.json")
			for _, p := range f.Parcels {
				row := parcelRow{Parcel: p}
				var dirs []string
				for _, name := range p.Skills {
					st := parcel.StatusOf(ix, m.allAgents, name)
					row.Status = append(row.Status, st)
					switch st {
					case parcel.On:
						row.On++
						dirs = append(dirs, off.Present(m.allAgents, name)[0])
					case parcel.Off:
						for _, e := range ix.Find(name).Entries {
							if dir := m.offDir(name, e); dir != "" {
								dirs = append(dirs, dir)
								break
							}
						}
					}
				}
				row.Chars = health.ClaudeCost(settings, dirs)
				m.parcelRows = append(m.parcelRows, row)
			}
		}
	}
	if err != nil {
		m.setStatus(sanitizeOneLine(err.Error()), statusToneErr)
	}
	m.focusParcel(focus)
}

func (m *Model) focusParcel(name string) {
	if i := slices.IndexFunc(m.parcelRows, func(r parcelRow) bool { return strings.EqualFold(r.Name, name) }); i >= 0 {
		m.parcelCursor = i
	}
	m.parcelCursor = max(0, min(m.parcelCursor, len(m.parcelRows)-1))
}

func (m Model) focusedParcel() (parcelRow, bool) {
	if m.parcelCursor < 0 || m.parcelCursor >= len(m.parcelRows) {
		return parcelRow{}, false
	}
	return m.parcelRows[m.parcelCursor], true
}

func (m Model) updateParcels(km tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	row, ok := m.focusedParcel()
	switch {
	case key.Matches(km, m.keys.Up):
		m.parcelCursor = max(0, m.parcelCursor-1)
	case key.Matches(km, m.keys.Down):
		m.parcelCursor = max(0, min(len(m.parcelRows)-1, m.parcelCursor+1))
	case key.Matches(km, m.keys.New):
		return m, m.openParcelName()
	case key.Matches(km, m.keys.Open):
		return m, m.openParcelOpen()
	case key.Matches(km, m.keys.Pack):
		if ok {
			return m, m.startPack(row)
		}
	case key.Matches(km, m.keys.Edit):
		if ok {
			m.openParcelPick(row.Name, row.Name, row.Skills)
		}
	case key.Matches(km, m.keys.Delete):
		if ok {
			m.modal = modalState{kind: modalParcelDelete, parcelName: row.Name, listChoice: 1}
		}
	case km.Code == tea.KeyEnter:
		if ok {
			m.openParcelUse(row.Name)
		}
	}
	return m, nil
}

func (m Model) parcelHints() []keyHint {
	hints := []keyHint{{"↑↓", "move", 7}, {"n", "new", 1}, {"O", "open", 2}}
	if len(m.parcelRows) > 0 {
		hints = append(hints, keyHint{"enter", "use", 0}, keyHint{"p", "pack", 3}, keyHint{"e", "edit", 4}, keyHint{"d", "delete", 5})
	}
	return hints
}

func onCount(row parcelRow) string { return fmt.Sprintf("%d of %d on", row.On, len(row.Skills)) }

func (m Model) renderParcels(width, height int) string {
	if width <= 0 || height <= 0 {
		return ""
	}
	count := len(m.parcelRows)
	meta := ""
	if count > 0 {
		meta = fmt.Sprintf("%d %s", count, pluralize(count, "parcel", "parcels"))
	}
	lines := []string{m.heading("Parcels", meta, width)}
	if height >= 7 {
		lines = append(lines, "")
	}
	bodyH := max(1, height-len(lines))
	if count == 0 {
		lines = append(lines, styledLines(m.theme.body, wrapWords(parcelAbout, min(width, maxDetailW)))...)
		lines = append(lines, styledLines(m.theme.accent, wrapWords("Press n to make one from your skills, or O to open one.", width))...)
		return fitLines(lines, height)
	}

	var body string
	switch {
	case m.width >= 84 && width >= 62:
		leftW := (width - paneGap) * 44 / 100
		body = m.joinPanes(m.renderParcelList(leftW, bodyH), m.renderParcelDetail(min(width-paneGap-leftW, maxDetailW), bodyH), leftW, bodyH)
	case bodyH <= 4:
		body = m.renderParcelList(width, bodyH)
	default:
		listH := max(1, min(count, bodyH*2/5))
		body = lipgloss.JoinVertical(lipgloss.Left, m.renderParcelList(width, listH), m.hairline(width),
			m.renderParcelDetail(width, bodyH-listH-1))
	}
	lines = append(lines, strings.Split(body, "\n")...)
	return fitLines(lines, height)
}

func (m Model) renderParcelList(width, height int) string {
	start, end := visibleWindow(m.parcelCursor, len(m.parcelRows), height)
	var rows []string
	for i := start; i < end; i++ {
		row := m.parcelRows[i]
		r := m.theme.newRow(width, i == m.parcelCursor)
		countW := min(lipgloss.Width(onCount(row)), max(0, width-r.used-8))
		r.name(sanitizeOneLine(row.Name), width-r.used-countW-2)
		r.space(2)
		r.cellRight(r.quiet(), onCount(row), countW)
		rows = append(rows, r.String())
	}
	return fitLines(rows, height)
}

func (m Model) statusMark(st parcel.Status) (mark, label string, style lipgloss.Style) {
	switch st {
	case parcel.On:
		return "✓", "on", m.theme.statusInstalled
	case parcel.Off:
		return "·", "off", m.theme.muted
	}
	return "✗", "missing", m.theme.statusWarn
}

func (m Model) renderParcelDetail(width, height int) string {
	row, ok := m.focusedParcel()
	d := m.newDetail(width, height)
	if !ok {
		return d.String()
	}
	d.add(m.theme.title.Render(truncateWidth(sanitizeOneLine(row.Name), d.w)))
	d.add(m.theme.body.Render(truncateWidth(onCount(row), d.w)))
	cost := fmt.Sprintf("Claude Code list: %s characters with all on", commas(row.Chars))
	if lipgloss.Width(cost) > d.w {
		cost = fmt.Sprintf("List: %s characters", commas(row.Chars))
	}
	d.add(m.theme.muted.Render(truncateWidth(cost, d.w)))

	nameW := 0
	for _, name := range row.Skills {
		nameW = max(nameW, lipgloss.Width(sanitizeOneLine(name)))
	}
	nameW = min(nameW, max(1, d.w-11))
	var lines []string
	for i, name := range row.Skills {
		mark, label, style := m.statusMark(row.Status[i])
		name = truncateWidth(sanitizeOneLine(name), nameW)
		lines = append(lines, style.Render(mark+" ")+m.theme.body.Render(name)+
			strings.Repeat(" ", nameW-lipgloss.Width(name)+2)+style.Render(label))
	}
	// The section takes a blank line and a label first.
	if room := d.room() - 2; room > 0 && len(lines) > room {
		hidden := len(lines) - room + 1
		lines = append(lines[:room-1], m.theme.muted.Render(fmt.Sprintf("and %d more, press e to see all", hidden)))
	}
	d.section("Skills", lines...)
	return d.String()
}

// Name dialog.

func (m *Model) openParcelName() tea.Cmd {
	if len(m.installedItems) == 0 {
		m.setStatus("No skills installed yet.", statusToneWarn)
		return nil
	}
	in := textinput.New()
	in.Placeholder = "e.g. web"
	in.CharLimit = 40
	in.Prompt = ""
	in.SetStyles(inputStyles(m.theme))
	cmd := in.Focus()
	m.modal = modalState{kind: modalParcelName, nameInput: in}
	return cmd
}

func (m Model) updateParcelName(msg tea.Msg) (tea.Model, tea.Cmd) {
	if km, ok := msg.(tea.KeyPressMsg); ok {
		switch {
		case key.Matches(km, m.keys.ForceQ):
			return m, tea.Quit
		case key.Matches(km, m.keys.Cancel):
			m.closeModal()
			return m, nil
		case km.Code == tea.KeyEnter:
			name := strings.TrimSpace(m.modal.nameInput.Value())
			f, err := parcel.Load(m.statePath)
			if err == nil {
				err = parcel.CheckName(name)
			}
			if err == nil && f.Index(name) >= 0 {
				err = errors.New("that parcel is there already")
			}
			if err != nil {
				m.modal.errMsg = sentence(err)
				return m, nil
			}
			m.openParcelPick(name, "", nil)
			return m, nil
		}
		m.modal.errMsg = ""
	}
	var cmd tea.Cmd
	m.modal.nameInput, cmd = m.modal.nameInput.Update(msg)
	return m, cmd
}

// sentence makes an error text into a sentence for the screen.
func sentence(err error) string {
	s := sanitizeOneLine(err.Error())
	if s == "" {
		return ""
	}
	return strings.ToUpper(s[:1]) + strings.TrimSuffix(s[1:], ".") + "."
}

func (m Model) parcelNameDialog() dialog {
	return dialog{maxW: 56, title: "New parcel", content: func(innerW int) []string {
		in := m.modal.nameInput
		fitTextInput(&in, max(1, innerW-3))
		lines := []string{
			m.theme.body.Render(truncateWidth("Name", innerW)),
			truncateStyledLine(m.theme.accent.Render("▌ ")+in.View(), innerW),
		}
		if m.modal.errMsg != "" {
			lines = append(lines, styledLines(m.theme.statusErr, wrapWords(m.modal.errMsg, innerW))...)
		}
		return lines
	}}
}

// Checklist dialog.

type pickRow struct {
	name string
	tag  string // "off", "missing", or empty.
	on   bool
}

// openParcelPick shows all skills. The skills of the parcel have a check, also
// when they are missing.
func (m *Model) openParcelPick(name, old string, members []string) {
	in := func(skill string) bool {
		return slices.ContainsFunc(members, func(n string) bool { return strings.EqualFold(n, skill) })
	}
	var picks []pickRow
	seen := map[string]bool{}
	for _, item := range m.installedItems {
		tag := ""
		if item.Off {
			tag = "off"
		} else if len(off.Present(m.allAgents, item.Name)) == 0 {
			tag = "missing"
		}
		seen[strings.ToLower(item.Name)] = true
		picks = append(picks, pickRow{name: item.Name, tag: tag, on: in(item.Name)})
	}
	for _, skill := range members {
		if !seen[strings.ToLower(skill)] {
			picks = append(picks, pickRow{name: skill, tag: "missing", on: true})
		}
	}
	slices.SortFunc(picks, func(a, b pickRow) int { return strings.Compare(strings.ToLower(a.name), strings.ToLower(b.name)) })
	m.modal = modalState{kind: modalParcelPick, parcelName: name, parcelOld: old, picks: picks}
}

// shownPicks returns the indices of the rows that match the filter.
func (m Model) shownPicks() []int {
	var out []int
	for i, p := range m.modal.picks {
		if strings.Contains(strings.ToLower(p.name), strings.ToLower(m.modal.filter)) {
			out = append(out, i)
		}
	}
	return out
}

func (m Model) parcelPickDialog() dialog {
	count := 0
	for _, p := range m.modal.picks {
		if p.on {
			count++
		}
	}
	title := fmt.Sprintf("Skills in %s: %d", sanitizeOneLine(m.modal.parcelName), count)
	if m.modal.filtering || m.modal.filter != "" {
		title = "Filter: " + m.modal.filter
		if m.modal.filtering {
			title += "▏"
		}
	}
	return dialog{maxW: 62, title: title, buttons: []string{"Save", "Cancel"},
		choice: m.modal.listChoice, scroll: m.modal.listScroll, content: func(innerW int) []string {
			var out []string
			for at, i := range m.shownPicks() {
				p := m.modal.picks[i]
				r := m.theme.newRow(innerW, at == m.modal.pickCursor)
				r.checkbox(p.on)
				tagW := lipgloss.Width(p.tag)
				r.name(sanitizeOneLine(p.name), max(1, innerW-r.used-tagW-1))
				r.space(1)
				r.cell(r.quiet(), p.tag, tagW)
				out = append(out, r.String())
			}
			if len(out) == 0 {
				out = append(out, m.theme.muted.Render(truncateWidth("No skill matches.", innerW)))
			}
			return out
		}}
}

func (m *Model) movePick(delta int) {
	n := len(m.shownPicks())
	m.modal.pickCursor = max(0, min(n-1, m.modal.pickCursor+delta))
	width, height := m.panelContentSize()
	d := m.parcelPickDialog()
	l := d.layout(width, height)
	win := l.contentH
	if win >= 3 {
		win-- // the scroll position line
	}
	win = max(1, win)
	if m.modal.pickCursor < m.modal.listScroll {
		m.modal.listScroll = m.modal.pickCursor
	} else if m.modal.pickCursor >= m.modal.listScroll+win {
		m.modal.listScroll = m.modal.pickCursor - win + 1
	}
	m.modal.listScroll = min(m.modal.listScroll, m.currentModalMaxScroll())
}

func (m Model) updateParcelPick(msg tea.Msg) (tea.Model, tea.Cmd) {
	km, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return m, nil
	}
	if key.Matches(km, m.keys.ForceQ) {
		return m, tea.Quit
	}
	setFilter := func(s string) {
		m.modal.filter, m.modal.pickCursor, m.modal.listScroll = s, 0, 0
	}
	if m.modal.filtering {
		switch {
		case km.Code == tea.KeyEnter:
			m.modal.filtering = false
		case km.Code == tea.KeyEscape:
			m.modal.filtering = false
			setFilter("")
		case km.Code == tea.KeyBackspace:
			if r := []rune(m.modal.filter); len(r) > 0 {
				setFilter(string(r[:len(r)-1]))
			}
		case km.Code == tea.KeyUp:
			m.movePick(-1)
		case km.Code == tea.KeyDown:
			m.movePick(1)
		case km.Text != "" && km.Text != " ":
			setFilter(m.modal.filter + km.Text)
		}
		return m, nil
	}
	switch {
	case key.Matches(km, m.keys.Cancel):
		if m.modal.filter != "" {
			setFilter("")
		} else {
			m.closeModal()
		}
	case key.Matches(km, m.keys.Search):
		m.modal.filtering = true
	case key.Matches(km, m.keys.Up):
		m.movePick(-1)
	case key.Matches(km, m.keys.Down):
		m.movePick(1)
	case key.Matches(km, m.keys.PgUp):
		m.movePick(-8)
	case key.Matches(km, m.keys.PgDown):
		m.movePick(8)
	case key.Matches(km, m.keys.Left), key.Matches(km, m.keys.Right), key.Matches(km, m.keys.NextTab), key.Matches(km, m.keys.PrevTab):
		m.modal.listChoice = 1 - m.modal.listChoice
	case key.Matches(km, m.keys.Toggle):
		if shown := m.shownPicks(); m.modal.pickCursor < len(shown) {
			m.modal.picks = slices.Clone(m.modal.picks)
			p := &m.modal.picks[shown[m.modal.pickCursor]]
			p.on = !p.on
		}
	case km.Code == tea.KeyEnter:
		if m.modal.listChoice == 1 {
			m.closeModal()
		} else {
			m.saveParcel()
		}
	}
	return m, nil
}

func (m *Model) saveParcel() {
	p := parcel.Parcel{Name: m.modal.parcelName}
	for _, row := range m.modal.picks {
		if row.on {
			p.Skills = append(p.Skills, row.name)
		}
	}
	if len(p.Skills) == 0 {
		m.setStatus("Select one skill or more.", statusToneWarn)
		return
	}
	f, err := parcel.Load(m.statePath)
	if err == nil {
		err = f.Put(m.modal.parcelOld, p)
	}
	if err == nil {
		err = parcel.Save(m.statePath, f)
	}
	m.closeModal()
	m.refreshParcels()
	if err != nil {
		m.setStatus(sentence(err), statusToneErr)
		return
	}
	m.focusParcel(p.Name)
	m.setStatus(fmt.Sprintf("Saved parcel %s. Press enter to use it.", sanitizeOneLine(p.Name)), statusToneOk)
}

// Dialogs with a list and two buttons: use, delete, and the two Health fixes.

func (m *Model) openParcelUse(name string) {
	f, err := parcel.Load(m.statePath)
	var ix off.Index
	if err == nil {
		ix, err = off.Load(m.statePath)
	}
	if err != nil {
		m.setStatus(sentence(err), statusToneErr)
		return
	}
	i := f.Index(name)
	if i < 0 {
		m.refreshParcels()
		m.setStatus(fmt.Sprintf("Parcel %s is not there now.", sanitizeOneLine(name)), statusToneWarn)
		return
	}
	turnOff, turnOn := f.Plan(i, ix, m.allAgents)
	if len(turnOff)+len(turnOn) == 0 {
		m.setStatus(fmt.Sprintf("Nothing changes for %s.", sanitizeOneLine(name)), statusToneMuted)
		return
	}
	m.modal = modalState{kind: modalParcelUse, parcelName: name, turnOff: turnOff, turnOn: turnOn}
}

// openUnlinkDialog lists the broken links that are directly in a skills folder.
// Undo can make only those again.
func (m *Model) openUnlinkDialog(issue health.Issue) {
	var paths []string
	for _, p := range m.fixablePaths(issue) {
		if _, err := os.Readlink(p); err != nil {
			continue
		}
		if _, err := os.Stat(p); errors.Is(err, fs.ErrNotExist) {
			paths = append(paths, p)
		}
	}
	if len(paths) == 0 {
		m.setStatus("Skillparcel cannot remove this link. Remove it yourself.", statusToneWarn)
		return
	}
	m.modal = modalState{kind: modalUnlink, paths: paths, listChoice: 1}
}

func (m *Model) openOffUnusedDialog(issue health.Issue) {
	var names []string
	for _, p := range m.fixablePaths(issue) {
		if name := filepath.Base(p); !slices.Contains(names, name) && len(off.Present(m.allAgents, name)) > 0 {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		m.setStatus("These skills are not in an agent folder now.", statusToneWarn)
		return
	}
	slices.Sort(names)
	m.modal = modalState{kind: modalOffUnused, turnOff: names, listChoice: 1}
}

func (m Model) listDialog() dialog {
	d := dialog{maxW: 64, choice: m.modal.listChoice, scroll: m.modal.listScroll}
	var content func(innerW int) []string
	wrapped := func(text string, innerW int) []string { return styledLines(m.theme.body, wrapWords(text, innerW)) }
	switch m.modal.kind {
	case modalParcelUse:
		d.title, d.buttons = fmt.Sprintf("Use %s?", sanitizeOneLine(m.modal.parcelName)), []string{"Use", "Cancel"}
		content = func(innerW int) []string {
			var out []string
			for _, group := range []struct {
				label string
				names []string
			}{{"Turns on", m.modal.turnOn}, {"Turns off", m.modal.turnOff}} {
				if len(out) > 0 {
					out = append(out, "")
				}
				out = append(out, m.theme.sectionLabel.Render(truncateWidth(fmt.Sprintf("%s (%d)", group.label, len(group.names)), innerW)))
				list := "nothing"
				if len(group.names) > 0 {
					list = sanitizeOneLine(strings.Join(group.names, ", "))
				}
				out = append(out, styledLines(m.theme.body, wrapWordsHard(list, innerW))...)
			}
			return out
		}
	case modalParcelDelete:
		d.title, d.buttons = fmt.Sprintf("Delete parcel %s?", sanitizeOneLine(m.modal.parcelName)), []string{"Delete", "Cancel"}
		content = func(innerW int) []string { return wrapped("The skills stay. Only the group goes away.", innerW) }
	case modalUnlink:
		n := len(m.modal.paths)
		d.title, d.buttons = fmt.Sprintf("Remove %d broken %s?", n, pluralize(n, "link", "links")), []string{"Remove", "Cancel"}
		content = func(innerW int) []string {
			var out []string
			for _, p := range m.modal.paths {
				out = append(out, styledLines(m.theme.body, wrapPath(sanitizeOneLine(shortPath(m.home, p)), innerW))...)
			}
			return out
		}
	case modalOffUnused:
		n := len(m.modal.turnOff)
		d.title, d.buttons = fmt.Sprintf("Turn off %d %s?", n, pluralize(n, "skill", "skills")), []string{"Turn off", "Cancel"}
		content = func(innerW int) []string {
			return styledLines(m.theme.body, wrapWordsHard(sanitizeOneLine(strings.Join(m.modal.turnOff, ", ")), innerW))
		}
	}
	d.content = content
	return d
}

func (m Model) updateListModal(msg tea.Msg) (tea.Model, tea.Cmd) {
	km, ok := msg.(tea.KeyPressMsg)
	if !ok {
		return m, nil
	}
	switch {
	case key.Matches(km, m.keys.ForceQ):
		return m, tea.Quit
	case key.Matches(km, m.keys.Cancel):
		m.closeModal()
		m.setStatus("Nothing changed.", statusToneMuted)
	case key.Matches(km, m.keys.Left), key.Matches(km, m.keys.Right), key.Matches(km, m.keys.NextTab), key.Matches(km, m.keys.PrevTab):
		m.modal.listChoice = 1 - m.modal.listChoice
	case key.Matches(km, m.keys.Up):
		m.scrollModal(&m.modal.listScroll, -1)
	case key.Matches(km, m.keys.Down):
		m.scrollModal(&m.modal.listScroll, 1)
	case key.Matches(km, m.keys.PgUp):
		m.scrollModal(&m.modal.listScroll, -5)
	case key.Matches(km, m.keys.PgDown):
		m.scrollModal(&m.modal.listScroll, 5)
	case km.Code == tea.KeyEnter:
		if m.modal.listChoice == 1 {
			m.closeModal()
			m.setStatus("Nothing changed.", statusToneMuted)
			return m, nil
		}
		m.confirmList()
	}
	return m, nil
}

func (m *Model) confirmList() {
	d := m.modal
	m.closeModal()
	switch d.kind {
	case modalParcelUse:
		res := m.switchSkills("Use "+d.parcelName, d.turnOff, d.turnOn)
		m.setSwitched(res, withUndoHint(fmt.Sprintf("%s: %d on, %d off.",
			sanitizeOneLine(d.parcelName), len(res.On), len(res.Off)), res.Saved), true)
	case modalParcelDelete:
		f, err := parcel.Load(m.statePath)
		if err == nil {
			if i := f.Index(d.parcelName); i >= 0 {
				f.Parcels = slices.Delete(f.Parcels, i, i+1)
				err = parcel.Save(m.statePath, f)
			}
		}
		m.refreshParcels()
		if err != nil {
			m.setStatus(sentence(err), statusToneErr)
			return
		}
		m.setStatus(fmt.Sprintf("Deleted parcel %s.", sanitizeOneLine(d.parcelName)), statusToneOk)
	case modalParcelPack:
		m.writePack(d)
	case modalUnlink:
		removed, problems, saved, err := history.Unlink(m.statePath, d.paths)
		m.refreshInstalledCache()
		m.refreshInstalledTab()
		m.setSwitched(history.SwitchResult{Problems: problems, Err: err, Saved: saved},
			withUndoHint(fmt.Sprintf("Removed %d broken %s.", len(removed), pluralize(len(removed), "link", "links")), saved), true)
	case modalOffUnused:
		res := m.switchSkills(fmt.Sprintf("Turn off %d %s", len(d.turnOff), pluralize(len(d.turnOff), "skill", "skills")), d.turnOff, nil)
		m.setSwitched(res, withUndoHint(fmt.Sprintf("Turned off %d %s.", len(res.Off), pluralize(len(res.Off), "skill", "skills")), res.Saved), true)
	}
}

func withUndoHint(msg string, saved bool) string {
	if saved {
		msg += " " + undoHint
	}
	return msg
}

// healthFix adds the key that does the fix. The doctor command has no keys, so
// the text of the issue does not name one.
func (m Model) healthFix(issue health.Issue) string {
	if len(m.fixablePaths(issue)) == 0 {
		return issue.Fix
	}
	switch issue.Kind {
	case health.KindBrokenLink:
		return "Press enter to remove the links, or put the folders back."
	case health.KindUnused:
		return "Press enter to turn them off, or remove the ones that you no longer need."
	}
	return issue.Fix
}

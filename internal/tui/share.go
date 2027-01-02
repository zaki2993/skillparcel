package tui

// Pack writes the file of a parcel. Open installs the skills of such a file.

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"charm.land/bubbles/v2/key"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"

	"github.com/zaki2993/skillparcel/internal/off"
	"github.com/zaki2993/skillparcel/internal/parcel"
	"github.com/zaki2993/skillparcel/internal/store"
)

type packedMsg struct {
	seq    int
	file   string
	exists bool
	shared parcel.Shared
	left   []parcel.LeftOut
	err    error
}

// openedParcel is the parcel file behind an install preview. The prepare
// command fills it before it sends its result.
type openedParcel struct {
	shared parcel.Shared
	notes  []string // Skills that the preview cannot show.
}

func (m *Model) startPack(row parcelRow) tea.Cmd {
	m.packSeq++
	seq, statePath, all := m.packSeq, m.statePath, m.allAgents
	return func() tea.Msg {
		msg := packedMsg{seq: seq}
		msg.shared, msg.left, msg.err = parcel.Pack(statePath, all, row.Name, row.Skills)
		if msg.err == nil {
			msg.file, msg.err = filepath.Abs(parcel.FileName(row.Name))
		}
		if msg.err == nil {
			_, err := os.Lstat(msg.file)
			msg.exists = err == nil
		}
		return msg
	}
}

func (m Model) updatePacked(msg packedMsg) (tea.Model, tea.Cmd) {
	if msg.seq != m.packSeq || m.tab != TabParcels || m.modal.kind != modalNone {
		return m, nil
	}
	switch {
	case msg.err != nil:
		m.setStatus(sentence(msg.err), statusToneErr)
	case len(msg.shared.Skills) == 0:
		text := "Nothing to pack."
		if len(msg.left) > 0 {
			text += fmt.Sprintf(" %s: %s.", sanitizeOneLine(msg.left[0].Name), msg.left[0].Reason)
		}
		if n := len(msg.left) - 1; n > 0 {
			text += fmt.Sprintf(" %d more left out.", n)
		}
		m.setStatus(text, statusToneWarn)
	default:
		m.modal = modalState{kind: modalParcelPack, shared: msg.shared, left: msg.left, packFile: msg.file, packExists: msg.exists}
		if msg.exists {
			m.modal.listChoice = 1
		}
	}
	return m, nil
}

func (m Model) packDialog() dialog {
	action := "Pack"
	if m.modal.packExists {
		action = "Replace"
	}
	return dialog{maxW: 64, title: fmt.Sprintf("Pack %s?", sanitizeOneLine(m.modal.shared.Name)),
		buttons: []string{action, "Cancel"}, choice: m.modal.listChoice, scroll: m.modal.listScroll,
		content: func(innerW int) []string {
			n := len(m.modal.shared.Skills)
			out := styledLines(m.theme.body, wrapPath(sanitizeOneLine(shortPath(m.home, m.modal.packFile)), innerW))
			out = append(out, styledLines(m.theme.muted, wrapWords(
				fmt.Sprintf("%d %s in the file.", n, pluralize(n, "skill", "skills")), innerW))...)
			if m.modal.packExists {
				out = append(out, styledLines(m.theme.statusWarn, wrapWords("This file is there already.", innerW))...)
			}
			if len(m.modal.left) > 0 {
				out = append(out, "", m.theme.sectionLabel.Render(truncateWidth(fmt.Sprintf("Left out (%d)", len(m.modal.left)), innerW)))
				for _, l := range m.modal.left {
					out = append(out, styledLines(m.theme.body, wrapWordsHard(sanitizeOneLine(l.Name)+": "+l.Reason, innerW))...)
				}
			}
			return out
		}}
}

func (m *Model) writePack(d modalState) {
	if err := d.shared.WriteFile(d.packFile); err != nil {
		m.setStatus(sentence(err), statusToneErr)
		return
	}
	m.setStatus(fmt.Sprintf("Wrote %s.", sanitizeOneLine(shortPath(m.home, d.packFile))), statusToneOk)
}

// Open dialog.

func (m *Model) openParcelOpen() tea.Cmd {
	if len(m.savedAgents) == 0 {
		m.setStatus("No agents selected. Press 3 to choose agents first.", statusToneWarn)
		return nil
	}
	in := textinput.New()
	in.Placeholder = "file or owner/repo"
	in.CharLimit = 512
	in.Prompt = ""
	in.SetStyles(inputStyles(m.theme))
	cmd := in.Focus()
	m.modal = modalState{kind: modalParcelOpen, nameInput: in}
	return cmd
}

func (m Model) updateParcelOpen(msg tea.Msg) (tea.Model, tea.Cmd) {
	if km, ok := msg.(tea.KeyPressMsg); ok {
		switch {
		case key.Matches(km, m.keys.ForceQ):
			return m, tea.Quit
		case key.Matches(km, m.keys.Cancel):
			m.closeModal()
			return m, nil
		case km.Code == tea.KeyEnter:
			arg := strings.TrimSpace(m.modal.nameInput.Value())
			if arg == "" {
				m.modal.errMsg = "Give a parcel file or OWNER/REPO."
				return m, nil
			}
			if rest, ok := strings.CutPrefix(arg, "~/"); ok {
				arg = filepath.Join(m.home, rest)
			}
			return m, m.startOpen(arg)
		}
		m.modal.errMsg = ""
	}
	var cmd tea.Cmd
	m.modal.nameInput, cmd = m.modal.nameInput.Update(msg)
	return m, cmd
}

func (m Model) parcelOpenDialog() dialog {
	return dialog{maxW: 64, title: "Open a parcel", content: func(innerW int) []string {
		in := m.modal.nameInput
		fitTextInput(&in, max(1, innerW-3))
		lines := []string{
			m.theme.body.Render(truncateWidth("File or OWNER/REPO", innerW)),
			truncateStyledLine(m.theme.accent.Render("▌ ")+in.View(), innerW),
		}
		if m.modal.errMsg != "" {
			lines = append(lines, styledLines(m.theme.statusErr, wrapWords(m.modal.errMsg, innerW))...)
		}
		return lines
	}}
}

// startOpen reads and downloads the parcel, then shows the install preview.
func (m *Model) startOpen(arg string) tea.Cmd {
	opened := &openedParcel{}
	statePath, selected := m.statePath, m.configuredAgents()
	if len(selected) == 0 {
		selected = m.allAgents
	}
	cmd := m.startPrepare(parcel.FetchTimeout, nil, "", func(ctx context.Context) ([]PreparedSkill, []string, error) {
		shared, err := parcel.ReadShared(ctx, arg)
		if err != nil {
			return nil, nil, err
		}
		opened.shared = shared
		fetched, err := parcel.Fetch(ctx, shared, nil)
		if err != nil {
			return nil, nil, err
		}
		state, err := store.LoadState(statePath)
		if err != nil {
			return nil, nil, err
		}
		ix, err := off.Load(statePath)
		if err != nil {
			return nil, nil, err
		}
		var prepared []PreparedSkill
		for _, f := range fetched {
			if f.Err != nil {
				opened.notes = append(opened.notes, fmt.Sprintf("! %s: %s", f.Entry.Name, sanitizeOneLine(f.Err.Error())))
				continue
			}
			prepared = append(prepared, PreparedSkill{
				Item:        DiscoverItem{Name: f.Entry.Name, Repo: f.Repo.String(), Path: f.Path},
				Skill:       f.Skill,
				ShortSHA:    shortSHA(f.SHA),
				MissingDeps: f.Missing,
				Keep:        parcel.Keep(ix, selected, state, f.Entry),
			})
		}
		if len(prepared) == 0 {
			return nil, nil, errors.New(strings.TrimPrefix(opened.notes[0], "! "))
		}
		return prepared, nil, nil
	})
	m.modal.opened = opened
	return cmd
}

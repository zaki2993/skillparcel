package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/zaki2993/skillparcel/internal/history"
	"github.com/zaki2993/skillparcel/internal/skills"
	"github.com/zaki2993/skillparcel/internal/store"
)

// undoNewest presses z and confirms. want is the title of the undone change.
func undoNewest(t *testing.T, m Model, want string) Model {
	t.Helper()
	m, _ = updateModel(m, keyPress('z', "z", 0))
	if m.modal.kind != modalUndoConfirm || m.modal.undoPlan.Entry.Title != want {
		t.Fatalf("kind %v, title %q, status %q", m.modal.kind, m.modal.undoPlan.Entry.Title, m.status)
	}
	m.modal.undoChoice = 0
	m, _ = updateModel(m, keyPress(tea.KeyEnter, "", 0))
	if m.modal.kind != modalNone || m.status != "✓ Undone: "+want+"." {
		t.Fatalf("kind %v, status %q", m.modal.kind, m.status)
	}
	return m
}

func TestUndoKeyAfterInstallAndRemove(t *testing.T) {
	home, cfgPath, statePath, cacheDir, all, dets, lookPath := newInstallTestEnv(t, []string{"codex"})
	m := NewModel(Options{
		Home: home, ConfigPath: cfgPath, StatePath: statePath, CacheDir: cacheDir,
		Config: store.Config{Agents: []string{"codex"}}, ConfigFound: true,
		AllAgents: all, Detections: dets, LookPath: lookPath,
		ActiveAgents: []string{"Codex"}, InitialTab: TabInstalled,
	})
	m, _ = updateModel(m, tea.WindowSizeMsg{Width: 80, Height: 30})
	z := keyPress('z', "z", 0)
	enter := keyPress(tea.KeyEnter, "", 0)

	m, _ = updateModel(m, z)
	if m.modal.kind != modalNone || m.status != "Nothing to undo." {
		t.Fatalf("empty history: kind %v, status %q", m.modal.kind, m.status)
	}

	s := makeTempSkill(t, "demo", "demo", "Demo.", nil)
	dest := filepath.Join(home, ".agents", "skills", "demo")
	m.modal = modalState{kind: modalInstallPreview, installEntries: []installPreviewEntry{{
		Selected: true,
		Prepared: PreparedSkill{Skill: s},
		Targets:  []installPreviewTarget{{Folder: filepath.Dir(dest), Agents: all[:1]}},
	}}}
	m.confirmInstall()
	if _, err := os.Stat(dest); err != nil {
		t.Fatalf("install: %v (%s)", err, m.status)
	}

	m, _ = updateModel(m, z)
	if m.modal.kind != modalUndoConfirm || m.modal.undoChoice != 1 {
		t.Fatalf("after install: kind %v, choice %d", m.modal.kind, m.modal.undoChoice)
	}
	view := m.View().Content
	if !strings.Contains(view, "Undo: Install demo?") || !strings.Contains(view, "delete") {
		t.Fatalf("dialog:\n%s", view)
	}
	m, _ = updateModel(m, enter) // The default is Cancel.
	if _, err := os.Stat(dest); err != nil || m.status != "Undo canceled." {
		t.Fatalf("cancel: %v, %q", err, m.status)
	}

	m.startRemoveFocused()
	m.confirmRemove()
	if _, err := os.Lstat(dest); !os.IsNotExist(err) {
		t.Fatalf("remove: %v (%s)", err, m.status)
	}
	if !strings.HasSuffix(m.status, undoHint) || len(m.installedItems) != 0 {
		t.Fatalf("status %q, items %d", m.status, len(m.installedItems))
	}

	// z also works when the list is empty, and Undo is the default here.
	m, _ = updateModel(m, z)
	if m.modal.kind != modalUndoConfirm || m.modal.undoChoice != 0 {
		t.Fatalf("after remove: kind %v, choice %d", m.modal.kind, m.modal.undoChoice)
	}
	m, _ = updateModel(m, enter)
	if st, err := skills.Compare(dest, s.Hash); err != nil || st != skills.Same {
		t.Fatalf("restore: %v %v (%s)", st, err, m.status)
	}
	if len(m.state.Skills) != 1 || m.status != "✓ Undone: Remove demo." {
		t.Fatalf("state %+v, status %q", m.state.Skills, m.status)
	}
	if got := history.List(statePath); len(got) != 1 {
		t.Fatalf("entries = %d, want 1", len(got))
	}
}

func TestUndoForgetsAChangeItCannotUndo(t *testing.T) {
	home, cfgPath, statePath, cacheDir, all, dets, lookPath := newInstallTestEnv(t, []string{"codex"})
	m := NewModel(Options{
		Home: home, ConfigPath: cfgPath, StatePath: statePath, CacheDir: cacheDir,
		Config: store.Config{Agents: []string{"codex"}}, ConfigFound: true,
		AllAgents: all, Detections: dets, LookPath: lookPath,
		ActiveAgents: []string{"Codex"}, InitialTab: TabInstalled,
	})
	m, _ = updateModel(m, tea.WindowSizeMsg{Width: 80, Height: 30})
	dest := filepath.Join(home, ".agents", "skills", "demo")
	m.modal = modalState{kind: modalInstallPreview, installEntries: []installPreviewEntry{{
		Selected: true,
		Prepared: PreparedSkill{Skill: makeTempSkill(t, "demo", "demo", "Demo.", nil)},
		Targets:  []installPreviewTarget{{Folder: filepath.Dir(dest), Agents: all[:1]}},
	}}}
	m.confirmInstall()
	note := filepath.Join(dest, "mine.txt")
	if err := os.WriteFile(note, []byte("my edit"), 0o644); err != nil {
		t.Fatal(err)
	}

	m, _ = updateModel(m, keyPress('z', "z", 0))
	view := m.View().Content
	if m.modal.undoChoice != 1 || !strings.Contains(view, "Forget") || !strings.Contains(view, "can be undone now") {
		t.Fatalf("choice %d, dialog:\n%s", m.modal.undoChoice, view)
	}
	m.modal.undoChoice = 0
	m, _ = updateModel(m, keyPress(tea.KeyEnter, "", 0))
	if _, err := os.Stat(note); err != nil || len(m.state.Skills) != 1 || len(history.List(statePath)) != 0 {
		t.Fatalf("after Forget: %v, %+v, %q", err, m.state.Skills, m.status)
	}
}

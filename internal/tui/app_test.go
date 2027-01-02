package tui

import (
	"bytes"
	"errors"
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

func keyPress(code rune, text string, mod tea.KeyMod) tea.KeyPressMsg {
	return tea.KeyPressMsg{Code: code, Text: text, Mod: mod}
}

func updateModel(m Model, msg tea.Msg) (Model, tea.Cmd) {
	next, cmd := m.Update(msg)
	return next.(Model), cmd
}

func TestInitialTabAndNormalization(t *testing.T) {
	m := NewModel(Options{InitialTab: TabAgents, ActiveAgents: []string{"Codex"}})
	if m.tab != TabAgents {
		t.Fatalf("initial tab = %v, want %v", m.tab, TabAgents)
	}
	if !m.View().AltScreen {
		t.Fatal("View().AltScreen = false, want true")
	}

	invalid := NewModel(Options{InitialTab: Tab(99)})
	if invalid.tab != TabDiscover {
		t.Fatalf("invalid initial tab = %v, want %v", invalid.tab, TabDiscover)
	}
}

func TestTabJumpsAndCycling(t *testing.T) {
	m := NewModel(Options{InitialTab: TabDiscover})

	// Number key jumps.
	m, _ = updateModel(m, keyPress('2', "2", 0))
	if m.tab != TabInstalled {
		t.Fatalf("after '2', tab = %v, want %v", m.tab, TabInstalled)
	}
	m, _ = updateModel(m, keyPress('3', "3", 0))
	if m.tab != TabAgents {
		t.Fatalf("after '3', tab = %v, want %v", m.tab, TabAgents)
	}
	m, _ = updateModel(m, keyPress('1', "1", 0))
	if m.tab != TabDiscover {
		t.Fatalf("after '1', tab = %v, want %v", m.tab, TabDiscover)
	}

	// Tab forward wraps from Health back to Discover.
	m, _ = updateModel(m, keyPress(tea.KeyTab, "", 0))
	if m.tab != TabInstalled {
		t.Fatalf("after Tab 1, tab = %v, want %v", m.tab, TabInstalled)
	}
	m, _ = updateModel(m, keyPress(tea.KeyTab, "", 0))
	if m.tab != TabAgents {
		t.Fatalf("after Tab 2, tab = %v, want %v", m.tab, TabAgents)
	}
	m, _ = updateModel(m, keyPress(tea.KeyTab, "", 0))
	if m.tab != TabHealth {
		t.Fatalf("after Tab 3, tab = %v, want %v", m.tab, TabHealth)
	}
	m, _ = updateModel(m, keyPress(tea.KeyTab, "", 0))
	if m.tab != TabParcels {
		t.Fatalf("after Tab 4, tab = %v, want %v", m.tab, TabParcels)
	}
	m, _ = updateModel(m, keyPress(tea.KeyTab, "", 0))
	if m.tab != TabDiscover {
		t.Fatalf("after Tab 3, tab = %v, want %v", m.tab, TabDiscover)
	}

	// Shift+Tab backward wraps from Discover to Parcels.
	m, _ = updateModel(m, keyPress(tea.KeyTab, "", tea.ModShift))
	if m.tab != TabParcels {
		t.Fatalf("after Shift+Tab 0, tab = %v, want %v", m.tab, TabParcels)
	}
	m, _ = updateModel(m, keyPress(tea.KeyTab, "", tea.ModShift))
	if m.tab != TabHealth {
		t.Fatalf("after Shift+Tab to Health, tab = %v, want %v", m.tab, TabHealth)
	}
	m, _ = updateModel(m, keyPress(tea.KeyTab, "", tea.ModShift))
	if m.tab != TabAgents {
		t.Fatalf("after Shift+Tab 1, tab = %v, want %v", m.tab, TabAgents)
	}
	m, _ = updateModel(m, keyPress(tea.KeyTab, "", tea.ModShift))
	if m.tab != TabInstalled {
		t.Fatalf("after Shift+Tab 2, tab = %v, want %v", m.tab, TabInstalled)
	}
	m, _ = updateModel(m, keyPress(tea.KeyTab, "", tea.ModShift))
	if m.tab != TabDiscover {
		t.Fatalf("after Shift+Tab 3, tab = %v, want %v", m.tab, TabDiscover)
	}
}

func TestQuitBindings(t *testing.T) {
	tests := []struct {
		name string
		msg  tea.KeyPressMsg
	}{
		{"q", keyPress('q', "q", 0)},
		{"ctrl+c", keyPress('c', "", tea.ModCtrl)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			m := NewModel(Options{})
			_, cmd := updateModel(m, tt.msg)
			if cmd == nil {
				t.Fatalf("%s returned nil cmd, want tea.Quit", tt.name)
			}
			if _, ok := cmd().(tea.QuitMsg); !ok {
				t.Fatalf("%s returned %T, want tea.QuitMsg", tt.name, cmd())
			}
		})
	}
}

func TestResizeBoundsAndContent(t *testing.T) {
	sizes := []struct {
		width  int
		height int
	}{
		{40, 12},
		{80, 24},
		{140, 40},
	}

	for _, sz := range sizes {
		for _, tab := range []Tab{TabDiscover, TabInstalled, TabAgents} {
			m := NewModel(Options{
				InitialTab:   tab,
				ActiveAgents: []string{"Codex", "Claude Code", "OpenCode"},
			})
			m, _ = updateModel(m, tea.WindowSizeMsg{Width: sz.width, Height: sz.height})
			view := m.View()
			if !view.AltScreen {
				t.Fatalf("size %dx%d tab %s: AltScreen = false, want true", sz.width, sz.height, tab.Title())
			}

			lines := strings.Split(view.Content, "\n")
			if len(lines) > sz.height {
				t.Errorf("size %dx%d tab %s: got %d lines, want <= %d", sz.width, sz.height, tab.Title(), len(lines), sz.height)
			}
			for i, line := range lines {
				if got := lipgloss.Width(line); got > sz.width {
					t.Errorf("size %dx%d tab %s line %d: width = %d, want <= %d", sz.width, sz.height, tab.Title(), i+1, got, sz.width)
				}
			}
			if !strings.Contains(view.Content, tab.Title()) {
				t.Errorf("size %dx%d tab %s: view missing tab title", sz.width, sz.height, tab.Title())
			}
		}
	}
}

func TestTinyResizeDoesNotPanic(t *testing.T) {
	for _, sz := range []struct{ w, h int }{{1, 1}, {10, 2}, {20, 4}} {
		m := NewModel(Options{ActiveAgents: []string{"Codex"}})
		m, _ = updateModel(m, tea.WindowSizeMsg{Width: sz.w, Height: sz.h})
		view := m.View()
		lines := strings.Split(view.Content, "\n")
		if len(lines) > sz.h {
			t.Errorf("size %dx%d: got %d lines, want <= %d", sz.w, sz.h, len(lines), sz.h)
		}
		for i, line := range lines {
			if got := lipgloss.Width(line); got > sz.w {
				t.Errorf("size %dx%d line %d: width = %d, want <= %d", sz.w, sz.h, i+1, got, sz.w)
			}
		}
	}
}

func TestActiveAgentsPill(t *testing.T) {
	empty := NewModel(Options{})
	empty, _ = updateModel(empty, tea.WindowSizeMsg{Width: 100, Height: 24})
	if !strings.Contains(empty.View().Content, "No agents set") {
		t.Error("empty agents view missing 'No agents set'")
	}

	configured := NewModel(Options{ActiveAgents: []string{"Codex", "Pi"}})
	configured, _ = updateModel(configured, tea.WindowSizeMsg{Width: 100, Height: 24})
	if !strings.Contains(configured.View().Content, "Codex, Pi") {
		t.Error("configured agents view missing 'Codex, Pi'")
	}
}

func TestRunExitsOnQuitKey(t *testing.T) {
	in := bytes.NewBufferString("q")
	var out bytes.Buffer
	if err := Run(Options{In: in, Out: &out}); err != nil {
		t.Fatalf("Run returned error: %v", err)
	}
}

func TestNormalizeRunError(t *testing.T) {
	if err := normalizeRunError(nil); err != nil {
		t.Fatalf("normalizeRunError(nil) = %v, want nil", err)
	}
	if err := normalizeRunError(tea.ErrInterrupted); err != nil {
		t.Fatalf("normalizeRunError(tea.ErrInterrupted) = %v, want nil", err)
	}
	wrapped := fmt.Errorf("program stopped: %w", tea.ErrInterrupted)
	if err := normalizeRunError(wrapped); err != nil {
		t.Fatalf("normalizeRunError(wrapped) = %v, want nil", err)
	}
	sentinel := errors.New("terminal failed")
	if err := normalizeRunError(sentinel); !errors.Is(err, sentinel) {
		t.Fatalf("normalizeRunError(sentinel) = %v, want %v", err, sentinel)
	}
}

package tui

import (
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/zaki2993/skillparcel/internal/agents"
	"github.com/zaki2993/skillparcel/internal/store"
)

func testEnv(t *testing.T) (home, cfgPath, statePath string, all []agents.Agent, dets []agents.Detection, lookPath func(string) (string, error)) {
	t.Helper()
	home = t.TempDir()
	cfgPath = filepath.Join(home, "config", "skillparcel", "config.json")
	statePath = filepath.Join(home, "config", "skillparcel", "state.json")
	noEnv := func(string) string { return "" }
	all = agents.All(home, noEnv, nil)
	lookPath = func(cmd string) (string, error) {
		switch cmd {
		case "codex":
			return "/usr/bin/codex", nil
		case "claude":
			return "/usr/bin/claude", nil
		default:
			return "", &exec.Error{Name: cmd, Err: exec.ErrNotFound}
		}
	}
	dets = agents.Detect(all, lookPath)
	return home, cfgPath, statePath, all, dets, lookPath
}

func typeText(m Model, s string) Model {
	for _, r := range s {
		m, _ = updateModel(m, keyPress(r, string(r), 0))
	}
	return m
}

func TestFirstRunPrechecksToggleAndSave(t *testing.T) {
	home, cfgPath, statePath, all, dets, lookPath := testEnv(t)

	m := NewModel(Options{
		Home:       home,
		ConfigPath: cfgPath,
		StatePath:  statePath,
		AllAgents:  all,
		Detections: dets,
		LookPath:   lookPath,
	})
	if !m.firstRun {
		t.Fatal("firstRun = false, want true")
	}
	if m.tab != TabAgents {
		t.Fatalf("initial tab = %v, want %v", m.tab, TabAgents)
	}
	if !m.selected["codex"] || !m.selected["claude"] || m.selected["pi"] {
		t.Fatalf("unexpected pre-checked selection: %+v", m.selected)
	}

	// Toggle Claude off (cursor starts on Codex at 0, move down to Claude at 1).
	m, _ = updateModel(m, keyPress(tea.KeyDown, "", 0))
	m, _ = updateModel(m, keyPress(tea.KeySpace, " ", 0))
	if m.selected["claude"] {
		t.Fatal("expected Claude to be toggled off")
	}

	// Move to Pi (index 2) and toggle on.
	m, _ = updateModel(m, keyPress('j', "j", 0))
	m, _ = updateModel(m, keyPress('x', "x", 0))
	if !m.selected["pi"] {
		t.Fatal("expected Pi to be toggled on")
	}

	// Press Enter to save and jump to Discover.
	m, _ = updateModel(m, keyPress(tea.KeyEnter, "", 0))
	if m.firstRun {
		t.Fatal("firstRun = true after save, want false")
	}
	if m.tab != TabDiscover {
		t.Fatalf("tab after first-run save = %v, want %v", m.tab, TabDiscover)
	}
	if !strings.Contains(m.status, "Saved 2 agents") {
		t.Errorf("status = %q, want saved confirmation", m.status)
	}

	got, found, err := store.Load(cfgPath)
	if err != nil || !found {
		t.Fatalf("store.Load = %+v, %v, %v", got, found, err)
	}
	if !reflect.DeepEqual(got.Agents, []string{"codex", "pi"}) {
		t.Errorf("saved agents = %v, want [codex pi]", got.Agents)
	}

	// Header pill immediately shows saved agents.
	m, _ = updateModel(m, tea.WindowSizeMsg{Width: 100, Height: 24})
	if !strings.Contains(m.View().Content, "Codex, Pi") {
		t.Errorf("header missing saved agents pill after save")
	}
}

func TestFirstRunNoInstalledRequiresManualSelection(t *testing.T) {
	home := t.TempDir()
	cfgPath := filepath.Join(home, "config.json")
	all := agents.All(home, func(string) string { return "" }, nil)
	noneLookPath := func(cmd string) (string, error) {
		return "", &exec.Error{Name: cmd, Err: exec.ErrNotFound}
	}
	dets := agents.Detect(all, noneLookPath)

	m := NewModel(Options{
		Home:       home,
		ConfigPath: cfgPath,
		AllAgents:  all,
		Detections: dets,
		LookPath:   noneLookPath,
	})
	for id, ok := range m.selected {
		if ok {
			t.Fatalf("agent %s pre-checked when none installed", id)
		}
	}

	m, _ = updateModel(m, keyPress(tea.KeyEnter, "", 0))
	if !m.firstRun || m.tab != TabAgents {
		t.Fatal("save with 0 selected must stay on first-run Agents tab")
	}
	if !strings.Contains(m.status, "Select at least one agent") {
		t.Errorf("status = %q, want empty-selection error", m.status)
	}
	if _, found, err := store.Load(cfgPath); err != nil || found {
		t.Errorf("config.json should not be created on rejected save (found=%v, err=%v)", found, err)
	}
}

func TestRestartLoadsSavedAgentsAndShowsSelection(t *testing.T) {
	home, cfgPath, statePath, all, dets, lookPath := testEnv(t)
	cfg := store.Config{Agents: []string{"codex", "pi"}}
	if err := store.Save(cfgPath, cfg); err != nil {
		t.Fatal(err)
	}

	m := NewModel(Options{
		Home:        home,
		ConfigPath:  cfgPath,
		StatePath:   statePath,
		Config:      cfg,
		ConfigFound: true,
		AllAgents:   all,
		Detections:  dets,
		LookPath:    lookPath,
		InitialTab:  TabDiscover,
	})
	if m.firstRun {
		t.Fatal("firstRun = true with saved config, want false")
	}
	if m.tab != TabDiscover {
		t.Fatalf("tab = %v, want %v", m.tab, TabDiscover)
	}
	m, _ = updateModel(m, tea.WindowSizeMsg{Width: 100, Height: 24})
	if !strings.Contains(m.View().Content, "Codex, Pi") {
		t.Error("header missing 'Codex, Pi'")
	}

	m, _ = updateModel(m, keyPress('3', "3", 0))
	if m.tab != TabAgents {
		t.Fatalf("after '3', tab = %v, want %v", m.tab, TabAgents)
	}
	if !m.selected["codex"] || !m.selected["pi"] || m.selected["claude"] {
		t.Errorf("unexpected restored selection: %+v", m.selected)
	}
}

func TestAddCustomAgentModalValidationAndSave(t *testing.T) {
	home, cfgPath, statePath, all, dets, lookPath := testEnv(t)
	cfg := store.Config{Agents: []string{"codex"}}
	m := NewModel(Options{
		Home:        home,
		ConfigPath:  cfgPath,
		StatePath:   statePath,
		Config:      cfg,
		ConfigFound: true,
		AllAgents:   all,
		Detections:  dets,
		LookPath:    lookPath,
		InitialTab:  TabAgents,
	})

	// Open modal with 'a'.
	m, _ = updateModel(m, keyPress('a', "a", 0))
	if m.modal.kind != modalAddCustom {
		t.Fatalf("modal.kind = %v, want modalAddCustom", m.modal.kind)
	}

	// Typing 'q' and '1' inside textinput must NOT quit or switch tabs.
	var cmd tea.Cmd
	m, cmd = updateModel(m, keyPress('q', "q", 0))
	if cmd != nil {
		if _, isQuit := cmd().(tea.QuitMsg); isQuit {
			t.Fatal("typing 'q' inside modal triggered quit")
		}
	}
	m, _ = updateModel(m, keyPress('1', "1", 0))
	if m.tab != TabAgents || m.modal.kind != modalAddCustom {
		t.Fatalf("typing '1' inside modal escaped modal or changed tab")
	}
	if got := m.modal.nameInput.Value(); got != "q1" {
		t.Fatalf("nameInput = %q, want %q", got, "q1")
	}

	// Ctrl+C still quits cleanly while modal is open.
	_, quitCmd := updateModel(m, keyPress('c', "", tea.ModCtrl))
	if quitCmd == nil {
		t.Fatal("ctrl+c inside modal returned nil cmd, want tea.Quit")
	}
	if _, ok := quitCmd().(tea.QuitMsg); !ok {
		t.Fatalf("ctrl+c inside modal returned %T, want tea.QuitMsg", quitCmd())
	}

	// Replace name with "Cursor", switch to folder, try invalid relative path.
	m.modal.nameInput.SetValue("Cursor")
	m, _ = updateModel(m, keyPress(tea.KeyTab, "", 0))
	if m.modal.focusField != 1 {
		t.Fatalf("focusField = %d, want 1", m.modal.focusField)
	}
	m = typeText(m, "relative/skills")
	m, _ = updateModel(m, keyPress(tea.KeyEnter, "", 0))
	if m.modal.kind != modalAddCustom || m.modal.errMsg == "" {
		t.Fatalf("expected inline error for relative folder, got kind=%v err=%q", m.modal.kind, m.modal.errMsg)
	}

	// Duplicate built-in name fails validation.
	m.modal.nameInput.SetValue("codex")
	m.modal.folderInput.SetValue("~/my-skills")
	m, _ = updateModel(m, keyPress(tea.KeyEnter, "", 0))
	if m.modal.kind != modalAddCustom || !strings.Contains(m.modal.errMsg, "already exists") {
		t.Fatalf("expected duplicate name error, got %q", m.modal.errMsg)
	}

	// Valid name + ~/my-skills adds custom agent, auto-checks, and moves cursor.
	m.modal.nameInput.SetValue("Cursor")
	m.modal.folderInput.SetValue("~/my-skills")
	m, _ = updateModel(m, keyPress(tea.KeyEnter, "", 0))
	if m.modal.kind != modalNone {
		t.Fatalf("modal stayed open after valid submit: %q", m.modal.errMsg)
	}
	if !strings.Contains(m.status, `Added custom agent "Cursor"`) {
		t.Errorf("status = %q, want added message", m.status)
	}
	last := m.allAgents[len(m.allAgents)-1]
	wantFolder := filepath.Join(home, "my-skills")
	if !last.Custom || last.Name != "Cursor" || last.Command != "custom:cursor" || last.Folders[0] != wantFolder {
		t.Fatalf("added custom agent = %+v", last)
	}
	if !m.selected["custom:cursor"] {
		t.Fatal("added custom agent should be auto-checked")
	}
	if m.agentCursor != len(m.allAgents)-1 {
		t.Fatalf("cursor = %d, want %d", m.agentCursor, len(m.allAgents)-1)
	}

	// Enter saves config.json with custom agent persisted.
	m, _ = updateModel(m, keyPress(tea.KeyEnter, "", 0))
	got, found, err := store.Load(cfgPath)
	if err != nil || !found {
		t.Fatalf("store.Load = %+v, %v, %v", got, found, err)
	}
	if !reflect.DeepEqual(got.Agents, []string{"codex", "custom:cursor"}) {
		t.Errorf("saved agents = %v, want [codex custom:cursor]", got.Agents)
	}
	wantCustom := []store.CustomAgent{{ID: "custom:cursor", Name: "Cursor", Folder: wantFolder}}
	if !reflect.DeepEqual(got.Custom, wantCustom) {
		t.Errorf("saved custom = %+v, want %+v", got.Custom, wantCustom)
	}

	// Opening modal and pressing Esc makes no changes.
	m, _ = updateModel(m, keyPress('a', "a", 0))
	m = typeText(m, "Temp")
	m, _ = updateModel(m, keyPress(tea.KeyEsc, "", 0))
	if m.modal.kind != modalNone {
		t.Fatal("Esc did not close modal")
	}
	if len(m.allAgents) != len(all)+1 {
		t.Fatalf("Esc modified agents list: len=%d", len(m.allAgents))
	}
}

func TestDeleteCustomAndBuiltInHint(t *testing.T) {
	home, cfgPath, statePath, _, _, lookPath := testEnv(t)
	customFolder := filepath.Join(home, ".cursor", "skills")
	all := agents.All(home, func(string) string { return "" }, []agents.CustomSpec{
		{ID: "custom:cursor", Name: "Cursor", Folder: customFolder},
	})
	dets := agents.Detect(all, lookPath)
	cfg := store.Config{
		Agents: []string{"codex", "custom:cursor"},
		Custom: []store.CustomAgent{{ID: "custom:cursor", Name: "Cursor", Folder: customFolder}},
	}
	m := NewModel(Options{
		Home:        home,
		ConfigPath:  cfgPath,
		StatePath:   statePath,
		Config:      cfg,
		ConfigFound: true,
		AllAgents:   all,
		Detections:  dets,
		LookPath:    lookPath,
		InitialTab:  TabAgents,
	})

	// Pressing 'd' on built-in Codex shows hint and does not delete.
	countBefore := len(m.allAgents)
	m, _ = updateModel(m, keyPress('d', "d", 0))
	if len(m.allAgents) != countBefore {
		t.Fatal("built-in agent was deleted")
	}
	if !strings.Contains(m.status, "Built-in agents cannot be deleted") {
		t.Errorf("status = %q, want built-in hint", m.status)
	}

	// Move to custom Cursor and delete with 'd', then save with Enter.
	m.agentCursor = len(m.allAgents) - 1
	m, _ = updateModel(m, keyPress('d', "d", 0))
	if len(m.allAgents) != countBefore-1 {
		t.Fatalf("after deleting custom agent, len = %d, want %d", len(m.allAgents), countBefore-1)
	}
	if !strings.Contains(m.status, `Removed custom agent "Cursor"`) {
		t.Errorf("status = %q, want removed message", m.status)
	}
	m, _ = updateModel(m, keyPress(tea.KeyEnter, "", 0))
	got, found, err := store.Load(cfgPath)
	if err != nil || !found {
		t.Fatalf("store.Load = %+v, %v, %v", got, found, err)
	}
	if !reflect.DeepEqual(got.Agents, []string{"codex"}) || len(got.Custom) != 0 {
		t.Errorf("saved config = %+v, want only codex and no custom", got)
	}
}

func TestSyncModalYesNoAndEsc(t *testing.T) {
	cases := []struct {
		name       string
		keys       []tea.KeyPressMsg
		wantAgents []string
		wantStatus string
	}{
		{
			name:       "confirm yes (default)",
			keys:       []tea.KeyPressMsg{keyPress(tea.KeyEnter, "", 0)},
			wantAgents: []string{"codex", "pi"},
			wantStatus: "marked 2 skills for sync",
		},
		{
			name:       "choose no",
			keys:       []tea.KeyPressMsg{keyPress(tea.KeyRight, "", 0), keyPress(tea.KeyEnter, "", 0)},
			wantAgents: []string{"codex"},
			wantStatus: "Existing skills unchanged",
		},
		{
			name:       "press esc",
			keys:       []tea.KeyPressMsg{keyPress(tea.KeyEsc, "", 0)},
			wantAgents: []string{"codex"},
			wantStatus: "Existing skills unchanged",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home, cfgPath, statePath, all, dets, lookPath := testEnv(t)
			cfg := store.Config{Agents: []string{"codex"}}
			initState := store.State{
				Skills: []store.SkillRecord{
					{Name: "skill-a", Source: "owner/a", Agents: []string{"codex"}},
					{Name: "skill-b", Source: "owner/b", Agents: []string{"codex", "pi"}}, // already has pi
				},
			}
			if err := store.Save(cfgPath, cfg); err != nil {
				t.Fatal(err)
			}
			if err := store.SaveState(statePath, initState); err != nil {
				t.Fatal(err)
			}

			m := NewModel(Options{
				Home:        home,
				ConfigPath:  cfgPath,
				StatePath:   statePath,
				Config:      cfg,
				ConfigFound: true,
				State:       initState,
				AllAgents:   all,
				Detections:  dets,
				LookPath:    lookPath,
				InitialTab:  TabAgents,
			})

			// Check Pi (index 2) and press Enter -> opens Sync modal.
			m.agentCursor = 2
			m, _ = updateModel(m, keyPress(tea.KeySpace, " ", 0))
			m, _ = updateModel(m, keyPress(tea.KeyEnter, "", 0))
			if m.modal.kind != modalSyncSkills {
				t.Fatalf("modal.kind = %v, want modalSyncSkills", m.modal.kind)
			}

			for _, k := range tc.keys {
				m, _ = updateModel(m, k)
			}
			if m.modal.kind != modalNone {
				t.Fatal("sync modal did not close")
			}
			if !strings.Contains(m.status, tc.wantStatus) {
				t.Errorf("status = %q, want substring %q", m.status, tc.wantStatus)
			}

			gotState, err := store.LoadState(statePath)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(gotState.Skills[0].Agents, tc.wantAgents) {
				t.Errorf("skill-a agents = %v, want %v", gotState.Skills[0].Agents, tc.wantAgents)
			}
			// skill-b already had pi and must stay deduplicated.
			if !reflect.DeepEqual(gotState.Skills[1].Agents, []string{"codex", "pi"}) {
				t.Errorf("skill-b agents = %v, want [codex pi]", gotState.Skills[1].Agents)
			}
		})
	}
}

func TestAgentsAndModalsLayoutBounds(t *testing.T) {
	home, cfgPath, statePath, _, _, lookPath := testEnv(t)
	all := agents.All(home, func(string) string { return "" }, []agents.CustomSpec{
		{ID: "custom:cursor", Name: "Cursor", Folder: filepath.Join(home, ".cursor", "skills")},
	})
	dets := agents.Detect(all, lookPath)
	cfg := store.Config{
		Agents: []string{"codex", "custom:cursor"},
		Custom: []store.CustomAgent{{ID: "custom:cursor", Name: "Cursor", Folder: filepath.Join(home, ".cursor", "skills")}},
	}
	state := store.State{
		Skills: []store.SkillRecord{
			{Name: "alpha", Source: "owner/alpha", Agents: []string{"codex"}},
		},
	}

	sizes := []struct{ w, h int }{
		{40, 12},
		{80, 24},
		{100, 30},
		{140, 40},
	}

	for _, sz := range sizes {
		// 1. Agents tab (first-run banner + status line).
		base := NewModel(Options{
			Home:       home,
			ConfigPath: cfgPath,
			StatePath:  statePath,
			AllAgents:  all,
			Detections: dets,
			LookPath:   lookPath,
		})
		base.setStatus("✓ Saved 2 agents.", statusToneOk)
		assertViewBounds(t, "agents-firstrun", base, sz.w, sz.h)

		// 2. Add custom modal with error.
		addM := NewModel(Options{
			Home:        home,
			ConfigPath:  cfgPath,
			StatePath:   statePath,
			Config:      cfg,
			ConfigFound: true,
			State:       state,
			AllAgents:   all,
			Detections:  dets,
			LookPath:    lookPath,
			InitialTab:  TabAgents,
		})
		addM, _ = updateModel(addM, keyPress('a', "a", 0))
		addM.modal.errMsg = "Folder path must be absolute or start with ~/"
		assertViewBounds(t, "modal-add-custom", addM, sz.w, sz.h)

		// 3. Sync existing skills modal.
		syncM := NewModel(Options{
			Home:        home,
			ConfigPath:  cfgPath,
			StatePath:   statePath,
			Config:      cfg,
			ConfigFound: true,
			State:       state,
			AllAgents:   all,
			Detections:  dets,
			LookPath:    lookPath,
			InitialTab:  TabAgents,
		})
		syncM.openSyncModal([]string{"pi"}, []string{"Pi"})
		assertViewBounds(t, "modal-sync", syncM, sz.w, sz.h)
	}
}

func assertViewBounds(t *testing.T, label string, m Model, w, h int) {
	t.Helper()
	m, _ = updateModel(m, tea.WindowSizeMsg{Width: w, Height: h})
	content := m.View().Content
	lines := strings.Split(content, "\n")
	if len(lines) > h {
		t.Errorf("%s %dx%d: got %d lines, want <= %d", label, w, h, len(lines), h)
	}
	for i, line := range lines {
		if got := lipgloss.Width(line); got > w {
			t.Errorf("%s %dx%d line %d: width = %d, want <= %d (%q)", label, w, h, i+1, got, w, line)
		}
	}
}

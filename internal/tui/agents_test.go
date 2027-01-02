package tui

import (
	"os"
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

	// Replace name with "Windsurf", switch to folder, try invalid relative path.
	m.modal.nameInput.SetValue("Windsurf")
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
	m.modal.nameInput.SetValue("Windsurf")
	m.modal.folderInput.SetValue("~/my-skills")
	m, _ = updateModel(m, keyPress(tea.KeyEnter, "", 0))
	if m.modal.kind != modalNone {
		t.Fatalf("modal stayed open after valid submit: %q", m.modal.errMsg)
	}
	if !strings.Contains(m.status, `Added custom agent "Windsurf"`) {
		t.Errorf("status = %q, want added message", m.status)
	}
	last := m.allAgents[len(m.allAgents)-1]
	wantFolder := filepath.Join(home, "my-skills")
	if !last.Custom || last.Name != "Windsurf" || last.Command != "custom:windsurf" || last.Folders[0] != wantFolder {
		t.Fatalf("added custom agent = %+v", last)
	}
	if !m.selected["custom:windsurf"] {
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
	if !reflect.DeepEqual(got.Agents, []string{"codex", "custom:windsurf"}) {
		t.Errorf("saved agents = %v, want [codex custom:windsurf]", got.Agents)
	}
	wantCustom := []store.CustomAgent{{ID: "custom:windsurf", Name: "Windsurf", Folder: wantFolder}}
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

	// Move to custom Cursor, press 'd' -> opens delete confirmation defaulting to Cancel.
	m.agentCursor = len(m.allAgents) - 1
	m, _ = updateModel(m, keyPress('d', "d", 0))
	if m.modal.kind != modalDeleteCustom || m.modal.deleteChoice != 1 {
		t.Fatalf("modal = (%v, choice=%d), want modalDeleteCustom defaulting to Cancel (1)", m.modal.kind, m.modal.deleteChoice)
	}
	// Pressing Enter immediately cancels without deleting.
	m, _ = updateModel(m, keyPress(tea.KeyEnter, "", 0))
	if m.modal.kind != modalNone || len(m.allAgents) != countBefore {
		t.Fatalf("Enter on default Cancel should keep agent (kind=%v, len=%d)", m.modal.kind, len(m.allAgents))
	}
	if !strings.Contains(m.status, "canceled") {
		t.Errorf("status = %q, want cancel message", m.status)
	}

	// Open again, press Esc -> cancels without deleting.
	m, _ = updateModel(m, keyPress('d', "d", 0))
	m, _ = updateModel(m, keyPress(tea.KeyEsc, "", 0))
	if m.modal.kind != modalNone || len(m.allAgents) != countBefore {
		t.Fatalf("Esc should keep agent (kind=%v, len=%d)", m.modal.kind, len(m.allAgents))
	}

	// Open again, switch to Delete agent and confirm, then save with Enter.
	m, _ = updateModel(m, keyPress('d', "d", 0))
	m, _ = updateModel(m, keyPress(tea.KeyLeft, "", 0))
	if m.modal.deleteChoice != 0 {
		t.Fatalf("deleteChoice = %d after Left, want 0", m.modal.deleteChoice)
	}
	m, _ = updateModel(m, keyPress(tea.KeyEnter, "", 0))
	if m.modal.kind != modalNone || len(m.allAgents) != countBefore-1 {
		t.Fatalf("after deleting custom agent, kind=%v len = %d, want %d", m.modal.kind, len(m.allAgents), countBefore-1)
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

			if len(tc.wantAgents) == 2 {
				m, _ = updateModel(m, keyPress('2', "2", 0))
				m = undoNewest(t, m, "Sync saved skills to agents")
				if !reflect.DeepEqual(m.state.Skills[0].Agents, []string{"codex"}) {
					t.Errorf("skill-a agents after undo = %v", m.state.Skills[0].Agents)
				}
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
		syncM.openSyncModal([]string{"pi"}, []string{"Pi"}, "", false)
		assertViewBounds(t, "modal-sync", syncM, sz.w, sz.h)

		// 4. Delete custom confirmation modal.
		delM := NewModel(Options{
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
		delM.agentCursor = len(delM.allAgents) - 1
		delM, _ = updateModel(delM, keyPress('d', "d", 0))
		assertViewBounds(t, "modal-delete-custom", delM, sz.w, sz.h)

		// 5. Dirty Agents tab with unsaved banner.
		dirtyM := NewModel(Options{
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
		dirtyM, _ = updateModel(dirtyM, keyPress(tea.KeySpace, " ", 0))
		assertViewBounds(t, "agents-dirty", dirtyM, sz.w, sz.h)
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

func TestAddCustomModalRejectsUnsafeAndDuplicateFolders(t *testing.T) {
	home, cfgPath, statePath, all, dets, lookPath := testEnv(t)
	cfgDir := filepath.Dir(cfgPath)
	if err := os.MkdirAll(cfgDir, 0o700); err != nil {
		t.Fatal(err)
	}
	linkToCfg := filepath.Join(home, "cfg-alias")
	if err := os.Symlink(cfgDir, linkToCfg); err != nil {
		t.Fatal(err)
	}
	geminiSkills := filepath.Join(home, ".gemini", "skills")
	linkToGemini := filepath.Join(home, "gemini-alias")
	if err := os.Symlink(geminiSkills, linkToGemini); err != nil {
		t.Fatal(err)
	}

	cases := []struct {
		name    string
		folder  string
		wantErr string
	}{
		{"root", "/", "filesystem root"},
		{"home tilde", "~", "home folder"},
		{"parent of home", "~/..", "parent of your home folder"},
		{"skillparcel config dir", cfgDir, "config folder"},
		{"parent of skillparcel config dir", filepath.Dir(cfgDir), "config folder"},
		{"inside skillparcel config dir", filepath.Join(cfgDir, "skills"), "config folder"},
		{"symlink to config dir", linkToCfg, "config folder"},
		{"secondary built-in folder", "~/.gemini/skills", "Antigravity CLI"},
		{"symlink to secondary built-in folder", linkToGemini, "Antigravity CLI"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m := NewModel(Options{
				Home:        home,
				ConfigPath:  cfgPath,
				StatePath:   statePath,
				Config:      store.Config{Agents: []string{"codex"}},
				ConfigFound: true,
				AllAgents:   all,
				Detections:  dets,
				LookPath:    lookPath,
				InitialTab:  TabAgents,
			})
			m, _ = updateModel(m, keyPress('a', "a", 0))
			m.modal.nameInput.SetValue("MyAgent")
			m.modal.folderInput.SetValue(tc.folder)
			m, _ = updateModel(m, keyPress(tea.KeyEnter, "", 0))
			if m.modal.kind != modalAddCustom {
				t.Fatalf("folder %q should be rejected", tc.folder)
			}
			if !strings.Contains(m.modal.errMsg, tc.wantErr) {
				t.Errorf("errMsg = %q, want substring %q", m.modal.errMsg, tc.wantErr)
			}
		})
	}
}

func TestAddCustomModalClearsErrorOnEdit(t *testing.T) {
	home, cfgPath, statePath, all, dets, lookPath := testEnv(t)
	m := NewModel(Options{
		Home:        home,
		ConfigPath:  cfgPath,
		StatePath:   statePath,
		Config:      store.Config{Agents: []string{"codex"}},
		ConfigFound: true,
		AllAgents:   all,
		Detections:  dets,
		LookPath:    lookPath,
		InitialTab:  TabAgents,
	})

	m, _ = updateModel(m, keyPress('a', "a", 0))
	m, _ = updateModel(m, keyPress(tea.KeyEnter, "", 0))
	if m.modal.errMsg == "" {
		t.Fatal("expected validation error on empty submit")
	}

	// Switching focus does not edit the value, so the error stays visible.
	m, _ = updateModel(m, keyPress(tea.KeyTab, "", 0))
	if m.modal.errMsg == "" {
		t.Fatal("expected validation error to remain on Tab")
	}

	// Typing into the active field clears the error immediately.
	m, _ = updateModel(m, keyPress('~', "~", 0))
	if m.modal.errMsg != "" {
		t.Errorf("errMsg = %q after typing, want empty", m.modal.errMsg)
	}
}

func TestDeleteAndReaddCustomAgentGetsFreshIDAndTriggersSync(t *testing.T) {
	home, cfgPath, statePath, _, _, lookPath := testEnv(t)
	oldFolder := filepath.Join(home, ".cursor", "skills")
	newFolder := filepath.Join(home, ".cursor-new", "skills")
	all := agents.All(home, func(string) string { return "" }, []agents.CustomSpec{
		{ID: "custom:cursor", Name: "Cursor", Folder: oldFolder},
	})
	dets := agents.Detect(all, lookPath)
	cfg := store.Config{
		Agents: []string{"codex", "custom:cursor"},
		Custom: []store.CustomAgent{{ID: "custom:cursor", Name: "Cursor", Folder: oldFolder}},
	}
	initState := store.State{
		Skills: []store.SkillRecord{
			{Name: "alpha", Source: "owner/alpha", Agents: []string{"codex", "custom:cursor"}},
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

	// Delete Cursor (confirming modal) and save so it leaves savedAgents, while state.json still references custom:cursor.
	m.agentCursor = len(m.allAgents) - 1
	m, _ = updateModel(m, keyPress('d', "d", 0))
	m, _ = updateModel(m, keyPress(tea.KeyLeft, "", 0))
	m, _ = updateModel(m, keyPress(tea.KeyEnter, "", 0))
	m, _ = updateModel(m, keyPress(tea.KeyEnter, "", 0))

	// Re-add Cursor with a new folder.
	m, _ = updateModel(m, keyPress('a', "a", 0))
	m.modal.nameInput.SetValue("Cursor")
	m.modal.folderInput.SetValue(newFolder)
	m, _ = updateModel(m, keyPress(tea.KeyEnter, "", 0))
	if m.modal.kind != modalNone {
		t.Fatalf("expected add modal to close, err=%q", m.modal.errMsg)
	}
	added := m.allAgents[len(m.allAgents)-1]
	if added.Command != "custom:cursor-2" {
		t.Fatalf("re-added ID = %q, want %q", added.Command, "custom:cursor-2")
	}

	// Saving triggers the Sync modal for the fresh ID.
	m, _ = updateModel(m, keyPress(tea.KeyEnter, "", 0))
	if m.modal.kind != modalSyncSkills {
		t.Fatalf("modal.kind = %v, want modalSyncSkills", m.modal.kind)
	}
	if !reflect.DeepEqual(m.modal.syncIDs, []string{"custom:cursor-2"}) {
		t.Errorf("syncIDs = %v, want [custom:cursor-2]", m.modal.syncIDs)
	}
}

func TestPreservesInvalidHandEditedCustomEntryAcrossSaves(t *testing.T) {
	home, cfgPath, statePath, _, _, lookPath := testEnv(t)
	badEntry := store.CustomAgent{ID: "custom:broken", Name: "Broken", Folder: "relative/skills"}
	goodEntry := store.CustomAgent{ID: "custom:cursor", Name: "Cursor", Folder: filepath.Join(home, ".cursor", "skills")}
	cfg := store.Config{
		Agents: []string{"codex", "custom:cursor"},
		Custom: []store.CustomAgent{badEntry, goodEntry},
	}
	all := agents.All(home, func(string) string { return "" }, []agents.CustomSpec{
		{ID: badEntry.ID, Name: badEntry.Name, Folder: badEntry.Folder},
		{ID: goodEntry.ID, Name: goodEntry.Name, Folder: goodEntry.Folder},
	})
	dets := agents.Detect(all, lookPath)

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
	if len(m.preservedCustom) != 1 || m.preservedCustom[0] != badEntry {
		t.Fatalf("preservedCustom = %+v, want [%+v]", m.preservedCustom, badEntry)
	}

	// Save without touching custom entries; badEntry must survive without duplicating goodEntry.
	m, _ = updateModel(m, keyPress(tea.KeyEnter, "", 0))
	got, found, err := store.Load(cfgPath)
	if err != nil || !found {
		t.Fatalf("store.Load = %+v, %v, %v", got, found, err)
	}
	wantCustom := []store.CustomAgent{goodEntry, badEntry}
	if !reflect.DeepEqual(got.Custom, wantCustom) {
		t.Errorf("saved custom = %+v, want %+v", got.Custom, wantCustom)
	}
}

func TestSyncReloadsFreshStateFromDisk(t *testing.T) {
	home, cfgPath, statePath, all, dets, lookPath := testEnv(t)
	cfg := store.Config{Agents: []string{"codex"}}
	initState := store.State{
		Skills: []store.SkillRecord{
			{Name: "skill-a", Source: "owner/a", Agents: []string{"codex"}},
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

	// Check Pi (index 2) and press Enter to open Sync modal.
	m.agentCursor = 2
	m, _ = updateModel(m, keyPress(tea.KeySpace, " ", 0))
	m, _ = updateModel(m, keyPress(tea.KeyEnter, "", 0))
	if m.modal.kind != modalSyncSkills {
		t.Fatalf("modal.kind = %v, want modalSyncSkills", m.modal.kind)
	}

	// Simulate a concurrent CLI write adding skill-b before the user confirms Yes.
	diskState := store.State{
		Skills: []store.SkillRecord{
			{Name: "skill-a", Source: "owner/a", Agents: []string{"codex"}},
			{Name: "skill-b", Source: "owner/b", Agents: []string{"codex"}},
		},
	}
	if err := store.SaveState(statePath, diskState); err != nil {
		t.Fatal(err)
	}

	m, _ = updateModel(m, keyPress(tea.KeyEnter, "", 0))
	if m.modal.kind != modalNone {
		t.Fatalf("sync modal stayed open: status=%q", m.status)
	}
	gotState, err := store.LoadState(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if len(gotState.Skills) != 2 {
		t.Fatalf("len(Skills) = %d, want 2 (concurrent skill lost)", len(gotState.Skills))
	}
	if !reflect.DeepEqual(gotState.Skills[1].Agents, []string{"codex", "pi"}) {
		t.Errorf("skill-b agents = %v, want [codex pi]", gotState.Skills[1].Agents)
	}
	if !strings.Contains(m.status, "marked 2 skills for sync") {
		t.Errorf("status = %q, want 2 skills", m.status)
	}
}

func TestSyncModalSkipsWriteWhenStateDeletedConcurrently(t *testing.T) {
	home, cfgPath, statePath, all, dets, lookPath := testEnv(t)
	cfg := store.Config{Agents: []string{"codex"}}
	initState := store.State{
		Skills: []store.SkillRecord{
			{Name: "skill-a", Source: "owner/a", Agents: []string{"codex"}},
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
	m.openSyncModal([]string{"pi"}, []string{"Pi"}, "", false)

	if err := os.Remove(statePath); err != nil {
		t.Fatal(err)
	}

	m, _ = updateModel(m, keyPress(tea.KeyEnter, "", 0))
	if m.modal.kind != modalNone {
		t.Fatalf("sync modal stayed open: status=%q", m.status)
	}
	if m.status != "✓ Saved agents. No saved skills remain." {
		t.Errorf("status = %q, want %q", m.status, "✓ Saved agents. No saved skills remain.")
	}
	if len(m.state.Skills) != 0 {
		t.Errorf("m.state.Skills = %+v, want empty", m.state.Skills)
	}
	if _, err := os.Stat(statePath); !os.IsNotExist(err) {
		t.Errorf("state.json should not be re-created, stat err = %v", err)
	}
}

func TestSyncModalKeepsModalOpenOnReadError(t *testing.T) {
	home, cfgPath, statePath, all, dets, lookPath := testEnv(t)
	cfg := store.Config{Agents: []string{"codex"}}
	initState := store.State{
		Skills: []store.SkillRecord{
			{Name: "skill-a", Source: "owner/a", Agents: []string{"codex"}},
		},
	}
	if err := store.Save(cfgPath, cfg); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(statePath, []byte("{bad json"), 0o600); err != nil {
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
	m.openSyncModal([]string{"pi"}, []string{"Pi"}, "", false)
	m, _ = updateModel(m, keyPress(tea.KeyEnter, "", 0))
	if m.modal.kind != modalSyncSkills {
		t.Fatal("sync modal should stay open when state load fails")
	}
	if !strings.Contains(m.status, "cannot read state") {
		t.Errorf("status = %q, want read error", m.status)
	}
}

func TestSyncModalButtonsVisibleAt40x12AndSingleRowAt80x24(t *testing.T) {
	home, cfgPath, statePath, all, dets, lookPath := testEnv(t)
	state := store.State{
		Skills: []store.SkillRecord{
			{Name: "alpha", Source: "owner/alpha", Agents: []string{"codex"}},
		},
	}
	m := NewModel(Options{
		Home:        home,
		ConfigPath:  cfgPath,
		StatePath:   statePath,
		Config:      store.Config{Agents: []string{"codex"}},
		ConfigFound: true,
		State:       state,
		AllAgents:   all,
		Detections:  dets,
		LookPath:    lookPath,
		InitialTab:  TabAgents,
	})
	m.openSyncModal([]string{"pi", "opencode", "agy"}, []string{"Pi", "OpenCode", "Antigravity CLI"}, "", false)

	assertViewBounds(t, "sync-40x12", m, 40, 12)
	m40, _ := updateModel(m, tea.WindowSizeMsg{Width: 40, Height: 12})
	view40 := m40.View().Content
	if !strings.Contains(view40, "Yes") || !strings.Contains(view40, "No") {
		t.Errorf("40x12 sync modal missing Yes/No buttons:\n%s", view40)
	}

	assertViewBounds(t, "sync-80x24", m, 80, 24)
	m80, _ := updateModel(m, tea.WindowSizeMsg{Width: 80, Height: 24})
	view80 := m80.View().Content
	foundOneRow := false
	for _, line := range strings.Split(view80, "\n") {
		if strings.Contains(line, "Yes, include existing") && strings.Contains(line, "No, future only") {
			foundOneRow = true
			break
		}
	}
	if !foundOneRow {
		t.Errorf("80x24 sync modal buttons not on one row:\n%s", view80)
	}
}

func TestInspectorWrapsLongCustomFolderWithoutTruncation(t *testing.T) {
	home, cfgPath, statePath, _, _, lookPath := testEnv(t)
	longFolder := filepath.Join(home, "very", "deeply", "nested", "custom", "agents", "skills", "directory", "name")
	all := agents.All(home, func(string) string { return "" }, []agents.CustomSpec{
		{ID: "custom:long", Name: "LongAgent", Folder: longFolder},
	})
	dets := agents.Detect(all, lookPath)
	m := NewModel(Options{
		Home:        home,
		ConfigPath:  cfgPath,
		StatePath:   statePath,
		Config:      store.Config{Agents: []string{"codex"}},
		ConfigFound: true,
		AllAgents:   all,
		Detections:  dets,
		LookPath:    lookPath,
		InitialTab:  TabAgents,
	})
	m.agentCursor = len(m.allAgents) - 1
	m, _ = updateModel(m, tea.WindowSizeMsg{Width: 100, Height: 30})
	inspector := m.renderAgentInspector(38, 22)
	if strings.Contains(inspector, "…") {
		t.Errorf("inspector truncated long folder path:\n%s", inspector)
	}
	if !strings.Contains(inspector, "directory/name") {
		t.Errorf("inspector missing end of wrapped folder path:\n%s", inspector)
	}
}

func writeTestSkill(t *testing.T, base, name string) {
	t.Helper()
	dir := filepath.Join(base, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("---\nname: "+name+"\ndescription: Test.\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestAgentsBadgesInlinePathsCountsAndSharedFolders(t *testing.T) {
	home, cfgPath, statePath, all, _, lookPath := testEnv(t)
	// Create ~/.pi/agent so Pi reports "folder only" (agents.Unknown).
	if err := os.MkdirAll(filepath.Join(home, ".pi", "agent"), 0o755); err != nil {
		t.Fatal(err)
	}
	// Shared skill in ~/.agents/skills (seen by Codex, Pi, OpenCode, Antigravity).
	writeTestSkill(t, filepath.Join(home, ".agents", "skills"), "shared-skill")
	// Duplicate skill name in ~/.pi/agent/skills must count once for Pi.
	writeTestSkill(t, filepath.Join(home, ".pi", "agent", "skills"), "shared-skill")
	// Second skill unique to Claude Code (also read by OpenCode).
	writeTestSkill(t, filepath.Join(home, ".claude", "skills"), "claude-only")

	dets := agents.Detect(all, lookPath)
	m := NewModel(Options{
		Home:        home,
		ConfigPath:  cfgPath,
		StatePath:   statePath,
		Config:      store.Config{Agents: []string{"codex", "claude"}},
		ConfigFound: true,
		AllAgents:   all,
		Detections:  dets,
		LookPath:    lookPath,
		InitialTab:  TabAgents,
	})

	if got := m.agentSkillCounts["codex"]; got != 1 {
		t.Errorf("codex skill count = %d, want 1", got)
	}
	if got := m.agentSkillCounts["pi"]; got != 1 {
		t.Errorf("pi skill count = %d, want 1 (deduplicated across folders)", got)
	}
	if got := m.agentSkillCounts["opencode"]; got != 2 {
		t.Errorf("opencode skill count = %d, want 2 (shared + claude)", got)
	}
	if got := m.agentSkillCounts["claude"]; got != 1 {
		t.Errorf("claude skill count = %d, want 1", got)
	}
	if got := m.agentSkillCounts["agy"]; got != 1 {
		t.Errorf("agy skill count = %d, want 1", got)
	}

	m, _ = updateModel(m, tea.WindowSizeMsg{Width: 120, Height: 30})
	view := m.View().Content
	for _, want := range []string{
		"Skills you install go to every checked agent.",
		"~/.agents/skills",
		"~/.claude/skills",
		"● found",
		"○ folder only",
		"○ not found",
		"1 skill",
		"2 skills",
		"Shared with",
		"Pi, OpenCode, Antigravity CLI",
	} {
		if !strings.Contains(view, want) {
			t.Errorf("120x30 Agents view missing %q:\n%s", want, view)
		}
	}
	if strings.Contains(view, "● installed") {
		t.Errorf("view still uses ambiguous '● installed' badge:\n%s", view)
	}

	// Focusing Pi (index 2) must show that it also reads ~/.agents/skills.
	m.agentCursor = 2
	piView := m.renderAgentInspector(42, 22)
	if !strings.Contains(piView, "~/.agents/skills") || !strings.Contains(piView, "Codex") {
		t.Errorf("Pi inspector missing shared ~/.agents/skills note:\n%s", piView)
	}

	// Verify compact 80x24 view fits and still shows inline paths and counts.
	assertViewBounds(t, "agents-80x24-phase7", m, 80, 24)
	m80, _ := updateModel(m, tea.WindowSizeMsg{Width: 80, Height: 24})
	view80 := m80.View().Content
	if !strings.Contains(view80, "~/.agents/skills") || !strings.Contains(view80, "1 skill") {
		t.Errorf("80x24 Agents view missing inline path or count:\n%s", view80)
	}
}

func TestAgentsUnsavedBannerDiscardAndTabSwitchFeedback(t *testing.T) {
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
	if m.agentsDirty() {
		t.Fatal("freshly loaded saved config should not be dirty")
	}

	// Toggle Claude on -> dirty banner shows.
	m.agentCursor = 1
	m, _ = updateModel(m, keyPress(tea.KeySpace, " ", 0))
	if !m.agentsDirty() {
		t.Fatal("expected agentsDirty after toggle")
	}
	m, _ = updateModel(m, tea.WindowSizeMsg{Width: 100, Height: 28})
	if !strings.Contains(m.View().Content, "Unsaved changes. Press enter to save or esc to discard.") {
		t.Errorf("missing unsaved banner:\n%s", m.View().Content)
	}

	// Toggle Claude back off -> clean again.
	m, _ = updateModel(m, keyPress(tea.KeySpace, " ", 0))
	if m.agentsDirty() {
		t.Fatal("toggling back should clear dirty state")
	}

	// Toggle Pi on, switch to Discover -> draft stays and warn status appears.
	m.agentCursor = 2
	m, _ = updateModel(m, keyPress(tea.KeySpace, " ", 0))
	m, _ = updateModel(m, keyPress('1', "1", 0))
	if m.tab != TabDiscover {
		t.Fatalf("tab = %v, want TabDiscover", m.tab)
	}
	if !strings.Contains(m.status, "Unsaved agent changes kept") {
		t.Errorf("status = %q, want unsaved warning", m.status)
	}
	if !m.selected["pi"] {
		t.Fatal("draft toggle for Pi should be preserved across tab switch")
	}

	// Return to Agents -> redundant tab-switch warning clears, unsaved banner stays, Esc discards.
	m, _ = updateModel(m, keyPress('3', "3", 0))
	if m.status == unsavedAgentsKeptMsg {
		t.Errorf("expected redundant tab-switch status to clear when returning to Agents")
	}
	if !m.agentsDirty() {
		t.Fatal("expected dirty state to remain when returning to Agents")
	}
	m, _ = updateModel(m, keyPress(tea.KeyEsc, "", 0))
	if m.agentsDirty() {
		t.Fatal("Esc should discard unsaved changes")
	}
	if m.selected["pi"] || !m.selected["codex"] {
		t.Fatalf("unexpected selection after Esc revert: %+v", m.selected)
	}
	if !strings.Contains(m.status, "Discarded unsaved agent changes") {
		t.Errorf("status = %q, want discard confirmation", m.status)
	}
}

func TestEditCustomAgentValidationPreserveIDAndSave(t *testing.T) {
	home, cfgPath, statePath, _, _, lookPath := testEnv(t)
	oldFolder := filepath.Join(home, ".cursor", "skills")
	newFolder := filepath.Join(home, ".windsurf", "skills")
	writeTestSkill(t, newFolder, "wind-skill")

	all := agents.All(home, func(string) string { return "" }, []agents.CustomSpec{
		{ID: "custom:cursor", Name: "Cursor", Folder: oldFolder},
	})
	dets := agents.Detect(all, lookPath)
	cfg := store.Config{
		Agents: []string{"codex", "custom:cursor"},
		Custom: []store.CustomAgent{{ID: "custom:cursor", Name: "Cursor", Folder: oldFolder}},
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

	// Built-in agent cannot be edited.
	m, _ = updateModel(m, keyPress('e', "e", 0))
	if m.modal.kind != modalNone || !strings.Contains(m.status, "Built-in agents cannot be edited") {
		t.Fatalf("editing built-in: kind=%v status=%q", m.modal.kind, m.status)
	}

	// Uncheck custom agent first, then open edit modal; selection state must be preserved.
	m.agentCursor = len(m.allAgents) - 1
	m, _ = updateModel(m, keyPress(tea.KeySpace, " ", 0))
	m, _ = updateModel(m, keyPress('e', "e", 0))
	if m.modal.kind != modalAddCustom || m.modal.editAgentID != "custom:cursor" {
		t.Fatalf("edit modal = (%v, id=%q), want edit custom:cursor", m.modal.kind, m.modal.editAgentID)
	}
	if m.modal.nameInput.Value() != "Cursor" || m.modal.folderInput.Value() != "~/.cursor/skills" {
		t.Fatalf("prefill = (%q, %q)", m.modal.nameInput.Value(), m.modal.folderInput.Value())
	}

	// Duplicate built-in name rejected.
	m.modal.nameInput.SetValue("Codex")
	m, _ = updateModel(m, keyPress(tea.KeyEnter, "", 0))
	if m.modal.kind != modalAddCustom || !strings.Contains(m.modal.errMsg, "already exists") {
		t.Fatalf("expected duplicate error, got kind=%v err=%q", m.modal.kind, m.modal.errMsg)
	}

	// Renaming and changing folder succeeds, keeps ID and unchecked state, and updates skill count.
	m.modal.nameInput.SetValue("Windsurf")
	m.modal.folderInput.SetValue("~/.windsurf/skills")
	m, _ = updateModel(m, keyPress(tea.KeyEnter, "", 0))
	if m.modal.kind != modalNone {
		t.Fatalf("modal stayed open: %q", m.modal.errMsg)
	}
	edited := m.allAgents[len(m.allAgents)-1]
	if edited.Command != "custom:cursor" || edited.Name != "Windsurf" || edited.Folders[0] != newFolder {
		t.Fatalf("edited = %+v", edited)
	}
	if m.selected["custom:cursor"] {
		t.Fatal("edit should preserve unchecked state")
	}
	if got := m.agentSkillCounts["custom:cursor"]; got != 1 {
		t.Fatalf("skill count after edit = %d, want 1", got)
	}
	if !m.agentsDirty() {
		t.Fatal("expected dirty after edit")
	}

	// Re-open edit and submit unchanged -> clean status.
	m, _ = updateModel(m, keyPress('e', "e", 0))
	m, _ = updateModel(m, keyPress(tea.KeyEnter, "", 0))
	if !strings.Contains(m.status, "No changes") {
		t.Errorf("status = %q, want no-changes message", m.status)
	}

	// Esc reverts the edit back to Cursor + oldFolder + checked.
	m, _ = updateModel(m, keyPress(tea.KeyEsc, "", 0))
	reverted := m.allAgents[len(m.allAgents)-1]
	if reverted.Name != "Cursor" || reverted.Folders[0] != oldFolder || !m.selected["custom:cursor"] {
		t.Fatalf("after Esc revert: agent=%+v selected=%v", reverted, m.selected["custom:cursor"])
	}

	// Edit again and save to config.json.
	m, _ = updateModel(m, keyPress('e', "e", 0))
	m.modal.nameInput.SetValue("Windsurf")
	m.modal.folderInput.SetValue("~/.windsurf/skills")
	m, _ = updateModel(m, keyPress(tea.KeyEnter, "", 0))
	m, _ = updateModel(m, keyPress(tea.KeyEnter, "", 0))
	got, found, err := store.Load(cfgPath)
	if err != nil || !found {
		t.Fatalf("store.Load = %+v, %v, %v", got, found, err)
	}
	wantCustom := []store.CustomAgent{{ID: "custom:cursor", Name: "Windsurf", Folder: newFolder}}
	if !reflect.DeepEqual(got.Custom, wantCustom) {
		t.Errorf("saved custom = %+v, want %+v", got.Custom, wantCustom)
	}
	if m.agentsDirty() {
		t.Fatal("expected clean after save")
	}
}

func TestAgentsQuitGuardAndFooterHints(t *testing.T) {
	home, cfgPath, statePath, all, dets, lookPath := testEnv(t)
	m := NewModel(Options{
		Home:        home,
		ConfigPath:  cfgPath,
		StatePath:   statePath,
		Config:      store.Config{Agents: []string{"codex"}},
		ConfigFound: true,
		AllAgents:   all,
		Detections:  dets,
		LookPath:    lookPath,
		InitialTab:  TabAgents,
	})

	// Make a dirty toggle.
	m.agentCursor = 1
	m, _ = updateModel(m, keyPress(tea.KeySpace, " ", 0))

	// Dirty footer at width 94..103 must show esc discard.
	for _, w := range []int{94, 98, 103} {
		footer := m.renderFooter(w)
		if !strings.Contains(footer, "esc") || !strings.Contains(footer, "discard") {
			t.Errorf("width %d dirty footer missing 'esc discard': %q", w, footer)
		}
		if got := lipgloss.Width(footer); got > w {
			t.Errorf("width %d dirty footer overflow: %d", w, got)
		}
	}

	// First 'q' warns and does NOT quit.
	var cmd tea.Cmd
	m, cmd = updateModel(m, keyPress('q', "q", 0))
	if cmd != nil {
		if _, ok := cmd().(tea.QuitMsg); ok {
			t.Fatal("first 'q' with unsaved changes should not quit")
		}
	}
	if !strings.Contains(m.status, "Press q again to quit") {
		t.Errorf("status = %q, want quit warning", m.status)
	}

	// Pressing another key clears quitArmed and stale warning so the next 'q' warns again.
	m, _ = updateModel(m, keyPress(tea.KeyDown, "", 0))
	if strings.Contains(m.status, "Press q again") {
		t.Errorf("status should clear after disarm, got %q", m.status)
	}
	m, cmd = updateModel(m, keyPress('q', "q", 0))
	if cmd != nil {
		if _, ok := cmd().(tea.QuitMsg); ok {
			t.Fatal("'q' after another key should warn again, not quit")
		}
	}

	// A key handled by an open modal also disarms quitArmed.
	m.openSyncModal([]string{"pi"}, []string{"Pi"}, "", false)
	m, _ = updateModel(m, keyPress(tea.KeyEsc, "", 0))
	if m.quitArmed {
		t.Fatal("modal Esc should disarm quitArmed")
	}
	m, cmd = updateModel(m, keyPress('q', "q", 0))
	if cmd != nil {
		if _, ok := cmd().(tea.QuitMsg); ok {
			t.Fatal("'q' after modal Esc should warn again, not quit")
		}
	}
	if !strings.Contains(m.status, "Enter to save, or Esc to discard") {
		t.Errorf("Agents tab quit-guard status = %q", m.status)
	}

	// Second consecutive 'q' quits.
	m, cmd = updateModel(m, keyPress('q', "q", 0))
	if cmd == nil {
		t.Fatal("second consecutive 'q' should quit")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatalf("expected tea.QuitMsg, got %T", cmd())
	}

	// Ctrl+C always quits immediately even when dirty and unarmed.
	m.quitArmed = false
	_, cmd = updateModel(m, keyPress('c', "", tea.ModCtrl))
	if cmd == nil {
		t.Fatal("ctrl+c should quit immediately")
	}
	if _, ok := cmd().(tea.QuitMsg); !ok {
		t.Fatalf("expected tea.QuitMsg on ctrl+c, got %T", cmd())
	}
}

func TestFirstRunEscResetAndSameTabRescan(t *testing.T) {
	home, cfgPath, statePath, all, dets, lookPath := testEnv(t)
	m := NewModel(Options{
		Home:       home,
		ConfigPath: cfgPath,
		StatePath:  statePath,
		AllAgents:  all,
		Detections: dets,
		LookPath:   lookPath,
	})
	m, _ = updateModel(m, keyPress(tea.KeySpace, " ", 0))
	if footer := m.renderFooter(100); !strings.Contains(footer, "esc") || !strings.Contains(footer, "reset") {
		t.Errorf("first-run dirty footer missing 'esc reset': %q", footer)
	}
	m, _ = updateModel(m, keyPress(tea.KeyEsc, "", 0))
	if !strings.Contains(m.status, "Reset agents to detected defaults") {
		t.Errorf("status = %q, want reset message", m.status)
	}

	// Pressing '2' while already on Installed must rescan disk.
	m2 := NewModel(Options{
		Home:        home,
		ConfigPath:  cfgPath,
		StatePath:   statePath,
		Config:      store.Config{Agents: []string{"codex"}},
		ConfigFound: true,
		AllAgents:   all,
		Detections:  dets,
		LookPath:    lookPath,
		InitialTab:  TabInstalled,
	})
	if len(m2.installedItems) != 0 {
		t.Fatalf("initial installedItems = %d, want 0", len(m2.installedItems))
	}
	writeTestSkill(t, filepath.Join(home, ".agents", "skills"), "added-later")
	m2, _ = updateModel(m2, keyPress('2', "2", 0))
	if len(m2.installedItems) != 1 || m2.installedItems[0].Name != "added-later" {
		t.Fatalf("pressing '2' on Installed did not rescan disk: %+v", m2.installedItems)
	}
}

func TestRepointedCustomAgentSaveWarnsOldFilesStay(t *testing.T) {
	home, cfgPath, statePath, _, _, lookPath := testEnv(t)
	oldFolder := filepath.Join(home, ".cursor", "skills")
	newFolder := filepath.Join(home, ".cursor-new", "skills")
	all := agents.All(home, func(string) string { return "" }, []agents.CustomSpec{
		{ID: "custom:cursor", Name: "Cursor", Folder: oldFolder},
	})
	dets := agents.Detect(all, lookPath)
	cfg := store.Config{
		Agents: []string{"codex", "custom:cursor"},
		Custom: []store.CustomAgent{{ID: "custom:cursor", Name: "Cursor", Folder: oldFolder}},
	}
	state := store.State{
		Skills: []store.SkillRecord{
			{Name: "alpha", Source: "owner/alpha", Agents: []string{"codex", "custom:cursor"}},
		},
	}
	m := NewModel(Options{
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

	m.agentCursor = len(m.allAgents) - 1
	m, _ = updateModel(m, keyPress('e', "e", 0))
	m.modal.folderInput.SetValue(newFolder)
	m, _ = updateModel(m, keyPress(tea.KeyEnter, "", 0))
	m, _ = updateModel(m, keyPress(tea.KeyEnter, "", 0))
	if !strings.Contains(m.status, "Old files for Cursor stay") || !strings.Contains(m.status, "repair") {
		t.Errorf("status = %q, want repointed old-files warning with repair hint", m.status)
	}

	// Combined save: repoint custom agent AND add Pi with saved skills present.
	// Closing the sync modal (Esc / Yes) must preserve the warning and fit in 80 columns.
	anotherFolder := filepath.Join(home, ".cursor-third", "skills")
	m.agentCursor = len(m.allAgents) - 1
	m, _ = updateModel(m, keyPress('e', "e", 0))
	m.modal.folderInput.SetValue(anotherFolder)
	m, _ = updateModel(m, keyPress(tea.KeyEnter, "", 0))
	m.agentCursor = 2 // Pi
	m, _ = updateModel(m, keyPress(tea.KeySpace, " ", 0))
	m, _ = updateModel(m, keyPress(tea.KeyEnter, "", 0))
	if m.modal.kind != modalSyncSkills {
		t.Fatalf("expected sync modal on combined save, got %v", m.modal.kind)
	}
	m, _ = updateModel(m, keyPress(tea.KeyEsc, "", 0))
	if !strings.Contains(m.status, "press 2 to repair") || m.statusTone != statusToneWarn {
		t.Errorf("combined save lost repoint warning after sync Esc: %q (tone=%v)", m.status, m.statusTone)
	}
	if line := m.renderStatusLine(78); lipgloss.Width(line) > 78 || !strings.Contains(line, "press 2 to repair") {
		t.Errorf("rendered 80-col status truncated repair hint: %q", line)
	}

	// Combined save with Yes on sync modal must also fit 80 columns and keep warn tone.
	fourthFolder := filepath.Join(home, ".cursor-fourth", "skills")
	m.agentCursor = len(m.allAgents) - 1
	m, _ = updateModel(m, keyPress('e', "e", 0))
	m.modal.folderInput.SetValue(fourthFolder)
	m, _ = updateModel(m, keyPress(tea.KeyEnter, "", 0))
	m.agentCursor = 3 // OpenCode
	m, _ = updateModel(m, keyPress(tea.KeySpace, " ", 0))
	m, _ = updateModel(m, keyPress(tea.KeyEnter, "", 0))
	if m.modal.kind != modalSyncSkills {
		t.Fatalf("expected sync modal on second combined save, got %v", m.modal.kind)
	}
	m, _ = updateModel(m, keyPress(tea.KeyEnter, "", 0))
	if !strings.Contains(m.status, "press 2 to repair") || m.statusTone != statusToneWarn {
		t.Errorf("combined save lost repoint warning after sync Yes: %q (tone=%v)", m.status, m.statusTone)
	}
	if line := m.renderStatusLine(78); !strings.Contains(line, "press 2 to repair") {
		t.Errorf("rendered 80-col Yes status truncated repair hint: %q", line)
	}
}

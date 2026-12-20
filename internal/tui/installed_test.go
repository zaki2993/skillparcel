package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/zaki2993/skillparcel/internal/skills"
	"github.com/zaki2993/skillparcel/internal/store"
)

func TestInstalledEmptyState(t *testing.T) {
	home, cfgPath, statePath, cacheDir, all, dets, lookPath := newInstallTestEnv(t, []string{"codex"})
	m := NewModel(Options{
		Home:        home,
		ConfigPath:  cfgPath,
		StatePath:   statePath,
		CacheDir:    cacheDir,
		Config:      store.Config{Agents: []string{"codex"}},
		ConfigFound: true,
		AllAgents:   all,
		Detections:  dets,
		LookPath:    lookPath,
		InitialTab:  TabInstalled,
	})
	m, _ = updateModel(m, tea.WindowSizeMsg{Width: 100, Height: 28})
	view := m.View().Content
	if !strings.Contains(view, "Press 1 to discover and install skills.") {
		t.Fatalf("empty installed view missing guidance:\n%s", view)
	}
}

func TestInstalledShowsManagedAndPersonalWithoutDuplicates(t *testing.T) {
	home, cfgPath, statePath, cacheDir, all, dets, lookPath := newInstallTestEnv(t, []string{"codex", "claude"})

	managedSkill := makeTempSkill(t, "managed-one", "managed-one", "Managed skill desc.", nil)
	if err := skills.Install(managedSkill, filepath.Join(home, ".agents", "skills")); err != nil {
		t.Fatal(err)
	}
	if err := skills.Install(managedSkill, filepath.Join(home, ".claude", "skills")); err != nil {
		t.Fatal(err)
	}
	codexReal, _ := filepath.EvalSymlinks(filepath.Join(home, ".agents", "skills", "managed-one"))
	claudeReal, _ := filepath.EvalSymlinks(filepath.Join(home, ".claude", "skills", "managed-one"))

	personalSkill := makeTempSkill(t, "personal-one", "personal-one", "My personal helper.", nil)
	if err := skills.Install(personalSkill, filepath.Join(home, ".claude", "skills")); err != nil {
		t.Fatal(err)
	}

	st := store.State{
		Skills: []store.SkillRecord{
			{
				Name:     "managed-one",
				Source:   "https://github.com/acme/repo/tree/0123456789abcdef0123456789abcdef01234567/skills/managed-one",
				Hash:     managedSkill.Hash,
				Revision: "0123456789abcdef0123456789abcdef01234567",
				Agents:   []string{"codex", "claude"},
				Owned:    []string{codexReal, claudeReal},
				Results: map[string]store.Result{
					"codex":  {Path: filepath.Join(home, ".agents", "skills", "managed-one"), Installed: true},
					"claude": {Path: filepath.Join(home, ".claude", "skills", "managed-one"), Installed: true},
				},
			},
		},
	}
	if err := store.SaveState(statePath, st); err != nil {
		t.Fatal(err)
	}

	m := NewModel(Options{
		Home:        home,
		ConfigPath:  cfgPath,
		StatePath:   statePath,
		CacheDir:    cacheDir,
		Config:      store.Config{Agents: []string{"codex", "claude"}},
		ConfigFound: true,
		State:       st,
		AllAgents:   all,
		Detections:  dets,
		LookPath:    lookPath,
		InitialTab:  TabInstalled,
	})
	m, _ = updateModel(m, tea.WindowSizeMsg{Width: 120, Height: 30})

	if len(m.installedItems) != 2 {
		t.Fatalf("len(installedItems) = %d, want 2 (no duplicates)", len(m.installedItems))
	}
	view := m.View().Content
	for _, want := range []string{
		"managed-one",
		"personal-one",
		"managed",
		"personal",
		"2/2",
		"Codex ✓",
		"~/.agents/skills/managed-one",
		"Claude Code ✓",
		"~/.claude/skills/managed-one",
		"Pi ✓",
		"Reload",
	} {
		if !strings.Contains(view, want) {
			t.Errorf("installed view (managed-one) missing %q:\n%s", want, view)
		}
	}

	// Move to personal-one (installed only in ~/.claude/skills): Pi is not selected and does not read it.
	m, _ = updateModel(m, keyPress('j', "j", 0))
	personalView := m.View().Content
	for _, want := range []string{
		"My personal helper.",
		"Claude Code ✓",
		"~/.claude/skills/personal-one",
		"Pi · not selected",
	} {
		if !strings.Contains(personalView, want) {
			t.Errorf("installed view (personal-one) missing %q:\n%s", want, personalView)
		}
	}
}

func TestInstalledSharePersonalDoesNotClaimOriginal(t *testing.T) {
	home, cfgPath, statePath, cacheDir, all, dets, lookPath := newInstallTestEnv(t, []string{"codex", "claude"})
	personal := makeTempSkill(t, "my-helper", "my-helper", "Personal helper.", nil)
	claudeFolder := filepath.Join(home, ".claude", "skills")
	if err := skills.Install(personal, claudeFolder); err != nil {
		t.Fatal(err)
	}
	origPath := filepath.Join(claudeFolder, "my-helper")
	origReal, _ := filepath.EvalSymlinks(origPath)

	m := NewModel(Options{
		Home:        home,
		ConfigPath:  cfgPath,
		StatePath:   statePath,
		CacheDir:    cacheDir,
		Config:      store.Config{Agents: []string{"codex", "claude"}},
		ConfigFound: true,
		AllAgents:   all,
		Detections:  dets,
		LookPath:    lookPath,
		InitialTab:  TabInstalled,
	})
	m, _ = updateModel(m, tea.WindowSizeMsg{Width: 110, Height: 28})

	// Press 's' to share.
	m, _ = updateModel(m, keyPress('s', "s", 0))
	if m.modal.kind != modalShareConfirm {
		t.Fatalf("expected modalShareConfirm, got %v (status=%q)", m.modal.kind, m.status)
	}
	if m.modal.shareChoice != 0 {
		t.Fatalf("share modal choice = %d, want 0 (Share default)", m.modal.shareChoice)
	}
	modalView := m.View().Content
	if !strings.Contains(modalView, "~/.agents/skills/my-helper") {
		t.Errorf("share modal missing target path:\n%s", modalView)
	}

	// Confirm Share.
	m, _ = updateModel(m, keyPress(tea.KeyEnter, "", 0))
	if m.modal.kind != modalNone {
		t.Fatalf("expected modal closed, got %v", m.modal.kind)
	}

	codexCopy := filepath.Join(home, ".agents", "skills", "my-helper")
	if _, err := os.Stat(filepath.Join(codexCopy, "SKILL.md")); err != nil {
		t.Fatalf("shared copy missing: %v", err)
	}
	codexReal, _ := filepath.EvalSymlinks(codexCopy)

	st, err := store.LoadState(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Skills) != 1 {
		t.Fatalf("len(state.Skills) = %d, want 1", len(st.Skills))
	}
	rec := st.Skills[0]
	for _, owned := range rec.Owned {
		if owned == origReal {
			t.Fatalf("original personal path %q must NEVER be in Owned: %v", origReal, rec.Owned)
		}
	}
	if len(rec.Owned) != 1 || rec.Owned[0] != codexReal {
		t.Fatalf("Owned = %v, want [%q]", rec.Owned, codexReal)
	}
	// Original personal copy must still exist untouched.
	if _, err := os.Stat(filepath.Join(origPath, "SKILL.md")); err != nil {
		t.Fatalf("original personal skill missing: %v", err)
	}
}

func TestInstalledRepairFromCacheAndSibling(t *testing.T) {
	t.Run("from cache", func(t *testing.T) {
		home, cfgPath, statePath, cacheDir, all, dets, lookPath := newInstallTestEnv(t, []string{"codex", "claude"})
		s := makeTempSkill(t, "repair-me", "repair-me", "Repairable skill.", nil)
		cacheApprovedCopy(cacheDir, s)

		st := store.State{
			Skills: []store.SkillRecord{
				{
					Name:   "repair-me",
					Source: "https://github.com/acme/repo/tree/main/repair-me",
					Hash:   s.Hash,
					Agents: []string{"codex", "claude"},
					Owned:  []string{},
				},
			},
		}
		if err := store.SaveState(statePath, st); err != nil {
			t.Fatal(err)
		}

		m := NewModel(Options{
			Home:        home,
			ConfigPath:  cfgPath,
			StatePath:   statePath,
			CacheDir:    cacheDir,
			Config:      store.Config{Agents: []string{"codex", "claude"}},
			ConfigFound: true,
			State:       st,
			AllAgents:   all,
			Detections:  dets,
			LookPath:    lookPath,
			InitialTab:  TabInstalled,
		})
		m, _ = updateModel(m, keyPress('r', "r", 0))
		if _, err := os.Stat(filepath.Join(home, ".agents", "skills", "repair-me", "SKILL.md")); err != nil {
			t.Fatalf("codex copy not restored: %v (status=%q)", err, m.status)
		}
		if _, err := os.Stat(filepath.Join(home, ".claude", "skills", "repair-me", "SKILL.md")); err != nil {
			t.Fatalf("claude copy not restored: %v", err)
		}
		loaded, _ := store.LoadState(statePath)
		if len(loaded.Skills[0].Owned) != 2 {
			t.Fatalf("Owned = %v, want 2 restored paths", loaded.Skills[0].Owned)
		}
	})

	t.Run("from sibling copy without cache", func(t *testing.T) {
		home, cfgPath, statePath, cacheDir, all, dets, lookPath := newInstallTestEnv(t, []string{"codex", "claude"})
		s := makeTempSkill(t, "sibling-skill", "sibling-skill", "Has sibling.", nil)
		if err := skills.Install(s, filepath.Join(home, ".agents", "skills")); err != nil {
			t.Fatal(err)
		}
		codexReal, _ := filepath.EvalSymlinks(filepath.Join(home, ".agents", "skills", "sibling-skill"))
		st := store.State{
			Skills: []store.SkillRecord{
				{
					Name:   "sibling-skill",
					Source: "https://github.com/acme/repo/tree/main/sibling-skill",
					Hash:   s.Hash,
					Agents: []string{"codex", "claude"},
					Owned:  []string{codexReal},
				},
			},
		}
		if err := store.SaveState(statePath, st); err != nil {
			t.Fatal(err)
		}

		m := NewModel(Options{
			Home:        home,
			ConfigPath:  cfgPath,
			StatePath:   statePath,
			CacheDir:    cacheDir,
			Config:      store.Config{Agents: []string{"codex", "claude"}},
			ConfigFound: true,
			State:       st,
			AllAgents:   all,
			Detections:  dets,
			LookPath:    lookPath,
			InitialTab:  TabInstalled,
		})
		m, _ = updateModel(m, keyPress('r', "r", 0))
		if _, err := os.Stat(filepath.Join(home, ".claude", "skills", "sibling-skill", "SKILL.md")); err != nil {
			t.Fatalf("claude copy not restored from sibling: %v (status=%q)", err, m.status)
		}
	})

	t.Run("no local copy shows error", func(t *testing.T) {
		home, cfgPath, statePath, cacheDir, all, dets, lookPath := newInstallTestEnv(t, []string{"codex"})
		st := store.State{
			Skills: []store.SkillRecord{
				{
					Name:   "gone-skill",
					Hash:   "deadbeef",
					Agents: []string{"codex"},
				},
			},
		}
		m := NewModel(Options{
			Home:        home,
			ConfigPath:  cfgPath,
			StatePath:   statePath,
			CacheDir:    cacheDir,
			Config:      store.Config{Agents: []string{"codex"}},
			ConfigFound: true,
			State:       st,
			AllAgents:   all,
			Detections:  dets,
			LookPath:    lookPath,
			InitialTab:  TabInstalled,
		})
		m, _ = updateModel(m, keyPress('r', "r", 0))
		if !strings.Contains(m.status, "No local approved copy") {
			t.Fatalf("expected missing local copy error, got %q", m.status)
		}
	})
}

func TestInstalledRemoveRules(t *testing.T) {
	home, cfgPath, statePath, cacheDir, all, dets, lookPath := newInstallTestEnv(t, []string{"codex", "claude"})

	// Personal skill: never opens delete modal.
	personal := makeTempSkill(t, "keep-personal", "keep-personal", "Personal.", nil)
	if err := skills.Install(personal, filepath.Join(home, ".agents", "skills")); err != nil {
		t.Fatal(err)
	}

	// Managed skill with 1 unchanged copy (codex) and 1 locally modified copy (claude).
	managed := makeTempSkill(t, "partial-managed", "partial-managed", "Managed.", nil)
	if err := skills.Install(managed, filepath.Join(home, ".agents", "skills")); err != nil {
		t.Fatal(err)
	}
	if err := skills.Install(managed, filepath.Join(home, ".claude", "skills")); err != nil {
		t.Fatal(err)
	}
	codexDir := filepath.Join(home, ".agents", "skills", "partial-managed")
	claudeDir := filepath.Join(home, ".claude", "skills", "partial-managed")
	codexReal, _ := filepath.EvalSymlinks(codexDir)
	claudeReal, _ := filepath.EvalSymlinks(claudeDir)
	// Edit Claude copy locally.
	if err := os.WriteFile(filepath.Join(claudeDir, "notes.txt"), []byte("my edit"), 0o644); err != nil {
		t.Fatal(err)
	}

	st := store.State{
		Skills: []store.SkillRecord{
			{
				Name:   "partial-managed",
				Source: "https://github.com/acme/repo/tree/main/partial-managed",
				Hash:   managed.Hash,
				Agents: []string{"codex", "claude"},
				Owned:  []string{codexReal, claudeReal},
			},
		},
	}
	if err := store.SaveState(statePath, st); err != nil {
		t.Fatal(err)
	}

	m := NewModel(Options{
		Home:        home,
		ConfigPath:  cfgPath,
		StatePath:   statePath,
		CacheDir:    cacheDir,
		Config:      store.Config{Agents: []string{"codex", "claude"}},
		ConfigFound: true,
		State:       st,
		AllAgents:   all,
		Detections:  dets,
		LookPath:    lookPath,
		InitialTab:  TabInstalled,
	})
	m, _ = updateModel(m, tea.WindowSizeMsg{Width: 110, Height: 28})

	// Item 0 is "keep-personal" (alphabetical).
	m, _ = updateModel(m, keyPress('d', "d", 0))
	if m.modal.kind != modalNone {
		t.Fatalf("personal skill opened remove modal: %v", m.modal.kind)
	}
	if m.status != "Personal skills are never deleted by Skillparcel." {
		t.Fatalf("unexpected personal remove status: %q", m.status)
	}

	// Move to "partial-managed" (index 1).
	m, _ = updateModel(m, keyPress('j', "j", 0))
	m, _ = updateModel(m, keyPress('d', "d", 0))
	if m.modal.kind != modalRemoveConfirm {
		t.Fatalf("expected modalRemoveConfirm, got %v", m.modal.kind)
	}
	if m.modal.removeChoice != 1 {
		t.Fatalf("removeChoice = %d, want 1 (Cancel default)", m.modal.removeChoice)
	}
	removeView := m.View().Content
	if !strings.Contains(removeView, "modified locally") {
		t.Errorf("remove modal should list modified copy:\n%s", removeView)
	}

	// Pressing Enter immediately cancels (defaults to Cancel).
	m, _ = updateModel(m, keyPress(tea.KeyEnter, "", 0))
	if m.modal.kind != modalNone || m.status != "Removal canceled." {
		t.Fatalf("expected Cancel default, got modal=%v status=%q", m.modal.kind, m.status)
	}
	if _, err := os.Stat(codexDir); err != nil {
		t.Fatalf("codex copy deleted on cancel: %v", err)
	}

	// Open again, switch to Remove, confirm.
	m, _ = updateModel(m, keyPress('d', "d", 0))
	m, _ = updateModel(m, keyPress(tea.KeyLeft, "", 0))
	if m.modal.removeChoice != 0 {
		t.Fatalf("removeChoice after Left = %d, want 0", m.modal.removeChoice)
	}
	m, _ = updateModel(m, keyPress(tea.KeyEnter, "", 0))

	if _, err := os.Stat(codexDir); !os.IsNotExist(err) {
		t.Errorf("unchanged codex copy should be removed, err=%v", err)
	}
	if _, err := os.Stat(filepath.Join(claudeDir, "notes.txt")); err != nil {
		t.Errorf("locally modified claude copy must stay untouched: %v", err)
	}
	loaded, err := store.LoadState(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Skills) != 1 || len(loaded.Skills[0].Owned) != 1 || loaded.Skills[0].Owned[0] != claudeReal {
		t.Errorf("state after partial remove = %+v, want claude copy retained", loaded.Skills)
	}
}

func TestInstalledAndModalsNarrowBounds(t *testing.T) {
	home, cfgPath, statePath, cacheDir, all, dets, lookPath := newInstallTestEnv(t, []string{"codex", "claude"})
	s := makeTempSkill(t, "long-skill", "long-skill", "A skill with a detailed description for narrow terminal checks.", nil)
	if err := skills.Install(s, filepath.Join(home, ".agents", "skills")); err != nil {
		t.Fatal(err)
	}
	codexReal, _ := filepath.EvalSymlinks(filepath.Join(home, ".agents", "skills", "long-skill"))
	st := store.State{
		Skills: []store.SkillRecord{
			{
				Name:   "long-skill",
				Source: "https://github.com/acme/repo/tree/main/long-skill",
				Hash:   s.Hash,
				Agents: []string{"codex"},
				Owned:  []string{codexReal},
			},
		},
	}

	m := NewModel(Options{
		Home:        home,
		ConfigPath:  cfgPath,
		StatePath:   statePath,
		CacheDir:    cacheDir,
		Config:      store.Config{Agents: []string{"codex", "claude"}},
		ConfigFound: true,
		State:       st,
		AllAgents:   all,
		Detections:  dets,
		LookPath:    lookPath,
		InitialTab:  TabInstalled,
	})

	for _, sz := range []struct{ w, h int }{{80, 24}, {40, 12}} {
		m, _ = updateModel(m, tea.WindowSizeMsg{Width: sz.w, Height: sz.h})
		assertBounds(t, "installed", m.View().Content, sz.w, sz.h)

		m.startShareFocused()
		assertBounds(t, "shareModal", m.View().Content, sz.w, sz.h)
		m.closeModal()

		m.startRemoveFocused()
		assertBounds(t, "removeModal", m.View().Content, sz.w, sz.h)
		m.closeModal()
	}
}

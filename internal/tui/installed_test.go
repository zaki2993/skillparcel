package tui

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/zaki2993/skillparcel/internal/agents"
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
	view := squeeze(m.View().Content)
	for _, want := range []string{
		"managed-one",
		"personal-one",
		"managed",
		"personal",
		"2/2",
		"✓ Codex",
		"~/.agents/skills/managed-one",
		"✓ Claude Code",
		"~/.claude/skills/managed-one",
		"Reload",
	} {
		if !strings.Contains(view, want) {
			t.Errorf("installed view (managed-one) missing %q:\n%s", want, view)
		}
	}
	if strings.Contains(view, "Pi ") {
		t.Errorf("installed view (managed-one) should hide unselected Pi:\n%s", view)
	}

	// Move to personal-one (installed only in ~/.claude/skills): Pi is not selected and must stay hidden.
	m, _ = updateModel(m, keyPress('j', "j", 0))
	personalView := squeeze(m.View().Content)
	for _, want := range []string{
		"My personal helper.",
		"✓ Claude Code",
		"~/.claude/skills/personal-one",
		"✗ Codex missing",
	} {
		if !strings.Contains(personalView, want) {
			t.Errorf("installed view (personal-one) missing %q:\n%s", want, personalView)
		}
	}
	if strings.Contains(personalView, "Pi ") {
		t.Errorf("installed view (personal-one) should hide unselected Pi:\n%s", personalView)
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

	m = undoNewest(t, m, "Share my-helper")
	if _, err := os.Lstat(codexCopy); !os.IsNotExist(err) || len(m.state.Skills) != 0 {
		t.Fatalf("undo left the shared copy or its record: %v, %+v", err, m.state.Skills)
	}
	if st, err := skills.Compare(origPath, personal.Hash); err != nil || st != skills.Same {
		t.Fatalf("undo changed the original: %v %v", st, err)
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
		if m.modal.kind != modalRepairConfirm {
			t.Fatalf("expected modalRepairConfirm, got %v (status=%q)", m.modal.kind, m.status)
		}
		if m.modal.repairChoice != 0 {
			t.Fatalf("repairChoice = %d, want 0 (Repair default)", m.modal.repairChoice)
		}
		modalView := m.View().Content
		if !strings.Contains(modalView, "~/.agents/skills/repair-me") || !strings.Contains(modalView, "~/.claude/skills/repair-me") {
			t.Errorf("repair modal missing destination folders:\n%s", modalView)
		}
		// Nothing written before confirm.
		if _, err := os.Stat(filepath.Join(home, ".agents", "skills", "repair-me", "SKILL.md")); !os.IsNotExist(err) {
			t.Fatalf("codex copy written before confirming repair")
		}
		m, _ = updateModel(m, keyPress(tea.KeyEnter, "", 0))
		if m.modal.kind != modalNone {
			t.Fatalf("expected modal closed after confirm, got %v", m.modal.kind)
		}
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

		m = undoNewest(t, m, "Repair repair-me")
		for _, folder := range []string{".agents", ".claude"} {
			if _, err := os.Lstat(filepath.Join(home, folder, "skills", "repair-me")); !os.IsNotExist(err) {
				t.Fatalf("undo left the %s copy: %v", folder, err)
			}
		}
		if len(m.state.Skills) != 1 || len(m.state.Skills[0].Owned) != 0 {
			t.Fatalf("state after undo: %+v", m.state.Skills)
		}
	})

	t.Run("esc cancel writes nothing", func(t *testing.T) {
		home, cfgPath, statePath, cacheDir, all, dets, lookPath := newInstallTestEnv(t, []string{"codex", "claude"})
		s := makeTempSkill(t, "cancel-repair", "cancel-repair", "Repairable skill.", nil)
		if err := skills.Install(s, filepath.Join(home, ".agents", "skills")); err != nil {
			t.Fatal(err)
		}
		codexReal, _ := filepath.EvalSymlinks(filepath.Join(home, ".agents", "skills", "cancel-repair"))
		st := store.State{
			Skills: []store.SkillRecord{
				{
					Name:   "cancel-repair",
					Source: "https://github.com/acme/repo/tree/main/cancel-repair",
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
		if m.modal.kind != modalRepairConfirm {
			t.Fatalf("expected modalRepairConfirm, got %v", m.modal.kind)
		}
		m, _ = updateModel(m, keyPress(tea.KeyEsc, "", 0))
		if m.modal.kind != modalNone || m.status != "Repair canceled." {
			t.Fatalf("expected Repair canceled, got modal=%v status=%q", m.modal.kind, m.status)
		}
		if _, err := os.Stat(filepath.Join(home, ".claude", "skills", "cancel-repair")); !os.IsNotExist(err) {
			t.Fatalf("claude copy should not exist after canceling repair")
		}
		if _, err := os.Stat(filepath.Join(cacheDir, s.Hash, "cancel-repair")); !os.IsNotExist(err) {
			t.Fatalf("cache should not be written when repair is canceled")
		}
	})

	t.Run("hash change in state aborts repair", func(t *testing.T) {
		home, cfgPath, statePath, cacheDir, all, dets, lookPath := newInstallTestEnv(t, []string{"codex", "claude"})
		s := makeTempSkill(t, "race-repair", "race-repair", "Repairable skill.", nil)
		cacheApprovedCopy(cacheDir, s)
		st := store.State{
			Skills: []store.SkillRecord{
				{
					Name:   "race-repair",
					Source: "https://github.com/acme/repo/tree/main/race-repair",
					Hash:   s.Hash,
					Agents: []string{"codex", "claude"},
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
		if m.modal.kind != modalRepairConfirm {
			t.Fatalf("expected modalRepairConfirm, got %v", m.modal.kind)
		}

		// Simulate another process updating the record's hash before confirm.
		changed := cloneState(st)
		changed.Skills[0].Hash = "different-hash"
		if err := store.SaveState(statePath, changed); err != nil {
			t.Fatal(err)
		}

		m, _ = updateModel(m, keyPress(tea.KeyEnter, "", 0))
		if m.modal.kind != modalNone {
			t.Fatalf("expected modal closed, got %v", m.modal.kind)
		}
		if !strings.Contains(m.status, "changed in state.json") {
			t.Fatalf("expected hash-change abort message, got %q", m.status)
		}
		if _, err := os.Stat(filepath.Join(home, ".agents", "skills", "race-repair")); !os.IsNotExist(err) {
			t.Fatalf("should not write files after hash change in state.json")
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
		if m.modal.kind != modalRepairConfirm {
			t.Fatalf("expected modalRepairConfirm, got %v (status=%q)", m.modal.kind, m.status)
		}
		m, _ = updateModel(m, keyPress(tea.KeyEnter, "", 0))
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

func TestShortPathResolvesSymlinkedHome(t *testing.T) {
	base := t.TempDir()
	realHome := filepath.Join(base, "real-home")
	if err := os.MkdirAll(filepath.Join(realHome, ".claude", "skills", "demo"), 0o755); err != nil {
		t.Fatal(err)
	}
	linkHome := filepath.Join(base, "link-home")
	if err := os.Symlink(realHome, linkHome); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	resolvedReal, err := filepath.EvalSymlinks(filepath.Join(realHome, ".claude", "skills", "demo"))
	if err != nil {
		t.Fatal(err)
	}
	got := shortPath(linkHome, resolvedReal)
	want := filepath.Join("~", ".claude", "skills", "demo")
	if got != want {
		t.Fatalf("shortPath(%q, %q) = %q, want %q", linkHome, resolvedReal, got, want)
	}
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

func TestInstalledRemovePreviewHonestyAndSymlinkRaceGuard(t *testing.T) {
	home, cfgPath, statePath, cacheDir, all, dets, lookPath := newInstallTestEnv(t, []string{"codex", "claude"})
	s := makeTempSkill(t, "race-remove", "race-remove", "Managed skill.", nil)

	// Set up a symlinked parent directory for codex's copy so we can swap the target.
	realRootA := filepath.Join(t.TempDir(), "real-a")
	realRootB := filepath.Join(t.TempDir(), "real-b")
	if err := skills.Install(s, realRootA); err != nil {
		t.Fatal(err)
	}
	if err := skills.Install(s, realRootB); err != nil {
		t.Fatal(err)
	}
	linkParent := filepath.Join(t.TempDir(), "link-parent")
	if err := os.Symlink(realRootA, linkParent); err != nil {
		t.Fatal(err)
	}
	swappedOwned := filepath.Join(linkParent, "race-remove")

	// Set up a second copy that will be added to state.json AFTER opening the Remove modal.
	lateFolder := filepath.Join(home, ".claude", "skills")
	if err := skills.Install(s, lateFolder); err != nil {
		t.Fatal(err)
	}
	lateReal, _ := filepath.EvalSymlinks(filepath.Join(lateFolder, "race-remove"))

	st := store.State{
		Skills: []store.SkillRecord{
			{
				Name:   "race-remove",
				Source: "https://github.com/acme/repo/tree/main/race-remove",
				Hash:   s.Hash,
				Agents: []string{"codex"},
				Owned:  []string{swappedOwned},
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

	// Open Remove modal; captures realRootA/race-remove as approved Real.
	m, _ = updateModel(m, keyPress('d', "d", 0))
	if m.modal.kind != modalRemoveConfirm {
		t.Fatalf("expected modalRemoveConfirm, got %v", m.modal.kind)
	}

	// 1) Swap symlink parent to realRootB (identical copy at a different real path).
	if err := os.Remove(linkParent); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(realRootB, linkParent); err != nil {
		t.Fatal(err)
	}
	// 2) Add unpreviewed path to state.json after the modal opened.
	updated := cloneState(st)
	updated.Skills[0].Owned = append(updated.Skills[0].Owned, lateReal)
	if err := store.SaveState(statePath, updated); err != nil {
		t.Fatal(err)
	}

	// Switch to Remove and confirm.
	m, _ = updateModel(m, keyPress(tea.KeyLeft, "", 0))
	m, _ = updateModel(m, keyPress(tea.KeyEnter, "", 0))

	// Both realRootB/race-remove and lateReal MUST stay untouched!
	if _, err := os.Stat(filepath.Join(realRootB, "race-remove", "SKILL.md")); err != nil {
		t.Errorf("swapped symlink target was deleted despite preview Real mismatch: %v", err)
	}
	if _, err := os.Stat(filepath.Join(lateReal, "SKILL.md")); err != nil {
		t.Errorf("unpreviewed path added after opening modal was deleted: %v", err)
	}
	if !strings.Contains(m.status, "another folder") {
		t.Errorf("expected symlink guard error in status, got %q", m.status)
	}
	loaded, err := store.LoadState(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Skills) != 1 || len(loaded.Skills[0].Owned) != 2 {
		t.Errorf("expected both owned paths retained in state, got %+v", loaded.Skills)
	}
}

func TestInstalledShareManagedRefusesModifiedAndCaches(t *testing.T) {
	t.Run("refuses locally modified only copy", func(t *testing.T) {
		home, cfgPath, statePath, cacheDir, all, dets, lookPath := newInstallTestEnv(t, []string{"codex", "claude"})
		s := makeTempSkill(t, "mod-share", "mod-share", "Managed skill.", nil)
		codexFolder := filepath.Join(home, ".agents", "skills")
		if err := skills.Install(s, codexFolder); err != nil {
			t.Fatal(err)
		}
		codexDir := filepath.Join(codexFolder, "mod-share")
		codexReal, _ := filepath.EvalSymlinks(codexDir)
		// Modify locally and do not populate cache.
		if err := os.WriteFile(filepath.Join(codexDir, "extra.txt"), []byte("dirty"), 0o644); err != nil {
			t.Fatal(err)
		}

		st := store.State{
			Skills: []store.SkillRecord{
				{
					Name:   "mod-share",
					Source: "https://github.com/acme/repo/tree/main/mod-share",
					Hash:   s.Hash,
					Agents: []string{"codex"},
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
		m, _ = updateModel(m, keyPress('s', "s", 0))
		if m.modal.kind != modalNone {
			t.Fatalf("share modal must not open for modified-only managed skill, got %v", m.modal.kind)
		}
		if !strings.Contains(m.status, "no unchanged approved copy") {
			t.Fatalf("expected refusal message, got %q", m.status)
		}
		if _, err := os.Stat(filepath.Join(home, ".claude", "skills", "mod-share")); !os.IsNotExist(err) {
			t.Fatalf("must not copy modified skill to claude")
		}
	})

	t.Run("caches approved copy and aborts on hash change", func(t *testing.T) {
		home, cfgPath, statePath, cacheDir, all, dets, lookPath := newInstallTestEnv(t, []string{"codex", "claude"})
		s := makeTempSkill(t, "ok-share", "ok-share", "Managed skill.", nil)
		codexFolder := filepath.Join(home, ".agents", "skills")
		if err := skills.Install(s, codexFolder); err != nil {
			t.Fatal(err)
		}
		codexReal, _ := filepath.EvalSymlinks(filepath.Join(codexFolder, "ok-share"))
		st := store.State{
			Skills: []store.SkillRecord{
				{
					Name:   "ok-share",
					Source: "https://github.com/acme/repo/tree/main/ok-share",
					Hash:   s.Hash,
					Agents: []string{"codex"},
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
		m, _ = updateModel(m, keyPress('s', "s", 0))
		if m.modal.kind != modalShareConfirm {
			t.Fatalf("expected modalShareConfirm, got %v (status=%q)", m.modal.kind, m.status)
		}
		m, _ = updateModel(m, keyPress(tea.KeyEnter, "", 0))
		if _, err := os.Stat(filepath.Join(cacheDir, s.Hash, "ok-share", "SKILL.md")); err != nil {
			t.Fatalf("confirmShare did not cache approved copy: %v", err)
		}

		// Now verify hash-change abort.
		m2 := NewModel(Options{
			Home:        home,
			ConfigPath:  cfgPath,
			StatePath:   statePath,
			CacheDir:    cacheDir,
			Config:      store.Config{Agents: []string{"codex", "claude", "pi"}},
			ConfigFound: true,
			State:       m.state,
			AllAgents:   all,
			Detections:  dets,
			LookPath:    lookPath,
			InitialTab:  TabInstalled,
		})
		// Manually remove claude copy so Share can target it.
		_ = os.RemoveAll(filepath.Join(home, ".claude", "skills", "ok-share"))
		m2.refreshInstalledTab()
		m2, _ = updateModel(m2, keyPress('s', "s", 0))
		if m2.modal.kind != modalShareConfirm {
			t.Fatalf("expected modalShareConfirm, got %v (status=%q)", m2.modal.kind, m2.status)
		}
		changed := cloneState(m2.state)
		changed.Skills[0].Hash = "changed-hash"
		if err := store.SaveState(statePath, changed); err != nil {
			t.Fatal(err)
		}
		m2, _ = updateModel(m2, keyPress(tea.KeyEnter, "", 0))
		if !strings.Contains(m2.status, "changed in state.json") {
			t.Fatalf("expected hash-change abort status, got %q", m2.status)
		}
		if _, err := os.Stat(filepath.Join(home, ".claude", "skills", "ok-share")); !os.IsNotExist(err) {
			t.Fatalf("must not write claude copy after hash change")
		}
	})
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

		m.startRepairFocused()
		assertBounds(t, "repairModal", m.View().Content, sz.w, sz.h)
		m.closeModal()

		m.startRemoveFocused()
		assertBounds(t, "removeModal", m.View().Content, sz.w, sz.h)
		m.closeModal()
	}
}

func TestInstalledPersonalSymlinksAndUnselectedAgents(t *testing.T) {
	home, cfgPath, statePath, cacheDir, all, dets, lookPath := newInstallTestEnv(t, []string{"codex", "claude", "opencode", "agy"})
	sharedDir := filepath.Join(home, ".agents", "skills")
	claudeDir := filepath.Join(home, ".claude", "skills")
	if err := os.MkdirAll(claudeDir, 0o755); err != nil {
		t.Fatal(err)
	}

	// Real personal skill in ~/.agents/skills/council, symlinked from ~/.claude/skills/council.
	council := makeTempSkill(t, "council", "council", "Council skill.", nil)
	if err := skills.Install(council, sharedDir); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(sharedDir, "council"), filepath.Join(claudeDir, "council")); err != nil {
		t.Fatal(err)
	}

	// Second personal skill with a broken symlink in ~/.claude/skills/other.
	other := makeTempSkill(t, "other", "other", "Other skill.", nil)
	if err := skills.Install(other, sharedDir); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(home, "missing-target"), filepath.Join(claudeDir, "other")); err != nil {
		t.Fatal(err)
	}

	m := NewModel(Options{
		Home:        home,
		ConfigPath:  cfgPath,
		StatePath:   statePath,
		CacheDir:    cacheDir,
		Config:      store.Config{Agents: []string{"codex", "claude", "opencode", "agy"}},
		ConfigFound: true,
		AllAgents:   all,
		Detections:  dets,
		LookPath:    lookPath,
		InitialTab:  TabInstalled,
	})
	m, _ = updateModel(m, tea.WindowSizeMsg{Width: 120, Height: 30})

	// Focused item is "council" (alphabetically first).
	councilView := squeeze(m.View().Content)
	if !strings.Contains(councilView, "✓ Claude Code") {
		t.Errorf("council symlink on Claude Code should show ✓:\n%s", councilView)
	}
	if strings.Contains(councilView, "✗ Claude Code missing") {
		t.Errorf("council symlink falsely reported missing on Claude Code:\n%s", councilView)
	}
	if strings.Contains(councilView, "Pi ") {
		t.Errorf("unselected Pi should be hidden from council view:\n%s", councilView)
	}

	// Share must see nothing missing for council.
	m.startShareFocused()
	if m.modal.kind != modalNone {
		t.Fatalf("Share modal opened for symlinked council, want none")
	}

	// Move to "other": broken symlink must show ! link (not missing), and Share skips it.
	m, _ = updateModel(m, keyPress('j', "j", 0))
	otherView := squeeze(m.View().Content)
	if !strings.Contains(otherView, "! Claude Code link") {
		t.Errorf("broken symlink on Claude Code should show ! link:\n%s", otherView)
	}
	if strings.Contains(otherView, "✗ Claude Code missing") {
		t.Errorf("broken symlink falsely reported missing:\n%s", otherView)
	}
	m.startShareFocused()
	if m.modal.kind != modalNone {
		t.Fatalf("Share modal opened for broken symlink skill, want none")
	}
	if !strings.Contains(m.status, "link or conflicting entry") {
		t.Errorf("Share status for broken symlink = %q, want link/conflict message", m.status)
	}

	// Sharing a valid symlinked personal skill to a new agent keeps the symlinked agent ✓ (not ! link).
	customDir := filepath.Join(home, ".custom", "skills")
	customAgent := agents.Agent{Name: "Custom", Command: "custom:one", ConfigDir: customDir, Folders: []string{customDir}, Custom: true}
	m.allAgents = append(m.allAgents, customAgent)
	m.savedAgents = []string{"codex", "claude", "custom:one"}
	m.refreshInstalledTab()
	m.installedCursor = 0
	m.startShareFocused()
	if m.modal.kind != modalShareConfirm {
		t.Fatalf("expected share modal for missing custom agent, got %v (%s)", m.modal.kind, m.status)
	}
	m.confirmShare()
	managedView := squeeze(m.View().Content)
	if !strings.Contains(managedView, "✓ Claude Code") || strings.Contains(managedView, "! Claude Code link") {
		t.Errorf("after Share, symlinked Claude Code should stay ✓:\n%s", managedView)
	}
	if !strings.Contains(managedView, "3/3") {
		t.Errorf("after Share, health should be 3/3:\n%s", managedView)
	}
}

func TestManagedHiddenUnselectedLinkDoesNotAffectHealth(t *testing.T) {
	home, cfgPath, statePath, cacheDir, all, dets, lookPath := newInstallTestEnv(t, []string{"claude"})
	claudeDir := filepath.Join(home, ".claude", "skills")
	sharedDir := filepath.Join(home, ".agents", "skills")
	if err := os.MkdirAll(sharedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	s := makeTempSkill(t, "solo", "solo", "Solo skill.", nil)
	if err := skills.Install(s, claudeDir); err != nil {
		t.Fatal(err)
	}
	claudeReal, _ := filepath.EvalSymlinks(filepath.Join(claudeDir, "solo"))
	// Broken link in unselected Codex folder must not taint Claude's health label.
	if err := os.Symlink(filepath.Join(home, "nowhere"), filepath.Join(sharedDir, "solo")); err != nil {
		t.Fatal(err)
	}

	st := store.State{
		Skills: []store.SkillRecord{
			{
				Name:   "solo",
				Source: "owner/solo",
				Hash:   s.Hash,
				Agents: []string{"claude"},
				Owned:  []string{claudeReal},
			},
		},
	}
	m := NewModel(Options{
		Home:        home,
		ConfigPath:  cfgPath,
		StatePath:   statePath,
		CacheDir:    cacheDir,
		Config:      store.Config{Agents: []string{"claude"}},
		ConfigFound: true,
		State:       st,
		AllAgents:   all,
		Detections:  dets,
		LookPath:    lookPath,
		InitialTab:  TabInstalled,
	})
	if got := m.installedItems[0].Health; got != "1/1" {
		t.Errorf("Health = %q, want 1/1 (hidden unselected link should not taint label)", got)
	}
}

func TestManagedUnownedSymlinkToOwnedCopyShowsPresent(t *testing.T) {
	home, cfgPath, statePath, cacheDir, all, dets, lookPath := newInstallTestEnv(t, []string{"codex", "claude"})
	claudeDir := filepath.Join(home, ".claude", "skills")
	sharedDir := filepath.Join(home, ".agents", "skills")
	if err := os.MkdirAll(sharedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	s := makeTempSkill(t, "linked-managed", "linked-managed", "Managed link test.", nil)
	if err := skills.Install(s, claudeDir); err != nil {
		t.Fatal(err)
	}
	claudePath := filepath.Join(claudeDir, "linked-managed")
	claudeReal, _ := filepath.EvalSymlinks(claudePath)
	// Unowned symlink in Codex pointing directly to the Skillparcel-owned Claude copy.
	if err := os.Symlink(claudePath, filepath.Join(sharedDir, "linked-managed")); err != nil {
		t.Fatal(err)
	}

	st := store.State{
		Skills: []store.SkillRecord{
			{
				Name:   "linked-managed",
				Source: "owner/linked-managed",
				Hash:   s.Hash,
				Agents: []string{"codex", "claude"},
				Owned:  []string{claudeReal},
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
	m, _ = updateModel(m, tea.WindowSizeMsg{Width: 120, Height: 30})
	if got := m.installedItems[0].Health; got != "2/2" {
		t.Errorf("Health = %q, want 2/2", got)
	}
	view := squeeze(m.View().Content)
	if !strings.Contains(view, "✓ Codex") || strings.Contains(view, "! Codex link") {
		t.Errorf("unowned symlink to owned copy should show ✓ Codex:\n%s", view)
	}

	// Replacing an actually owned copy with a symlink must still warn ! link (even under a symlinked parent dir).
	realParent := filepath.Join(home, "dotfiles-claude")
	if err := os.MkdirAll(filepath.Join(realParent, "skills"), 0o755); err != nil {
		t.Fatal(err)
	}
	symClaudeDir := filepath.Join(home, "sym-claude", "skills")
	if err := os.MkdirAll(filepath.Dir(symClaudeDir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(realParent, "skills"), symClaudeDir); err != nil {
		t.Fatal(err)
	}
	if err := skills.Install(s, symClaudeDir); err != nil {
		t.Fatal(err)
	}
	symOwnedReal, _ := filepath.EvalSymlinks(filepath.Join(symClaudeDir, "linked-managed"))
	if err := os.RemoveAll(filepath.Join(symClaudeDir, "linked-managed")); err != nil {
		t.Fatal(err)
	}
	// Replace owned path with symlink pointing to another owned copy.
	if err := os.Symlink(claudePath, filepath.Join(symClaudeDir, "linked-managed")); err != nil {
		t.Fatal(err)
	}
	symAgent := agents.Agent{Name: "DotClaude", Command: "custom:dot", ConfigDir: symClaudeDir, Folders: []string{symClaudeDir}, Custom: true}
	m2 := NewModel(Options{
		Home:        home,
		ConfigPath:  cfgPath,
		StatePath:   statePath,
		CacheDir:    cacheDir,
		Config:      store.Config{Agents: []string{"claude", "custom:dot"}},
		ConfigFound: true,
		State: store.State{
			Skills: []store.SkillRecord{
				{Name: "linked-managed", Source: "owner/linked-managed", Hash: s.Hash, Agents: []string{"claude", "custom:dot"}, Owned: []string{claudeReal, symOwnedReal}},
			},
		},
		AllAgents:  append(slices.Clone(all), symAgent),
		Detections: dets,
		LookPath:   lookPath,
		InitialTab: TabInstalled,
	})
	m2, _ = updateModel(m2, tea.WindowSizeMsg{Width: 120, Height: 30})
	if !strings.Contains(squeeze(m2.View().Content), "! DotClaude link") {
		t.Errorf("owned copy replaced by symlink under symlinked parent should warn ! link:\n%s", m2.View().Content)
	}
}

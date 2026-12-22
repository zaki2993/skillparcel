package tui

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"github.com/zaki2993/skillparcel/internal/registry"
	"github.com/zaki2993/skillparcel/internal/skills"
	"github.com/zaki2993/skillparcel/internal/store"
	"github.com/zaki2993/skillparcel/internal/update"
)

// newManagedModel installs s for each agent in installed and tracks it with recAgents.
func newManagedModel(t *testing.T, s *skills.Skill, selected, installed, recAgents []string) (Model, map[string]string) {
	t.Helper()
	home, cfgPath, statePath, cacheDir, all, dets, lookPath := newInstallTestEnv(t, selected)
	folders := map[string]string{
		"codex":  filepath.Join(home, ".agents", "skills"),
		"claude": filepath.Join(home, ".claude", "skills"),
	}
	rec := store.SkillRecord{Name: s.Name, Source: "https://github.com/acme/repo/tree/abc/" + s.Name, Hash: s.Hash, Agents: recAgents, Results: map[string]store.Result{}}
	paths := map[string]string{}
	for _, id := range installed {
		if err := skills.Install(s, folders[id]); err != nil {
			t.Fatal(err)
		}
		real, err := filepath.EvalSymlinks(filepath.Join(folders[id], s.Name))
		if err != nil {
			t.Fatal(err)
		}
		paths[id] = real
		rec.Owned = append(rec.Owned, real)
		rec.Results[id] = store.Result{Path: real, Installed: true}
	}
	st := store.State{Skills: []store.SkillRecord{rec}}
	if err := store.SaveState(statePath, st); err != nil {
		t.Fatal(err)
	}
	m := NewModel(Options{
		Home: home, ConfigPath: cfgPath, StatePath: statePath, CacheDir: cacheDir,
		Config: store.Config{Agents: selected}, ConfigFound: true, State: st,
		AllAgents: all, Detections: dets, LookPath: lookPath, InitialTab: TabInstalled,
	})
	m, _ = updateModel(m, tea.WindowSizeMsg{Width: 110, Height: 34})
	return m, paths
}

func loadTestState(t *testing.T, m Model) store.State {
	t.Helper()
	st, err := store.LoadState(m.statePath)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func TestRemoveForgetsAgentThatLostItsCopy(t *testing.T) {
	s := makeTempSkill(t, "demo", "demo", "Demo.", nil)
	m, paths := newManagedModel(t, s, []string{"codex", "claude"}, []string{"codex", "claude"}, []string{"codex", "claude"})
	edited := filepath.Join(paths["claude"], "notes.txt")
	if err := os.WriteFile(edited, []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	m.refreshInstalledCache()

	m, _ = updateModel(m, keyPress('d', "d", 0))
	m, _ = updateModel(m, keyPress(tea.KeyLeft, "", 0))
	m, _ = updateModel(m, keyPress(tea.KeyEnter, "", 0))

	if _, err := os.Stat(paths["codex"]); !os.IsNotExist(err) {
		t.Errorf("codex copy still exists: %v", err)
	}
	if got, err := os.ReadFile(edited); err != nil || string(got) != "mine" {
		t.Errorf("edited claude copy changed: %q %v", got, err)
	}
	st := loadTestState(t, m)
	if len(st.Skills) != 1 || !slices.Equal(st.Skills[0].Agents, []string{"claude"}) {
		t.Fatalf("agents after remove = %+v, want only claude", st.Skills)
	}
	if _, ok := st.Skills[0].Results["codex"]; ok {
		t.Errorf("codex result kept: %+v", st.Skills[0].Results)
	}
	if m.installedItems[0].CanRepair {
		t.Error("repair would restore the copy the user just removed")
	}
}

func TestRemoveThatChangesNothingDoesNotWriteState(t *testing.T) {
	s := makeTempSkill(t, "demo", "demo", "Demo.", nil)
	m, paths := newManagedModel(t, s, []string{"codex"}, []string{"codex"}, []string{"codex"})
	m, _ = updateModel(m, keyPress('d', "d", 0))
	// The user edits the copy while the dialog is open, so the removal is refused.
	if err := os.WriteFile(filepath.Join(paths["codex"], "notes.txt"), []byte("mine"), 0o644); err != nil {
		t.Fatal(err)
	}
	past := time.Now().Add(-time.Hour).Truncate(time.Second)
	if err := os.Chtimes(m.statePath, past, past); err != nil {
		t.Fatal(err)
	}
	m, _ = updateModel(m, keyPress(tea.KeyLeft, "", 0))
	m, _ = updateModel(m, keyPress(tea.KeyEnter, "", 0))

	if _, err := os.Stat(filepath.Join(paths["codex"], "notes.txt")); err != nil {
		t.Fatalf("edited copy was deleted: %v", err)
	}
	info, err := os.Stat(m.statePath)
	if err != nil {
		t.Fatal(err)
	}
	if !info.ModTime().Equal(past) {
		t.Error("state.json was written although nothing changed")
	}
}

func installPreviewFor(t *testing.T, m Model, s *skills.Skill) Model {
	t.Helper()
	next, _ := m.openDepPreview([]PreparedSkill{{Item: DiscoverItem{Key: s.Name, Name: s.Name}, Skill: s}}, nil, nil, "")
	m = next.(Model)
	if m.modal.kind != modalInstallPreview {
		t.Fatalf("no install preview: kind=%v status=%q", m.modal.kind, m.status)
	}
	return m
}

func TestInstallTracksOnlyAgentsThatGotACopy(t *testing.T) {
	s := makeTempSkill(t, "demo", "demo", "Demo.", nil)
	home, cfgPath, statePath, cacheDir, all, dets, lookPath := newInstallTestEnv(t, []string{"codex", "claude"})
	other := makeTempSkill(t, "demo", "demo", "A different personal skill.", nil)
	if err := skills.Install(other, filepath.Join(home, ".claude", "skills")); err != nil {
		t.Fatal(err)
	}
	m := NewModel(Options{
		Home: home, ConfigPath: cfgPath, StatePath: statePath, CacheDir: cacheDir,
		Config: store.Config{Agents: []string{"codex", "claude"}}, ConfigFound: true,
		AllAgents: all, Detections: dets, LookPath: lookPath,
	})
	m = installPreviewFor(t, m, s)
	m.confirmInstall()

	st := loadTestState(t, m)
	if len(st.Skills) != 1 || !slices.Equal(st.Skills[0].Agents, []string{"codex"}) {
		t.Fatalf("agents = %+v, want only codex", st.Skills)
	}
	got, err := skills.Read(filepath.Join(home, ".claude", "skills", "demo"))
	if err != nil || got.Hash != other.Hash {
		t.Errorf("personal claude skill changed: %v", err)
	}
}

func TestReinstallOfSameFilesKeepsTrackedSource(t *testing.T) {
	s := makeTempSkill(t, "demo", "demo", "Demo.", nil)
	m, _ := newManagedModel(t, s, []string{"codex", "claude"}, []string{"codex"}, []string{"codex"})
	want := m.state.Skills[0].Source
	m = installPreviewFor(t, m, s)
	m.confirmInstall()

	rec := loadTestState(t, m).Skills[0]
	if rec.Source != want {
		t.Errorf("source = %q, want %q", rec.Source, want)
	}
	if !slices.Contains(rec.Agents, "claude") || len(rec.Owned) != 2 {
		t.Errorf("new claude copy is not tracked: %+v", rec)
	}
}

func TestRepairSkipsSelectedAgentThatNeverHadTheSkill(t *testing.T) {
	s := makeTempSkill(t, "demo", "demo", "Demo.", nil)
	m, _ := newManagedModel(t, s, []string{"codex", "claude"}, []string{"codex"}, []string{"codex"})
	if m.installedItems[0].CanRepair {
		t.Fatal("repair offered for an agent that never had the skill")
	}
	m, _ = updateModel(m, keyPress('r', "r", 0))
	if m.modal.kind != modalNone || !strings.Contains(m.status, "Press s to share") {
		t.Fatalf("kind=%v status=%q", m.modal.kind, m.status)
	}
	if _, err := os.Stat(filepath.Join(m.home, ".claude", "skills", "demo")); !os.IsNotExist(err) {
		t.Errorf("repair wrote a claude copy: %v", err)
	}
}

func TestInstalledTextIsSanitized(t *testing.T) {
	s := makeTempSkill(t, "demo", "demo", `"Bad \e[2J\e[31mtext"`, nil)
	m, _ := newManagedModel(t, s, []string{"codex"}, []string{"codex"}, []string{"codex"})
	m.installedItems[0].Source = "https://example.com/\x1b[2Jx"
	if strings.ContainsRune(m.installedItems[0].Description, '\x1b') {
		t.Errorf("description has an escape: %q", m.installedItems[0].Description)
	}
	if strings.Contains(m.renderInstalledInspector(70, 40), "\x1b[2J") {
		t.Error("inspector prints a raw terminal escape")
	}
}

func TestManagedHealthLabelShowsErrors(t *testing.T) {
	if got := managedHealthLabel(2, 1, 0, 0, 0, 1); got != "error" {
		t.Errorf("one unreadable copy: %q, want error", got)
	}
	if got := managedHealthLabel(0, 0, 0, 0, 0, 1); got != "error" {
		t.Errorf("unassigned unreadable copy: %q, want error", got)
	}
	if got := managedHealthLabel(2, 2, 0, 0, 0, 0); got != "2/2" {
		t.Errorf("healthy: %q, want 2/2", got)
	}
}

func TestPersonalSkillInstallsMissingDepsFromItsFolder(t *testing.T) {
	m := newDepsTestModel(t, nil)
	pack := filepath.Join(t.TempDir(), "pack")
	mainDir := writeDepSkill(t, pack, "main-skill", "Read [helper](../helper-skill/SKILL.md).\n")
	writeDepSkill(t, pack, "helper-skill", "Helper.\n")
	m.tab = TabInstalled
	m.installedItems = []installedSkillItem{{Name: "main-skill", ReadableDir: mainDir, Deps: []skills.DepStatus{{Name: "helper-skill"}}}}
	m, _ = pressKey(t, m, 'i')
	if m.modal.kind != modalInstallPreview || !strings.Contains(stripStyles(m.renderInstallPreviewModal(100, 40)), "[x] helper-skill") {
		t.Fatalf("kind=%v status=%q", m.modal.kind, m.status)
	}
}

func TestMissingDepsFooterShowsUpdateAll(t *testing.T) {
	m := newDepsTestModel(t, nil)
	m.tab = TabInstalled
	m.installedItems = ghInstalledItem("helper")
	for _, w := range []int{30, 60, 90, 120, 140} {
		if footer := stripStyles(m.renderFooter(w)); !strings.Contains(footer, "u/U") {
			t.Errorf("width %d: %q has no u/U", w, footer)
		}
	}
}

func TestStaleUpdateResultsAreDropped(t *testing.T) {
	s := makeTempSkill(t, "demo", "demo", "Demo.", nil)
	m, _ := newManagedModel(t, s, []string{"codex"}, []string{"codex"}, []string{"codex"})
	stale := update.Plan{Record: store.SkillRecord{Name: "demo", Hash: "old"}, Status: update.StatusUpdateAvailable}

	one, _ := updateModel(m, updateCheckedOneMsg{seq: m.updateSeq, plan: stale})
	if one.modal.kind == modalUpdatePreview || one.updateAvailable["demo"] || !strings.Contains(one.status, "changed during the check") {
		t.Errorf("one: kind=%v status=%q", one.modal.kind, one.status)
	}
	all, _ := updateModel(m, updateCheckedAllMsg{seq: m.updateSeq, plans: []update.Plan{stale}})
	if all.updateAvailable["demo"] || !strings.Contains(all.status, "changed during the check") {
		t.Errorf("all: badges=%v status=%q", all.updateAvailable, all.status)
	}
}

func TestStaleUpdateBadgeIsCleared(t *testing.T) {
	s := makeTempSkill(t, "demo", "demo", "Demo.", nil)
	setup := func() Model {
		m, _ := newManagedModel(t, s, []string{"codex"}, []string{"codex"}, []string{"codex"})
		m.updateAvailable = map[string]bool{"demo": true}
		return m
	}
	// Same files, but tracked from another repo when the check started.
	stale := update.Plan{Record: store.SkillRecord{Name: "demo", Hash: s.Hash, Source: "https://github.com/other/repo"}, Status: update.StatusNoSkillChanges}
	m, _ := updateModel(setup(), updateCheckedOneMsg{plan: stale})
	if m.updateAvailable["demo"] || !strings.Contains(m.status, "changed during the check") {
		t.Errorf("one: badge=%v status=%q", m.updateAvailable, m.status)
	}
	m, _ = updateModel(setup(), updateCheckedAllMsg{plans: []update.Plan{stale}})
	if m.updateAvailable["demo"] {
		t.Error("all: old badge kept")
	}
	m = setup()
	m, _ = updateModel(m, keyPress('d', "d", 0))
	m, _ = updateModel(m, keyPress(tea.KeyLeft, "", 0))
	m, _ = updateModel(m, keyPress(tea.KeyEnter, "", 0))
	if len(m.state.Skills) != 0 || m.updateAvailable["demo"] {
		t.Errorf("remove: skills=%d badge=%v", len(m.state.Skills), m.updateAvailable)
	}
	// A new version installed after the old copy was deleted by hand.
	m = setup()
	if err := os.RemoveAll(m.state.Skills[0].Owned[0]); err != nil {
		t.Fatal(err)
	}
	m = installPreviewFor(t, m, makeTempSkill(t, "demo", "demo", "Version two.", nil))
	m.confirmInstall()
	if m.state.Skills[0].Hash == s.Hash || m.updateAvailable["demo"] {
		t.Errorf("replace: %+v badge=%v", m.state.Skills[0], m.updateAvailable)
	}
	// A failed save keeps the old state, so the badge stays too.
	m = setup()
	m, _ = updateModel(m, keyPress('d', "d", 0))
	dir := filepath.Dir(m.statePath)
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chmod(dir, 0o700) })
	m, _ = updateModel(m, keyPress(tea.KeyLeft, "", 0))
	m, _ = updateModel(m, keyPress(tea.KeyEnter, "", 0))
	if strings.Contains(m.status, "cannot save state") && !m.updateAvailable["demo"] {
		t.Error("badge cleared although the state was not saved")
	}
}

func TestDiscoverViewerReportsLookupError(t *testing.T) {
	want := errors.New("rate limited")
	msg := fetchDiscoverViewer(context.Background(), 1, DiscoverItem{Repo: "acme/demo", SkillID: "x"},
		func(context.Context, string, string) (registry.Detail, error) { return registry.Detail{}, want })
	if !errors.Is(msg.err, want) {
		t.Errorf("err = %v, want %v", msg.err, want)
	}
}

func TestFitTextInputKeepsCursorVisible(t *testing.T) {
	in := textinput.New()
	in.Prompt = ""
	in.SetValue("/home/someone/a/very/long/folder/END")
	in.CursorEnd()
	in.Focus()
	fitTextInput(&in, 10)
	if got := stripStyles(in.View()); !strings.Contains(got, "END") {
		t.Errorf("view = %q, want the end of the text", got)
	}
	in.SetCursor(0)
	fitTextInput(&in, 10)
	if got := stripStyles(in.View()); in.Position() != 0 || !strings.HasPrefix(got, "/home") {
		t.Errorf("view = %q at %d, want the start of the text", got, in.Position())
	}
}

func TestDiscoverFolderURLBrowsesItsRepo(t *testing.T) {
	for _, q := range []string{"https://github.com/acme/pack/tree/main/skills/demo", "github.com/acme/pack", "GitHub.com/acme/pack", "https://GitHub.com/acme/pack"} {
		m := newDepsTestModel(t, nil)
		m.tab = TabDiscover
		m.searchInput.SetValue(q)
		m.onDiscoverQueryChanged()
		if !m.discoverRepoMode || m.discoverRepoQuery != "acme/pack" {
			t.Errorf("%s: repo mode=%v query=%q", q, m.discoverRepoMode, m.discoverRepoQuery)
		}
	}
}

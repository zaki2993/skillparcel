package tui

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/zaki2993/skillparcel/internal/github"
	"github.com/zaki2993/skillparcel/internal/skills"
	"github.com/zaki2993/skillparcel/internal/store"
)

func TestPrepareInstallAndPreviewToggleDependencies(t *testing.T) {
	const sha = "1111111111111111111111111111111111111111"
	archive := makeZipArchive(t, "owner-repo-"+sha, map[string]string{
		"skills/phase-loop/SKILL.md":        "---\nname: phase-loop\ndescription: Phased loop.\ndepends:\n  - ext/missing-repo\n---\nRead [full-stop](../full-stop/SKILL.md), [already](../already-here/SKILL.md), and [esc](../../../etc/SKILL.md).\n",
		"skills/full-stop/SKILL.md":         "---\nname: full-stop\ndescription: Stop at PR gate.\ndepends:\n  - ext/transitive-other\n---\nRead [full-send](../full-send/SKILL.md) and [shared](../shared-dir/SKILL.md).\n",
		"skills/full-send/SKILL.md":         "---\nname: full-send\ndescription: Ship PR.\n---\nRun scripts/check.sh\n",
		"skills/full-send/scripts/check.sh": "#!/bin/sh\necho ok\n",
		"skills/already-here/SKILL.md":      "---\nname: already-here\ndescription: Already installed.\n---\nDone.\n",
		"skills/shared-dir/SKILL.md":        "---\nname: shared-tool\ndescription: Shared helper.\n---\nHelper.\n",
	})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/owner/repo/commits/HEAD":
			_, _ = w.Write([]byte(sha + "\n"))
		case "/repos/owner/repo/zipball/" + sha:
			_, _ = w.Write(archive)
		default:
			http.NotFound(w, r)
		}
	}))
	oldBase := github.BaseURL
	github.BaseURL = srv.URL
	t.Cleanup(func() {
		github.BaseURL = oldBase
		srv.Close()
	})

	home, cfgPath, statePath, cacheDir, all, dets, lookPath := newInstallTestEnv(t, []string{"codex"})

	// Pre-install already-here into Codex so preview omits it from optional deps.
	alreadyDir := filepath.Join(home, ".agents", "skills", "already-here")
	if err := os.MkdirAll(alreadyDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(alreadyDir, "SKILL.md"), []byte("---\nname: already-here\ndescription: Already installed.\n---\nDone.\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	items := []DiscoverItem{{
		Key:  catalogKey("owner/repo", "skills/phase-loop"),
		Name: "phase-loop",
		Repo: "owner/repo",
		Path: "skills/phase-loop",
	}}
	prepared, err := prepareInstall(context.Background(), items)
	if err != nil {
		t.Fatalf("prepareInstall failed: %v", err)
	}
	if len(prepared) != 5 { // phase-loop + full-stop + already-here + full-send + shared-tool
		t.Fatalf("len(prepared) = %d, want 5", len(prepared))
	}

	m := NewModel(Options{
		Home:         home,
		ConfigPath:   cfgPath,
		StatePath:    statePath,
		CacheDir:     cacheDir,
		Config:       store.Config{Agents: []string{"codex"}},
		ConfigFound:  true,
		AllAgents:    all,
		Detections:   dets,
		LookPath:     lookPath,
		ActiveAgents: []string{"Codex"},
	})
	m.width, m.height = 100, 32
	entries := m.buildInstallPreview(prepared)
	m.openInstallPreviewModal(entries)

	rendered := stripStyles(m.renderInstallPreviewModal(96, 40))
	for _, want := range []string{
		"phase-loop",
		"Unresolved dependency: ext/missing-repo",
		"Unresolved dependency: ext/transitive-other",
		"Dependencies (2 of 3 selected)",
		"[x] full-stop",
		"[ ] full-send",
		"[x] shared-tool",
		"needed by phase-loop",
		"needed by full-stop",
		"! 1 script — opt-in",
	} {
		if !strings.Contains(rendered, want) {
			t.Errorf("preview modal missing %q:\n%s", want, rendered)
		}
	}
	if strings.Contains(rendered, "[ ] already-here") {
		t.Errorf("preview modal should omit already-installed dep already-here:\n%s", rendered)
	}

	// "a" selects every dep when one is unchecked, then clears them all.
	next, _ := m.updateInstallPreviewModal(tea.KeyPressMsg{Code: 'a', Text: "a"})
	m = next.(Model)
	if v := stripStyles(m.renderInstallPreviewModal(96, 40)); !strings.Contains(v, "Dependencies (3 of 3 selected)") || !strings.Contains(v, "[x] full-send") {
		t.Fatalf("after a expected all deps selected:\n%s", v)
	}
	next, _ = m.updateInstallPreviewModal(tea.KeyPressMsg{Code: 'a', Text: "a"})
	m = next.(Model)
	if v := stripStyles(m.renderInstallPreviewModal(96, 40)); !strings.Contains(v, "Dependencies (0 of 3 selected)") || !strings.Contains(v, "[ ] full-stop") {
		t.Fatalf("after second a expected no deps selected:\n%s", v)
	}

	// Check full-stop: its clean helper shared-tool follows; scripted full-send stays unchecked.
	next, _ = m.updateInstallPreviewModal(tea.KeyPressMsg{Code: tea.KeySpace})
	m = next.(Model)
	afterToggle := stripStyles(m.renderInstallPreviewModal(96, 28))
	if !strings.Contains(afterToggle, "[x] full-stop") || !strings.Contains(afterToggle, "[ ] full-send") || !strings.Contains(afterToggle, "[x] shared-tool") {
		t.Fatalf("after Space toggle expected full-stop and shared-tool checked, full-send unchecked:\n%s", afterToggle)
	}
	if !strings.Contains(afterToggle, "Install 1 skill + 2 deps?") {
		t.Errorf("expected updated modal title with + 2 deps:\n%s", afterToggle)
	}

	// Confirm install with Enter.
	next, _ = m.updateInstallPreviewModal(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(Model)

	if _, err := os.Stat(filepath.Join(home, ".agents", "skills", "phase-loop", "SKILL.md")); err != nil {
		t.Errorf("phase-loop not installed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, ".agents", "skills", "full-stop", "SKILL.md")); err != nil {
		t.Errorf("checked dep full-stop not installed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, ".agents", "skills", "full-send", "SKILL.md")); err == nil {
		t.Errorf("unchecked dep full-send should not be installed")
	}

	saved, err := store.LoadState(statePath)
	if err != nil {
		t.Fatal(err)
	}
	idx := slices.IndexFunc(saved.Skills, func(r store.SkillRecord) bool { return r.Name == "phase-loop" })
	if idx < 0 {
		t.Fatalf("phase-loop missing from state.json: %+v", saved.Skills)
	}
	if !slices.Contains(saved.Skills[idx].Depends, "full-stop") {
		t.Errorf("phase-loop Depends = %v, want full-stop", saved.Skills[idx].Depends)
	}
	if slices.Contains(saved.Skills[idx].Depends, "etc") {
		t.Errorf("phase-loop Depends leaked escaped link etc: %v", saved.Skills[idx].Depends)
	}
	fsRecIdx := slices.IndexFunc(saved.Skills, func(r store.SkillRecord) bool { return r.Name == "full-stop" })
	if fsRecIdx < 0 || !slices.Contains(saved.Skills[fsRecIdx].Depends, "shared-tool") {
		t.Errorf("full-stop Depends = %+v, want shared-tool", saved.Skills)
	}
	if slices.Contains(saved.Skills[fsRecIdx].Depends, "shared-dir") {
		t.Errorf("full-stop Depends leaked folder basename shared-dir: %v", saved.Skills[fsRecIdx].Depends)
	}

	// Installed tab shows live dependency status for full-stop (✓) and full-send (✗ missing).
	fsIdx := slices.IndexFunc(m.installedItems, func(it installedSkillItem) bool { return it.Name == "full-stop" })
	if fsIdx < 0 {
		t.Fatalf("full-stop not in installedItems")
	}
	m.installedCursor = fsIdx
	inspector := m.renderInstalledInspector(60, 24)
	if !strings.Contains(inspector, "Dependencies") || !strings.Contains(inspector, "full-send ✗ missing") {
		t.Errorf("inspector missing dep warning for full-stop:\n%s", inspector)
	}
	plIdx := slices.IndexFunc(m.installedItems, func(it installedSkillItem) bool { return it.Name == "phase-loop" })
	m.installedCursor = plIdx
	plInspector := m.renderInstalledInspector(60, 24)
	if !strings.Contains(plInspector, "full-stop ✓") {
		t.Errorf("inspector missing present dep full-stop ✓:\n%s", plInspector)
	}

	// Remove modal on full-stop warns that phase-loop depends on it and defaults to Cancel.
	m.installedCursor = fsIdx
	m.startRemoveFocused()
	if m.modal.kind != modalRemoveConfirm || m.modal.removeChoice != 1 {
		t.Fatalf("expected remove modal defaulting to Cancel, got kind=%d choice=%d", m.modal.kind, m.modal.removeChoice)
	}
	removeView := m.renderRemoveConfirmModal(76, 20)
	if !strings.Contains(removeView, "Required by installed skill: phase-loop") {
		t.Errorf("remove modal missing dependent warning:\n%s", removeView)
	}

	// Confirm remove of full-stop: phase-loop must stay untouched on disk.
	m.modal.removeChoice = 0
	m.confirmRemove()
	if _, err := os.Stat(filepath.Join(home, ".agents", "skills", "phase-loop", "SKILL.md")); err != nil {
		t.Errorf("dependent skill phase-loop was unexpectedly deleted: %v", err)
	}
}

func TestShareModalWarnsOnMissingDepsAndRespectsUnselectedAgents(t *testing.T) {
	home, cfgPath, statePath, cacheDir, all, dets, lookPath := newInstallTestEnv(t, []string{"codex", "claude"})
	codexDir := filepath.Join(home, ".agents", "skills")
	piDir := filepath.Join(home, ".pi", "agent", "skills")
	if err := os.MkdirAll(filepath.Join(codexDir, "runner"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(codexDir, "runner", "SKILL.md"),
		[]byte("---\nname: runner\ndescription: Runner.\ndepends: [helper-pi, missing-x]\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Put helper-pi only in unselected Pi folder: must still show as missing for selected agents.
	if err := os.MkdirAll(filepath.Join(piDir, "helper-pi"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(piDir, "helper-pi", "SKILL.md"),
		[]byte("---\nname: helper-pi\ndescription: Pi helper.\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	m := NewModel(Options{
		Home:         home,
		ConfigPath:   cfgPath,
		StatePath:    statePath,
		CacheDir:     cacheDir,
		Config:       store.Config{Agents: []string{"codex", "claude"}},
		ConfigFound:  true,
		AllAgents:    all,
		Detections:   dets,
		LookPath:     lookPath,
		ActiveAgents: []string{"Codex", "Claude Code"},
	})
	m.width, m.height = 100, 30
	idx := slices.IndexFunc(m.installedItems, func(it installedSkillItem) bool { return it.Name == "runner" })
	if idx < 0 {
		t.Fatalf("runner not in installedItems")
	}
	m.installedCursor = idx
	m.startShareFocused()
	if m.modal.kind != modalShareConfirm {
		t.Fatalf("expected share modal, got %d (status: %s)", m.modal.kind, m.status)
	}
	shareView := m.renderShareConfirmModal(76, 20)
	if !strings.Contains(shareView, "Missing dependencies: helper-pi, missing-x") {
		t.Errorf("share modal missing dependency warning:\n%s", shareView)
	}
	// Ensure helper-pi is recognized as parsed dep.
	if s, err := skills.Read(filepath.Join(codexDir, "runner")); err != nil || len(s.Depends) != 2 {
		t.Errorf("runner Depends = %v, err=%v", s, err)
	}
}

func TestConfirmSharePreservesManagedDepends(t *testing.T) {
	home, cfgPath, statePath, cacheDir, all, dets, lookPath := newInstallTestEnv(t, []string{"codex", "claude"})
	codexSkillDir := filepath.Join(home, ".agents", "skills", "owner-skill")
	if err := os.MkdirAll(codexSkillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	md := "---\nname: owner-skill\ndescription: Links mismatched folder.\n---\nRead [shared](../shared-dir/SKILL.md).\n"
	if err := os.WriteFile(filepath.Join(codexSkillDir, "SKILL.md"), []byte(md), 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := skills.Read(codexSkillDir)
	if err != nil {
		t.Fatal(err)
	}
	realPath, _ := filepath.EvalSymlinks(codexSkillDir)
	initialState := store.State{Skills: []store.SkillRecord{{
		Name:    "owner-skill",
		Source:  "owner/repo",
		Hash:    s.Hash,
		Agents:  []string{"codex"},
		Owned:   []string{realPath},
		Results: map[string]store.Result{"codex": {Path: codexSkillDir, Installed: true}},
		Depends: []string{"shared-tool"},
	}}}
	if err := store.SaveState(statePath, initialState); err != nil {
		t.Fatal(err)
	}

	m := NewModel(Options{
		Home:         home,
		ConfigPath:   cfgPath,
		StatePath:    statePath,
		CacheDir:     cacheDir,
		Config:       store.Config{Agents: []string{"codex", "claude"}},
		ConfigFound:  true,
		State:        initialState,
		AllAgents:    all,
		Detections:   dets,
		LookPath:     lookPath,
		ActiveAgents: []string{"Codex", "Claude Code"},
	})
	idx := slices.IndexFunc(m.installedItems, func(it installedSkillItem) bool { return it.Name == "owner-skill" })
	if idx < 0 {
		t.Fatal("owner-skill missing from installedItems")
	}
	m.installedCursor = idx
	m.startShareFocused()
	if m.modal.kind != modalShareConfirm {
		t.Fatalf("expected share modal, got %d (%s)", m.modal.kind, m.status)
	}
	m.confirmShare()

	saved, err := store.LoadState(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if len(saved.Skills) != 1 {
		t.Fatalf("expected 1 state record, got %+v", saved.Skills)
	}
	if !slices.Equal(saved.Skills[0].Depends, []string{"shared-tool"}) {
		t.Errorf("confirmShare leaked raw deps: got %v, want [shared-tool]", saved.Skills[0].Depends)
	}
}

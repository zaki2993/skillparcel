package tui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/zaki2993/skillparcel/internal/github"
	"github.com/zaki2993/skillparcel/internal/skills"
	"github.com/zaki2993/skillparcel/internal/store"
)

func writeDepSkill(t *testing.T, parent, name, body string) string {
	t.Helper()
	dir := filepath.Join(parent, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	md := "---\nname: " + name + "\ndescription: " + name + " skill.\n---\n" + body
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(md), 0o644); err != nil {
		t.Fatal(err)
	}
	return dir
}

var ansiSeq = regexp.MustCompile(`\x1b\[[0-9;:]*[A-Za-z]`)

func stripStyles(s string) string { return ansiSeq.ReplaceAllString(s, "") }

func newDepsTestModel(t *testing.T, prep func(ctx context.Context, items []DiscoverItem) ([]PreparedSkill, error)) Model {
	t.Helper()
	home, cfgPath, statePath, cacheDir, all, dets, lookPath := newInstallTestEnv(t, []string{"codex"})
	m := NewModel(Options{
		Home:             home,
		ConfigPath:       cfgPath,
		StatePath:        statePath,
		CacheDir:         cacheDir,
		Config:           store.Config{Agents: []string{"codex"}},
		ConfigFound:      true,
		AllAgents:        all,
		Detections:       dets,
		LookPath:         lookPath,
		ActiveAgents:     []string{"Codex"},
		PrepareInstallFn: prep,
	})
	m.width, m.height = 110, 34
	return m
}

func pressKey(t *testing.T, m Model, r rune) (Model, tea.Cmd) {
	t.Helper()
	next, cmd := m.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	return next.(Model), cmd
}

func TestRepoFromSource(t *testing.T) {
	cases := map[string]string{
		"https://github.com/t3dotgg/tstack/tree/abc123/skills/full-stop": "t3dotgg/tstack",
		"https://github.com/owner/repo":                                  "owner/repo",
		"https://github.com/owner/repo/tree/sha":                         "owner/repo",
	}
	for src, want := range cases {
		repo, ok := repoFromSource(src)
		if !ok || repo.String() != want {
			t.Errorf("repoFromSource(%q) = %q, %v; want %q", src, repo.String(), ok, want)
		}
	}
	for _, src := range []string{"", "/home/u/pack/skill", "https://gitlab.com/a/b", "https://github.com/onlyowner"} {
		if _, ok := repoFromSource(src); ok {
			t.Errorf("repoFromSource(%q) should fail", src)
		}
	}
}

func TestPreviewConflictDepStartsUnchecked(t *testing.T) {
	m := newDepsTestModel(t, nil)
	src := t.TempDir()
	mainDir := writeDepSkill(t, src, "main-skill", "Main.\n")
	cleanDir := writeDepSkill(t, src, "clean-dep", "Clean.\n")
	conflictDir := writeDepSkill(t, src, "conflict-dep", "Repo copy.\n")
	writeDepSkill(t, filepath.Join(m.home, ".agents", "skills"), "conflict-dep", "Different local copy.\n")

	read := func(dir string) *skills.Skill {
		s, err := skills.ReadSource(dir)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	entries := m.buildInstallPreview([]PreparedSkill{
		{Item: DiscoverItem{Name: "main-skill"}, Skill: read(mainDir)},
		{Item: DiscoverItem{Name: "clean-dep"}, Skill: read(cleanDir), IsDep: true, RequiredBy: []string{"main-skill"}},
		{Item: DiscoverItem{Name: "conflict-dep"}, Skill: read(conflictDir), IsDep: true, RequiredBy: []string{"main-skill"}},
	})
	m.openInstallPreviewModal(entries)
	view := stripStyles(m.renderInstallPreviewModal(100, 40))
	for _, want := range []string{"[x] clean-dep", "[ ] conflict-dep", "! conflict — opt-in", "Dependencies (1 of 2 selected)"} {
		if !strings.Contains(view, want) {
			t.Errorf("preview missing %q:\n%s", want, view)
		}
	}

	footer := stripStyles(m.renderFooter(110))
	for _, want := range []string{"space toggle", "a all", "enter confirm"} {
		if !strings.Contains(footer, want) {
			t.Errorf("preview footer missing %q: %q", want, footer)
		}
	}
}

func TestInstalledInstallMissingDepsFromGitHub(t *testing.T) {
	src := t.TempDir()
	depDir := writeDepSkill(t, src, "babysit-pr", "Babysit.\n")
	var gotItems []DiscoverItem
	m := newDepsTestModel(t, func(ctx context.Context, items []DiscoverItem) ([]PreparedSkill, error) {
		gotItems = items
		s, err := skills.ReadSource(depDir)
		if err != nil {
			return nil, err
		}
		return []PreparedSkill{{Item: items[0], Skill: s}}, nil
	})
	m.tab = TabInstalled
	m.installedItems = []installedSkillItem{{
		Name:    "full-stop",
		Managed: true,
		Source:  "https://github.com/t3dotgg/tstack/tree/abc123/skills/full-stop",
		Deps:    []skills.DepStatus{{Name: "babysit-pr"}},
	}}
	m.installedCursor = 0

	if footer := stripStyles(m.renderFooter(120)); !strings.Contains(footer, "i install deps") {
		t.Errorf("Installed footer missing i hint: %q", footer)
	}
	if view := stripStyles(m.renderInstalledInspector(60, 24)); !strings.Contains(view, "Press i to install missing dependencies.") {
		t.Errorf("inspector missing i hint:\n%s", view)
	}

	m, cmd := pressKey(t, m, 'i')
	if cmd == nil || m.modal.kind != modalInstallLoading {
		t.Fatalf("expected loading modal, got kind=%d cmd=%v", m.modal.kind, cmd)
	}
	next, _ := m.Update(cmd())
	m = next.(Model)
	if len(gotItems) != 1 || gotItems[0].Repo != "t3dotgg/tstack" || gotItems[0].SkillID != "babysit-pr" {
		t.Fatalf("prepare items = %+v", gotItems)
	}
	if m.modal.kind != modalInstallPreview {
		t.Fatalf("expected install preview, got kind=%d status=%q", m.modal.kind, m.status)
	}
	view := stripStyles(m.renderInstallPreviewModal(100, 40))
	for _, want := range []string{"Install 1 dependency?", "[x] babysit-pr", "needed by full-stop", "~/.agents/skills/babysit-pr"} {
		if !strings.Contains(view, want) {
			t.Errorf("preview missing %q:\n%s", want, view)
		}
	}
}

func TestInstalledInstallMissingDepsFallsBackToDiscover(t *testing.T) {
	m := newDepsTestModel(t, func(ctx context.Context, items []DiscoverItem) ([]PreparedSkill, error) {
		return nil, errSkillNotInRepo
	})
	m.tab = TabInstalled
	m.installedItems = []installedSkillItem{{
		Name:    "full-stop",
		Managed: true,
		Source:  "https://github.com/t3dotgg/tstack/tree/abc123/skills/full-stop",
		Deps:    []skills.DepStatus{{Name: "external-helper"}},
	}}

	m, cmd := pressKey(t, m, 'i')
	next, _ := m.Update(cmd())
	m = next.(Model)
	if m.tab != TabDiscover || m.searchInput.Value() != "external-helper" || m.modal.kind != modalNone {
		t.Fatalf("expected Discover search for external-helper, got tab=%d query=%q modal=%d", m.tab, m.searchInput.Value(), m.modal.kind)
	}
	if m.status != "Not found in the source repo: external-helper. Pick a source in Discover." {
		t.Errorf("status should be a plain sentence: %q", m.status)
	}

	// A personal skill has no known source: go straight to Discover.
	m = newDepsTestModel(t, nil)
	m.tab = TabInstalled
	m.installedItems = []installedSkillItem{{Name: "mine", Deps: []skills.DepStatus{{Name: "helper-x"}}}}
	m, _ = pressKey(t, m, 'i')
	if m.tab != TabDiscover || m.searchInput.Value() != "helper-x" {
		t.Fatalf("personal skill: tab=%d query=%q", m.tab, m.searchInput.Value())
	}
}

func TestInstalledInstallMissingDepsFromLocalParent(t *testing.T) {
	m := newDepsTestModel(t, nil)
	pack := filepath.Join(t.TempDir(), "pack")
	mainDir := writeDepSkill(t, pack, "main-skill", "Read [helper](../helper-skill/SKILL.md).\n")
	writeDepSkill(t, pack, "helper-skill", "Read [deep](../deep-skill/SKILL.md).\n")
	writeDepSkill(t, pack, "deep-skill", "Deep.\n")
	m.tab = TabInstalled
	m.installedItems = []installedSkillItem{{
		Name:    "main-skill",
		Managed: true,
		Source:  mainDir,
		Deps:    []skills.DepStatus{{Name: "helper-skill"}},
	}}

	m, _ = pressKey(t, m, 'i')
	if m.modal.kind != modalInstallPreview {
		t.Fatalf("expected install preview, got kind=%d status=%q", m.modal.kind, m.status)
	}
	view := stripStyles(m.renderInstallPreviewModal(100, 40))
	for _, want := range []string{"[x] helper-skill", "[x] deep-skill", "needed by helper-skill"} {
		if !strings.Contains(view, want) {
			t.Errorf("preview missing %q:\n%s", want, view)
		}
	}
	if strings.Contains(view, "[x] main-skill") || strings.Contains(view, "[ ] main-skill") {
		t.Errorf("preview should not offer the parent skill again:\n%s", view)
	}
}

func TestInstalledFooterHidesInstallDepsWhenNoneMissing(t *testing.T) {
	m := newDepsTestModel(t, nil)
	m.tab = TabInstalled
	m.installedItems = []installedSkillItem{{Name: "ok", Deps: []skills.DepStatus{{Name: "x", Present: true}}}}
	if footer := stripStyles(m.renderFooter(120)); strings.Contains(footer, "install deps") {
		t.Errorf("footer should hide i hint: %q", footer)
	}
}

func readDepSkill(t *testing.T, dir string) *skills.Skill {
	t.Helper()
	s, err := skills.ReadSource(dir)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func ghInstalledItem(deps ...string) []installedSkillItem {
	item := installedSkillItem{
		Name:    "full-stop",
		Managed: true,
		Source:  "https://github.com/t3dotgg/tstack/tree/abc123/skills/full-stop",
	}
	for _, d := range deps {
		item.Deps = append(item.Deps, skills.DepStatus{Name: d})
	}
	return []installedSkillItem{item}
}

func TestInstalledInstallMissingDepsPartialRepoMatch(t *testing.T) {
	src := t.TempDir()
	helperDir := writeDepSkill(t, src, "helper", "Helper.\n")
	parentDir := writeDepSkill(t, src, "full-stop", "Parent.\n")
	m := newDepsTestModel(t, func(ctx context.Context, items []DiscoverItem) ([]PreparedSkill, error) {
		if items[0].Name != "helper" {
			return nil, errSkillNotInRepo
		}
		// The repo resolver also returns the parent through a back link; it must be dropped.
		return []PreparedSkill{
			{Item: items[0], Skill: readDepSkill(t, helperDir)},
			{Item: DiscoverItem{Name: "full-stop"}, Skill: readDepSkill(t, parentDir), IsDep: true, RequiredBy: []string{"helper"}},
		}, nil
	})
	m.tab = TabInstalled
	m.installedItems = ghInstalledItem("ext-tool", "helper")

	m, cmd := pressKey(t, m, 'i')
	next, _ := m.Update(cmd())
	m = next.(Model)
	if m.modal.kind != modalInstallPreview {
		t.Fatalf("expected preview, got kind=%d tab=%d status=%q", m.modal.kind, m.tab, m.status)
	}
	view := stripStyles(m.renderInstallPreviewModal(100, 40))
	for _, want := range []string{"[x] helper", "! Not found in the source repo: ext-tool."} {
		if !strings.Contains(view, want) {
			t.Errorf("preview missing %q:\n%s", want, view)
		}
	}
	if strings.Contains(view, "] full-stop") {
		t.Errorf("preview should not offer the parent skill:\n%s", view)
	}
}

func TestInstalledInstallMissingDepsNetworkErrorStaysPut(t *testing.T) {
	m := newDepsTestModel(t, func(ctx context.Context, items []DiscoverItem) ([]PreparedSkill, error) {
		return nil, errors.New("cannot resolve t3dotgg/tstack: rate limited")
	})
	m.tab = TabInstalled
	m.installedItems = ghInstalledItem("helper")

	m, cmd := pressKey(t, m, 'i')
	next, _ := m.Update(cmd())
	m = next.(Model)
	if m.tab != TabInstalled || m.modal.kind != modalNone || !strings.Contains(m.status, "Install failed") {
		t.Fatalf("network error: tab=%d modal=%d status=%q", m.tab, m.modal.kind, m.status)
	}
}

func TestInstalledInstallMissingDepsAlreadyOnDisk(t *testing.T) {
	src := t.TempDir()
	helperDir := writeDepSkill(t, src, "helper", "Helper.\n")
	m := newDepsTestModel(t, func(ctx context.Context, items []DiscoverItem) ([]PreparedSkill, error) {
		return []PreparedSkill{{Item: items[0], Skill: readDepSkill(t, helperDir)}}, nil
	})
	writeDepSkill(t, filepath.Join(m.home, ".agents", "skills"), "helper", "Helper.\n")
	m.tab = TabInstalled
	m.installedItems = ghInstalledItem("helper")

	m, cmd := pressKey(t, m, 'i')
	next, _ := m.Update(cmd())
	m = next.(Model)
	if m.modal.kind != modalNone || !strings.Contains(m.status, "already installed") {
		t.Fatalf("expected no empty preview, got kind=%d status=%q", m.modal.kind, m.status)
	}
}

func TestInstalledInstallMissingDepsLocalPartial(t *testing.T) {
	m := newDepsTestModel(t, nil)
	pack := filepath.Join(t.TempDir(), "pack")
	mainDir := writeDepSkill(t, pack, "main-skill", "Read [helper](../helper-skill/SKILL.md).\n")
	writeDepSkill(t, pack, "helper-skill", "Helper.\n")
	writeDepSkill(t, pack, "unrelated", "Not a dependency.\n")
	m.tab = TabInstalled
	m.installedItems = []installedSkillItem{{
		Name:    "main-skill",
		Managed: true,
		Source:  mainDir,
		Deps:    []skills.DepStatus{{Name: "helper-skill"}, {Name: "gone-skill"}},
	}}

	m, _ = pressKey(t, m, 'i')
	if m.modal.kind != modalInstallPreview {
		t.Fatalf("expected preview, got kind=%d status=%q", m.modal.kind, m.status)
	}
	if !strings.Contains(m.status, "gone-skill") {
		t.Errorf("status should name the unfound dep: %q", m.status)
	}
	view := stripStyles(m.renderInstallPreviewModal(100, 40))
	if !strings.Contains(view, "[x] helper-skill") || strings.Contains(view, "unrelated") {
		t.Errorf("preview should list only the missing dep:\n%s", view)
	}
}

func TestPreviewUnchecksOrphanAndShowsAllPaths(t *testing.T) {
	m := newDepsTestModel(t, nil)
	src := t.TempDir()
	mainDir := writeDepSkill(t, src, "main-skill", "Main.\n")
	riskyDir := writeDepSkill(t, src, "risky", "Risky.\n")
	if err := os.MkdirAll(filepath.Join(riskyDir, "scripts"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(riskyDir, "scripts", "run.sh"), []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	deepDir := writeDepSkill(t, src, "deep", "Deep.\n")
	entries := m.buildInstallPreview([]PreparedSkill{
		{Item: DiscoverItem{Name: "main-skill"}, Skill: readDepSkill(t, mainDir)},
		{Item: DiscoverItem{Name: "risky"}, Skill: readDepSkill(t, riskyDir), IsDep: true, RequiredBy: []string{"main-skill"}},
		{Item: DiscoverItem{Name: "deep"}, Skill: readDepSkill(t, deepDir), IsDep: true, RequiredBy: []string{"risky"}},
	})
	m.openInstallPreviewModal(entries)
	view := stripStyles(m.renderInstallPreviewModal(100, 40))
	for _, want := range []string{"[ ] risky", "[ ] deep", "~/.agents/skills/risky", "~/.agents/skills/deep"} {
		if !strings.Contains(view, want) {
			t.Errorf("preview missing %q:\n%s", want, view)
		}
	}
}

func TestPreviewEnterWithNothingSelectedStaysOpen(t *testing.T) {
	m := newDepsTestModel(t, nil)
	dir := writeDepSkill(t, t.TempDir(), "helper", "Helper.\n")
	m.openInstallPreviewModal(m.buildInstallPreview([]PreparedSkill{
		{Item: DiscoverItem{Name: "helper"}, Skill: readDepSkill(t, dir), IsDep: true, RequiredBy: []string{"x"}},
	}))
	m, _ = pressKey(t, m, 'a') // clears the only selected dep
	next, _ := m.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
	m = next.(Model)
	if m.modal.kind != modalInstallPreview || !strings.Contains(m.status, "Nothing selected") {
		t.Fatalf("Enter with nothing selected: kind=%d status=%q", m.modal.kind, m.status)
	}
}

func TestInstallPreviewFooterNarrowWidths(t *testing.T) {
	m := newDepsTestModel(t, nil)
	dir := writeDepSkill(t, t.TempDir(), "helper", "Helper.\n")
	m.openInstallPreviewModal(m.buildInstallPreview([]PreparedSkill{
		{Item: DiscoverItem{Name: "helper"}, Skill: readDepSkill(t, dir), IsDep: true, RequiredBy: []string{"x"}},
	}))
	for _, w := range []int{100, 70, 40, 30} {
		footer := stripStyles(m.renderFooter(w))
		if !strings.Contains(footer, "a") || !strings.Contains(footer, "enter") {
			t.Errorf("width %d footer missing a/enter: %q", w, footer)
		}
	}
	m.modal = modalState{}
	m.tab = TabInstalled
	m.installedItems = ghInstalledItem("helper")
	for _, w := range []int{120, 90, 50, 30} {
		if footer := stripStyles(m.renderFooter(w)); !strings.Contains(footer, "i") {
			t.Errorf("width %d Installed footer missing i: %q", w, footer)
		}
	}
}

func TestInstalledInstallMissingDepsFetchesAllInOneCall(t *testing.T) {
	src := t.TempDir()
	dirs := map[string]string{
		"helper": writeDepSkill(t, src, "helper", "Helper.\n"),
		"tool":   writeDepSkill(t, src, "tool", "Tool.\n"),
	}
	calls := 0
	m := newDepsTestModel(t, func(ctx context.Context, items []DiscoverItem) ([]PreparedSkill, error) {
		calls++
		var out []PreparedSkill
		for _, it := range items {
			out = append(out, PreparedSkill{Item: it, Skill: readDepSkill(t, dirs[it.Name])})
		}
		return out, nil
	})
	m.tab = TabInstalled
	m.installedItems = ghInstalledItem("helper", "tool")

	m, cmd := pressKey(t, m, 'i')
	next, _ := m.Update(cmd())
	m = next.(Model)
	if calls != 1 {
		t.Errorf("expected one fetch for all names, got %d", calls)
	}
	view := stripStyles(m.renderInstallPreviewModal(100, 40))
	for _, want := range []string{"[x] helper", "[x] tool", "Dependencies (2 of 2 selected)"} {
		if !strings.Contains(view, want) {
			t.Errorf("preview missing %q:\n%s", want, view)
		}
	}
}

func TestInstalledInstallMissingDepsUnfoundWhenRestInstalled(t *testing.T) {
	src := t.TempDir()
	helperDir := writeDepSkill(t, src, "helper", "Helper.\n")
	m := newDepsTestModel(t, func(ctx context.Context, items []DiscoverItem) ([]PreparedSkill, error) {
		if len(items) != 1 || items[0].Name != "helper" {
			return nil, errSkillNotInRepo
		}
		return []PreparedSkill{{Item: items[0], Skill: readDepSkill(t, helperDir)}}, nil
	})
	writeDepSkill(t, filepath.Join(m.home, ".agents", "skills"), "helper", "Helper.\n")
	m.tab = TabInstalled
	m.installedItems = ghInstalledItem("helper", "ext-tool")

	m, cmd := pressKey(t, m, 'i')
	next, _ := m.Update(cmd())
	m = next.(Model)
	if m.tab != TabDiscover || m.searchInput.Value() != "ext-tool" {
		t.Fatalf("expected Discover search for ext-tool, got tab=%d query=%q status=%q", m.tab, m.searchInput.Value(), m.status)
	}
	if !strings.Contains(m.status, "Not found in the source repo: ext-tool.") {
		t.Errorf("status should name the unfound dep: %q", m.status)
	}
}

func TestPreviewSpaceUnchecksHelpersOfUncheckedDep(t *testing.T) {
	m := newDepsTestModel(t, nil)
	src := t.TempDir()
	helperDir := writeDepSkill(t, src, "helper", "Helper.\n")
	deepDir := writeDepSkill(t, src, "deep", "Deep.\n")
	entries := m.buildInstallPreview([]PreparedSkill{
		{Item: DiscoverItem{Name: "helper"}, Skill: readDepSkill(t, helperDir), IsDep: true, RequiredBy: []string{"full-stop"}},
		{Item: DiscoverItem{Name: "deep"}, Skill: readDepSkill(t, deepDir), IsDep: true, RequiredBy: []string{"helper"}},
	})
	m.openInstallPreviewModal(entries)
	m.tab = TabInstalled

	m, _ = pressKey(t, m, ' ')
	view := stripStyles(m.renderInstallPreviewModal(100, 40))
	if !strings.Contains(view, "[ ] helper") || !strings.Contains(view, "[ ] deep") {
		t.Fatalf("unchecking helper should uncheck deep:\n%s", view)
	}
	// A user can still check a helper on its own.
	m.modal.depCursor = 1
	m, _ = pressKey(t, m, ' ')
	view = stripStyles(m.renderInstallPreviewModal(100, 40))
	if !strings.Contains(view, "[x] deep") {
		t.Errorf("Space should check deep on its own:\n%s", view)
	}
}

func TestPreviewSelectAllSkipsFullyBlockedDep(t *testing.T) {
	m := newDepsTestModel(t, nil)
	src := t.TempDir()
	cleanDir := writeDepSkill(t, src, "clean-dep", "Clean.\n")
	conflictDir := writeDepSkill(t, src, "conflict-dep", "Repo copy.\n")
	writeDepSkill(t, filepath.Join(m.home, ".agents", "skills"), "conflict-dep", "Different local copy.\n")
	entries := m.buildInstallPreview([]PreparedSkill{
		{Item: DiscoverItem{Name: "clean-dep"}, Skill: readDepSkill(t, cleanDir), IsDep: true, RequiredBy: []string{"main"}},
		{Item: DiscoverItem{Name: "conflict-dep"}, Skill: readDepSkill(t, conflictDir), IsDep: true, RequiredBy: []string{"main"}},
	})
	m.openInstallPreviewModal(entries)

	// clean-dep is the only dep that can install, so a clears it, then selects it again.
	m, _ = pressKey(t, m, 'a')
	if view := stripStyles(m.renderInstallPreviewModal(100, 40)); !strings.Contains(view, "Dependencies (0 of 2 selected)") {
		t.Fatalf("a should clear all:\n%s", view)
	}
	m, _ = pressKey(t, m, 'a')
	view := stripStyles(m.renderInstallPreviewModal(100, 40))
	if !strings.Contains(view, "[x] clean-dep") || !strings.Contains(view, "[ ] conflict-dep") {
		t.Errorf("a should skip a dep blocked for every agent:\n%s", view)
	}
}

func TestDepOnlyPreviewShowsDependencyLimit(t *testing.T) {
	m := newDepsTestModel(t, nil)
	helperDir := writeDepSkill(t, t.TempDir(), "helper", "Helper.\n")
	next, _ := m.openDepPreview([]PreparedSkill{
		{Item: DiscoverItem{Name: "helper"}, Skill: readDepSkill(t, helperDir), IsDep: true, RequiredBy: []string{"main"}, DepCapped: true},
	}, nil, nil, "Not found")
	m = next.(Model)
	view := stripStyles(m.renderInstallPreviewModal(100, 40))
	if !strings.Contains(view, "Dependency limit") {
		t.Errorf("dep-only preview should show the limit note:\n%s", view)
	}
}

func writeBadSkill(t *testing.T, pack, name, body string) {
	t.Helper()
	dir := writeDepSkill(t, pack, name, body)
	// A symlink in the folder makes ReadSource fail.
	outside := filepath.Join(t.TempDir(), "outside.txt")
	if err := os.WriteFile(outside, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(dir, "link.txt")); err != nil {
		t.Fatal(err)
	}
}

func TestInstalledInstallMissingDepsLocalBadSibling(t *testing.T) {
	m := newDepsTestModel(t, nil)
	pack := filepath.Join(t.TempDir(), "pack")
	mainDir := writeDepSkill(t, pack, "main-skill", "Read [helper](../helper/SKILL.md) and [bad](../bad/SKILL.md).\n")
	writeDepSkill(t, pack, "helper", "Helper.\n")
	writeBadSkill(t, pack, "bad", "Read [deep](../deep/SKILL.md).\n")
	writeDepSkill(t, pack, "deep", "Deep.\n")
	m.tab = TabInstalled
	m.installedItems = []installedSkillItem{{
		Name:    "main-skill",
		Managed: true,
		Source:  mainDir,
		Deps:    []skills.DepStatus{{Name: "helper"}, {Name: "bad"}},
	}}

	m, _ = pressKey(t, m, 'i')
	if m.modal.kind != modalInstallPreview {
		t.Fatalf("expected preview, got kind=%d status=%q", m.modal.kind, m.status)
	}
	view := stripStyles(m.renderInstallPreviewModal(100, 40))
	if !strings.Contains(view, "[x] helper") || !strings.Contains(view, "! Invalid SKILL.md: bad.") {
		t.Errorf("preview missing helper or invalid note:\n%s", view)
	}
	if !strings.Contains(m.status, "Skipped because only an invalid skill needs them: deep.") {
		t.Errorf("status should name the skipped helper: %q", m.status)
	}
	if strings.Contains(view, "] deep") {
		t.Errorf("deep should not be offered:\n%s", view)
	}

	// With only the bad sibling missing, the status names the real cause.
	m = newDepsTestModel(t, nil)
	m.tab = TabInstalled
	m.installedItems = []installedSkillItem{{
		Name:    "main-skill",
		Managed: true,
		Source:  mainDir,
		Deps:    []skills.DepStatus{{Name: "bad"}},
	}}
	m, _ = pressKey(t, m, 'i')
	if m.modal.kind != modalNone || m.tab != TabInstalled || !strings.Contains(m.status, "Invalid SKILL.md: bad.") {
		t.Errorf("bad only: kind=%d tab=%d status=%q", m.modal.kind, m.tab, m.status)
	}
}

func TestPreviewToggleOnlyMovesHelpersOfThatDep(t *testing.T) {
	m := newDepsTestModel(t, nil)
	src := t.TempDir()
	read := func(name string) *skills.Skill { return readDepSkill(t, writeDepSkill(t, src, name, name+".\n")) }
	entries := m.buildInstallPreview([]PreparedSkill{
		{Item: DiscoverItem{Name: "d"}, Skill: read("d"), IsDep: true, RequiredBy: []string{"main"}},
		{Item: DiscoverItem{Name: "h"}, Skill: read("h"), IsDep: true, RequiredBy: []string{"d"}},
		{Item: DiscoverItem{Name: "x"}, Skill: read("x"), IsDep: true, RequiredBy: []string{"main"}},
	})
	m.openInstallPreviewModal(entries)
	box := func(name string) string {
		for _, e := range m.modal.installEntries {
			if e.Prepared.Skill.Name == name {
				if e.Selected {
					return "x"
				}
				return " "
			}
		}
		return "?"
	}

	m, _ = pressKey(t, m, ' ') // uncheck d -> h follows
	if box("d") != " " || box("h") != " " || box("x") != "x" {
		t.Fatalf("after uncheck d: d=%q h=%q x=%q", box("d"), box("h"), box("x"))
	}
	m, _ = pressKey(t, m, ' ') // check d again -> h follows
	if box("d") != "x" || box("h") != "x" {
		t.Fatalf("after re-check d: d=%q h=%q", box("d"), box("h"))
	}
	m, _ = pressKey(t, m, ' ') // uncheck d
	m.modal.depCursor = 1
	m, _ = pressKey(t, m, ' ') // check h alone
	m.modal.depCursor = 2
	m, _ = pressKey(t, m, ' ') // uncheck unrelated x
	if box("h") != "x" || box("x") != " " {
		t.Errorf("unchecking x must not touch h: h=%q x=%q", box("h"), box("x"))
	}
}

func TestPreviewBlockedDepAndItsHelper(t *testing.T) {
	m := newDepsTestModel(t, nil)
	src := t.TempDir()
	conflictDir := writeDepSkill(t, src, "conflict-dep", "Repo copy.\n")
	childDir := writeDepSkill(t, src, "child", "Child.\n")
	writeDepSkill(t, filepath.Join(m.home, ".agents", "skills"), "conflict-dep", "Different local copy.\n")
	entries := m.buildInstallPreview([]PreparedSkill{
		{Item: DiscoverItem{Name: "conflict-dep"}, Skill: readDepSkill(t, conflictDir), IsDep: true, RequiredBy: []string{"main"}},
		{Item: DiscoverItem{Name: "child"}, Skill: readDepSkill(t, childDir), IsDep: true, RequiredBy: []string{"conflict-dep"}},
	})
	m.openInstallPreviewModal(entries)

	m, _ = pressKey(t, m, 'a')
	view := stripStyles(m.renderInstallPreviewModal(100, 40))
	if !strings.Contains(view, "[ ] conflict-dep") || !strings.Contains(view, "[ ] child") {
		t.Errorf("a must not select a helper of a blocked dep:\n%s", view)
	}
	m.modal.depCursor = 0
	m, _ = pressKey(t, m, ' ')
	if m.modal.installEntries[0].Selected || !strings.Contains(m.status, "cannot install") {
		t.Errorf("Space on a blocked dep: selected=%v status=%q", m.modal.installEntries[0].Selected, m.status)
	}
	if title := stripStyles(m.renderInstallPreviewModal(100, 40)); !strings.Contains(title, "Choose dependencies to install") {
		t.Errorf("title with nothing selected:\n%s", title)
	}
}

func TestPreviewSelectAllClearsWithBlockedHelper(t *testing.T) {
	m := newDepsTestModel(t, nil)
	src := t.TempDir()
	cleanDir := writeDepSkill(t, src, "x-clean", "Clean.\n")
	conflictDir := writeDepSkill(t, src, "b-blocked", "Repo copy.\n")
	childDir := writeDepSkill(t, src, "c-child", "Child.\n")
	writeDepSkill(t, filepath.Join(m.home, ".agents", "skills"), "b-blocked", "Different local copy.\n")
	entries := m.buildInstallPreview([]PreparedSkill{
		{Item: DiscoverItem{Name: "x-clean"}, Skill: readDepSkill(t, cleanDir), IsDep: true, RequiredBy: []string{"main"}},
		{Item: DiscoverItem{Name: "b-blocked"}, Skill: readDepSkill(t, conflictDir), IsDep: true, RequiredBy: []string{"main"}},
		{Item: DiscoverItem{Name: "c-child"}, Skill: readDepSkill(t, childDir), IsDep: true, RequiredBy: []string{"b-blocked"}},
	})
	m.openInstallPreviewModal(entries)

	m, _ = pressKey(t, m, 'a')
	if view := stripStyles(m.renderInstallPreviewModal(100, 40)); !strings.Contains(view, "Dependencies (0 of 3 selected)") {
		t.Fatalf("first a should clear x-clean (nothing else can install):\n%s", view)
	}
	m, _ = pressKey(t, m, 'a')
	if view := stripStyles(m.renderInstallPreviewModal(100, 40)); !strings.Contains(view, "Dependencies (1 of 3 selected)") || !strings.Contains(view, "[x] x-clean") {
		t.Fatalf("second a should select x-clean only:\n%s", view)
	}
	m, _ = pressKey(t, m, 'a')
	if view := stripStyles(m.renderInstallPreviewModal(100, 40)); !strings.Contains(view, "Dependencies (0 of 3 selected)") {
		t.Errorf("third a should clear again:\n%s", view)
	}
}

func TestFetchRepoDepsTimeoutAndMerge(t *testing.T) {
	repo, _ := github.Parse("owner/repo")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, _, err := fetchRepoDeps(ctx, func(context.Context, []DiscoverItem) ([]PreparedSkill, error) {
		return nil, fmt.Errorf("wrap: %w", errSkillNotInRepo)
	}, repo, "parent", []string{"a", "b"})
	if !errors.Is(err, context.Canceled) {
		t.Errorf("timeout should return the context error, got %v", err)
	}

	src := t.TempDir()
	shared := readDepSkill(t, writeDepSkill(t, src, "shared", "Shared.\n"))
	out, unfound, err := fetchRepoDeps(context.Background(), func(context.Context, []DiscoverItem) ([]PreparedSkill, error) {
		return []PreparedSkill{
			{Skill: shared, IsDep: true, RequiredBy: []string{"A"}, MissingDeps: []skills.MissingDep{{Raw: "x.md", RequiredBy: "shared"}}},
			{Skill: shared, IsDep: true, RequiredBy: []string{"a", "B"}, MissingDeps: []skills.MissingDep{{Raw: "y.md", RequiredBy: "shared"}}, DepCapped: true},
		}, nil
	}, repo, "parent", []string{"shared"})
	if err != nil || len(unfound) != 0 || len(out) != 1 {
		t.Fatalf("merge: out=%d unfound=%v err=%v", len(out), unfound, err)
	}
	got := out[0]
	if strings.Join(got.RequiredBy, ",") != "A,B" || len(got.MissingDeps) != 2 || !got.DepCapped {
		t.Errorf("merge: requiredBy=%v missing=%v capped=%v", got.RequiredBy, got.MissingDeps, got.DepCapped)
	}
}

func TestSearchDiscoverForResetsCategory(t *testing.T) {
	m := newDepsTestModel(t, nil)
	m.discoverCatIdx = 2
	next, _ := m.searchDiscoverFor("helper", "Pick one.")
	m = next.(Model)
	if m.discoverCatIdx != 0 || m.searchInput.Value() != "helper" || m.status != "Pick one." {
		t.Errorf("searchDiscoverFor: cat=%d query=%q status=%q", m.discoverCatIdx, m.searchInput.Value(), m.status)
	}
}

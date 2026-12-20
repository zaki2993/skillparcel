package tui

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/zaki2993/skillparcel/internal/agents"
	"github.com/zaki2993/skillparcel/internal/github"
	"github.com/zaki2993/skillparcel/internal/skills"
	"github.com/zaki2993/skillparcel/internal/store"
)

func makeTempSkill(t *testing.T, folderName, fmName, desc string, extra map[string]string) *skills.Skill {
	t.Helper()
	dir := filepath.Join(t.TempDir(), folderName)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	md := "---\nname: " + fmName + "\ndescription: " + desc + "\n---\n# " + fmName + "\n"
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(md), 0o644); err != nil {
		t.Fatal(err)
	}
	for rel, body := range extra {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	s, err := skills.ReadSource(dir)
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func makeZipArchive(t *testing.T, top string, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for rel, body := range files {
		w, err := zw.Create(top + "/" + rel)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(body)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func newInstallTestEnv(t *testing.T, selected []string) (home, cfgPath, statePath, cacheDir string, all []agents.Agent, dets []agents.Detection, lookPath func(string) (string, error)) {
	t.Helper()
	root := t.TempDir()
	home = filepath.Join(root, "home")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	cfgPath = filepath.Join(root, "config", "config.json")
	statePath = filepath.Join(root, "config", "state.json")
	cacheDir = filepath.Join(root, "cache")
	all = agents.Known(home, func(string) string { return "" })
	lookPath = func(cmd string) (string, error) {
		return "/usr/bin/" + cmd, nil
	}
	dets = agents.Detect(all, lookPath)
	if err := store.Save(cfgPath, store.Config{Agents: selected}); err != nil {
		t.Fatal(err)
	}
	return home, cfgPath, statePath, cacheDir, all, dets, lookPath
}

func TestPrepareInstallDeduplicatesRepoAndFindsSkills(t *testing.T) {
	const sha = "0123456789abcdef0123456789abcdef01234567"
	var zipHits atomic.Int32
	var resolveHits atomic.Int32

	archive := makeZipArchive(t, "acme-repo-0123456", map[string]string{
		"skills/react-bp/SKILL.md":         "---\nname: vercel-react-bp\ndescription: React patterns.\n---\n",
		"skills/react-bp/scripts/check.sh": "echo hi\n",
		"skills/pg-tune/SKILL.md":          "---\nname: postgres-tune\ndescription: Tune Postgres.\n---\n",
		"tests/fixtures/pg-tune/SKILL.md":  "---\nname: postgres-tune\ndescription: Should be ignored.\n---\n",
		"skills/folder-only/SKILL.md":      "---\nname: renamed-skill\ndescription: Matched by folder.\n---\n",
		"skills/nested/sub/SKILL.md":       "---\nname: deep-skill\ndescription: Deep.\n---\n",
	})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/acme/repo/commits/HEAD":
			resolveHits.Add(1)
			w.Write([]byte(sha + "\n"))
		case "/repos/acme/repo/zipball/" + sha:
			zipHits.Add(1)
			w.Header().Set("Content-Type", "application/zip")
			w.Write(archive)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	oldBase := github.BaseURL
	github.BaseURL = srv.URL
	t.Cleanup(func() { github.BaseURL = oldBase })

	items := []DiscoverItem{
		{Name: "vercel-react-bp", Repo: "acme/repo", Path: "skills/react-bp"},
		{Name: "postgres-tune", SkillID: "postgres-tune", Repo: "acme/repo", Path: ""},
		{Name: "folder-only", SkillID: "folder-only", Repo: "acme/repo", Path: ""},
	}
	prepared, err := prepareInstall(context.Background(), items)
	if err != nil {
		t.Fatalf("prepareInstall: %v", err)
	}
	if resolveHits.Load() != 1 || zipHits.Load() != 1 {
		t.Fatalf("expected 1 resolve and 1 zipball download, got resolve=%d zip=%d", resolveHits.Load(), zipHits.Load())
	}
	if len(prepared) != 3 {
		t.Fatalf("len(prepared) = %d, want 3", len(prepared))
	}
	if prepared[0].Skill.Name != "vercel-react-bp" || prepared[0].ShortSHA != "0123456" {
		t.Errorf("prepared[0] = %q @ %q", prepared[0].Skill.Name, prepared[0].ShortSHA)
	}
	if !strings.Contains(prepared[0].Skill.Source, "/tree/"+sha+"/skills/react-bp") {
		t.Errorf("prepared[0].Source = %q", prepared[0].Skill.Source)
	}
	if prepared[1].Skill.Description != "Tune Postgres." {
		t.Errorf("prepared[1] matched wrong SKILL.md (got %q)", prepared[1].Skill.Description)
	}
	if prepared[2].Skill.Name != "renamed-skill" {
		t.Errorf("prepared[2] = %q, want renamed-skill", prepared[2].Skill.Name)
	}

	// Path traversal must be rejected.
	if _, err := prepareInstall(context.Background(), []DiscoverItem{
		{Name: "evil", Repo: "acme/repo", Path: "../outside"},
	}); err == nil {
		t.Fatal("expected traversal path error")
	}
}

func TestDiscoverInstallLoadingCancelAndStaleReply(t *testing.T) {
	home, cfgPath, statePath, cacheDir, all, dets, lookPath := newInstallTestEnv(t, []string{"codex"})
	var cancelObserved atomic.Bool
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
		InitialTab:  TabDiscover,
		Catalog:     sampleDiscoverCatalog(),
		PrepareInstallFn: func(ctx context.Context, items []DiscoverItem) ([]PreparedSkill, error) {
			if ctx.Err() != nil {
				cancelObserved.Store(true)
			}
			return nil, errors.New("should be ignored")
		},
	})
	m, _ = updateModel(m, tea.WindowSizeMsg{Width: 120, Height: 45})

	// Enter opens loading modal.
	m, cmd := updateModel(m, keyPress(tea.KeyEnter, "", 0))
	if m.modal.kind != modalInstallLoading {
		t.Fatalf("modal = %v, want modalInstallLoading", m.modal.kind)
	}
	if cmd == nil {
		t.Fatal("expected async prepare command")
	}
	if !strings.Contains(m.View().Content, "Preparing install") {
		t.Errorf("loading modal missing title:\n%s", m.View().Content)
	}

	// Esc cancels loading and increments sequence.
	seq := m.installSeq
	m, _ = updateModel(m, keyPress(tea.KeyEsc, "", 0))
	if m.modal.kind != modalNone {
		t.Fatalf("modal after Esc = %v, want modalNone", m.modal.kind)
	}
	if m.status != "Install canceled." {
		t.Fatalf("status after Esc = %q", m.status)
	}

	// Stale reply with old sequence is ignored.
	m, _ = updateModel(m, installPreparedMsg{seq: seq, err: errors.New("boom")})
	if m.modal.kind != modalNone || m.status != "Install canceled." {
		t.Fatalf("stale reply leaked: modal=%v status=%q", m.modal.kind, m.status)
	}
}

func TestDiscoverMultiSelectInstallFlowPreviewCacheAndProof(t *testing.T) {
	home, cfgPath, statePath, cacheDir, all, dets, lookPath := newInstallTestEnv(t, []string{"codex", "claude"})
	const sha = "abcdef1234567890abcdef1234567890abcdef12"

	pgSkill := makeTempSkill(t, "pg-dir", "postgres-tuning", "Tune Postgres queries.", map[string]string{
		"scripts/analyze.sh": "echo ok\n",
	})
	pgSkill.Source = "https://github.com/supabase/agent-skills/tree/" + sha + "/skills/postgres-tuning"
	pgSkill.Revision = sha

	reactSkill := makeTempSkill(t, "react-dir", "react-best-practices", "Optimize React apps.", nil)
	reactSkill.Source = "https://github.com/vercel-labs/agent-skills/tree/" + sha + "/skills/react-best-practices"
	reactSkill.Revision = sha

	// Pre-create an identical copy of react-best-practices in ~/.claude/skills (unowned).
	if err := skills.Install(reactSkill, filepath.Join(home, ".claude", "skills")); err != nil {
		t.Fatal(err)
	}
	// Pre-create a conflicting copy of postgres-tuning in ~/.claude/skills (blocked).
	conflictDir := filepath.Join(home, ".claude", "skills", "postgres-tuning")
	if err := os.MkdirAll(conflictDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(conflictDir, "SKILL.md"), []byte("---\nname: postgres-tuning\ndescription: local fork\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}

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
		InitialTab:  TabDiscover,
		Catalog:     sampleDiscoverCatalog(),
		PrepareInstallFn: func(ctx context.Context, items []DiscoverItem) ([]PreparedSkill, error) {
			var out []PreparedSkill
			for _, it := range items {
				switch it.Name {
				case "postgres-tuning":
					out = append(out, PreparedSkill{Item: it, Skill: pgSkill, ShortSHA: "abcdef1"})
				case "react-best-practices":
					out = append(out, PreparedSkill{Item: it, Skill: reactSkill, ShortSHA: "abcdef1"})
				}
			}
			return out, nil
		},
	})
	m, _ = updateModel(m, tea.WindowSizeMsg{Width: 130, Height: 34})

	// Multi-select postgres-tuning and react-best-practices.
	m, _ = updateModel(m, keyPress(tea.KeySpace, " ", 0))
	m, _ = updateModel(m, keyPress('j', "j", 0))
	m, _ = updateModel(m, keyPress(tea.KeySpace, " ", 0))
	if m.checkedCount() != 2 {
		t.Fatalf("checkedCount = %d, want 2", m.checkedCount())
	}

	// Press Enter -> loading -> execute async cmd -> preview modal.
	m, cmd := updateModel(m, keyPress(tea.KeyEnter, "", 0))
	if m.modal.kind != modalInstallLoading {
		t.Fatalf("expected modalInstallLoading, got %v", m.modal.kind)
	}
	msg := cmd()
	m, _ = updateModel(m, msg)
	if m.modal.kind != modalInstallPreview {
		t.Fatalf("expected modalInstallPreview, got %v", m.modal.kind)
	}
	if m.modal.installChoice != 0 {
		t.Fatalf("install preview choice = %d, want 0 (Install default)", m.modal.installChoice)
	}

	preview := m.View().Content
	for _, want := range []string{
		"postgres-tuning",
		"react-best-practices",
		"abcdef1",
		"script",
		"~/.agents/skills/postgres-tuning",
		"~/.claude/skills/postgres-tuning",
		"new",
		"already installed",
		"blocked",
		"also read by",
	} {
		if !strings.Contains(preview, want) {
			t.Errorf("preview missing %q:\n%s", want, preview)
		}
	}

	// Press Enter to confirm (defaults to Install).
	m, _ = updateModel(m, keyPress(tea.KeyEnter, "", 0))
	if m.modal.kind != modalNone {
		t.Fatalf("expected modal closed after install, got %v", m.modal.kind)
	}
	if m.checkedCount() != 0 {
		t.Errorf("checkedCount after install = %d, want 0", m.checkedCount())
	}
	if !strings.Contains(m.status, "Codex") || !strings.Contains(m.status, "Restart Codex") {
		t.Errorf("expected agent names and reload hint in status, got %q", m.status)
	}

	// Verify files written on disk.
	if _, err := os.Stat(filepath.Join(home, ".agents", "skills", "postgres-tuning", "SKILL.md")); err != nil {
		t.Errorf("missing postgres-tuning in codex folder: %v", err)
	}
	if _, err := os.Stat(filepath.Join(home, ".agents", "skills", "react-best-practices", "SKILL.md")); err != nil {
		t.Errorf("missing react-best-practices in codex folder: %v", err)
	}
	// Verify cache populated.
	if _, err := os.Stat(filepath.Join(cacheDir, pgSkill.Hash, "postgres-tuning", "SKILL.md")); err != nil {
		t.Errorf("missing cached copy of postgres-tuning: %v", err)
	}

	// Verify state.json ownership rules: pre-existing react-best-practices in Claude Code must NOT be in Owned.
	st, err := store.LoadState(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Skills) != 2 {
		t.Fatalf("len(state.Skills) = %d, want 2", len(st.Skills))
	}
	claudeReactReal, _ := filepath.EvalSymlinks(filepath.Join(home, ".claude", "skills", "react-best-practices"))
	codexReactReal, _ := filepath.EvalSymlinks(filepath.Join(home, ".agents", "skills", "react-best-practices"))
	for _, r := range st.Skills {
		if r.Name == "react-best-practices" {
			for _, owned := range r.Owned {
				if owned == claudeReactReal {
					t.Errorf("unowned pre-existing Claude copy was added to Owned: %v", r.Owned)
				}
			}
			foundCodex := false
			for _, owned := range r.Owned {
				if owned == codexReactReal {
					foundCodex = true
				}
			}
			if !foundCodex {
				t.Errorf("expected Codex copy %q in Owned, got %v", codexReactReal, r.Owned)
			}
		}
	}

	// Discover view must show ✓ and per-agent proof paths right away.
	m.discoverCursor = 0
	discoverView := m.View().Content
	if !strings.Contains(discoverView, "Codex ✓ ~/.agents/skills/postgres-tuning") {
		t.Errorf("discover view missing Codex proof path:\n%s", discoverView)
	}
}

func TestInstallHashConflictAndDuplicateBatchGuard(t *testing.T) {
	home, cfgPath, statePath, cacheDir, all, dets, lookPath := newInstallTestEnv(t, []string{"codex", "claude"})
	v1 := makeTempSkill(t, "pg-v1", "postgres-tuning", "Version one.", nil)
	v2 := makeTempSkill(t, "pg-v2", "postgres-tuning", "Version two.", nil)

	codexFolder := filepath.Join(home, ".agents", "skills")
	if err := skills.Install(v1, codexFolder); err != nil {
		t.Fatal(err)
	}
	v1Real, _ := filepath.EvalSymlinks(filepath.Join(codexFolder, "postgres-tuning"))
	st := store.State{
		Skills: []store.SkillRecord{
			{
				Name:   "postgres-tuning",
				Source: "https://github.com/acme/repo/tree/v1/postgres-tuning",
				Hash:   v1.Hash,
				Agents: []string{"codex"},
				Owned:  []string{v1Real},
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
		InitialTab:  TabDiscover,
		Catalog:     sampleDiscoverCatalog(),
	})
	m, _ = updateModel(m, tea.WindowSizeMsg{Width: 120, Height: 45})

	// Build preview with v2 (different hash) + a duplicate v2 entry in same batch.
	entries := m.buildInstallPreview([]PreparedSkill{
		{Item: DiscoverItem{Name: "postgres-tuning", Repo: "acme/repo"}, Skill: v2, ShortSHA: "2222222"},
		{Item: DiscoverItem{Name: "postgres-tuning", Repo: "acme/other"}, Skill: v2, ShortSHA: "3333333"},
	})
	m.openInstallPreviewModal(entries)
	preview := m.View().Content
	if !strings.Contains(preview, "Another version of postgres-tuning is already managed") {
		t.Errorf("preview missing managed version conflict message:\n%s", preview)
	}
	if !strings.Contains(preview, "Duplicate skill") {
		t.Errorf("preview missing duplicate batch message:\n%s", preview)
	}

	// Confirming install must leave v1 record and files untouched and not install v2 anywhere.
	m, _ = updateModel(m, keyPress(tea.KeyEnter, "", 0))
	if _, err := os.Stat(filepath.Join(home, ".claude", "skills", "postgres-tuning")); !os.IsNotExist(err) {
		t.Errorf("conflicting v2 should not be installed in claude folder")
	}
	loaded, err := store.LoadState(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if len(loaded.Skills) != 1 || loaded.Skills[0].Hash != v1.Hash || len(loaded.Skills[0].Owned) != 1 || loaded.Skills[0].Owned[0] != v1Real {
		t.Fatalf("existing managed record was clobbered: %+v", loaded.Skills)
	}
	// Verify v1 file contents remain untouched.
	data, err := os.ReadFile(filepath.Join(v1Real, "SKILL.md"))
	if err != nil || !strings.Contains(string(data), "Version one.") {
		t.Fatalf("existing v1 file modified or missing: err=%v data=%q", err, string(data))
	}
}

func TestDiscoverDropsCheckmarkWhenDeletedOnDisk(t *testing.T) {
	home, cfgPath, statePath, cacheDir, all, dets, lookPath := newInstallTestEnv(t, []string{"codex"})
	s := makeTempSkill(t, "pg-dir", "postgres-tuning", "Tune Postgres queries.", nil)
	codexFolder := filepath.Join(home, ".agents", "skills")
	if err := skills.Install(s, codexFolder); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(codexFolder, "postgres-tuning")
	codexReal, _ := filepath.EvalSymlinks(dest)
	st := store.State{
		Skills: []store.SkillRecord{
			{
				Name:   "postgres-tuning",
				Hash:   s.Hash,
				Agents: []string{"codex"},
				Owned:  []string{codexReal},
				Results: map[string]store.Result{
					"codex": {Path: dest, Installed: true},
				},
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
		InitialTab:  TabDiscover,
		Catalog:     sampleDiscoverCatalog(),
	})
	if !m.isSkillInstalled("postgres-tuning") || !m.isAgentSkillInstalled("codex", "postgres-tuning") {
		t.Fatal("expected skill marked installed while present on disk")
	}

	// Delete the skill folder outside Skillparcel.
	if err := os.RemoveAll(dest); err != nil {
		t.Fatal(err)
	}
	m.refreshInstalledCache()
	if m.isSkillInstalled("postgres-tuning") || m.isAgentSkillInstalled("codex", "postgres-tuning") {
		t.Fatal("expected Discover to drop checkmark after folder is deleted on disk")
	}

	// Also verify fallback rec.Agents without Results does not show ✓ when missing on disk.
	m.state.Skills[0].Results = nil
	m.refreshInstalledCache()
	if m.isSkillInstalled("postgres-tuning") || m.isAgentSkillInstalled("codex", "postgres-tuning") {
		t.Fatal("expected Discover to drop checkmark for rec.Agents when folder is missing on disk")
	}
}

func TestInstallModalsNarrowBounds(t *testing.T) {
	home, cfgPath, statePath, cacheDir, all, dets, lookPath := newInstallTestEnv(t, []string{"codex", "claude"})
	s := makeTempSkill(t, "demo", "demo-skill", "A long demo description for narrow rendering.", map[string]string{
		"scripts/run.sh": "echo hi\n",
	})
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
		InitialTab:  TabDiscover,
		Catalog:     sampleDiscoverCatalog(),
	})

	for _, sz := range []struct{ w, h int }{{80, 24}, {40, 12}} {
		m, _ = updateModel(m, tea.WindowSizeMsg{Width: sz.w, Height: sz.h})
		m.openInstallLoadingModal(1, []string{"demo-skill"})
		assertBounds(t, "installLoading", m.View().Content, sz.w, sz.h)

		entries := m.buildInstallPreview([]PreparedSkill{{Item: DiscoverItem{Name: "demo-skill", Repo: "acme/demo"}, Skill: s, ShortSHA: "1234567"}})
		m.openInstallPreviewModal(entries)
		assertBounds(t, "installPreview", m.View().Content, sz.w, sz.h)
	}
}

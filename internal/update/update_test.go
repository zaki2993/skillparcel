package update

import (
	"archive/zip"
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zaki2993/skillparcel/internal/agents"
	"github.com/zaki2993/skillparcel/internal/github"
	"github.com/zaki2993/skillparcel/internal/skills"
	"github.com/zaki2993/skillparcel/internal/store"
)

func TestParseGitHubSource(t *testing.T) {
	r, p, ok := ParseGitHubSource("https://github.com/acme/repo/tree/0123456789abcdef0123456789abcdef01234567/skills/demo")
	if !ok || r.String() != "acme/repo" || p != "skills/demo" {
		t.Fatalf("unexpected parse: r=%v p=%q ok=%v", r, p, ok)
	}
	r, p, ok = ParseGitHubSource("https://github.com/acme/repo")
	if !ok || r.String() != "acme/repo" || p != "." {
		t.Fatalf("unexpected root parse: r=%v p=%q ok=%v", r, p, ok)
	}
	if _, _, ok := ParseGitHubSource("/tmp/local-skill"); ok {
		t.Fatal("local path should not parse as GitHub")
	}
}

func TestCheckAndApplyLocalUpdatePreservesLocalEdit(t *testing.T) {
	home := t.TempDir()
	srcDir := filepath.Join(home, "src", "demo")
	codexDir := filepath.Join(home, ".agents", "skills")
	claudeDir := filepath.Join(home, ".claude", "skills")
	cacheDir := filepath.Join(home, "cache")
	for _, d := range []string{srcDir, codexDir, claudeDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(srcDir, "SKILL.md"), []byte("---\nname: demo\ndescription: v1\n---\nhello v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	v1, err := skills.Read(srcDir)
	if err != nil {
		t.Fatal(err)
	}
	if err := skills.Install(v1, codexDir); err != nil {
		t.Fatal(err)
	}
	if err := skills.Install(v1, claudeDir); err != nil {
		t.Fatal(err)
	}
	// Locally edit Claude copy.
	claudeCopy := filepath.Join(claudeDir, "demo")
	if err := os.WriteFile(filepath.Join(claudeCopy, "SKILL.md"), []byte("my custom edit"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Update upstream source with a new line and a new script.
	if err := os.MkdirAll(filepath.Join(srcDir, "scripts"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "SKILL.md"), []byte("---\nname: demo\ndescription: v2\n---\nhello v2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "scripts", "run.sh"), []byte("#!/bin/sh\necho ok\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	all := []agents.Agent{
		{Command: "codex", Name: "Codex", Folders: []string{codexDir}},
		{Command: "claude", Name: "Claude Code", Folders: []string{claudeDir}},
	}
	codexCopy := filepath.Join(codexDir, "demo")
	st := store.State{
		Skills: []store.SkillRecord{{
			Name:   "demo",
			Source: srcDir,
			Hash:   v1.Hash,
			Agents: []string{"codex", "claude"},
			Owned:  []string{codexCopy, claudeCopy},
		}},
	}

	plan := CheckOne(context.Background(), st.Skills[0], all, all, cacheDir, home)
	if plan.Status != StatusUpdateAvailable {
		t.Fatalf("expected StatusUpdateAvailable, got %v (err=%v)", plan.Status, plan.Err)
	}
	if len(plan.Diff.NewScripts) != 1 || plan.Diff.NewScripts[0] != "scripts/run.sh" {
		t.Fatalf("expected new script scripts/run.sh, got %v", plan.Diff.NewScripts)
	}
	if plan.UpdatableCount() != 1 {
		t.Fatalf("expected 1 updatable target, got %d (%+v)", plan.UpdatableCount(), plan.Targets)
	}

	res := Apply(plan, &st, cacheDir, nil)
	if res.Updated != 1 || res.Skipped != 1 || res.Failed != 0 || !res.StateChanged {
		t.Fatalf("unexpected Apply result: %+v", res)
	}
	// Codex copy updated, Claude local edit untouched.
	gotCodex, _ := os.ReadFile(filepath.Join(codexCopy, "SKILL.md"))
	if !strings.Contains(string(gotCodex), "hello v2") {
		t.Fatalf("codex copy not updated: %q", string(gotCodex))
	}
	gotClaude, _ := os.ReadFile(filepath.Join(claudeCopy, "SKILL.md"))
	if string(gotClaude) != "my custom edit" {
		t.Fatalf("claude local edit overwritten: %q", string(gotClaude))
	}
}

func TestCheckAllGitHubGroupingAndNoSkillChanges(t *testing.T) {
	origBase := github.BaseURL
	t.Cleanup(func() { github.BaseURL = origBase })

	oldSHA := "1111111111111111111111111111111111111111"
	newSHA := "2222222222222222222222222222222222222222"
	resolveCalls := 0
	zipCalls := 0

	zipBytes := buildTestZip(t, map[string]string{
		"repo-main/skills/alpha/SKILL.md": "---\nname: alpha\ndescription: unchanged\n---\nsame body\n",
		"repo-main/README.md":             "updated readme only\n",
	})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/acme/pack/commits/HEAD":
			resolveCalls++
			_, _ = w.Write([]byte(newSHA))
		case "/repos/acme/pack/zipball/" + newSHA:
			zipCalls++
			_, _ = w.Write(zipBytes)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	github.BaseURL = srv.URL

	home := t.TempDir()
	codexDir := filepath.Join(home, ".agents", "skills")
	alphaDir := filepath.Join(codexDir, "alpha")
	if err := os.MkdirAll(alphaDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(alphaDir, "SKILL.md"), []byte("---\nname: alpha\ndescription: unchanged\n---\nsame body\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := skills.Read(alphaDir)
	if err != nil {
		t.Fatal(err)
	}

	all := []agents.Agent{{Command: "codex", Name: "Codex", Folders: []string{codexDir}}}
	st := store.State{
		Skills: []store.SkillRecord{{
			Name:     "alpha",
			Source:   "https://github.com/acme/pack/tree/" + oldSHA + "/skills/alpha",
			Revision: oldSHA,
			Hash:     s.Hash,
			Agents:   []string{"codex"},
			Owned:    []string{alphaDir},
		}},
	}

	plans := CheckAll(context.Background(), st.Skills, all, all, filepath.Join(home, "cache"), home)
	if resolveCalls != 1 || zipCalls != 1 {
		t.Fatalf("expected 1 resolve and 1 zip call, got resolve=%d zip=%d", resolveCalls, zipCalls)
	}
	if len(plans) != 1 || plans[0].Status != StatusNoSkillChanges {
		t.Fatalf("expected StatusNoSkillChanges, got %+v", plans)
	}
	res := Apply(plans[0], &st, filepath.Join(home, "cache"), nil)
	if !res.StateChanged || st.Skills[0].Revision != newSHA {
		t.Fatalf("expected Revision refreshed to %s, got %+v", newSHA, st.Skills[0])
	}
}

func buildTestZip(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		fh := &zip.FileHeader{Name: name, Method: zip.Deflate}
		fh.SetMode(0o644)
		w, err := zw.CreateHeader(fh)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestUpdateRound1SafetyGuards(t *testing.T) {
	home := t.TempDir()
	srcDir := filepath.Join(home, "src", "demo")
	codexDir := filepath.Join(home, ".agents", "skills")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(codexDir, 0o755); err != nil {
		t.Fatal(err)
	}
	// Upstream skill renamed from "demo" to "other-name".
	if err := os.WriteFile(filepath.Join(srcDir, "SKILL.md"), []byte("---\nname: other-name\ndescription: renamed\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	all := []agents.Agent{{Command: "codex", Name: "Codex", Folders: []string{codexDir}}}
	rec := store.SkillRecord{Name: "demo", Source: srcDir, Hash: "old-hash"}
	plan := CheckOne(context.Background(), rec, all, all, filepath.Join(home, "cache"), home)
	if plan.Status != StatusError || plan.Err == nil || !strings.Contains(plan.Err.Error(), "renamed") {
		t.Fatalf("expected rename error, got status=%v err=%v", plan.Status, plan.Err)
	}

	// Stale state hash must be rejected by Apply.
	st := store.State{Skills: []store.SkillRecord{{Name: "demo", Hash: "newer-hash"}}}
	stalePlan := Plan{Record: store.SkillRecord{Name: "demo", Hash: "old-hash"}, Status: StatusNoSkillChanges, NewRevision: "abc"}
	res := Apply(stalePlan, &st, filepath.Join(home, "cache"), nil)
	if res.Failed != 1 || res.StateChanged {
		t.Fatalf("expected stale hash rejection, got %+v", res)
	}

	// Same files tracked from another source must be rejected too.
	movedState := store.State{Skills: []store.SkillRecord{{Name: "demo", Hash: "h", Source: "repo-b"}}}
	movedPlan := Plan{Record: store.SkillRecord{Name: "demo", Hash: "h", Source: "repo-a"}, Status: StatusNoSkillChanges, NewRevision: "abc"}
	if res := Apply(movedPlan, &movedState, filepath.Join(home, "cache"), nil); res.Failed != 1 || movedState.Skills[0].Source != "repo-b" {
		t.Fatalf("expected source change rejection, got %+v %+v", res, movedState.Skills[0])
	}

	// resolveSafeRepoDir rejects control chars and traversal.
	if _, _, err := resolveSafeRepoDir(home, home, "skills/\x00bad"); err == nil {
		t.Fatal("expected control-char rejection")
	}
	if _, _, err := resolveSafeRepoDir(home, home, "../escape"); err == nil {
		t.Fatal("expected traversal rejection")
	}

	// Retry reconciliation: copy already at new version advances record Hash when Failed == 0.
	v1Dir := filepath.Join(home, "v1", "demo")
	v2Dir := filepath.Join(home, "v2", "demo")
	for _, d := range []string{v1Dir, v2Dir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(v1Dir, "SKILL.md"), []byte("---\nname: demo\ndescription: v1\ndepends:\n  - old-dep\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(v2Dir, "SKILL.md"), []byte("---\nname: demo\ndescription: v2\ndepends:\n  - old-dep\n  - brand-new-dep\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	v1Skill, err := skills.Read(v1Dir)
	if err != nil {
		t.Fatal(err)
	}
	v2Skill, err := skills.Read(v2Dir)
	if err != nil {
		t.Fatal(err)
	}
	// Install v2 on disk while state still records v1 (simulating failed state save after file swap).
	if err := skills.Install(v2Skill, codexDir); err != nil {
		t.Fatal(err)
	}
	copyPath := filepath.Join(codexDir, "demo")
	retryState := store.State{Skills: []store.SkillRecord{{
		Name:    "demo",
		Source:  v2Dir,
		Hash:    v1Skill.Hash,
		Depends: []string{"old-dep"},
		Owned:   []string{copyPath},
	}}}
	retryPlan := CheckOne(context.Background(), retryState.Skills[0], all, all, filepath.Join(home, "cache"), home)
	if retryPlan.Status != StatusUpdateAvailable {
		t.Fatalf("expected StatusUpdateAvailable, got %v", retryPlan.Status)
	}
	// Pre-existing old-dep must NOT be listed in NewMissingDeps; brand-new-dep must be.
	if len(retryPlan.NewMissingDeps) != 1 || retryPlan.NewMissingDeps[0] != "brand-new-dep" {
		t.Fatalf("expected only brand-new-dep in NewMissingDeps, got %v", retryPlan.NewMissingDeps)
	}
	retryRes := Apply(retryPlan, &retryState, filepath.Join(home, "cache"), nil)
	if retryRes.Updated != 1 || retryRes.Failed != 0 || !retryRes.StateChanged || retryState.Skills[0].Hash != v2Skill.Hash {
		t.Fatalf("expected retry to reconcile hash to v2, got res=%+v hash=%s", retryRes, retryState.Skills[0].Hash)
	}
}

func TestGitHubMovedAndRenamedSkill(t *testing.T) {
	const sha = "2222222222222222222222222222222222222222"
	check := func(files map[string]string) Plan {
		t.Helper()
		orig := github.BaseURL
		defer func() { github.BaseURL = orig }()
		zipBytes := buildTestZip(t, files)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/repos/acme/pack/commits/HEAD":
				_, _ = w.Write([]byte(sha))
			case "/repos/acme/pack/zipball/" + sha:
				_, _ = w.Write(zipBytes)
			default:
				http.NotFound(w, r)
			}
		}))
		defer srv.Close()
		github.BaseURL = srv.URL
		home := t.TempDir()
		all := []agents.Agent{{Command: "codex", Name: "Codex", Folders: []string{filepath.Join(home, "skills")}}}
		rec := store.SkillRecord{Name: "alpha", Hash: "old", Source: "https://github.com/acme/pack/tree/1111111111111111111111111111111111111111/skills/alpha"}
		return CheckOne(context.Background(), rec, all, all, filepath.Join(home, "cache"), home)
	}

	moved := check(map[string]string{"repo-main/new/alpha/SKILL.md": "---\nname: alpha\ndescription: moved\n---\n"})
	if moved.Status != StatusUpdateAvailable {
		t.Errorf("moved skill: status=%v err=%v", moved.Status, moved.Err)
	}
	replaced := check(map[string]string{
		"repo-main/skills/alpha/SKILL.md": "---\nname: beta\ndescription: other\n---\n",
		"repo-main/new/alpha/SKILL.md":    "---\nname: alpha\ndescription: moved\n---\n",
	})
	if replaced.Status != StatusUpdateAvailable {
		t.Errorf("old folder holds another skill: status=%v err=%v", replaced.Status, replaced.Err)
	}
	renamed := check(map[string]string{"repo-main/skills/beta/SKILL.md": "---\nname: beta\ndescription: other\n---\n"})
	if renamed.Status == StatusUpdateAvailable || renamed.Err == nil {
		t.Errorf("a different skill was offered as an update: %+v", renamed)
	}
}

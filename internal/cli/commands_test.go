package cli

import (
	"archive/zip"
	"bytes"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zaki2993/skillparcel/internal/github"
	"github.com/zaki2993/skillparcel/internal/skills"
	"github.com/zaki2993/skillparcel/internal/store"
)

func setupAgents(t *testing.T, agentIDs ...string) string {
	t.Helper()
	home := isolateEnv(t)
	cfgPath, err := store.ConfigPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Save(cfgPath, store.Config{Agents: agentIDs}); err != nil {
		t.Fatal(err)
	}
	return home
}

func writeSkillDir(t *testing.T, parent, name, desc string, extra map[string]string, scripts map[string]string) string {
	t.Helper()
	dir := filepath.Join(parent, name)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	md := "---\nname: " + name + "\ndescription: " + desc + "\n---\n\n# " + name + "\n"
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(md), 0o644); err != nil {
		t.Fatal(err)
	}
	for rel, content := range extra {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for rel, content := range scripts {
		p := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func withTTY(t *testing.T, input string) {
	t.Helper()
	oldIn := stdin
	oldInteractive := interactiveFn
	stdin = strings.NewReader(input)
	interactiveFn = func() bool { return true }
	t.Cleanup(func() {
		stdin = oldIn
		interactiveFn = oldInteractive
	})
}

type zipEntry struct {
	name    string
	content string
	mode    fs.FileMode
}

func makeRepoZip(t *testing.T, top string, entries []zipEntry) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range entries {
		mode := e.mode
		if mode == 0 {
			mode = 0o644
		}
		hdr := &zip.FileHeader{
			Name:   top + "/" + e.name,
			Method: zip.Deflate,
		}
		hdr.SetMode(mode)
		w, err := zw.CreateHeader(hdr)
		if err != nil {
			t.Fatal(err)
		}
		if mode&fs.ModeDir == 0 {
			if _, err := w.Write([]byte(e.content)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func startFakeGitHub(t *testing.T, owner, repo, sha string, archive []byte) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		base := "/repos/" + owner + "/" + repo
		switch r.URL.Path {
		case base + "/commits/HEAD":
			w.Write([]byte(sha + "\n"))
		case base + "/zipball/" + sha:
			w.Write(archive)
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
}

func TestAddLocalRequiresConfiguredAgents(t *testing.T) {
	isolateEnv(t)
	src := writeSkillDir(t, t.TempDir(), "demo-skill", "A demo skill.", nil, nil)

	var stdout, stderr bytes.Buffer
	code := Run([]string{"add", src, "--yes"}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	if !strings.Contains(stderr.String(), "no agents configured") {
		t.Errorf("stderr = %q, want no agents configured message", stderr.String())
	}
}

func TestAddLocalYesInstallsCachesAndPrintsProof(t *testing.T) {
	home := setupAgents(t, "codex", "claude")
	src := writeSkillDir(t, t.TempDir(), "demo-skill", "A demo skill.", nil, map[string]string{
		"scripts/run.sh": "#!/bin/sh\necho hi\n",
	})

	var stdout, stderr bytes.Buffer
	code := Run([]string{"add", src, "--yes"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr.String())
	}
	out := stdout.String()
	for _, want := range []string{
		"demo-skill",
		"Warning: contains 1 script",
		"new  ~/.agents/skills/demo-skill",
		"new  ~/.claude/skills/demo-skill",
		"Codex ✓ ~/.agents/skills/demo-skill",
		"Claude Code ✓ ~/.claude/skills/demo-skill",
		"Restart Codex",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("stdout missing %q:\n%s", want, out)
		}
	}

	codexCopy := filepath.Join(home, ".agents", "skills", "demo-skill", "SKILL.md")
	claudeCopy := filepath.Join(home, ".claude", "skills", "demo-skill", "SKILL.md")
	for _, p := range []string{codexCopy, claudeCopy} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("expected installed file %s: %v", p, err)
		}
	}

	statePath, _ := store.StatePath()
	st, err := store.LoadState(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Skills) != 1 || st.Skills[0].Name != "demo-skill" {
		t.Fatalf("state.Skills = %+v, want 1 demo-skill record", st.Skills)
	}
	cacheDir, _ := store.CacheDir()
	cached := filepath.Join(cacheDir, st.Skills[0].Hash, "demo-skill", "SKILL.md")
	if _, err := os.Stat(cached); err != nil {
		t.Errorf("expected cached copy at %s: %v", cached, err)
	}
}

func TestAddLocalNonTTYPreviewOnlyWritesNothing(t *testing.T) {
	home := setupAgents(t, "codex")
	src := writeSkillDir(t, t.TempDir(), "preview-skill", "Preview only.", nil, nil)

	var stdout, stderr bytes.Buffer
	code := Run([]string{"add", src}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "Re-run with --yes to install without a prompt.") {
		t.Errorf("stdout = %q, want re-run hint", stdout.String())
	}
	if _, err := os.Lstat(filepath.Join(home, ".agents", "skills", "preview-skill")); !os.IsNotExist(err) {
		t.Errorf("non-TTY add should not install files, got err = %v", err)
	}
	statePath, _ := store.StatePath()
	if _, err := os.Lstat(statePath); !os.IsNotExist(err) {
		t.Errorf("non-TTY add should not create state.json, got err = %v", err)
	}
}

func TestAddLocalTTYCancelAndDefaultYes(t *testing.T) {
	home := setupAgents(t, "codex")
	src := writeSkillDir(t, t.TempDir(), "tty-skill", "TTY test.", nil, nil)

	withTTY(t, "n\n")
	var out1, err1 bytes.Buffer
	if code := Run([]string{"add", src}, &out1, &err1); code != 0 {
		t.Fatalf("cancel exit code = %d, stderr = %q", code, err1.String())
	}
	if !strings.Contains(out1.String(), "Install canceled.") {
		t.Errorf("stdout = %q, want cancel message", out1.String())
	}
	if _, err := os.Lstat(filepath.Join(home, ".agents", "skills", "tty-skill")); !os.IsNotExist(err) {
		t.Errorf("canceled install wrote files")
	}

	withTTY(t, "\n")
	var out2, err2 bytes.Buffer
	if code := Run([]string{"add", src}, &out2, &err2); code != 0 {
		t.Fatalf("default-yes exit code = %d, stderr = %q", code, err2.String())
	}
	if _, err := os.Stat(filepath.Join(home, ".agents", "skills", "tty-skill", "SKILL.md")); err != nil {
		t.Errorf("default-yes install did not write file: %v", err)
	}
}

func TestAddVersionConflictBlocked(t *testing.T) {
	home := setupAgents(t, "codex")
	v1 := writeSkillDir(t, t.TempDir(), "conflict-skill", "Version one.", nil, nil)
	var out1, err1 bytes.Buffer
	if code := Run([]string{"add", v1, "--yes"}, &out1, &err1); code != 0 {
		t.Fatalf("v1 add exit code = %d, stderr = %q", code, err1.String())
	}

	v2 := writeSkillDir(t, t.TempDir(), "conflict-skill", "Version two.", nil, nil)
	var out2, err2 bytes.Buffer
	code := Run([]string{"add", v2, "--yes"}, &out2, &err2)
	if code != 1 {
		t.Fatalf("v2 add exit code = %d, want 1", code)
	}
	want := "Another version of conflict-skill is already managed. Remove or delete the old copy first."
	if !strings.Contains(out2.String(), want) {
		t.Errorf("stdout = %q, want %q", out2.String(), want)
	}
	data, err := os.ReadFile(filepath.Join(home, ".agents", "skills", "conflict-skill", "SKILL.md"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "Version one.") {
		t.Errorf("existing v1 file was overwritten: %s", data)
	}
}

func TestAddGitHubRepoAndSkillFilter(t *testing.T) {
	const sha = "0123456789abcdef0123456789abcdef01234567"
	archive := makeRepoZip(t, "owner-skills-"+sha[:7], []zipEntry{
		{name: "skills/alpha/SKILL.md", content: "---\nname: alpha\ndescription: Alpha skill.\n---\n"},
		{name: "skills/beta-dir/SKILL.md", content: "---\nname: beta\ndescription: Beta skill.\n---\n"},
		{name: "tests/fixture/SKILL.md", content: "---\nname: ignored-fixture\ndescription: Ignored.\n---\n"},
	})
	startFakeGitHub(t, "owner", "skills", sha, archive)
	home := setupAgents(t, "codex")

	// Missing --skill returns exit 1.
	var missOut, missErr bytes.Buffer
	if code := Run([]string{"add", "owner/skills", "--skill", "nope", "-y"}, &missOut, &missErr); code != 1 {
		t.Fatalf("missing skill exit code = %d, want 1", code)
	}
	if !strings.Contains(missErr.String(), `no skill named "nope"`) {
		t.Errorf("stderr = %q, want missing skill error", missErr.String())
	}

	// Interspersed flags work; URL form works; ignored test fixture skipped.
	var stdout, stderr bytes.Buffer
	code := Run([]string{"add", "https://github.com/owner/skills", "--skill", "beta", "-y"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), sha[:7]) {
		t.Errorf("stdout missing short SHA:\n%s", stdout.String())
	}
	if _, err := os.Stat(filepath.Join(home, ".agents", "skills", "beta", "SKILL.md")); err != nil {
		t.Errorf("beta not installed: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(home, ".agents", "skills", "alpha")); !os.IsNotExist(err) {
		t.Errorf("alpha should not have been installed")
	}

	statePath, _ := store.StatePath()
	st, err := store.LoadState(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Skills) != 1 || st.Skills[0].Revision != sha {
		t.Fatalf("unexpected state: %+v", st.Skills)
	}
	wantSrc := "https://github.com/owner/skills/tree/" + sha + "/skills/beta-dir"
	if st.Skills[0].Source != wantSrc {
		t.Errorf("Source = %q, want %q", st.Skills[0].Source, wantSrc)
	}
}

func TestAddGitHubRejectsSymlinkInSkill(t *testing.T) {
	const sha = "fedcba9876543210fedcba9876543210fedcba98"
	archive := makeRepoZip(t, "owner-bad-"+sha[:7], []zipEntry{
		{name: "skills/evil/SKILL.md", content: "---\nname: evil\ndescription: Evil.\n---\n"},
		{name: "skills/evil/escape", content: "/etc/passwd", mode: fs.ModeSymlink | 0o777},
	})
	startFakeGitHub(t, "owner", "bad", sha, archive)
	setupAgents(t, "codex")

	var stdout, stderr bytes.Buffer
	code := Run([]string{"add", "owner/bad", "--yes"}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	if !strings.Contains(stderr.String(), "is a link") {
		t.Errorf("stderr = %q, want symlink rejection", stderr.String())
	}
}

func TestRemoveFlows(t *testing.T) {
	home := setupAgents(t, "codex", "claude")
	src := writeSkillDir(t, t.TempDir(), "rem-skill", "Removable.", nil, nil)
	var addOut, addErr bytes.Buffer
	if code := Run([]string{"add", src, "--yes"}, &addOut, &addErr); code != 0 {
		t.Fatalf("add failed: %d %s", code, addErr.String())
	}

	codexDir := filepath.Join(home, ".agents", "skills", "rem-skill")
	claudeDir := filepath.Join(home, ".claude", "skills", "rem-skill")

	// Non-TTY preview-only deletes nothing.
	var prevOut, prevErr bytes.Buffer
	if code := Run([]string{"remove", "rem-skill"}, &prevOut, &prevErr); code != 0 {
		t.Fatalf("non-TTY remove exit code = %d, stderr = %q", code, prevErr.String())
	}
	if !strings.Contains(prevOut.String(), "Re-run with --yes to remove without a prompt.") {
		t.Errorf("stdout = %q, want re-run hint", prevOut.String())
	}
	if _, err := os.Stat(codexDir); err != nil {
		t.Fatalf("non-TTY remove deleted %s", codexDir)
	}

	// TTY default-No cancels.
	withTTY(t, "\n")
	var canOut, canErr bytes.Buffer
	if code := Run([]string{"remove", "rem-skill"}, &canOut, &canErr); code != 0 {
		t.Fatalf("cancel remove exit code = %d, stderr = %q", code, canErr.String())
	}
	if !strings.Contains(canOut.String(), "Removal canceled.") {
		t.Errorf("stdout = %q, want cancel message", canOut.String())
	}
	if _, err := os.Stat(codexDir); err != nil {
		t.Fatalf("canceled remove deleted %s", codexDir)
	}

	// Modify Claude copy locally; it must stay untouched.
	if err := os.WriteFile(filepath.Join(claudeDir, "local.txt"), []byte("edit"), 0o644); err != nil {
		t.Fatal(err)
	}

	var rmOut, rmErr bytes.Buffer
	if code := Run([]string{"remove", "rem-skill", "--yes"}, &rmOut, &rmErr); code != 0 {
		t.Fatalf("remove --yes exit code = %d, stderr = %q", code, rmErr.String())
	}
	if !strings.Contains(rmOut.String(), "Left untouched:") || !strings.Contains(rmOut.String(), "modified locally") {
		t.Errorf("stdout missing modified warning:\n%s", rmOut.String())
	}
	if _, err := os.Lstat(codexDir); !os.IsNotExist(err) {
		t.Errorf("unchanged copy %s should be removed", codexDir)
	}
	if _, err := os.Stat(filepath.Join(claudeDir, "local.txt")); err != nil {
		t.Errorf("modified copy was not preserved: %v", err)
	}
}

func TestRemoveRefusesPersonalAndUnknown(t *testing.T) {
	home := setupAgents(t, "codex")
	writeSkillDir(t, filepath.Join(home, ".agents", "skills"), "my-personal", "Personal skill.", nil, nil)

	var pOut, pErr bytes.Buffer
	if code := Run([]string{"remove", "my-personal", "--yes"}, &pOut, &pErr); code != 1 {
		t.Fatalf("personal remove exit code = %d, want 1", code)
	}
	if !strings.Contains(pErr.String(), "Personal skills are never deleted by Skillparcel.") {
		t.Errorf("stderr = %q, want personal refusal", pErr.String())
	}

	var uOut, uErr bytes.Buffer
	if code := Run([]string{"remove", "missing-skill", "--yes"}, &uOut, &uErr); code != 1 {
		t.Fatalf("unknown remove exit code = %d, want 1", code)
	}
	if !strings.Contains(uErr.String(), "No managed skill named missing-skill.") {
		t.Errorf("stderr = %q, want unknown skill error", uErr.String())
	}
}

func TestSyncFlows(t *testing.T) {
	home := setupAgents(t, "codex", "claude")
	src := writeSkillDir(t, t.TempDir(), "sync-skill", "Sync test.", nil, nil)
	var addOut, addErr bytes.Buffer
	if code := Run([]string{"add", src, "--yes"}, &addOut, &addErr); code != 0 {
		t.Fatalf("add failed: %d %s", code, addErr.String())
	}

	// Already in sync.
	var okOut, okErr bytes.Buffer
	if code := Run([]string{"sync"}, &okOut, &okErr); code != 0 {
		t.Fatalf("sync exit code = %d, stderr = %q", code, okErr.String())
	}
	if !strings.Contains(okOut.String(), "All managed skills are already in sync.") {
		t.Errorf("stdout = %q, want already in sync message", okOut.String())
	}

	// Delete Claude copy; verify non-TTY preview writes nothing.
	claudeDir := filepath.Join(home, ".claude", "skills", "sync-skill")
	if err := os.RemoveAll(claudeDir); err != nil {
		t.Fatal(err)
	}
	var prevOut, prevErr bytes.Buffer
	if code := Run([]string{"sync"}, &prevOut, &prevErr); code != 0 {
		t.Fatalf("sync preview exit code = %d, stderr = %q", code, prevErr.String())
	}
	if !strings.Contains(prevOut.String(), "Re-run with --yes to sync without a prompt.") {
		t.Errorf("stdout = %q, want re-run hint", prevOut.String())
	}
	if _, err := os.Lstat(claudeDir); !os.IsNotExist(err) {
		t.Fatalf("non-TTY sync wrote %s", claudeDir)
	}

	// Restore from cache with --yes.
	var repOut, repErr bytes.Buffer
	if code := Run([]string{"sync", "--yes"}, &repOut, &repErr); code != 0 {
		t.Fatalf("sync --yes exit code = %d, stderr = %q", code, repErr.String())
	}
	if !strings.Contains(repOut.String(), "Claude Code ✓ ~/.claude/skills/sync-skill") {
		t.Errorf("stdout missing proof:\n%s", repOut.String())
	}
	if _, err := os.Stat(filepath.Join(claudeDir, "SKILL.md")); err != nil {
		t.Fatalf("claude copy not restored: %v", err)
	}

	// Remove cache AND Claude copy; restore from Codex sibling copy.
	cacheDir, _ := store.CacheDir()
	_ = os.RemoveAll(cacheDir)
	_ = os.RemoveAll(claudeDir)
	var sibOut, sibErr bytes.Buffer
	if code := Run([]string{"sync", "--yes"}, &sibOut, &sibErr); code != 0 {
		t.Fatalf("sibling sync exit code = %d, stderr = %q", code, sibErr.String())
	}
	if _, err := os.Stat(filepath.Join(claudeDir, "SKILL.md")); err != nil {
		t.Fatalf("claude copy not restored from sibling: %v", err)
	}

	// Remove all copies and cache -> exit 1 with no local copy message.
	_ = os.RemoveAll(cacheDir)
	_ = os.RemoveAll(claudeDir)
	_ = os.RemoveAll(filepath.Join(home, ".agents", "skills", "sync-skill"))
	var noneOut, noneErr bytes.Buffer
	if code := Run([]string{"sync", "--yes"}, &noneOut, &noneErr); code != 1 {
		t.Fatalf("unavailable sync exit code = %d, want 1", code)
	}
	if !strings.Contains(noneOut.String(), "No local approved copy of sync-skill found.") {
		t.Errorf("stdout = %q, want no local copy message", noneOut.String())
	}
}

func TestListShowsManagedStatusesAndPersonalDeduped(t *testing.T) {
	home := setupAgents(t, "codex", "claude", "pi")
	src := writeSkillDir(t, t.TempDir(), "managed-one", "Managed skill.", nil, nil)
	var addOut, addErr bytes.Buffer
	if code := Run([]string{"add", src, "--yes"}, &addOut, &addErr); code != 0 {
		t.Fatalf("add failed: %d %s", code, addErr.String())
	}

	// Make Codex modified, remove Claude, replace Pi with a symlink.
	codexDir := filepath.Join(home, ".agents", "skills", "managed-one")
	if err := os.WriteFile(filepath.Join(codexDir, "note.txt"), []byte("edited"), 0o644); err != nil {
		t.Fatal(err)
	}
	claudeDir := filepath.Join(home, ".claude", "skills", "managed-one")
	if err := os.RemoveAll(claudeDir); err != nil {
		t.Fatal(err)
	}
	piDir := filepath.Join(home, ".pi", "agent", "skills", "managed-one")
	if err := os.MkdirAll(filepath.Dir(piDir), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(piDir); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(src, piDir); err != nil {
		t.Fatal(err)
	}

	// Add a valid personal skill in Claude folder.
	writeSkillDir(t, filepath.Join(home, ".claude", "skills"), "personal-one", "Personal skill.", nil, nil)

	// Record a second clean managed skill so we verify ✓ status too.
	src2 := writeSkillDir(t, t.TempDir(), "healthy-one", "Healthy.", nil, nil)
	s2, err := skills.Read(src2)
	if err != nil {
		t.Fatal(err)
	}
	if err := skills.Install(s2, filepath.Join(home, ".agents", "skills")); err != nil {
		t.Fatal(err)
	}
	statePath, _ := store.StatePath()
	st, _ := store.LoadState(statePath)
	st.Skills = append(st.Skills, store.SkillRecord{
		Name:   s2.Name,
		Source: src2,
		Hash:   s2.Hash,
		Agents: []string{"codex"},
		Owned:  []string{filepath.Join(home, ".agents", "skills", s2.Name)},
	})
	if err := store.SaveState(statePath, st); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	if code := Run([]string{"list"}, &stdout, &stderr); code != 0 {
		t.Fatalf("list exit code = %d, stderr = %q", code, stderr.String())
	}
	out := stdout.String()
	for _, want := range []string{
		"healthy-one (managed)",
		"Codex  ✓  ~/.agents/skills/healthy-one",
		"managed-one (managed)",
		"~ modified",
		"✗ missing",
		"link",
		"personal-one (personal)",
		"~/.claude/skills/personal-one",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("list output missing %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "managed-one (personal)") {
		t.Errorf("managed-one should not be duplicated as personal:\n%s", out)
	}
}

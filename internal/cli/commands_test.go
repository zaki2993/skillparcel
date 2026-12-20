package cli

import (
	"archive/zip"
	"bytes"
	"flag"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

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

func TestAddTwoSegmentRelativeLocalFolder(t *testing.T) {
	home := setupAgents(t, "codex")
	work := t.TempDir()
	writeSkillDir(t, filepath.Join(work, "skills"), "demo", "Relative local skill.", nil, nil)
	t.Chdir(work)

	var stdout, stderr bytes.Buffer
	code := Run([]string{"add", "skills/demo", "--yes"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr.String())
	}
	if _, err := os.Stat(filepath.Join(home, ".agents", "skills", "demo", "SKILL.md")); err != nil {
		t.Fatalf("expected local skills/demo to be installed: %v", err)
	}
}

func TestAddSkillFlagValidationAndDoubleDashParsing(t *testing.T) {
	setupAgents(t, "codex")
	src := writeSkillDir(t, t.TempDir(), "flag-skill", "Flag test.", nil, nil)

	for _, args := range [][]string{
		{"add", "--skill", "", src},
		{"add", "--skill", "   ", src},
		{"add", "--skill=", src},
	} {
		var out, errBuf bytes.Buffer
		if code := Run(args, &out, &errBuf); code != 2 {
			t.Fatalf("%v exit code = %d, want 2 (stderr=%q)", args, code, errBuf.String())
		}
		if !strings.Contains(errBuf.String(), "--skill cannot be empty") {
			t.Errorf("%v stderr = %q, want --skill cannot be empty", args, errBuf.String())
		}
	}

	// parseInterspersed must not treat "--" as a terminator when it is a flag value.
	cases := []struct {
		name      string
		args      []string
		wantPos   []string
		wantSkill string
		wantYes   bool
	}{
		{
			name:      "double dash as skill value before trailing flag",
			args:      []string{"--skill", "--", "owner/repo", "--yes"},
			wantPos:   []string{"owner/repo"},
			wantSkill: "--",
			wantYes:   true,
		},
		{
			name:      "double dash terminator before dash-prefixed arg",
			args:      []string{"--yes", "--", "-weird"},
			wantPos:   []string{"-weird"},
			wantSkill: "",
			wantYes:   true,
		},
		{
			name:      "double dash value followed by double dash terminator",
			args:      []string{"--skill", "--", "--", "-weird"},
			wantPos:   []string{"-weird"},
			wantSkill: "--",
			wantYes:   false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fs := flag.NewFlagSet("add", flag.ContinueOnError)
			fs.SetOutput(io.Discard)
			skill := fs.String("skill", "", "")
			yes := fs.Bool("yes", false, "")
			pos, err := parseInterspersed(fs, tc.args)
			if err != nil {
				t.Fatalf("parseInterspersed(%v) error = %v", tc.args, err)
			}
			if !slices.Equal(pos, tc.wantPos) {
				t.Errorf("pos = %v, want %v", pos, tc.wantPos)
			}
			if *skill != tc.wantSkill {
				t.Errorf("skill = %q, want %q", *skill, tc.wantSkill)
			}
			if *yes != tc.wantYes {
				t.Errorf("yes = %v, want %v", *yes, tc.wantYes)
			}
		})
	}

	// End-to-end: verify "-- -weird" passes "-weird" as the positional source (not as flags).
	var wOut, wErr bytes.Buffer
	code := Run([]string{"add", "--yes", "--", "-weird"}, &wOut, &wErr)
	if code == 2 {
		t.Fatalf("add -- -weird failed flag parsing (exit 2): stderr = %q", wErr.String())
	}
	if !strings.Contains(wErr.String(), "-weird") {
		t.Errorf("stderr = %q, want -weird treated as positional source", wErr.String())
	}
}

func TestRemovePartialDoesNotResurrectOnSyncAndAllModifiedSkipsStateWrite(t *testing.T) {
	home := setupAgents(t, "codex", "claude")
	src := writeSkillDir(t, t.TempDir(), "partial-skill", "Partial remove test.", nil, nil)
	var addOut, addErr bytes.Buffer
	if code := Run([]string{"add", src, "--yes"}, &addOut, &addErr); code != 0 {
		t.Fatalf("add failed: %d %s", code, addErr.String())
	}

	codexDir := filepath.Join(home, ".agents", "skills", "partial-skill")
	claudeDir := filepath.Join(home, ".claude", "skills", "partial-skill")
	if err := os.WriteFile(filepath.Join(claudeDir, "local.txt"), []byte("edit"), 0o644); err != nil {
		t.Fatal(err)
	}

	var rmOut, rmErr bytes.Buffer
	if code := Run([]string{"remove", "partial-skill", "--yes"}, &rmOut, &rmErr); code != 0 {
		t.Fatalf("partial remove failed: %d %s", code, rmErr.String())
	}
	if _, err := os.Lstat(codexDir); !os.IsNotExist(err) {
		t.Fatalf("expected codex copy removed, err = %v", err)
	}
	if _, err := os.Stat(filepath.Join(claudeDir, "local.txt")); err != nil {
		t.Fatalf("expected modified claude copy kept: %v", err)
	}

	statePath, _ := store.StatePath()
	st, err := store.LoadState(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Skills) != 1 {
		t.Fatalf("state.Skills len = %d, want 1", len(st.Skills))
	}
	if slices.Contains(st.Skills[0].Agents, "codex") {
		t.Errorf("codex should be removed from rec.Agents: %v", st.Skills[0].Agents)
	}
	if !slices.Contains(st.Skills[0].Agents, "claude") {
		t.Errorf("claude should stay in rec.Agents: %v", st.Skills[0].Agents)
	}
	if _, ok := st.Skills[0].Results["codex"]; ok {
		t.Errorf("codex should be removed from rec.Results: %+v", st.Skills[0].Results)
	}

	// Sync after partial remove must not resurrect the removed codex copy.
	var syncOut, syncErr bytes.Buffer
	if code := Run([]string{"sync", "--yes"}, &syncOut, &syncErr); code != 0 {
		t.Fatalf("sync failed: %d %s", code, syncErr.String())
	}
	if _, err := os.Lstat(codexDir); !os.IsNotExist(err) {
		t.Errorf("sync resurrected removed codex copy at %s", codexDir)
	}

	// All-modified remove must skip writing state.json.
	past := time.Now().Add(-10 * time.Minute).Truncate(time.Second)
	if err := os.Chtimes(statePath, past, past); err != nil {
		t.Fatal(err)
	}
	beforeBytes, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatal(err)
	}
	var noopOut, noopErr bytes.Buffer
	if code := Run([]string{"remove", "partial-skill", "--yes"}, &noopOut, &noopErr); code != 0 {
		t.Fatalf("all-modified remove failed: %d %s", code, noopErr.String())
	}
	if !strings.Contains(noopOut.String(), "No unchanged copies removed.") {
		t.Errorf("stdout = %q, want no unchanged copies message", noopOut.String())
	}
	info, err := os.Stat(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if !info.ModTime().Equal(past) {
		t.Errorf("state.json was rewritten on no-op remove: modtime = %v, want %v", info.ModTime(), past)
	}
	afterBytes, _ := os.ReadFile(statePath)
	if !bytes.Equal(beforeBytes, afterBytes) {
		t.Errorf("state.json content changed on no-op remove")
	}
}

func TestRemoveWrongCaseGivesManagedHint(t *testing.T) {
	setupAgents(t, "codex")
	src := writeSkillDir(t, t.TempDir(), "my-skill", "Case test.", nil, nil)
	var addOut, addErr bytes.Buffer
	if code := Run([]string{"add", src, "--yes"}, &addOut, &addErr); code != 0 {
		t.Fatalf("add failed: %d %s", code, addErr.String())
	}

	var rmOut, rmErr bytes.Buffer
	code := Run([]string{"remove", "My-Skill", "--yes"}, &rmOut, &rmErr)
	if code != 1 {
		t.Fatalf("exit code = %d, want 1", code)
	}
	if !strings.Contains(rmErr.String(), `No managed skill named "My-Skill". Did you mean "my-skill"?`) {
		t.Errorf("stderr = %q, want wrong-case managed skill hint", rmErr.String())
	}
	if strings.Contains(rmErr.String(), "Personal skills are never deleted") {
		t.Errorf("stderr falsely claimed personal skill: %q", rmErr.String())
	}
}

func TestAddSameHashPreservesSourceRevisionAndSkipsStateWrite(t *testing.T) {
	const sha = "1234567890abcdef1234567890abcdef12345678"
	const skillMD = "---\nname: keep-skill\ndescription: Keep metadata.\n---\n\n# keep-skill\n"
	archive := makeRepoZip(t, "owner-keep-"+sha[:7], []zipEntry{
		{name: "skills/keep-skill/SKILL.md", content: skillMD},
	})
	startFakeGitHub(t, "owner", "keep", sha, archive)
	home := setupAgents(t, "codex")

	var addOut, addErr bytes.Buffer
	if code := Run([]string{"add", "owner/keep", "--yes"}, &addOut, &addErr); code != 0 {
		t.Fatalf("initial add failed: %d %s", code, addErr.String())
	}

	statePath, _ := store.StatePath()
	past := time.Now().Add(-10 * time.Minute).Truncate(time.Second)
	if err := os.Chtimes(statePath, past, past); err != nil {
		t.Fatal(err)
	}
	wantSrc := "https://github.com/owner/keep/tree/" + sha + "/skills/keep-skill"

	// Re-run add with local identical copy AND a newly enabled blocked agent (claude).
	cfgPath, _ := store.ConfigPath()
	if err := store.Save(cfgPath, store.Config{Agents: []string{"codex", "claude"}}); err != nil {
		t.Fatal(err)
	}
	writeSkillDir(t, filepath.Join(home, ".claude", "skills"), "keep-skill", "Different personal copy.", nil, nil)

	localDir := filepath.Join(t.TempDir(), "keep-skill")
	if err := os.MkdirAll(localDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(localDir, "SKILL.md"), []byte(skillMD), 0o644); err != nil {
		t.Fatal(err)
	}

	var reOut, reErr bytes.Buffer
	if code := Run([]string{"add", localDir, "--yes"}, &reOut, &reErr); code != 0 {
		t.Fatalf("re-add exit code = %d, stderr = %q", code, reErr.String())
	}

	info, err := os.Stat(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if !info.ModTime().Equal(past) {
		t.Errorf("state.json was rewritten on no-op add: modtime = %v, want %v", info.ModTime(), past)
	}
	st, err := store.LoadState(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if st.Skills[0].Source != wantSrc || st.Skills[0].Revision != sha {
		t.Errorf("Source/Revision overwritten: %+v", st.Skills[0])
	}
	if slices.Contains(st.Skills[0].Agents, "claude") {
		t.Errorf("blocked agent claude should not be added to rec.Agents: %v", st.Skills[0].Agents)
	}
}

func TestSyncNonTTYUnavailableAndStaleRecord(t *testing.T) {
	home := setupAgents(t, "codex")
	src := writeSkillDir(t, t.TempDir(), "gone-skill", "Unavailable sync.", nil, nil)
	var addOut, addErr bytes.Buffer
	if code := Run([]string{"add", src, "--yes"}, &addOut, &addErr); code != 0 {
		t.Fatalf("add failed: %d %s", code, addErr.String())
	}

	cacheDir, _ := store.CacheDir()
	_ = os.RemoveAll(cacheDir)
	_ = os.RemoveAll(filepath.Join(home, ".agents", "skills", "gone-skill"))

	// Non-TTY preview without --yes exits 0.
	var prevOut, prevErr bytes.Buffer
	if code := Run([]string{"sync"}, &prevOut, &prevErr); code != 0 {
		t.Fatalf("non-TTY sync exit code = %d, want 0", code)
	}
	if !strings.Contains(prevOut.String(), "No local approved copy of gone-skill found.") {
		t.Errorf("stdout = %q, want unavailable message", prevOut.String())
	}

	// Non-TTY with --yes exits 1.
	var yesOut, yesErr bytes.Buffer
	if code := Run([]string{"sync", "--yes"}, &yesOut, &yesErr); code != 1 {
		t.Fatalf("sync --yes exit code = %d, want 1", code)
	}

	// Stale record deleted between preview and confirm exits 1.
	statePath, _ := store.StatePath()
	s, err := skills.Read(src)
	if err != nil {
		t.Fatal(err)
	}
	plans := []cliRepairPlan{{
		Record: store.SkillRecord{Name: "deleted-between", Hash: s.Hash},
		Skill:  s,
	}}
	var staleOut, staleErr bytes.Buffer
	if code := executeSync(&staleOut, &staleErr, home, statePath, cacheDir, plans, 0); code != 1 {
		t.Fatalf("stale executeSync exit code = %d, want 1", code)
	}
	if !strings.Contains(staleOut.String(), "no longer tracked in state.json") {
		t.Errorf("stdout = %q, want stale record message", staleOut.String())
	}
}

func TestListCorruptConfigExitsOne(t *testing.T) {
	isolateEnv(t)
	cfgPath, err := store.ConfigPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgPath, []byte("{bad json"), 0o644); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	code := Run([]string{"list"}, &stdout, &stderr)
	if code != 1 {
		t.Fatalf("list exit code = %d, want 1", code)
	}
	if !strings.Contains(stderr.String(), "cannot read saved agents") {
		t.Errorf("stderr = %q, want corrupt config error", stderr.String())
	}
}

func TestAddMultiSkillDuplicateBlockedAndRemoveSymlink(t *testing.T) {
	t.Run("multi-skill repo without --skill", func(t *testing.T) {
		const sha = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
		archive := makeRepoZip(t, "owner-multi-"+sha[:7], []zipEntry{
			{name: "skills/alpha/SKILL.md", content: "---\nname: alpha\ndescription: Alpha.\n---\n"},
			{name: "skills/beta/SKILL.md", content: "---\nname: beta\ndescription: Beta.\n---\n"},
		})
		startFakeGitHub(t, "owner", "multi", sha, archive)
		home := setupAgents(t, "codex")

		var out, errBuf bytes.Buffer
		if code := Run([]string{"add", "owner/multi", "--yes"}, &out, &errBuf); code != 0 {
			t.Fatalf("exit code = %d, stderr = %q", code, errBuf.String())
		}
		for _, name := range []string{"alpha", "beta"} {
			if _, err := os.Stat(filepath.Join(home, ".agents", "skills", name, "SKILL.md")); err != nil {
				t.Errorf("expected %s installed: %v", name, err)
			}
		}
	})

	t.Run("duplicate skill names in one repo", func(t *testing.T) {
		const sha = "bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"
		archive := makeRepoZip(t, "owner-dup-"+sha[:7], []zipEntry{
			{name: "a/dup/SKILL.md", content: "---\nname: dup\ndescription: First.\n---\n"},
			{name: "b/dup/SKILL.md", content: "---\nname: dup\ndescription: Second.\n---\n"},
		})
		startFakeGitHub(t, "owner", "dup", sha, archive)
		home := setupAgents(t, "codex")

		var out, errBuf bytes.Buffer
		if code := Run([]string{"add", "owner/dup", "--yes"}, &out, &errBuf); code != 0 {
			t.Fatalf("exit code = %d, stderr = %q", code, errBuf.String())
		}
		if !strings.Contains(out.String(), `Duplicate skill "dup"`) {
			t.Errorf("stdout missing duplicate block message:\n%s", out.String())
		}
		if _, err := os.Stat(filepath.Join(home, ".agents", "skills", "dup", "SKILL.md")); err != nil {
			t.Errorf("expected first dup installed: %v", err)
		}
	})

	t.Run("personal and symlink targets blocked on add", func(t *testing.T) {
		home := setupAgents(t, "codex", "claude")
		src := writeSkillDir(t, t.TempDir(), "block-me", "Incoming skill.", nil, nil)

		// Personal copy at codex target.
		writeSkillDir(t, filepath.Join(home, ".agents", "skills"), "block-me", "Personal copy.", nil, nil)

		// Symlink at claude target.
		claudeParent := filepath.Join(home, ".claude", "skills")
		if err := os.MkdirAll(claudeParent, 0o755); err != nil {
			t.Fatal(err)
		}
		target := writeSkillDir(t, t.TempDir(), "ext-target", "External.", nil, nil)
		if err := os.Symlink(target, filepath.Join(claudeParent, "block-me")); err != nil {
			t.Fatal(err)
		}

		var out, errBuf bytes.Buffer
		if code := Run([]string{"add", src, "--yes"}, &out, &errBuf); code != 1 {
			t.Fatalf("exit code = %d, want 1", code)
		}
		if strings.Count(out.String(), "blocked") < 2 {
			t.Errorf("stdout should show both targets blocked:\n%s", out.String())
		}
		statePath, _ := store.StatePath()
		if _, err := os.Lstat(statePath); !os.IsNotExist(err) {
			t.Errorf("blocked add should not create state.json, err = %v", err)
		}
	})

	t.Run("symlinked owned copy kept on remove", func(t *testing.T) {
		home := setupAgents(t, "codex")
		src := writeSkillDir(t, t.TempDir(), "sym-skill", "Symlink remove test.", nil, nil)
		var addOut, addErr bytes.Buffer
		if code := Run([]string{"add", src, "--yes"}, &addOut, &addErr); code != 0 {
			t.Fatalf("add failed: %d %s", code, addErr.String())
		}

		codexDir := filepath.Join(home, ".agents", "skills", "sym-skill")
		if err := os.RemoveAll(codexDir); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(src, codexDir); err != nil {
			t.Fatal(err)
		}

		statePath, _ := store.StatePath()
		past := time.Now().Add(-10 * time.Minute).Truncate(time.Second)
		if err := os.Chtimes(statePath, past, past); err != nil {
			t.Fatal(err)
		}

		var rmOut, rmErr bytes.Buffer
		if code := Run([]string{"remove", "sym-skill", "--yes"}, &rmOut, &rmErr); code != 0 {
			t.Fatalf("remove exit code = %d, stderr = %q", code, rmErr.String())
		}
		if !strings.Contains(rmOut.String(), "Left untouched:") || !strings.Contains(rmOut.String(), "symbolic link") {
			t.Errorf("stdout missing symlink kept notice:\n%s", rmOut.String())
		}
		if fi, err := os.Lstat(codexDir); err != nil || fi.Mode()&os.ModeSymlink == 0 {
			t.Errorf("expected symlink preserved at %s, err = %v", codexDir, err)
		}
		if info, err := os.Stat(statePath); err != nil || !info.ModTime().Equal(past) {
			t.Errorf("expected state.json untouched when only symlink kept, err = %v", err)
		}
	})
}

package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/zaki2993/skillparcel/internal/store"
)

func TestAddWithDepsListAndRemoveWarning(t *testing.T) {
	home := setupAgents(t, "codex")
	const sha = "2222222222222222222222222222222222222222"
	archive := makeRepoZip(t, "owner-repo-"+sha, []zipEntry{
		{name: "skills/phase-loop/SKILL.md", content: "---\nname: phase-loop\ndescription: Loop.\ndepends:\n  - ext/other\n---\nRead [full-stop](../full-stop/SKILL.md) and [esc](../../../etc/SKILL.md).\n"},
		{name: "skills/full-stop/SKILL.md", content: "---\nname: full-stop\ndescription: Stop.\ndepends:\n  - ext/trans-other\n---\nRead [full-send](../full-send/SKILL.md) and [shared](../shared-dir/SKILL.md).\n"},
		{name: "skills/full-send/SKILL.md", content: "---\nname: full-send\ndescription: Send.\n---\nDone.\n"},
		{name: "skills/full-send/scripts/run.sh", content: "#!/bin/sh\necho hi\n", mode: 0o755},
		{name: "skills/shared-dir/SKILL.md", content: "---\nname: shared-tool\ndescription: Shared.\n---\nShared.\n"},
	})
	startFakeGitHub(t, "owner", "repo", sha, archive)

	// Without --with-deps: non-interactive preview lists missing deps and unresolved external ref, writes nothing.
	var out, errBuf bytes.Buffer
	if code := Run([]string{"add", "--skill", "phase-loop", "owner/repo"}, &out, &errBuf); code != 0 {
		t.Fatalf("add preview failed: code=%d stderr=%s", code, errBuf.String())
	}
	preview := out.String()
	for _, want := range []string{
		"unresolved dependency ext/other",
		"unresolved dependency ext/trans-other",
		"Missing dependencies (not included; re-run with --with-deps):",
		"full-stop (needed by phase-loop)",
		"full-send (needed by full-stop)",
		"shared-tool (needed by full-stop)",
		"contains 1 script",
	} {
		if !strings.Contains(preview, want) {
			t.Errorf("preview missing %q:\n%s", want, preview)
		}
	}
	if _, err := os.Stat(filepath.Join(home, ".agents", "skills", "phase-loop")); err == nil {
		t.Fatal("preview should not write files")
	}

	// With --with-deps --yes: installs phase-loop, full-stop, and full-send, and records depends.
	out.Reset()
	errBuf.Reset()
	if code := Run([]string{"add", "--skill", "phase-loop", "--with-deps", "--yes", "owner/repo"}, &out, &errBuf); code != 0 {
		t.Fatalf("add --with-deps failed: code=%d stderr=%s", code, errBuf.String())
	}
	for _, name := range []string{"phase-loop", "full-stop", "full-send"} {
		if _, err := os.Stat(filepath.Join(home, ".agents", "skills", name, "SKILL.md")); err != nil {
			t.Errorf("expected %s installed: %v", name, err)
		}
	}

	// list prints Depends on statuses.
	out.Reset()
	errBuf.Reset()
	if code := Run([]string{"list"}, &out, &errBuf); code != 0 {
		t.Fatalf("list failed: code=%d stderr=%s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "Depends on: full-stop ✓") {
		t.Errorf("list missing dependency status:\n%s", out.String())
	}

	// Remove preview on full-stop warns that phase-loop depends on it, and remove does not delete phase-loop.
	out.Reset()
	errBuf.Reset()
	if code := Run([]string{"remove", "full-stop"}, &out, &errBuf); code != 0 {
		t.Fatalf("remove preview failed: code=%d stderr=%s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "Warning: required by installed skill: phase-loop") {
		t.Errorf("remove preview missing dependent warning:\n%s", out.String())
	}

	out.Reset()
	errBuf.Reset()
	if code := Run([]string{"remove", "--yes", "full-stop"}, &out, &errBuf); code != 0 {
		t.Fatalf("remove --yes failed: code=%d stderr=%s", code, errBuf.String())
	}
	if _, err := os.Stat(filepath.Join(home, ".agents", "skills", "phase-loop", "SKILL.md")); err != nil {
		t.Errorf("dependent skill phase-loop was removed: %v", err)
	}

	// list now shows full-stop as missing for phase-loop.
	out.Reset()
	errBuf.Reset()
	if code := Run([]string{"list"}, &out, &errBuf); code != 0 {
		t.Fatalf("list after remove failed: code=%d stderr=%s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "Depends on: full-stop ✗ missing") {
		t.Errorf("list after remove should show full-stop missing:\n%s", out.String())
	}

	// Confirm state.json recorded depends on phase-loop.
	statePath, err := store.StatePath()
	if err != nil {
		t.Fatal(err)
	}
	state, err := store.LoadState(statePath)
	if err != nil {
		t.Fatal(err)
	}
	idx := slices.IndexFunc(state.Skills, func(r store.SkillRecord) bool { return r.Name == "phase-loop" })
	if idx < 0 || !slices.Contains(state.Skills[idx].Depends, "full-stop") {
		t.Errorf("state depends missing full-stop: %+v", state.Skills)
	}
	if slices.Contains(state.Skills[idx].Depends, "etc") {
		t.Errorf("state depends leaked escaped link etc: %v", state.Skills[idx].Depends)
	}

	// Simulate pre-Phase-8 state (no Depends stored) and verify no-op reinstall persists Depends.
	state.Skills[idx].Depends = nil
	if err := store.SaveState(statePath, state); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errBuf.Reset()
	if code := Run([]string{"add", "--skill", "phase-loop", "--yes", "owner/repo"}, &out, &errBuf); code != 0 {
		t.Fatalf("no-op reinstall failed: code=%d stderr=%s", code, errBuf.String())
	}
	reloaded, err := store.LoadState(statePath)
	if err != nil {
		t.Fatal(err)
	}
	rIdx := slices.IndexFunc(reloaded.Skills, func(r store.SkillRecord) bool { return r.Name == "phase-loop" })
	if rIdx < 0 || !slices.Contains(reloaded.Skills[rIdx].Depends, "full-stop") {
		t.Errorf("no-op reinstall did not persist depends: %+v", reloaded.Skills)
	}
}

func TestAddPreviewLabelsConflictingDep(t *testing.T) {
	home := setupAgents(t, "codex")
	pack := filepath.Join(t.TempDir(), "pack")
	mainDir := writeSkillDir(t, pack, "main-skill", "Main.", nil, nil)
	if err := os.WriteFile(filepath.Join(mainDir, "SKILL.md"),
		[]byte("---\nname: main-skill\ndescription: Main.\n---\nRead [helper](../helper-skill/SKILL.md).\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeSkillDir(t, pack, "helper-skill", "Repo version.", nil, nil)
	// Place a conflicting copy in Codex's skills folder.
	writeSkillDir(t, filepath.Join(home, ".agents", "skills"), "helper-skill", "Different local version.", nil, nil)

	var out, errBuf bytes.Buffer
	if code := Run([]string{"add", mainDir}, &out, &errBuf); code != 0 {
		t.Fatalf("preview failed: code=%d stderr=%s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "Additional dependencies") || !strings.Contains(out.String(), "[conflict on disk]") {
		t.Errorf("preview should label conflicting dep:\n%s", out.String())
	}
}

func TestAddLocalSiblingDeps(t *testing.T) {
	home := setupAgents(t, "codex")
	pack := filepath.Join(t.TempDir(), "pack")
	mainDir := writeSkillDir(t, pack, "main-skill", "Main.", nil, nil)
	if err := os.WriteFile(filepath.Join(mainDir, "SKILL.md"),
		[]byte("---\nname: main-skill\ndescription: Main.\n---\nRead [helper](../helper-skill/SKILL.md).\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeSkillDir(t, pack, "helper-skill", "Helper.", nil, nil)

	var out, errBuf bytes.Buffer
	if code := Run([]string{"add", "--with-deps", "--yes", mainDir}, &out, &errBuf); code != 0 {
		t.Fatalf("local add --with-deps failed: code=%d stderr=%s", code, errBuf.String())
	}
	for _, name := range []string{"main-skill", "helper-skill"} {
		if _, err := os.Stat(filepath.Join(home, ".agents", "skills", name, "SKILL.md")); err != nil {
			t.Errorf("expected %s installed: %v", name, err)
		}
	}
}

func TestAddLocalFromHomeKeepsDeclaredDependsAndReinstallReplacesStale(t *testing.T) {
	home := setupAgents(t, "codex")
	skillDir := filepath.Join(home, "solo-home-skill")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"),
		[]byte("---\nname: solo-home-skill\ndescription: Lives directly in HOME.\ndepends: [needed-helper]\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	var out, errBuf bytes.Buffer
	if code := Run([]string{"add", "--yes", skillDir}, &out, &errBuf); code != 0 {
		t.Fatalf("add from home failed: code=%d stderr=%s", code, errBuf.String())
	}
	statePath, err := store.StatePath()
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.LoadState(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if len(st.Skills) != 1 || !slices.Equal(st.Skills[0].Depends, []string{"needed-helper"}) {
		t.Fatalf("add from home dropped declared deps: %+v", st.Skills)
	}

	// Inject stale dep and confirm same-hash reinstall replaces it cleanly.
	st.Skills[0].Depends = []string{"stale-dir", "needed-helper"}
	if err := store.SaveState(statePath, st); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	errBuf.Reset()
	if code := Run([]string{"add", "--yes", skillDir}, &out, &errBuf); code != 0 {
		t.Fatalf("reinstall failed: code=%d stderr=%s", code, errBuf.String())
	}
	reloaded, err := store.LoadState(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(reloaded.Skills[0].Depends, []string{"needed-helper"}) {
		t.Errorf("reinstall kept stale deps: got %v, want [needed-helper]", reloaded.Skills[0].Depends)
	}
}

// writeDepPack makes main-skill linking to helper-skill. A scripted helper gets scripts/run.sh.
func writeDepPack(t *testing.T, scriptedHelper bool) string {
	t.Helper()
	pack := filepath.Join(t.TempDir(), "pack")
	mainDir := writeSkillDir(t, pack, "main-skill", "Main.", nil, nil)
	if err := os.WriteFile(filepath.Join(mainDir, "SKILL.md"),
		[]byte("---\nname: main-skill\ndescription: Main.\n---\nRead [helper](../helper-skill/SKILL.md).\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	var scripts map[string]string
	if scriptedHelper {
		scripts = map[string]string{"scripts/run.sh": "#!/bin/sh\necho hi\n"}
	}
	writeSkillDir(t, pack, "helper-skill", "Helper.", nil, scripts)
	return mainDir
}

func TestAddInteractiveDepPrompt(t *testing.T) {
	cases := []struct {
		name         string
		scripted     bool
		input        string
		wantPrompt   string
		wantMain     bool
		wantHelper   bool
		wantCanceled bool
	}{
		{"clean default installs deps", false, "\n", "[Y]es (with deps) / [o]nly requested / [n]o", true, true, false},
		{"clean only requested", false, "o\n", "[Y]es (with deps)", true, false, false},
		{"scripted default skips deps", true, "\n", "[y]es (with deps) / [O]nly requested / [n]o", true, false, false},
		{"scripted explicit yes", true, "y\n", "[O]nly requested", true, true, false},
		{"no cancels", false, "n\n", "[Y]es", false, false, true},
		{"eof cancels", false, "", "[Y]es", false, false, true},
		{"typo asks again", false, "yep\no\n", "Type y, o, or n.", true, false, false},
		{"three typos cancel", false, "a\nb\nc\n", "Type y, o, or n.", false, false, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			home := setupAgents(t, "codex")
			mainDir := writeDepPack(t, tc.scripted)
			withTTY(t, tc.input)

			var out, errBuf bytes.Buffer
			if code := Run([]string{"add", mainDir}, &out, &errBuf); code != 0 {
				t.Fatalf("add failed: code=%d stderr=%s", code, errBuf.String())
			}
			got := out.String()
			if !strings.Contains(got, tc.wantPrompt) {
				t.Errorf("prompt missing %q:\n%s", tc.wantPrompt, got)
			}
			helperDest := filepath.Join(home, ".agents", "skills", "helper-skill")
			if !strings.Contains(got, "new  ~/.agents/skills/helper-skill  (Codex; also read by") {
				t.Errorf("dep destination not shown:\n%s", got)
			}
			if tc.scripted && !strings.Contains(got, "script") {
				t.Errorf("script warning missing:\n%s", got)
			}
			if tc.wantCanceled && !strings.Contains(got, "Install canceled.") {
				t.Errorf("expected cancel message:\n%s", got)
			}
			_, err := os.Stat(filepath.Join(home, ".agents", "skills", "main-skill", "SKILL.md"))
			if (err == nil) != tc.wantMain {
				t.Errorf("main-skill installed = %v, want %v", err == nil, tc.wantMain)
			}
			_, err = os.Stat(filepath.Join(helperDest, "SKILL.md"))
			if (err == nil) != tc.wantHelper {
				t.Errorf("helper-skill installed = %v, want %v", err == nil, tc.wantHelper)
			}
		})
	}
}

func TestAddDepPromptSkippedWithYesAndWithoutTTY(t *testing.T) {
	home := setupAgents(t, "codex")
	mainDir := writeDepPack(t, false)

	var out, errBuf bytes.Buffer
	if code := Run([]string{"add", mainDir}, &out, &errBuf); code != 0 {
		t.Fatalf("preview failed: code=%d stderr=%s", code, errBuf.String())
	}
	if strings.Contains(out.String(), "[o]nly requested") || !strings.Contains(out.String(), "Missing dependencies (not included; re-run with --with-deps)") {
		t.Errorf("non-TTY preview changed:\n%s", out.String())
	}

	out.Reset()
	withTTY(t, "")
	if code := Run([]string{"add", "--yes", mainDir}, &out, &errBuf); code != 0 {
		t.Fatalf("--yes failed: code=%d stderr=%s", code, errBuf.String())
	}
	if strings.Contains(out.String(), "[o]nly requested") {
		t.Errorf("--yes must not prompt:\n%s", out.String())
	}
	if _, err := os.Stat(filepath.Join(home, ".agents", "skills", "helper-skill")); err == nil {
		t.Errorf("--yes without --with-deps must not install deps")
	}
}

func TestAddInteractiveConflictDepDefaultsToOnlyRequested(t *testing.T) {
	home := setupAgents(t, "codex")
	mainDir := writeDepPack(t, false)
	writeSkillDir(t, filepath.Join(home, ".agents", "skills"), "helper-skill", "Different local version.", nil, nil)
	withTTY(t, "\n")

	var out, errBuf bytes.Buffer
	if code := Run([]string{"add", mainDir}, &out, &errBuf); code != 0 {
		t.Fatalf("add failed: code=%d stderr=%s", code, errBuf.String())
	}
	if !strings.Contains(out.String(), "[O]nly requested") || !strings.Contains(out.String(), "blocked  ~/.agents/skills/helper-skill") {
		t.Errorf("conflict dep should default to only requested:\n%s", out.String())
	}
	if _, err := os.Stat(filepath.Join(home, ".agents", "skills", "main-skill", "SKILL.md")); err != nil {
		t.Errorf("main-skill not installed: %v", err)
	}
	got, err := os.ReadFile(filepath.Join(home, ".agents", "skills", "helper-skill", "SKILL.md"))
	if err != nil || !strings.Contains(string(got), "Different local version.") {
		t.Errorf("personal helper-skill changed: %q %v", got, err)
	}
}

func TestAddInteractiveWithDepsFlagKeepsYesNoPrompt(t *testing.T) {
	home := setupAgents(t, "codex")
	mainDir := writeDepPack(t, false)
	withTTY(t, "\n")

	var out, errBuf bytes.Buffer
	if code := Run([]string{"add", "--with-deps", mainDir}, &out, &errBuf); code != 0 {
		t.Fatalf("add failed: code=%d stderr=%s", code, errBuf.String())
	}
	if strings.Contains(out.String(), "[o]nly requested") || !strings.Contains(out.String(), "[Y/n]") {
		t.Errorf("--with-deps should keep the yes/no prompt:\n%s", out.String())
	}
	if _, err := os.Stat(filepath.Join(home, ".agents", "skills", "helper-skill", "SKILL.md")); err != nil {
		t.Errorf("helper-skill not installed: %v", err)
	}
}

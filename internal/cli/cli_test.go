package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zaki2993/skillparcel/internal/skills"
	"github.com/zaki2993/skillparcel/internal/store"
)

func isolateEnv(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "config"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, "cache"))
	t.Setenv("PI_CODING_AGENT_DIR", "")
	t.Setenv("TERM", "dumb")
	return home
}

func TestRun(t *testing.T) {
	tests := []struct {
		name       string
		args       []string
		wantCode   int
		wantStdout string
		wantStderr string
	}{
		{"no arguments non-tty", nil, 0, helpText, ""},
		{"long help", []string{"--help"}, 0, helpText, ""},
		{"single dash help", []string{"-help"}, 0, helpText, ""},
		{"short help", []string{"-h"}, 0, helpText, ""},
		{"version", []string{"--version"}, 0, "skillparcel dev\n", ""},
		{"help wins over version", []string{"--version", "--help"}, 0, helpText, ""},
		{"version wins over command", []string{"--version", "agents"}, 0, "skillparcel dev\n", ""},
		{"agents help", []string{"agents", "--help"}, 0, agentsHelpText, ""},
		{"list help", []string{"list", "-h"}, 0, listHelpText, ""},
		{"unknown flag", []string{"--bogus"}, 2, "", "flag provided but not defined: -bogus"},
		{"unknown command", []string{"upgrade"}, 2, "", `unknown command "upgrade"`},
		{"agents extra arg", []string{"agents", "x"}, 2, "", `agents takes no arguments, got "x"`},
		{"agents bad flag", []string{"agents", "--bogus"}, 2, "", "flag provided but not defined: -bogus"},
		{"list extra arg", []string{"list", "x"}, 2, "", `list takes no arguments, got "x"`},
		{"list bad flag", []string{"list", "--bogus"}, 2, "", "flag provided but not defined: -bogus"},
		{"add missing source", []string{"add"}, 2, "", "add requires exactly 1 source"},
		{"add too many args", []string{"add", "a", "b"}, 2, "", "add requires exactly 1 source"},
		{"add bad flag", []string{"add", "--bogus"}, 2, "", "flag provided but not defined: -bogus"},
		{"remove missing name", []string{"remove"}, 2, "", "remove requires exactly 1 skill name"},
		{"remove too many args", []string{"remove", "a", "b"}, 2, "", "remove requires exactly 1 skill name"},
		{"remove bad flag", []string{"remove", "--bogus"}, 2, "", "flag provided but not defined: -bogus"},
		{"sync extra arg", []string{"sync", "extra"}, 2, "", `sync takes no arguments, got "extra"`},
		{"sync bad flag", []string{"sync", "-z"}, 2, "", "flag provided but not defined: -z"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			isolateEnv(t)
			var stdout, stderr bytes.Buffer
			code := Run(tt.args, &stdout, &stderr)

			if code != tt.wantCode {
				t.Errorf("exit code = %d, want %d", code, tt.wantCode)
			}
			if stdout.String() != tt.wantStdout {
				t.Errorf("stdout = %q, want %q", stdout.String(), tt.wantStdout)
			}
			if tt.wantStderr == "" && stderr.Len() > 0 {
				t.Errorf("stderr = %q, want empty", stderr.String())
			}
			if !strings.Contains(stderr.String(), tt.wantStderr) {
				t.Errorf("stderr = %q, want it to contain %q", stderr.String(), tt.wantStderr)
			}
		})
	}
}

func TestRunReadOnlyCommandsCreateNoFiles(t *testing.T) {
	home := isolateEnv(t)

	for _, args := range [][]string{nil, {"--help"}, {"--version"}, {"agents"}, {"list"}} {
		var stdout, stderr bytes.Buffer
		code := Run(args, &stdout, &stderr)
		if code != 0 {
			t.Fatalf("Run(%v) exit code = %d, stderr = %q", args, code, stderr.String())
		}
	}

	entries, err := os.ReadDir(home)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) > 0 {
		t.Errorf("Run created %d entries in HOME, want 0", len(entries))
	}
}

func TestSubcommandsHelpCreateNoFiles(t *testing.T) {
	tests := []struct {
		name      string
		args      []string
		wantUsage string
	}{
		{"add --help", []string{"add", "--help"}, addHelpText},
		{"add -h after source", []string{"add", "owner/repo", "-h"}, addHelpText},
		{"remove -h", []string{"remove", "-h"}, removeHelpText},
		{"sync --help", []string{"sync", "--help"}, syncHelpText},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			home := isolateEnv(t)
			var stdout, stderr bytes.Buffer
			code := Run(tt.args, &stdout, &stderr)

			if code != 0 {
				t.Errorf("exit code = %d, want 0", code)
			}
			if stdout.String() != tt.wantUsage {
				t.Errorf("stdout = %q, want %q", stdout.String(), tt.wantUsage)
			}
			if stderr.Len() > 0 {
				t.Errorf("stderr = %q, want empty", stderr.String())
			}
			entries, err := os.ReadDir(home)
			if err != nil {
				t.Fatal(err)
			}
			if len(entries) > 0 {
				t.Errorf("Run(%v) created %d entries in HOME, want 0", tt.args, len(entries))
			}
		})
	}
}

func TestAgentsReportsSavedConfig(t *testing.T) {
	isolateEnv(t)
	cfgPath, err := store.ConfigPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Save(cfgPath, store.Config{Agents: []string{"codex", "pi"}}); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	code := Run([]string{"agents"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "Your agents: Codex, Pi") {
		t.Errorf("stdout = %q, want saved agents line", stdout.String())
	}
}

func TestListReportsSavedSkills(t *testing.T) {
	isolateEnv(t)
	var emptyOut, emptyErr bytes.Buffer
	if code := Run([]string{"list"}, &emptyOut, &emptyErr); code != 0 {
		t.Fatalf("empty list exit code = %d, stderr = %q", code, emptyErr.String())
	}
	if !strings.Contains(emptyOut.String(), "No saved skills yet.") {
		t.Errorf("empty list stdout = %q, want empty message", emptyOut.String())
	}

	statePath, err := store.StatePath()
	if err != nil {
		t.Fatal(err)
	}
	err = store.SaveState(statePath, store.State{
		Skills: []store.SkillRecord{
			{
				Name:   "beta-skill",
				Source: "owner/beta",
				Agents: []string{"codex"},
			},
			{
				Name:   "alpha-skill",
				Source: "owner/alpha",
				Agents: []string{"claude", "pi"},
			},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	code := Run([]string{"list"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr.String())
	}
	out := stdout.String()
	alphaIdx := strings.Index(out, "alpha-skill")
	betaIdx := strings.Index(out, "beta-skill")
	if alphaIdx == -1 || betaIdx == -1 || alphaIdx > betaIdx {
		t.Errorf("stdout = %q, want alpha-skill before beta-skill", out)
	}
	if !strings.Contains(out, "Claude Code, Pi") {
		t.Errorf("stdout = %q, want resolved agent names", out)
	}
}

func TestAgentsNonTTYIncludesCustomAndCreatesNoFiles(t *testing.T) {
	home := isolateEnv(t)
	cfgPath, err := store.ConfigPath()
	if err != nil {
		t.Fatal(err)
	}
	customDir := filepath.Join(home, ".cursor", "skills")
	if err := os.MkdirAll(customDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := store.Save(cfgPath, store.Config{
		Agents: []string{"codex", "custom:cursor"},
		Custom: []store.CustomAgent{
			{ID: "custom:cursor", Name: "Cursor", Folder: customDir},
		},
	}); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	code := Run([]string{"agents"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr.String())
	}
	out := stdout.String()
	for _, want := range []string{"Cursor", "~/.cursor/skills", "custom", "Your agents: Codex, Cursor"} {
		if !strings.Contains(out, want) {
			t.Errorf("stdout = %q, want %q", out, want)
		}
	}

	// Ensure no state.json or extra config files were created.
	entries, err := os.ReadDir(filepath.Dir(cfgPath))
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "config.json" {
		t.Errorf("config dir entries = %v, want only config.json", entries)
	}
}

func TestListResolvesCustomAgentNames(t *testing.T) {
	home := isolateEnv(t)
	cfgPath, err := store.ConfigPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Save(cfgPath, store.Config{
		Agents: []string{"custom:cursor"},
		Custom: []store.CustomAgent{
			{ID: "custom:cursor", Name: "Cursor", Folder: filepath.Join(home, ".cursor", "skills")},
		},
	}); err != nil {
		t.Fatal(err)
	}
	statePath, err := store.StatePath()
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveState(statePath, store.State{
		Skills: []store.SkillRecord{
			{Name: "my-skill", Source: "owner/repo", Agents: []string{"codex", "custom:cursor"}},
		},
	}); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	code := Run([]string{"list"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr.String())
	}
	out := stdout.String()
	if !strings.Contains(out, "Codex, Cursor") {
		t.Errorf("stdout = %q, want 'Codex, Cursor'", out)
	}
	if strings.Contains(out, "custom:cursor") {
		t.Errorf("stdout = %q, should resolve custom:cursor to Cursor", out)
	}
}

func TestListSymlinkedPersonalSkillsAndHidesUnselectedAgents(t *testing.T) {
	home := isolateEnv(t)
	cfgPath, err := store.ConfigPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Save(cfgPath, store.Config{
		Agents: []string{"codex", "claude"},
	}); err != nil {
		t.Fatal(err)
	}

	sharedDir := filepath.Join(home, ".agents", "skills")
	claudeDir := filepath.Join(home, ".claude", "skills")
	if err := os.MkdirAll(filepath.Join(sharedDir, "council"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sharedDir, "council", "SKILL.md"), []byte("---\nname: council\ndescription: Council skill.\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(claudeDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(sharedDir, "council"), filepath.Join(claudeDir, "council")); err != nil {
		t.Fatal(err)
	}

	if err := os.MkdirAll(filepath.Join(sharedDir, "broken"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sharedDir, "broken", "SKILL.md"), []byte("---\nname: broken\ndescription: Broken link.\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(home, "missing"), filepath.Join(claudeDir, "broken")); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	code := Run([]string{"list"}, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr.String())
	}
	out := stdout.String()
	for _, want := range []string{
		"Claude Code  ✓  ~/.claude/skills/council",
		"Claude Code  link  ~/.claude/skills/broken",
		"Codex  ✓  ~/.agents/skills/council",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("list output missing %q:\n%s", want, out)
		}
	}
	for _, unwanted := range []string{"Pi  ", "OpenCode  ", "Antigravity CLI  "} {
		if strings.Contains(out, unwanted) {
			t.Errorf("list output should hide unselected agent %q:\n%s", unwanted, out)
		}
	}

	// Managed skill with an unowned symlink pointing to the owned copy must show ✓ (not link).
	statePath, err := store.StatePath()
	if err != nil {
		t.Fatal(err)
	}
	ownedDir := filepath.Join(claudeDir, "managed-link")
	if err := os.MkdirAll(ownedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ownedDir, "SKILL.md"), []byte("---\nname: managed-link\ndescription: Managed.\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	ms, err := skills.Read(ownedDir)
	if err != nil {
		t.Fatal(err)
	}
	ownedReal, _ := filepath.EvalSymlinks(ownedDir)
	if err := os.Symlink(ownedDir, filepath.Join(sharedDir, "managed-link")); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveState(statePath, store.State{
		Skills: []store.SkillRecord{
			{Name: "managed-link", Source: "owner/ml", Hash: ms.Hash, Agents: []string{"codex", "claude"}, Owned: []string{ownedReal}},
		},
	}); err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	stderr.Reset()
	if code := Run([]string{"list"}, &stdout, &stderr); code != 0 {
		t.Fatalf("list exit code = %d, stderr = %q", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "Codex  ✓  ~/.agents/skills/managed-link") {
		t.Errorf("managed symlink to owned copy should show ✓:\n%s", stdout.String())
	}
}

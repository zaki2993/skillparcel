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

func TestRunUpdateCheckDiffAndYes(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", filepath.Join(home, "cfg"))
	t.Setenv("XDG_CACHE_HOME", filepath.Join(home, "cache"))
	t.Setenv("PI_CODING_AGENT_DIR", filepath.Join(home, "pi"))

	origInteractive := interactiveFn
	interactiveFn = func() bool { return false }
	t.Cleanup(func() { interactiveFn = origInteractive })

	cfgPath, err := store.ConfigPath()
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Save(cfgPath, store.Config{Agents: []string{"codex", "claude"}}); err != nil {
		t.Fatal(err)
	}

	srcDir := filepath.Join(home, "src", "demo")
	codexDir := filepath.Join(home, ".agents", "skills")
	claudeDir := filepath.Join(home, ".claude", "skills")
	for _, d := range []string{srcDir, codexDir, claudeDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(srcDir, "SKILL.md"), []byte("---\nname: demo\ndescription: v1\n---\nold body\n"), 0o644); err != nil {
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
	codexCopy := filepath.Join(codexDir, "demo")
	claudeCopy := filepath.Join(claudeDir, "demo")
	if err := os.WriteFile(filepath.Join(claudeCopy, "SKILL.md"), []byte("keep my edit"), 0o644); err != nil {
		t.Fatal(err)
	}

	statePath, err := store.StatePath()
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveState(statePath, store.State{
		Skills: []store.SkillRecord{{
			Name:   "demo",
			Source: srcDir,
			Hash:   v1.Hash,
			Agents: []string{"codex", "claude"},
			Owned:  []string{codexCopy, claudeCopy},
		}},
	}); err != nil {
		t.Fatal(err)
	}

	// Update upstream source.
	if err := os.WriteFile(filepath.Join(srcDir, "SKILL.md"), []byte("---\nname: demo\ndescription: v2\n---\nnew body\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. --check --diff prints diff and writes nothing.
	var out, errOut bytes.Buffer
	code := Run([]string{"update", "--check", "--diff", "demo"}, &out, &errOut)
	if code != 0 {
		t.Fatalf("--check exited %d: stderr=%s", code, errOut.String())
	}
	for _, want := range []string{"↑ demo", "-old body", "+new body", "locally edited"} {
		if !strings.Contains(out.String(), want) {
			t.Fatalf("expected %q in --check --diff output:\n%s", want, out.String())
		}
	}
	// Disk must still have v1.
	gotCodex, _ := os.ReadFile(filepath.Join(codexCopy, "SKILL.md"))
	if !strings.Contains(string(gotCodex), "old body") {
		t.Fatalf("--check modified disk: %q", string(gotCodex))
	}

	// 2. --yes updates Codex copy and leaves Claude local edit untouched.
	out.Reset()
	errOut.Reset()
	code = Run([]string{"update", "--yes", "demo"}, &out, &errOut)
	if code != 0 {
		t.Fatalf("--yes exited %d: stderr=%s", code, errOut.String())
	}
	gotCodex, _ = os.ReadFile(filepath.Join(codexCopy, "SKILL.md"))
	if !strings.Contains(string(gotCodex), "new body") {
		t.Fatalf("codex copy not updated: %q", string(gotCodex))
	}
	gotClaude, _ := os.ReadFile(filepath.Join(claudeCopy, "SKILL.md"))
	if string(gotClaude) != "keep my edit" {
		t.Fatalf("claude local edit overwritten: %q", string(gotClaude))
	}
}

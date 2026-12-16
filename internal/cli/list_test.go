package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// installDemo installs a test skill named demo with approval and returns its folder.
func installDemo(t *testing.T) string {
	t.Helper()
	fakeConfirm(t, true)
	dir := skillDir(t, "demo")
	if code, _, errOut := runAddCmd(t, dir); code != 0 {
		t.Fatalf("add: exit code = %d, stderr = %q", code, errOut)
	}
	return dir
}

func runCmd(t *testing.T, args ...string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code = Run(args, &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestListShowsAccess(t *testing.T) {
	home := newHome(t)
	fakeAgents(t, "codex", "claude")
	saveAgents(t, "codex", "claude", "pi")
	installDemo(t)

	// Edit the Claude Code copy, and put a second copy where Pi also looks.
	edited := filepath.Join(home, ".claude", "skills", "demo", "SKILL.md")
	if err := os.WriteFile(edited, []byte("my edit"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(home, ".pi", "agent", "skills", "demo", "SKILL.md"), "other")
	statePath := filepath.Join(home, ".config", "skillparcel", "state.json")
	before, _ := os.ReadFile(statePath)

	code, out, errOut := runCmd(t, "list")
	if code != 0 || errOut != "" {
		t.Fatalf("exit code = %d, stderr = %q", code, errOut)
	}
	table, _, _ := strings.Cut(out, "Reload steps:")
	got := lines(table)
	for name, want := range map[string]string{
		"Codex":       "✓ Codex ~/.agents/skills/demo",
		"Claude Code": "✓ Claude Code ~/.claude/skills/demo local edits",
		"Pi":          "? Pi ~/.agents/skills/demo agent may be installed, another copy is in ~/.pi/agent/skills/demo, the agent may load it",
	} {
		if got[name] != want {
			t.Errorf("%s line = %q, want %q", name, got[name], want)
		}
	}
	for _, want := range []string{"demo\n  Source:", "Reload steps:", "Claude Code: Claude Code detects new skills.", "Pi: Run /reload"} {
		if !strings.Contains(out, want) {
			t.Errorf("output has no %q:\n%s", want, out)
		}
	}
	for _, line := range strings.Split(out, "\n") {
		if strings.HasSuffix(line, " ") {
			t.Errorf("line %q ends with a space", line)
		}
	}
	if after, _ := os.ReadFile(statePath); !bytes.Equal(before, after) {
		t.Error("list changed state.json")
	}
	if data, _ := os.ReadFile(edited); string(data) != "my edit" {
		t.Error("list changed the edited copy")
	}
}

func TestListConflictAndMissing(t *testing.T) {
	home := newHome(t)
	fakeAgents(t, "codex", "claude")
	saveAgents(t, "codex", "claude")
	theirs := filepath.Join(home, ".claude", "skills", "demo")
	if err := os.MkdirAll(theirs, 0o755); err != nil {
		t.Fatal(err)
	}
	fakeConfirm(t, true)
	runAddCmd(t, skillDir(t, "demo"))
	if err := os.RemoveAll(filepath.Join(home, ".agents", "skills", "demo")); err != nil {
		t.Fatal(err)
	}

	code, out, _ := runCmd(t, "list")
	got := lines(out)
	if code != 0 ||
		got["Codex"] != "✗ Codex ~/.agents/skills/demo the copy is missing" ||
		!strings.HasPrefix(got["Claude Code"], "✗ Claude Code ~/.claude/skills/demo skipped: a different copy of demo") {
		t.Errorf("exit code = %d, output:\n%s", code, out)
	}
	if strings.Contains(out, "Reload steps:") {
		t.Errorf("reload steps for agents without a copy:\n%s", out)
	}
}

func TestListEmpty(t *testing.T) {
	home := newHome(t)
	code, out, _ := runCmd(t, "list")
	if code != 0 || !strings.Contains(out, "has not installed any skills yet") {
		t.Errorf("exit code = %d, output:\n%s", code, out)
	}
	if entries, _ := os.ReadDir(home); len(entries) > 0 {
		t.Errorf("list created %d entries in the home folder, want 0", len(entries))
	}
	if code, _, errOut := runCmd(t, "list", "demo"); code != 2 || !strings.Contains(errOut, "list takes no arguments") {
		t.Errorf("list demo: exit code = %d, stderr = %q", code, errOut)
	}
}

func writeFile(t *testing.T, path, data string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
		t.Fatal(err)
	}
}

// A copy without SKILL.md gives no access. A skipped agent that reads
// another copy is uncertain, not without access.
func TestListUnusableCopyAndOtherCopy(t *testing.T) {
	home := newHome(t)
	fakeAgents(t, "codex", "pi")
	saveAgents(t, "codex", "pi")
	writeFile(t, filepath.Join(home, ".pi", "agent", "skills", "demo", "SKILL.md"), "their skill")
	fakeConfirm(t, true)
	runAddCmd(t, skillDir(t, "demo"))
	if err := os.Remove(filepath.Join(home, ".agents", "skills", "demo", "SKILL.md")); err != nil {
		t.Fatal(err)
	}

	_, out, _ := runCmd(t, "list")
	got := lines(out)
	if got["Codex"] != "✗ Codex ~/.agents/skills/demo the copy has no SKILL.md" {
		t.Errorf("Codex line = %q", got["Codex"])
	}
	if !strings.HasPrefix(got["Pi"], "✗ Pi ~/.pi/agent/skills/demo skipped:") {
		t.Errorf("Pi line = %q", got["Pi"])
	}

	// With SKILL.md back, Pi can load the shared copy too.
	writeFile(t, filepath.Join(home, ".agents", "skills", "demo", "SKILL.md"), "x")
	_, out, _ = runCmd(t, "list")
	if pi := lines(out)["Pi"]; !strings.HasPrefix(pi, "? Pi") || !strings.HasSuffix(pi, "another copy is in ~/.agents/skills/demo, the agent may load it") {
		t.Errorf("Pi line = %q", pi)
	}
}

// An agent that is not installed gets no reload step. A link to the
// recorded copy is no other copy, and a folder named SKILL.md is no skill.
func TestListAbsentAgentAndLinkedCopy(t *testing.T) {
	home := newHome(t)
	fakeAgents(t, "pi")
	saveAgents(t, "codex", "pi")
	installDemo(t)
	piCopy := filepath.Join(home, ".pi", "agent", "skills", "demo")
	if err := os.MkdirAll(filepath.Dir(piCopy), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(home, ".agents", "skills", "demo"), piCopy); err != nil {
		t.Fatal(err)
	}

	_, out, _ := runCmd(t, "list")
	table, steps, _ := strings.Cut(out, "Reload steps:")
	got := lines(table)
	if got["Pi"] != "✓ Pi ~/.agents/skills/demo" {
		t.Errorf("Pi line = %q", got["Pi"])
	}
	if !strings.HasPrefix(got["Codex"], "? Codex") || strings.Contains(steps, "Codex:") || !strings.Contains(steps, "Pi:") {
		t.Errorf("output:\n%s", out)
	}

	if err := os.Remove(piCopy); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(piCopy, "SKILL.md"), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, out, _ := runCmd(t, "list"); lines(out)["Pi"] != "✓ Pi ~/.agents/skills/demo" {
		t.Errorf("Pi line = %q", lines(out)["Pi"])
	}
}

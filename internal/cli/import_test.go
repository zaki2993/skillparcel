package cli

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeImports replaces the skill list. pick returns the IDs to select
// from the options. The last check function is saved in *check.
func fakeImports(t *testing.T, pick func([]skillOption) []string) (check *func([]string) error) {
	t.Helper()
	old := chooseList
	t.Cleanup(func() { chooseList = old })
	check = new(func([]string) error)
	chooseList = func(_ string, options []skillOption, c func([]string) error) ([]string, bool, error) {
		*check = c
		ids := pick(options)
		return ids, ids != nil, nil
	}
	return check
}

// pickPath selects the option whose label ends with path.
func pickPath(path string) func([]skillOption) []string {
	return func(options []skillOption) []string {
		for _, o := range options {
			if strings.HasSuffix(o.Label, path) {
				return []string{o.ID}
			}
		}
		return []string{}
	}
}

// putSkill copies a test skill into folder and returns the copy.
func putSkill(t *testing.T, folder, name, extra string) string {
	t.Helper()
	dest := filepath.Join(folder, name)
	if err := os.CopyFS(dest, os.DirFS(skillDir(t, name))); err != nil {
		t.Fatal(err)
	}
	if extra != "" {
		writeFile(t, filepath.Join(dest, "notes.md"), extra)
	}
	return dest
}

// The phase example: import a Claude Code skill into Codex, then remove it.
// The original stays intact.
func TestImportClaudeSkill(t *testing.T) {
	home := newHome(t)
	fakeAgents(t, "codex", "claude")
	saveAgents(t, "codex", "claude")
	original := putSkill(t, filepath.Join(home, ".claude", "skills"), "demo", "")
	before, _ := os.ReadFile(filepath.Join(original, "SKILL.md"))
	fakeConfirm(t, true)
	fakeImports(t, pickPath("~/.claude/skills/demo"))

	code, out, errOut := runCmd(t, "import")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr = %q, output:\n%s", code, errOut, out)
	}
	for _, want := range []string{
		"Skills in your agents' folders:\n  demo",
		"  ~/.agents/skills/demo\n    For Codex: new copy\n",
		"  ~/.claude/skills/demo\n    For Claude Code: already installed\n",
		"Installed for Codex in ~/.agents/skills/demo.\n",
		"Added demo to Skillparcel's records.\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output has no %q:\n%s", want, out)
		}
	}
	state, _ := loadState(t)
	if len(state.Skills) != 1 || state.Skills[0].Source != original || len(state.Skills[0].Owned) != 1 ||
		state.Skills[0].Owned[0] != filepath.Join(home, ".agents", "skills", "demo") {
		t.Fatalf("records = %+v", state.Skills)
	}

	code, out, _ = runCmd(t, "remove", "demo")
	if code != 0 || !strings.Contains(out, "For Claude Code: keep, it is the original source folder") ||
		!strings.Contains(out, "Deleted ~/.agents/skills/demo.") {
		t.Errorf("remove: exit code = %d, output:\n%s", code, out)
	}
	if after, _ := os.ReadFile(filepath.Join(original, "SKILL.md")); len(before) == 0 || string(after) != string(before) {
		t.Errorf("original SKILL.md = %q, want %q", after, before)
	}
	if !exists(filepath.Join(original, "scripts", "run.sh")) {
		t.Error("remove changed the original")
	}
}

// Two versions of one skill both appear, and only one can be chosen.
// The other version stays unchanged.
func TestImportDifferentVersions(t *testing.T) {
	home := newHome(t)
	fakeAgents(t, "claude", "pi")
	saveAgents(t, "claude", "pi")
	claudeCopy := putSkill(t, filepath.Join(home, ".claude", "skills"), "demo", "")
	putSkill(t, filepath.Join(home, ".pi", "agent", "skills"), "demo", "pi notes")
	fakeConfirm(t, true)
	check := fakeImports(t, pickPath("~/.pi/agent/skills/demo"))

	code, out, _ := runCmd(t, "import")
	if !strings.Contains(out, "~/.claude/skills/demo\n") || !strings.Contains(out, "~/.pi/agent/skills/demo\n") ||
		!strings.Contains(out, "The copies of demo differ. Choose one version.") {
		t.Errorf("output:\n%s", out)
	}
	if err := (*check)([]string{"0", "1"}); err == nil || !strings.Contains(err.Error(), "choose one version of demo") {
		t.Errorf("check of both versions = %v", err)
	}
	if code != 1 || !strings.Contains(out, "For Claude Code: skip: a different copy of demo") {
		t.Errorf("exit code = %d, output:\n%s", code, out)
	}
	if exists(filepath.Join(claudeCopy, "notes.md")) {
		t.Error("import changed the Claude Code version")
	}
}

// A version that no agent gets is not recorded.
func TestImportNoAgentGetsIt(t *testing.T) {
	home := newHome(t)
	fakeAgents(t, "claude", "pi")
	saveAgents(t, "claude")
	putSkill(t, filepath.Join(home, ".claude", "skills"), "demo", "")
	putSkill(t, filepath.Join(home, ".pi", "agent", "skills"), "demo", "pi notes")
	fakeConfirm(t, true)
	fakeImports(t, pickPath("~/.pi/agent/skills/demo"))

	code, out, errOut := runCmd(t, "import")
	if code != 1 || !strings.Contains(out, "No agent got demo, so Skillparcel did not record it.") ||
		strings.Contains(out, "Added demo") || !strings.Contains(errOut, "Fix the problems above, then try again.") {
		t.Errorf("exit code = %d, stderr = %q, output:\n%s", code, errOut, out)
	}
	if code, out, _ := runCmd(t, "list"); code != 0 || !strings.Contains(out, "has not installed any skills") {
		t.Errorf("list: exit code = %d, output:\n%s", code, out)
	}
}

// Copies that Skillparcel made, links, and folders without a valid skill
// are not offered.
func TestImportSkipsOwnedAndInvalid(t *testing.T) {
	home := newHome(t)
	saveAgents(t, "codex", "claude")
	installDemo(t)
	claude := filepath.Join(home, ".claude", "skills")
	if err := os.RemoveAll(filepath.Join(claude, "demo")); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(claude, "broken", "notes.md"), "no skill file")
	writeFile(t, filepath.Join(claude, ".hidden", "SKILL.md"), "x")
	if err := os.Symlink(skillDir(t, "linked"), filepath.Join(claude, "linked")); err != nil {
		t.Fatal(err)
	}
	asked := false
	fakeImports(t, func([]skillOption) []string { asked = true; return nil })

	code, out, _ := runCmd(t, "import")
	if code != 0 || asked {
		t.Errorf("exit code = %d, list shown = %v", code, asked)
	}
	for _, want := range []string{
		"Found no valid skills in your agents' folders.",
		"  ~/.claude/skills/broken: the folder has no SKILL.md file\n",
		"  ~/.claude/skills/linked: it is a link, not a real folder\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output has no %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "hidden") || strings.Contains(out, "  demo") {
		t.Errorf("output:\n%s", out)
	}
}

func TestImportCanceledAndNoTerminal(t *testing.T) {
	home := newHome(t)
	saveAgents(t, "codex", "claude")
	putSkill(t, filepath.Join(home, ".claude", "skills"), "demo", "")
	asked := fakeConfirm(t, false)
	fakeImports(t, func([]skillOption) []string { return nil })
	if code, out, _ := runCmd(t, "import"); code != 0 || !strings.Contains(out, "Canceled. Nothing was imported.") || *asked != 0 {
		t.Errorf("cancel the list: exit code = %d, output:\n%s", code, out)
	}

	fakeImports(t, pickPath("~/.claude/skills/demo"))
	if code, out, _ := runCmd(t, "import"); code != 0 || !strings.Contains(out, "Canceled. Nothing was imported.") || *asked != 1 {
		t.Errorf("cancel the approval: exit code = %d, output:\n%s", code, out)
	}
	if exists(filepath.Join(home, ".agents", "skills", "demo")) {
		t.Error("cancel made a copy")
	}
	if _, ok := loadState(t); ok {
		t.Error("cancel saved records")
	}

	interactive = func() bool { return false }
	code, out, errOut := runCmd(t, "import")
	if code != 1 || !strings.Contains(out, "  demo") || !strings.Contains(errOut, "needs a terminal") {
		t.Errorf("no terminal: exit code = %d, stderr = %q, output:\n%s", code, errOut, out)
	}
	if code, _, errOut := runCmd(t, "import", "demo"); code != 2 || !strings.Contains(errOut, "import takes no arguments") {
		t.Errorf("argument: exit code = %d, stderr = %q", code, errOut)
	}
}

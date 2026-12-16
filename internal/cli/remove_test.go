package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/zaki2993/skillparcel/internal/store"
)

// The phase example: an edited copy survives, and the unchanged copy that
// Skillparcel made disappears.
func TestRemoveKeepsEditedCopy(t *testing.T) {
	home := newHome(t)
	fakeAgents(t, "codex", "claude")
	saveAgents(t, "codex", "claude")
	installDemo(t)
	edited := filepath.Join(home, ".claude", "skills", "demo", "SKILL.md")
	if err := os.WriteFile(edited, []byte("my edit"), 0o644); err != nil {
		t.Fatal(err)
	}

	code, out, errOut := runCmd(t, "remove", "demo")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr = %q", code, errOut)
	}
	for _, want := range []string{
		"  ~/.agents/skills/demo\n    For Codex: delete\n",
		"  ~/.claude/skills/demo\n    For Claude Code: keep, it has local edits\n",
		"Agents that lose access: Codex.\n",
		"Deleted ~/.agents/skills/demo.\n",
		"Removed demo from Skillparcel's records.\n",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output has no %q:\n%s", want, out)
		}
	}
	if exists(filepath.Join(home, ".agents", "skills", "demo")) {
		t.Error("the unchanged copy is still there")
	}
	if entries, _ := os.ReadDir(filepath.Join(home, ".agents", "skills")); len(entries) != 0 {
		t.Errorf("the skills folder has %d entries, want 0", len(entries))
	}
	if data, _ := os.ReadFile(edited); string(data) != "my edit" {
		t.Errorf("edited file = %q, want it unchanged", data)
	}
	if state, _ := loadState(t); len(state.Skills) != 0 {
		t.Errorf("state has %d records, want 0", len(state.Skills))
	}
}

// Codex is not on PATH here. It still loses access, because the skill
// was installed for it.
func TestRemoveCanceled(t *testing.T) {
	home := newHome(t)
	fakeAgents(t)
	saveAgents(t, "codex")
	installDemo(t)
	fakeConfirm(t, false)

	code, out, _ := runCmd(t, "remove", "demo")
	if code != 0 || !strings.Contains(out, "Canceled. Nothing was removed.") || !strings.Contains(out, "Agents that lose access: Codex.") {
		t.Errorf("exit code = %d, output:\n%s", code, out)
	}
	if !exists(filepath.Join(home, ".agents", "skills", "demo", "SKILL.md")) {
		t.Error("cancel deleted the copy")
	}
	if state, _ := loadState(t); len(state.Skills) != 1 {
		t.Errorf("state has %d records, want 1", len(state.Skills))
	}
}

func TestRemoveNeedsTerminal(t *testing.T) {
	home := newHome(t)
	saveAgents(t, "codex")
	installDemo(t)
	interactive = func() bool { return false }

	code, out, errOut := runCmd(t, "remove", "demo")
	if code != 1 || !strings.Contains(errOut, "needs a terminal") || !strings.Contains(out, "For Codex: delete") {
		t.Errorf("exit code = %d, stderr = %q, output:\n%s", code, errOut, out)
	}
	if !exists(filepath.Join(home, ".agents", "skills", "demo")) {
		t.Error("remove deleted a copy without approval")
	}
	if code, _, errOut := runCmd(t, "remove"); code != 2 || !strings.Contains(errOut, "remove needs a skill name") {
		t.Errorf("remove without a name: exit code = %d, stderr = %q", code, errOut)
	}
}

// A copy that was already there before the install is not Skillparcel's.
func TestRemoveKeepsCopyItDidNotMake(t *testing.T) {
	home := newHome(t)
	fakeAgents(t, "codex", "claude")
	saveAgents(t, "codex", "claude")
	dir := skillDir(t, "demo")
	theirs := filepath.Join(home, ".claude", "skills", "demo")
	if err := os.CopyFS(theirs, os.DirFS(dir)); err != nil {
		t.Fatal(err)
	}
	fakeConfirm(t, true)
	if code, out, _ := runAddCmd(t, dir); code != 0 || !strings.Contains(out, "For Claude Code: already installed") {
		t.Fatalf("add: exit code = %d, output:\n%s", code, out)
	}

	code, out, _ := runCmd(t, "remove", "demo")
	if code != 0 || !strings.Contains(out, "For Claude Code: keep, Skillparcel did not make this copy") ||
		!strings.Contains(out, "Agents that lose access: Codex.") {
		t.Errorf("exit code = %d, output:\n%s", code, out)
	}
	if !exists(filepath.Join(theirs, "SKILL.md")) {
		t.Error("remove deleted a copy that Skillparcel did not make")
	}
	if exists(filepath.Join(home, ".agents", "skills", "demo")) {
		t.Error("remove kept the copy that Skillparcel made")
	}
}

// A record that points outside the known skills folders deletes nothing.
func TestRemoveKeepsCopyOutsideSkillsFolders(t *testing.T) {
	newHome(t)
	saveAgents(t, "codex")
	installDemo(t)
	path, _ := store.StatePath()
	state, _ := loadState(t)
	tmp, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	elsewhere := filepath.Join(tmp, "demo")
	if err := os.CopyFS(elsewhere, os.DirFS(state.Skills[0].Owned[0])); err != nil {
		t.Fatal(err)
	}
	state.Skills[0].Owned = append(state.Skills[0].Owned, elsewhere)
	if err := store.SaveState(path, state); err != nil {
		t.Fatal(err)
	}

	code, out, _ := runCmd(t, "remove", "demo")
	if code != 0 || !strings.Contains(out, "keep, it is not in a known skills folder") {
		t.Errorf("exit code = %d, output:\n%s", code, out)
	}
	if !exists(filepath.Join(elsewhere, "SKILL.md")) {
		t.Error("remove deleted a folder outside the skills folders")
	}
}

func TestRemoveChoosesFromList(t *testing.T) {
	home := newHome(t)
	saveAgents(t, "codex")
	installDemo(t)
	old := chooseSkills
	t.Cleanup(func() { chooseSkills = old })
	var offered []string
	chooseSkills = func(names []string) ([]string, bool, error) {
		offered = names
		return nil, false, nil
	}

	code, out, _ := runCmd(t, "remove")
	if code != 0 || !strings.Contains(out, "Canceled. Nothing was removed.") || !slices.Equal(offered, []string{"demo"}) {
		t.Errorf("cancel: exit code = %d, offered %q, output:\n%s", code, offered, out)
	}
	chooseSkills = func(names []string) ([]string, bool, error) { return []string{"demo"}, true, nil }
	if code, out, _ := runCmd(t, "remove"); code != 0 || !strings.Contains(out, "Removed demo") {
		t.Errorf("remove: exit code = %d, output:\n%s", code, out)
	}
	if exists(filepath.Join(home, ".agents", "skills", "demo")) {
		t.Error("the copy is still there")
	}
}

func TestRemoveUnknownName(t *testing.T) {
	newHome(t)
	saveAgents(t, "codex")
	installDemo(t)
	code, _, errOut := runCmd(t, "remove", "demo", "other")
	if code != 1 || !strings.Contains(errOut, `no record of a skill named "other"`) {
		t.Errorf("exit code = %d, stderr = %q", code, errOut)
	}
	if state, _ := loadState(t); len(state.Skills) != 1 {
		t.Error("a failed remove changed the records")
	}
}

// A skills folder that links back to the source parent never loses the original.
func TestRemoveKeepsSourceFolder(t *testing.T) {
	home := newHome(t)
	saveAgents(t, "codex")
	dir := installDemo(t)
	shared := filepath.Join(home, ".agents", "skills")
	if err := os.RemoveAll(shared); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Dir(dir), shared); err != nil {
		t.Fatal(err)
	}

	code, out, _ := runCmd(t, "remove", "demo")
	if code != 0 || !strings.Contains(out, "keep, it is the original source folder") {
		t.Errorf("exit code = %d, output:\n%s", code, out)
	}
	if !exists(filepath.Join(dir, "SKILL.md")) {
		t.Error("remove deleted the original skill folder")
	}
}

// A link in Pi's folder to the deleted copy does not keep Pi's access.
func TestRemoveLinkedCopyLosesAccess(t *testing.T) {
	home := newHome(t)
	fakeAgents(t, "codex", "pi")
	saveAgents(t, "codex", "pi")
	installDemo(t)
	piSkills := filepath.Join(home, ".pi", "agent", "skills")
	if err := os.MkdirAll(piSkills, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(home, ".agents", "skills", "demo"), filepath.Join(piSkills, "demo")); err != nil {
		t.Fatal(err)
	}
	fakeConfirm(t, false)
	if _, out, _ := runCmd(t, "remove", "demo"); !strings.Contains(out, "Agents that lose access: Codex, Pi.") {
		t.Errorf("preview:\n%s", out)
	}
}

// Two paths to one folder delete it once and report success.
func TestRemoveTwoPathsToOneFolder(t *testing.T) {
	home := newHome(t)
	saveAgents(t, "codex", "claude")
	installDemo(t)
	claude := filepath.Join(home, ".claude", "skills")
	if err := os.RemoveAll(claude); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(home, ".agents", "skills"), claude); err != nil {
		t.Fatal(err)
	}
	code, out, errOut := runCmd(t, "remove", "demo")
	if code != 0 || !strings.Contains(out, "Removed demo") {
		t.Errorf("exit code = %d, stderr = %q, output:\n%s", code, errOut, out)
	}
	if state, _ := loadState(t); len(state.Skills) != 0 {
		t.Errorf("state has %d records, want 0", len(state.Skills))
	}
}

// A skills folder that became a link to another copy of the skill keeps
// that copy, even when its content matches.
func TestRemoveKeepsCopyBehindNewLink(t *testing.T) {
	home := newHome(t)
	saveAgents(t, "codex")
	dir := installDemo(t)
	shared := filepath.Join(home, ".agents", "skills")
	theirs := filepath.Join(home, "dotfiles", "skills")
	if err := os.CopyFS(filepath.Join(theirs, "demo"), os.DirFS(dir)); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(shared); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(theirs, shared); err != nil {
		t.Fatal(err)
	}

	code, out, _ := runCmd(t, "remove", "demo")
	if code != 0 || !strings.Contains(out, "For Codex: keep, Skillparcel did not make this copy") {
		t.Errorf("exit code = %d, output:\n%s", code, out)
	}
	if !exists(filepath.Join(theirs, "demo", "SKILL.md")) {
		t.Error("remove deleted a copy that Skillparcel did not make")
	}
}

// A SKILL.md that links into the deleted copy gives no access after.
func TestRemoveLinkedFileLosesAccess(t *testing.T) {
	home := newHome(t)
	fakeAgents(t, "codex", "pi")
	saveAgents(t, "codex", "pi")
	installDemo(t)
	piCopy := filepath.Join(home, ".pi", "agent", "skills", "demo")
	if err := os.MkdirAll(piCopy, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(home, ".agents", "skills", "demo", "SKILL.md"), filepath.Join(piCopy, "SKILL.md")); err != nil {
		t.Fatal(err)
	}
	fakeConfirm(t, false)
	if _, out, _ := runCmd(t, "remove", "demo"); !strings.Contains(out, "Agents that lose access: Codex, Pi.") {
		t.Errorf("preview:\n%s", out)
	}
}

// A failed deletion keeps the record and says that the copy is still there.
func TestRemoveCannotDelete(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root ignores folder permissions")
	}
	home := newHome(t)
	saveAgents(t, "codex")
	installDemo(t)
	shared := filepath.Join(home, ".agents", "skills")
	if err := os.Chmod(shared, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(shared, 0o755) })

	code, out, errOut := runCmd(t, "remove", "demo")
	if code != 1 || !strings.Contains(out, "Could not delete ~/.agents/skills/demo for Codex: ") || !strings.Contains(errOut, "could not delete every copy") {
		t.Errorf("exit code = %d, stderr = %q, output:\n%s", code, errOut, out)
	}
	if !exists(filepath.Join(shared, "demo", "SKILL.md")) {
		t.Error("the copy is gone")
	}
	if state, _ := loadState(t); len(state.Skills) != 1 {
		t.Errorf("state has %d records, want 1", len(state.Skills))
	}
}

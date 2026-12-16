package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zaki2993/skillparcel/internal/store"
)

// skillDir makes a valid skill folder outside the home folder.
func skillDir(t *testing.T, name string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), name)
	if err := os.MkdirAll(filepath.Join(dir, "scripts"), 0o755); err != nil {
		t.Fatal(err)
	}
	skill := "---\nname: " + name + "\ndescription: Test skill.\n---\n# Test\n"
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(skill), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "scripts", "run.sh"), []byte("echo hi\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

// fakeConfirm makes the CLI act as if it runs in a terminal and answers
// each approval question with answer. It returns a pointer to the count of questions.
func fakeConfirm(t *testing.T, answer bool) *int {
	t.Helper()
	oldInteractive, oldConfirm := interactive, confirm
	t.Cleanup(func() { interactive, confirm = oldInteractive, oldConfirm })
	interactive = func() bool { return true }
	asked := 0
	confirm = func(string, string) (bool, error) {
		asked++
		return answer, nil
	}
	return &asked
}

func runAddCmd(t *testing.T, dir string) (code int, stdout, stderr string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code = Run([]string{"add", dir}, &out, &errOut)
	return code, out.String(), errOut.String()
}

func loadState(t *testing.T) (store.State, bool) {
	t.Helper()
	path, err := store.StatePath()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); err != nil {
		return store.State{}, false
	}
	s, err := store.LoadState(path)
	if err != nil {
		t.Fatal(err)
	}
	return s, true
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func TestAddTwice(t *testing.T) {
	home := newHome(t)
	saveAgents(t, "codex", "claude", "pi")
	asked := fakeConfirm(t, true)
	dir := skillDir(t, "demo")

	code, out, errOut := runAddCmd(t, dir)
	if code != 0 {
		t.Fatalf("first add: exit code = %d, stderr = %q", code, errOut)
	}
	for _, want := range []string{"scripts/run.sh", "script, Skillparcel never runs it", "For Codex, Pi: new copy", "For Claude Code: new copy", "Other agents that read this folder: OpenCode, Antigravity CLI."} {
		if !strings.Contains(out, want) {
			t.Errorf("preview has no %q:\n%s", want, out)
		}
	}
	for _, line := range strings.Split(out, "\n") {
		if strings.HasSuffix(line, " ") {
			t.Errorf("line %q ends with a space", line)
		}
	}
	shared := filepath.Join(home, ".agents", "skills", "demo")
	claude := filepath.Join(home, ".claude", "skills", "demo")
	for _, path := range []string{shared, claude} {
		if !exists(filepath.Join(path, "SKILL.md")) {
			t.Errorf("%s has no SKILL.md", path)
		}
	}
	if info, err := os.Stat(filepath.Join(shared, "scripts", "run.sh")); err != nil || info.Mode().Perm() != 0o755 {
		t.Errorf("run.sh mode = %v, %v, want 0755", info, err)
	}
	if exists(filepath.Join(home, ".pi")) {
		t.Error("Pi got a second copy, want it to use the shared folder")
	}

	code, out, _ = runAddCmd(t, dir)
	if code != 0 || !strings.Contains(out, "Nothing to install.") {
		t.Errorf("second add: exit code = %d, output:\n%s", code, out)
	}
	if *asked != 1 {
		t.Errorf("asked %d times, want 1", *asked)
	}

	state, _ := loadState(t)
	if len(state.Skills) != 1 {
		t.Fatalf("state has %d records, want 1", len(state.Skills))
	}
	r := state.Skills[0]
	if r.Source != dir || len(r.Owned) != 2 || len(r.Agents) != 3 {
		t.Errorf("record = %+v", r)
	}
	for _, id := range []string{"codex", "claude", "pi"} {
		if !r.Results[id].Installed {
			t.Errorf("result for %s = %+v, want installed", id, r.Results[id])
		}
	}
}

func TestAddCanceled(t *testing.T) {
	home := newHome(t)
	saveAgents(t, "codex")
	fakeConfirm(t, false)

	code, out, _ := runAddCmd(t, skillDir(t, "demo"))
	if code != 0 || !strings.Contains(out, "Canceled. Nothing was installed.") {
		t.Errorf("exit code = %d, output:\n%s", code, out)
	}
	if exists(filepath.Join(home, ".agents")) {
		t.Error("cancel created the skills folder")
	}
	if _, found := loadState(t); found {
		t.Error("cancel wrote state.json")
	}
}

func TestAddConflict(t *testing.T) {
	home := newHome(t)
	saveAgents(t, "codex", "claude")
	fakeConfirm(t, true)
	theirs := filepath.Join(home, ".claude", "skills", "demo", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(theirs), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(theirs, []byte("their skill"), 0o644); err != nil {
		t.Fatal(err)
	}

	code, out, errOut := runAddCmd(t, skillDir(t, "demo"))
	if code != 1 || !strings.Contains(errOut, "Fix the problems above, then run the same add command again.") {
		t.Errorf("exit code = %d, want 1, stderr = %q", code, errOut)
	}
	if !strings.Contains(out, "Skipped Claude Code: a different copy of demo is already there") {
		t.Errorf("output has no skip reason:\n%s", out)
	}
	if data, _ := os.ReadFile(theirs); string(data) != "their skill" {
		t.Errorf("existing SKILL.md = %q, want it unchanged", data)
	}
	if !exists(filepath.Join(home, ".agents", "skills", "demo", "SKILL.md")) {
		t.Error("Codex did not get its copy")
	}

	state, _ := loadState(t)
	r := state.Skills[0]
	if len(r.Owned) != 1 || r.Owned[0] != filepath.Join(home, ".agents", "skills", "demo") {
		t.Errorf("owned = %q, want only the Codex copy", r.Owned)
	}
	if res := r.Results["claude"]; res.Installed || res.Reason == "" {
		t.Errorf("Claude Code result = %+v, want a failure with a reason", res)
	}
}

func TestAddRejectsLinkOutside(t *testing.T) {
	home := newHome(t)
	saveAgents(t, "codex")
	asked := fakeConfirm(t, true)
	dir := skillDir(t, "demo")
	if err := os.Symlink("/etc/passwd", filepath.Join(dir, "passwd")); err != nil {
		t.Fatal(err)
	}

	code, _, errOut := runAddCmd(t, dir)
	if code != 1 || !strings.Contains(errOut, "passwd is a link") {
		t.Errorf("exit code = %d, stderr = %q", code, errOut)
	}
	if *asked != 0 || exists(filepath.Join(home, ".agents")) {
		t.Error("a rejected skill reached the question or wrote files")
	}
}

func TestAddNeedsTerminal(t *testing.T) {
	home := newHome(t)
	saveAgents(t, "codex")

	code, out, errOut := runAddCmd(t, skillDir(t, "demo"))
	if code != 1 || !strings.Contains(errOut, "needs a terminal") {
		t.Errorf("exit code = %d, stderr = %q", code, errOut)
	}
	if !strings.Contains(out, "new copy") {
		t.Errorf("no preview without a terminal:\n%s", out)
	}
	if exists(filepath.Join(home, ".agents")) {
		t.Error("add wrote files without approval")
	}
}

func TestAddArguments(t *testing.T) {
	newHome(t)
	t.Chdir(t.TempDir())
	if err := os.Mkdir("demo", 0o755); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		args []string
		code int
		want string
	}{
		{[]string{"add", "demo"}, 2, `"demo" is a folder here. Use ./demo to install the folder, or --sort fit to search`},
		{[]string{"add", "a/b/c"}, 2, `Use ./a/b/c`},
		{[]string{"add", "./a", "./b"}, 2, `"./a" is a path or repository`},
		{[]string{"add", "speed", "up", "CI/CD"}, 2, `"CI/CD" is a path or repository`},
		{[]string{"add", "https://example.com/foo"}, 2, `"https://example.com/foo" is not a GitHub repository. Use owner/repo`},
		{[]string{"add", "--sort", "fit"}, 2, "--sort works only with task words"},
		{[]string{"add", "postgres", "--sort", "stars"}, 2, "put options such as --sort before the task words"},
		{[]string{"add", "--sort", "stars"}, 2, "--sort works only with task words"},
		{[]string{"add", "--sort", "stars", "o/r"}, 2, "--sort works only with task words"},
		{[]string{"add", "--sort", "size", "postgres"}, 2, `--sort takes fit or stars, not "size"`},
		{[]string{"add", "./demo"}, 1, "choose your agents first"},
		{[]string{"add", "./my skills/demo"}, 1, "choose your agents first"},
	}
	for _, tt := range tests {
		var stdout, stderr bytes.Buffer
		code := Run(tt.args, &stdout, &stderr)
		if code != tt.code || !strings.Contains(stderr.String(), tt.want) {
			t.Errorf("Run(%q) = %d, %q, want %d and %q", tt.args, code, stderr.String(), tt.code, tt.want)
		}
	}

	// These arguments are task words. No skill fits them.
	if err := os.WriteFile("notes", nil, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"add", "notes"}, {"add", "--sort", "fit", "demo"}, {"add", "sourdough/rye bread"}} {
		var stdout, stderr bytes.Buffer
		code := Run(args, &stdout, &stderr)
		if code != 1 || !strings.Contains(stdout.String(), "No reviewed skill fits") {
			t.Errorf("Run(%q) = %d, stdout %q, stderr %q, want a search", args, code, stdout.String(), stderr.String())
		}
	}
}

// A new agent that reads an existing copy gets a record without a question,
// but only in a terminal.
func TestAddRecordsAgentOfExistingCopy(t *testing.T) {
	newHome(t)
	saveAgents(t, "codex")
	asked := fakeConfirm(t, true)
	dir := skillDir(t, "demo")
	if code, _, errOut := runAddCmd(t, dir); code != 0 {
		t.Fatalf("first add: exit code = %d, stderr = %q", code, errOut)
	}
	saveAgents(t, "codex", "pi")
	interactive = func() bool { return false }
	if code, _, errOut := runAddCmd(t, dir); code != 0 {
		t.Errorf("add without a terminal: exit code = %d, stderr = %q", code, errOut)
	}
	if state, _ := loadState(t); len(state.Skills[0].Agents) != 1 {
		t.Errorf("add without a terminal changed the record: %+v", state.Skills[0])
	}
	interactive = func() bool { return true }
	code, out, _ := runAddCmd(t, dir)
	if code != 0 || !strings.Contains(out, "Nothing to install.") || *asked != 1 {
		t.Errorf("second add: exit code = %d, asked %d times, output:\n%s", code, *asked, out)
	}
	state, _ := loadState(t)
	if r := state.Skills[0]; !r.Results["pi"].Installed || len(r.Agents) != 2 || len(r.Owned) != 1 {
		t.Errorf("record = %+v, want Pi recorded and one owned copy", r)
	}
}

// A selected agent that reads another target's folder shows in the warning,
// because it will see the new copy too.
func TestAddWarnsSelectedReader(t *testing.T) {
	home := newHome(t)
	saveAgents(t, "codex", "pi")
	fakeConfirm(t, false)
	theirs := filepath.Join(home, ".pi", "agent", "skills", "demo")
	if err := os.MkdirAll(theirs, 0o755); err != nil {
		t.Fatal(err)
	}
	_, out, _ := runAddCmd(t, skillDir(t, "demo"))
	if !strings.Contains(out, "Other agents that read this folder: Pi, OpenCode, Antigravity CLI.") {
		t.Errorf("preview does not warn about Pi:\n%s", out)
	}
}

func TestClean(t *testing.T) {
	if got := clean("one.\ntwo\tthree\x1b[2J"); got != "one. two three?[2J" {
		t.Errorf("clean = %q", got)
	}
}

// Without an approved install, nothing is recorded, even when every
// destination already has a copy.
func TestAddNothingNewWritesNoRecord(t *testing.T) {
	home := newHome(t)
	saveAgents(t, "claude")
	theirs := filepath.Join(home, ".claude", "skills", "demo")
	if err := os.MkdirAll(theirs, 0o755); err != nil {
		t.Fatal(err)
	}
	code, out, errOut := runAddCmd(t, skillDir(t, "demo"))
	if code != 1 || !strings.Contains(out, "Nothing to install.") || !strings.Contains(errOut, "then run the same add command again") {
		t.Errorf("exit code = %d, stderr = %q, output:\n%s", code, errOut, out)
	}
	if _, found := loadState(t); found {
		t.Error("add wrote state.json without an approved install")
	}
}

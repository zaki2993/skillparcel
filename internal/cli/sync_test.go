package cli

import (
	"archive/zip"
	"bytes"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/zaki2993/skillparcel/internal/github"
	"github.com/zaki2993/skillparcel/internal/skills"
	"github.com/zaki2993/skillparcel/internal/store"
)

// fakeShare answers the question about saved skills with choice, or
// cancels if choice is "". It returns a pointer to the count of questions.
func fakeShare(t *testing.T, choice string) *int {
	t.Helper()
	old := askShare
	t.Cleanup(func() { askShare = old })
	asked := 0
	askShare = func(string) (string, bool, error) {
		asked++
		return choice, choice != "", nil
	}
	return &asked
}

// addAgents makes the agent menu return ids. The main menu must not open.
func addAgents(t *testing.T, ids ...string) {
	t.Helper()
	fakeTerminal(t, func([]agentOption) ([]string, bool, error) { return ids, true, nil }, noMenu(t))
}

func record(t *testing.T, name string) store.SkillRecord {
	t.Helper()
	state, _ := loadState(t)
	for _, r := range state.Skills {
		if r.Name == name {
			return r
		}
	}
	t.Fatalf("no record of %s in %+v", name, state.Skills)
	return store.SkillRecord{}
}

func TestSyncRepairsMissingCopy(t *testing.T) {
	home := newHome(t)
	fakeAgents(t, "codex", "claude")
	saveAgents(t, "codex", "claude")
	fakeConfirm(t, true)
	dir := skillDir(t, "demo")
	if code, _, errOut := runAddCmd(t, dir); code != 0 {
		t.Fatalf("add: exit code = %d, stderr = %q", code, errOut)
	}
	claude := filepath.Join(home, ".claude", "skills", "demo")
	os.RemoveAll(claude)

	code, out, errOut := runCmd(t, "sync")
	if code != 0 {
		t.Fatalf("sync: exit code = %d, stderr = %q, output:\n%s", code, errOut, out)
	}
	for _, want := range []string{"Skill:    demo\nSource:   " + dir, "For Claude Code: new copy", "Installed for Claude Code"} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "For Codex") {
		t.Errorf("sync touched the Codex copy:\n%s", out)
	}
	if !exists(filepath.Join(claude, "SKILL.md")) {
		t.Fatal("the Claude Code copy is still missing")
	}
	if r := record(t, "demo"); len(r.Owned) != 2 || !r.Results["claude"].Installed {
		t.Errorf("record = %+v", r)
	}

	code, out, _ = runCmd(t, "sync")
	if code != 0 || !strings.Contains(out, "Nothing to repair.") {
		t.Errorf("second sync: exit code = %d, output:\n%s", code, out)
	}

	// Sync saved the approved copy, so a repair works without the source.
	os.RemoveAll(dir)
	os.RemoveAll(claude)
	code, out, errOut = runCmd(t, "sync")
	if code != 0 || !strings.Contains(out, "Using the cached copy of demo.") || !exists(filepath.Join(claude, "SKILL.md")) {
		t.Errorf("sync from the cache: exit code = %d, stderr = %q, output:\n%s", code, errOut, out)
	}
}

// Sync keeps local edits, copies that an agent can already read, and
// removed skills.
func TestSyncKeepsEditsAndRemovedSkills(t *testing.T) {
	home := newHome(t)
	fakeAgents(t, "codex", "claude", "opencode")
	saveAgents(t, "codex", "claude")
	fakeConfirm(t, true)
	if code, _, errOut := runAddCmd(t, skillDir(t, "demo")); code != 0 {
		t.Fatalf("add: exit code = %d, stderr = %q", code, errOut)
	}
	claude := filepath.Join(home, ".claude", "skills", "demo")
	writeFile(t, filepath.Join(claude, "notes.md"), "my edit")

	code, out, _ := runCmd(t, "sync")
	if code != 0 || !strings.Contains(out, "Nothing to repair.") {
		t.Errorf("sync: exit code = %d, output:\n%s", code, out)
	}
	if !exists(filepath.Join(claude, "notes.md")) {
		t.Error("sync lost the local edit")
	}

	if code, out, errOut := runCmd(t, "remove", "demo"); code != 0 {
		t.Fatalf("remove: exit code = %d, stderr = %q, output:\n%s", code, errOut, out)
	}
	code, out, _ = runCmd(t, "sync")
	if code != 0 || !strings.Contains(out, "Nothing to repair.") || exists(filepath.Join(home, ".agents", "skills", "demo")) {
		t.Errorf("sync after remove: exit code = %d, output:\n%s", code, out)
	}
}

func TestSyncReportsSourceProblems(t *testing.T) {
	home := newHome(t)
	fakeAgents(t, "codex", "claude")
	saveAgents(t, "codex", "claude")
	fakeConfirm(t, true)
	dir := skillDir(t, "demo")
	if code, _, errOut := runAddCmd(t, dir); code != 0 {
		t.Fatalf("add: exit code = %d, stderr = %q", code, errOut)
	}
	claude := filepath.Join(home, ".claude", "skills", "demo")
	os.RemoveAll(claude)

	writeFile(t, filepath.Join(dir, "notes.md"), "a later change")
	code, out, _ := runCmd(t, "sync")
	if want := "Cannot repair demo for Claude Code: the files in " + dir + " differ from the approved version."; code != 1 || !strings.Contains(out, want) {
		t.Errorf("changed source: exit code = %d, want 1 and %q in:\n%s", code, want, out)
	}
	os.RemoveAll(dir)
	code, out, errOut := runCmd(t, "sync")
	if want := "Cannot repair demo for Claude Code: cannot read the source:"; code != 1 || !strings.Contains(out, want) {
		t.Errorf("missing source: exit code = %d, want 1 and %q in:\n%s", code, want, out)
	}
	if want := "then run 'skillparcel sync'"; !strings.Contains(errOut, want) {
		t.Errorf("missing source: stderr = %q, want %q", errOut, want)
	}
	if exists(claude) {
		t.Error("sync installed a copy without the approved files")
	}
}

func TestSyncNeedsTerminal(t *testing.T) {
	home := newHome(t)
	fakeAgents(t, "codex", "claude")
	saveAgents(t, "codex", "claude")
	fakeConfirm(t, true)
	if code, _, errOut := runAddCmd(t, skillDir(t, "demo")); code != 0 {
		t.Fatalf("add: exit code = %d, stderr = %q", code, errOut)
	}
	claude := filepath.Join(home, ".claude", "skills", "demo")
	os.RemoveAll(claude)
	interactive = func() bool { return false }

	code, out, errOut := runCmd(t, "sync")
	if code != 1 || !strings.Contains(out, "For Claude Code: new copy") || !strings.Contains(errOut, "needs a terminal") {
		t.Errorf("exit code = %d, stderr = %q, output:\n%s", code, errOut, out)
	}
	if exists(claude) {
		t.Error("sync wrote without approval")
	}
	if code, _, errOut := runCmd(t, "sync", "now"); code != 2 || !strings.Contains(errOut, `sync takes no arguments, got "now"`) {
		t.Errorf("sync now: exit code = %d, stderr = %q", code, errOut)
	}
}

// Sync installs the approved commit, not the newest one.
func TestSyncGitHubSource(t *testing.T) {
	home := newHome(t)
	fakeAgents(t, "codex", "claude")
	saveAgents(t, "codex", "claude")
	head := sha1
	zips := map[string][]byte{
		sha1: repoZip(t, "1", map[string]string{"skills/alpha/SKILL.md": skillMD("alpha", "v1")}),
		sha2: repoZip(t, "2", map[string]string{"skills/alpha/SKILL.md": skillMD("alpha", "v2")}),
	}
	fetched := fakeGitHub(t, &head, zips)
	fakeImports(t, pickNames("alpha"))
	fakeConfirm(t, true)
	if code, out, errOut := runCmd(t, "add", "o/r"); code != 0 {
		t.Fatalf("add: exit code = %d, stderr = %q, output:\n%s", code, errOut, out)
	}
	claude := filepath.Join(home, ".claude", "skills", "alpha")
	os.RemoveAll(claude)
	head = sha2

	code, out, errOut := runCmd(t, "sync")
	if code != 0 || !strings.Contains(out, "Commit:   "+sha1) {
		t.Fatalf("sync: exit code = %d, stderr = %q, output:\n%s", code, errOut, out)
	}
	if data, _ := os.ReadFile(filepath.Join(claude, "SKILL.md")); string(data) != skillMD("alpha", "v1") {
		t.Errorf("repaired copy = %q, want version 1", data)
	}
	if got := (*fetched)[len(*fetched)-1]; got != sha1 {
		t.Errorf("sync downloaded %s, want %s", got, sha1)
	}
}

// The phase example: add an agent with a read-only folder, restore access,
// and sync. A skill that the user did not choose stays absent.
func TestAddAgentOffersSavedSkills(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root can write to a read-only folder")
	}
	home := newHome(t)
	fakeAgents(t, "codex", "claude")
	saveAgents(t, "codex")
	fakeConfirm(t, true)
	for _, name := range []string{"alpha", "beta"} {
		if code, _, errOut := runAddCmd(t, skillDir(t, name)); code != 0 {
			t.Fatalf("add %s: exit code = %d, stderr = %q", name, code, errOut)
		}
	}
	folder := filepath.Join(home, ".claude", "skills")
	if err := os.MkdirAll(folder, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(folder, 0o555); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(folder, 0o755) })
	addAgents(t, "codex", "claude")
	fakeShare(t, shareSome)
	fakeImports(t, pickNames("alpha"))

	code, out, errOut := runCmd(t, "agents")
	if code != 1 || !strings.Contains(out, "For Claude Code: new copy") || !strings.Contains(out, "Skipped Claude Code:") {
		t.Errorf("agents: exit code = %d, want 1, stderr = %q, output:\n%s", code, errOut, out)
	}
	if r := record(t, "alpha"); !slices.Contains(r.Agents, "claude") || r.Results["claude"].Installed {
		t.Errorf("alpha record = %+v, want claude intended and not installed", r)
	}
	if r := record(t, "beta"); slices.Contains(r.Agents, "claude") {
		t.Errorf("beta record = %+v, want no claude", r)
	}

	os.Chmod(folder, 0o755)
	code, out, errOut = runCmd(t, "sync")
	if code != 0 {
		t.Fatalf("sync: exit code = %d, stderr = %q, output:\n%s", code, errOut, out)
	}
	if !exists(filepath.Join(folder, "alpha", "SKILL.md")) || exists(filepath.Join(folder, "beta")) {
		t.Errorf("after sync, alpha in Claude Code = %v, beta = %v, want only alpha", exists(filepath.Join(folder, "alpha")), exists(filepath.Join(folder, "beta")))
	}
	if r := record(t, "alpha"); !r.Results["claude"].Installed || len(r.Owned) != 2 {
		t.Errorf("alpha record after sync = %+v", r)
	}
}

func TestAddAgentNoneOrCancel(t *testing.T) {
	home := newHome(t)
	fakeAgents(t, "codex", "claude")
	fakeConfirm(t, true)
	// Claude Code was chosen once and removed later.
	saveAgents(t, "codex", "claude")
	if code, _, errOut := runAddCmd(t, skillDir(t, "demo")); code != 0 {
		t.Fatalf("add: exit code = %d, stderr = %q", code, errOut)
	}
	claude := filepath.Join(home, ".claude", "skills", "demo")
	os.RemoveAll(claude)
	saveAgents(t, "codex")
	addAgents(t, "codex", "claude")

	fakeShare(t, "")
	code, out, _ := runCmd(t, "agents")
	if code != 0 || !strings.Contains(out, "Canceled. Your saved skills did not change.") {
		t.Errorf("cancel: exit code = %d, output:\n%s", code, out)
	}
	if r := record(t, "demo"); !slices.Contains(r.Agents, "claude") {
		t.Errorf("cancel changed the record: %+v", r)
	}

	saveAgents(t, "codex")
	fakeShare(t, shareNone)
	code, out, _ = runCmd(t, "agents")
	if code != 0 || !strings.Contains(out, "Saved. Skillparcel gives Claude Code none of your saved skills.") {
		t.Errorf("none: exit code = %d, output:\n%s", code, out)
	}
	if r := record(t, "demo"); slices.Contains(r.Agents, "claude") {
		t.Errorf("record still lists Claude Code: %+v", r)
	}
	code, out, _ = runCmd(t, "sync")
	if code != 0 || !strings.Contains(out, "Nothing to repair.") || exists(claude) {
		t.Errorf("sync: exit code = %d, output:\n%s", code, out)
	}

	// Without saved skills, no question appears.
	newHome(t)
	saveAgents(t, "codex")
	asked := fakeShare(t, shareAll)
	if code, _, errOut := runCmd(t, "agents"); code != 0 || *asked != 0 {
		t.Errorf("no records: exit code = %d, asked %d times, stderr = %q", code, *asked, errOut)
	}
}

func TestParseSource(t *testing.T) {
	tests := []struct {
		source, repo, path string
		ok                 bool
	}{
		{"https://github.com/o/r", "o/r", ".", true},
		{"https://github.com/o/r/tree/HEAD/skills/a%20b", "o/r", "skills/a b", true},
		{"https://github.com/o/r/blob/HEAD/x", "", "", false},
		{"https://github.com/o", "", "", false},
		{"/home/me/skills/demo", "", "", false},
	}
	for _, tt := range tests {
		repo, path, ok := parseSource(tt.source)
		want := github.Repo{}
		if tt.ok {
			want, _ = github.Parse(tt.repo)
		}
		if repo != want || path != tt.path || ok != tt.ok {
			t.Errorf("parseSource(%q) = %v, %q, %v", tt.source, repo, path, ok)
		}
	}
}

// Two skills from one commit, one at the top folder, repair after cache
// loss.
func TestSyncGitHubTopFolder(t *testing.T) {
	home := newHome(t)
	fakeAgents(t, "codex", "claude")
	saveAgents(t, "codex", "claude")
	head := sha1
	fetched := fakeGitHub(t, &head, map[string][]byte{sha1: repoZip(t, "1", map[string]string{
		"SKILL.md":             skillMD("top", "v1"),
		"skills/beta/SKILL.md": skillMD("beta", "v1"),
	})})
	fakeImports(t, pickNames("top", "beta"))
	fakeConfirm(t, true)
	if code, out, errOut := runCmd(t, "add", "o/r"); code != 0 {
		t.Fatalf("add: exit code = %d, stderr = %q, output:\n%s", code, errOut, out)
	}
	claude := filepath.Join(home, ".claude", "skills")
	os.RemoveAll(claude)
	os.RemoveAll(filepath.Join(home, ".cache"))

	code, out, errOut := runCmd(t, "sync")
	if code != 0 || !exists(filepath.Join(claude, "top", "SKILL.md")) || !exists(filepath.Join(claude, "beta", "SKILL.md")) {
		t.Errorf("sync: exit code = %d, stderr = %q, output:\n%s", code, errOut, out)
	}
	if len(*fetched) != 2 {
		t.Errorf("downloads = %v, want one for add and one for sync", *fetched)
	}
}

// A new agent that already reads a copy gets a result, not a repair.
func TestAddAgentReadsSharedCopy(t *testing.T) {
	home := newHome(t)
	fakeAgents(t, "codex", "pi")
	saveAgents(t, "codex")
	fakeConfirm(t, true)
	if code, _, errOut := runAddCmd(t, skillDir(t, "demo")); code != 0 {
		t.Fatalf("add: exit code = %d, stderr = %q", code, errOut)
	}
	addAgents(t, "codex", "pi")
	fakeShare(t, shareAll)

	code, out, errOut := runCmd(t, "agents")
	if code != 0 || !strings.Contains(out, "Nothing to repair.") {
		t.Errorf("agents: exit code = %d, stderr = %q, output:\n%s", code, errOut, out)
	}
	want := filepath.Join(home, ".agents", "skills", "demo")
	if res := record(t, "demo").Results["pi"]; !res.Installed || res.Path != want {
		t.Errorf("pi result = %+v, want installed in %s", res, want)
	}
}

// saveRecords replaces the install records.
func saveRecords(t *testing.T, records ...store.SkillRecord) {
	t.Helper()
	path, err := store.StatePath()
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SaveState(path, store.State{Skills: records}); err != nil {
		t.Fatal(err)
	}
}

func TestSyncTwoSavedVersions(t *testing.T) {
	newHome(t)
	fakeAgents(t, "codex", "claude", "pi")
	saveAgents(t, "codex", "claude")
	fakeConfirm(t, true)
	one, two := skillDir(t, "demo"), skillDir(t, "demo")
	writeFile(t, filepath.Join(two, "notes.md"), "version two")
	a, err := skills.Read(one)
	if err != nil {
		t.Fatal(err)
	}
	b, err := skills.Read(two)
	if err != nil {
		t.Fatal(err)
	}

	// The same files from two sources need one repair. A missing first
	// source does not stop it.
	saveRecords(t,
		store.SkillRecord{Name: "demo", Source: "/gone", Hash: a.Hash, Agents: []string{"codex"}},
		store.SkillRecord{Name: "demo", Source: one, Hash: a.Hash, Agents: []string{"codex"}})
	code, out, errOut := runCmd(t, "sync")
	if code != 0 || strings.Count(out, "Installed for Codex") != 1 || strings.Contains(out, "Cannot repair") {
		t.Errorf("same files: exit code = %d, stderr = %q, output:\n%s", code, errOut, out)
	}
	addAgents(t, "codex", "claude", "pi")
	fakeShare(t, shareAll)
	if code, out, errOut := runCmd(t, "agents"); code != 0 || strings.Contains(out, "two versions") {
		t.Errorf("all with the same files: exit code = %d, stderr = %q, output:\n%s", code, errOut, out)
	}

	// Two versions for one agent are reported.
	newHome(t)
	saveAgents(t, "codex", "claude")
	saveRecords(t,
		store.SkillRecord{Name: "demo", Source: one, Hash: a.Hash, Agents: []string{"codex"}},
		store.SkillRecord{Name: "demo", Source: two, Hash: b.Hash, Agents: []string{"codex", "claude"}})
	code, out, _ = runCmd(t, "sync")
	if want := "Cannot repair demo for Codex: Skillparcel saved two versions."; code != 1 || !strings.Contains(out, want) || !strings.Contains(out, "Installed for Claude Code") {
		t.Errorf("two versions: exit code = %d, want 1 and %q in:\n%s", code, want, out)
	}

	// "All saved skills" asks for one version of each skill.
	addAgents(t, "codex", "claude", "pi")
	fakeShare(t, shareAll)
	fakeImports(t, func(options []skillOption) []string { return []string{options[1].ID} })
	code, out, errOut = runCmd(t, "agents")
	if !strings.Contains(out, "You saved two versions of demo.") {
		t.Errorf("all: exit code = %d, stderr = %q, output:\n%s", code, errOut, out)
	}
	state, _ := loadState(t)
	if slices.Contains(state.Skills[0].Agents, "pi") || !slices.Contains(state.Skills[1].Agents, "pi") {
		t.Errorf("records = %+v, want pi only on the second version", state.Skills)
	}
}

func TestParseSourceRejectsEscape(t *testing.T) {
	for _, source := range []string{
		"https://github.com/o/r/tree/HEAD/..",
		"https://github.com/o/r/tree/HEAD/a/%2E%2E/b",
		"https://github.com/o/r/tree/HEAD/a//b",
		"https://github.com/o/r/tree/HEAD/%2Fetc",
	} {
		if _, _, ok := parseSource(source); ok {
			t.Errorf("parseSource(%q) accepted the path", source)
		}
	}
	r := store.SkillRecord{Name: "demo", Source: "https://github.com/o/r", Hash: "x", Revision: "abc"}
	if _, err := approved(t.Context(), io.Discard, r, "", t.TempDir(), map[string]string{}); err == nil || !strings.Contains(err.Error(), "no valid commit") {
		t.Errorf("short commit: err = %v", err)
	}
	r.Name = "../demo"
	if _, err := approved(t.Context(), io.Discard, r, "", t.TempDir(), map[string]string{}); err == nil || !strings.Contains(err.Error(), "no valid name") {
		t.Errorf("bad name: err = %v", err)
	}
}

func TestSyncDeclined(t *testing.T) {
	home := newHome(t)
	fakeAgents(t, "codex", "claude")
	saveAgents(t, "codex", "claude")
	fakeConfirm(t, true)
	if code, _, errOut := runAddCmd(t, skillDir(t, "demo")); code != 0 {
		t.Fatalf("add: exit code = %d, stderr = %q", code, errOut)
	}
	claude := filepath.Join(home, ".claude", "skills", "demo")
	os.RemoveAll(claude)
	fakeConfirm(t, false)
	code, out, _ := runCmd(t, "sync")
	if code != 0 || !strings.Contains(out, "Canceled. Nothing was repaired.") || exists(claude) {
		t.Errorf("exit code = %d, output:\n%s", code, out)
	}
}

// A failed download does not block the next repository.
func TestSyncAfterFailedDownload(t *testing.T) {
	home := newHome(t)
	fakeAgents(t, "codex")
	saveAgents(t, "codex")
	fakeConfirm(t, true)
	head := sha2
	fakeGitHub(t, &head, map[string][]byte{
		sha1: badZip(t),
		sha2: repoZip(t, "2", map[string]string{"skills/beta/SKILL.md": skillMD("beta", "v2")}),
	})
	dir := filepath.Join(t.TempDir(), "beta")
	writeFile(t, filepath.Join(dir, "SKILL.md"), skillMD("beta", "v2"))
	beta, err := skills.Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	saveRecords(t,
		store.SkillRecord{Name: "alpha", Source: "https://github.com/o/r/tree/HEAD/skills/alpha", Hash: beta.Hash, Revision: sha1, Agents: []string{"codex"}},
		store.SkillRecord{Name: "beta", Source: "https://github.com/o/r/tree/HEAD/skills/beta", Hash: beta.Hash, Revision: sha2, Agents: []string{"codex"}})

	code, out, errOut := runCmd(t, "sync")
	if code != 1 || !strings.Contains(out, "Cannot repair alpha for Codex") || !exists(filepath.Join(home, ".agents", "skills", "beta", "SKILL.md")) {
		t.Errorf("exit code = %d, stderr = %q, output:\n%s", code, errOut, out)
	}
}

// badZip returns an archive that fails after its folder is made: its
// entries have two top folders.
func badZip(t *testing.T) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, name := range []string{"a/x.md", "b/y.md"} {
		if _, err := zw.Create(name); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

package cli

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/zaki2993/skillparcel/internal/catalog"
	"github.com/zaki2993/skillparcel/internal/github"
	"github.com/zaki2993/skillparcel/internal/skills"
)

// hashOf returns the hash that skills.Read gives the skill with files.
func hashOf(t *testing.T, name string, files map[string]string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), name)
	for p, data := range files {
		writeFile(t, filepath.Join(dir, filepath.FromSlash(p)), data)
	}
	skill, err := skills.Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	return skill.Hash
}

func fakeCatalog(t *testing.T, entries ...catalog.Entry) {
	t.Helper()
	old := loadCatalog
	t.Cleanup(func() { loadCatalog = old })
	loadCatalog = func() (catalog.Catalog, error) { return catalog.Catalog{Skills: entries}, nil }
}

func fakeCategory(t *testing.T, choice string) {
	t.Helper()
	old := chooseCategory
	t.Cleanup(func() { chooseCategory = old })
	chooseCategory = func([]string) (string, bool, error) { return choice, choice != "", nil }
}

// pickEntries selects the catalog options for the skills in names.
func pickEntries(names ...string) func([]skillOption) []string {
	return func(options []skillOption) []string {
		var ids []string
		for _, o := range options {
			name, _, _ := strings.Cut(o.Label, "  ")
			if slices.Contains(names, name) {
				ids = append(ids, o.ID)
			}
		}
		return ids
	}
}

// testEntry is a reviewed skill of the repository o/r at sha1.
func testEntry(name, category, hash string) catalog.Entry {
	return catalog.Entry{
		Name: name, Category: category, Purpose: "Helps with " + name + ".",
		Repo: "o/r", Path: "skills/" + name, Commit: sha1, Hash: hash, License: "MIT",
		Stars: 1234, StarsDate: "2026-12-16", Reviewed: "2026-12-16", Why: "It fits.",
	}
}

// The real catalog can be browsed without a terminal and without the network.
func TestBrowseOffline(t *testing.T) {
	home := newHome(t)
	github.BaseURL = "http://127.0.0.1:1" // Any request fails.
	t.Cleanup(func() { github.BaseURL = "https://api.github.com" })
	putSkill(t, filepath.Join(home, ".claude", "skills"), "frontend-design", "")

	code, out, errOut := runCmd(t, "add")
	if code != 0 || errOut != "" {
		t.Fatalf("exit code = %d, stderr = %q", code, errOut)
	}
	for _, want := range []string{
		"Frontend\n",
		"Databases\n",
		"  frontend-design  (a skill with this name is in ~/.claude/skills)\n",
		"    Source:    https://github.com/anthropics/skills/tree/c82f95bc9d46711013adb11f692bcd915f559ce0/skills/frontend-design\n",
		"    License:   Apache-2.0\n",
		"    Stars:     208,569 on 2026-12-16\n",
		"    Reviewed:  2026-12-16, commit c82f95bc9d46\n",
		"  supabase-postgres-best-practices\n",
		"Run 'skillparcel add' in a terminal to install a skill.",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

// The phase example: the reviewed commit installs, although HEAD moved to a
// new commit. A second install works from the cache without GitHub.
func TestBrowseInstallsReviewedCommit(t *testing.T) {
	home := newHome(t)
	fakeAgents(t, "codex", "claude")
	saveAgents(t, "codex", "claude")
	v1 := map[string]string{"skills/alpha/SKILL.md": skillMD("alpha", "v1"), "skills/beta/SKILL.md": skillMD("beta", "v1")}
	v2 := map[string]string{"skills/alpha/SKILL.md": skillMD("alpha", "v2"), "skills/beta/SKILL.md": skillMD("beta", "v2")}
	head := sha2 // The repository moved on after the review.
	fetched := fakeGitHub(t, &head, map[string][]byte{sha1: repoZip(t, "1", v1), sha2: repoZip(t, "2", v2)})
	alpha := testEntry("alpha", "Frontend", hashOf(t, "alpha", map[string]string{"SKILL.md": skillMD("alpha", "v1")}))
	beta := testEntry("beta", "Frontend", hashOf(t, "beta", map[string]string{"SKILL.md": skillMD("beta", "v1")}))
	fakeCatalog(t, alpha, beta, testEntry("gamma", "Databases", strings.Repeat("0", 64)))
	fakeCategory(t, "Frontend")
	fakeImports(t, pickEntries("alpha", "beta"))
	asked := fakeConfirm(t, true)

	code, out, errOut := runCmd(t, "add")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr = %q, output:\n%s", code, errOut, out)
	}
	if strings.Contains(out, "gamma") {
		t.Errorf("the output shows a skill of another category:\n%s", out)
	}
	for _, want := range []string{
		"Reading o/r at commit 111111111111 from GitHub...\n",
		"Source:       https://github.com/o/r/tree/HEAD/skills/alpha\nCommit:       " + sha1 + "\n",
		"Added beta to Skillparcel's records.",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if *asked != 1 || len(*fetched) != 1 || (*fetched)[0] != sha1 {
		t.Errorf("questions = %d, archive downloads = %v, want 1 and only %s", *asked, *fetched, sha1)
	}
	for _, n := range []string{"alpha", "beta"} {
		for _, folder := range []string{filepath.Join(home, ".agents", "skills"), filepath.Join(home, ".claude", "skills")} {
			if data, err := os.ReadFile(filepath.Join(folder, n, "SKILL.md")); string(data) != skillMD(n, "v1") {
				t.Errorf("%s in %s = %q, %v, want the reviewed version", n, folder, data, err)
			}
		}
		if !exists(filepath.Join(home, ".cache", "skillparcel", map[string]string{"alpha": alpha.Hash, "beta": beta.Hash}[n], n, "SKILL.md")) {
			t.Errorf("%s is not in the cache", n)
		}
	}
	state, _ := loadState(t)
	if len(state.Skills) != 2 || state.Skills[0].Source != "https://github.com/o/r/tree/HEAD/skills/alpha" || state.Skills[0].Revision != sha1 {
		t.Errorf("records = %+v", state.Skills)
	}

	// The list marks the installed skills.
	interactive = func() bool { return false }
	if _, out, _ := runCmd(t, "add"); !strings.Contains(out, "  alpha  (installed)\n") {
		t.Errorf("the list does not mark alpha as installed:\n%s", out)
	}
	interactive = func() bool { return true }

	// Without GitHub, a new agent folder gets the cached copy.
	github.BaseURL = "http://127.0.0.1:1"
	if err := os.RemoveAll(filepath.Join(home, ".claude", "skills", "alpha")); err != nil {
		t.Fatal(err)
	}
	fakeImports(t, pickEntries("alpha"))
	code, out, errOut = runCmd(t, "add")
	if code != 0 || !strings.Contains(out, "Using the cached copy of alpha.") {
		t.Fatalf("cached install: exit code = %d, stderr = %q, output:\n%s", code, errOut, out)
	}
	if data, _ := os.ReadFile(filepath.Join(home, ".claude", "skills", "alpha", "SKILL.md")); string(data) != skillMD("alpha", "v1") {
		t.Errorf("cached install wrote %q", data)
	}
}

// Files that differ from the review never install, and a changed cache is
// not used.
func TestBrowseRefusesOtherFiles(t *testing.T) {
	home := newHome(t)
	fakeAgents(t, "codex")
	saveAgents(t, "codex")
	head := sha1
	files := map[string]string{"skills/alpha/SKILL.md": skillMD("alpha", "v1")}
	fakeGitHub(t, &head, map[string][]byte{sha1: repoZip(t, "1", files)})
	good := hashOf(t, "alpha", map[string]string{"SKILL.md": skillMD("alpha", "v1")})
	fakeCatalog(t, testEntry("alpha", "Frontend", strings.Repeat("0", 64)))
	fakeCategory(t, "Frontend")
	fakeImports(t, pickEntries("alpha"))
	asked := fakeConfirm(t, true)

	code, _, errOut := runCmd(t, "add")
	if code != 1 || !strings.Contains(errOut, "cannot get alpha: the files at commit 111111111111 differ from the reviewed files. Nothing was installed.") {
		t.Errorf("exit code = %d, stderr = %q", code, errOut)
	}
	if *asked != 0 || exists(filepath.Join(home, ".agents", "skills", "alpha")) || exists(filepath.Join(home, ".cache", "skillparcel")) {
		t.Error("the changed files were offered, installed, or cached")
	}

	// A changed copy in the cache is replaced by the reviewed files.
	fakeCatalog(t, testEntry("alpha", "Frontend", good))
	writeFile(t, filepath.Join(home, ".cache", "skillparcel", good, "alpha", "SKILL.md"), skillMD("alpha", "changed"))
	code, out, errOut := runCmd(t, "add")
	if code != 0 || strings.Contains(out, "Using the cached copy") {
		t.Fatalf("exit code = %d, stderr = %q, output:\n%s", code, errOut, out)
	}
	for _, path := range []string{filepath.Join(home, ".agents", "skills", "alpha", "SKILL.md"), filepath.Join(home, ".cache", "skillparcel", good, "alpha", "SKILL.md")} {
		if data, _ := os.ReadFile(path); string(data) != skillMD("alpha", "v1") {
			t.Errorf("%s = %q, want the reviewed version", path, data)
		}
	}
}

// A repository listing labels a catalog skill with other files as unreviewed.
func TestAddRepoLabelsUnreviewed(t *testing.T) {
	newHome(t)
	fakeAgents(t, "codex")
	saveAgents(t, "codex")
	head := sha2
	fakeGitHub(t, &head, map[string][]byte{sha2: repoZip(t, "2", map[string]string{
		"skills/alpha/SKILL.md": skillMD("alpha", "v2"),
		"skills/beta/SKILL.md":  skillMD("beta", "v1"),
		"skills/other/SKILL.md": skillMD("other", "v1"),
	})})
	fakeCatalog(t,
		testEntry("alpha", "Frontend", hashOf(t, "alpha", map[string]string{"SKILL.md": skillMD("alpha", "v1")})),
		testEntry("beta", "Frontend", hashOf(t, "beta", map[string]string{"SKILL.md": skillMD("beta", "v1")})),
	)

	_, out, _ := runCmd(t, "add", "o/r")
	for _, want := range []string{
		"  alpha  skills/alpha  unreviewed version\n",
		"  beta   skills/beta   reviewed\n",
		"  other  skills/other\n",
		"Run 'skillparcel add' to install the reviewed version.",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

// The main menu opens the catalog.
func TestMenuBrowse(t *testing.T) {
	newHome(t)
	fakeAgents(t, "codex")
	saveAgents(t, "codex")
	calls := 0
	fakeTerminal(t, nil, func([]string) (string, bool, error) {
		calls++
		if calls == 1 {
			return menuBrowse, true, nil
		}
		return menuQuit, true, nil
	})
	fakeCategory(t, "")
	code, out, _ := runCmd(t)
	if code != 0 || calls != 2 || !strings.Contains(out, "Canceled. Nothing was installed.") {
		t.Errorf("exit code = %d, menu calls = %d, output:\n%s", code, calls, out)
	}
}

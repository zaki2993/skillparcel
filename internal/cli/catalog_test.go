package cli

import (
	"archive/zip"
	"bytes"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/zaki2993/skillparcel/internal/catalog"
	"github.com/zaki2993/skillparcel/internal/github"
	"github.com/zaki2993/skillparcel/internal/skills"
	"github.com/zaki2993/skillparcel/internal/store"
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

// cacheDir returns the test cache folder. Its place depends on the OS.
func cacheDir(t *testing.T) string {
	t.Helper()
	dir, err := store.CacheDir()
	if err != nil {
		t.Fatal(err)
	}
	return dir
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
	chooseCategory = func(string, []string) (string, bool, error) { return choice, choice != "", nil }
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
	cat, err := catalog.Load()
	if err != nil {
		t.Fatal(err)
	}
	first := cat.Skills[0] // The weekly job changes the star counts.

	code, out, errOut := runCmd(t, "add")
	if code != 0 || errOut != "" {
		t.Fatalf("exit code = %d, stderr = %q", code, errOut)
	}
	for _, want := range []string{
		"Frontend\n",
		"Backend\n",
		"  frontend-design  (a skill with this name is in ~/.claude/skills)\n",
		"    Source:    https://github.com/anthropics/skills/tree/c82f95bc9d46711013adb11f692bcd915f559ce0/skills/frontend-design\n",
		"    License:   Apache-2.0\n",
		"    Stars:     " + thousands(first.Stars) + " on " + first.StarsDate + "\n",
		"    Reviewed:  2026-12-16, commit c82f95bc9d46\n",
		"  supabase-postgres-best-practices\n",
		"Run 'skillparcel add' in a terminal to install a skill, or 'skillparcel add <task words>' to search.",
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
	fakeCatalog(t, alpha, beta, testEntry("gamma", "Backend", strings.Repeat("0", 64)))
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
		if !exists(filepath.Join(cacheDir(t), map[string]string{"alpha": alpha.Hash, "beta": beta.Hash}[n], n, "SKILL.md")) {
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
	if code != 1 || !strings.Contains(errOut, "cannot get alpha: the files at commit 111111111111 differ from the approved files. Nothing was installed.") {
		t.Errorf("exit code = %d, stderr = %q", code, errOut)
	}
	if *asked != 0 || exists(filepath.Join(home, ".agents", "skills", "alpha")) || exists(cacheDir(t)) {
		t.Error("the changed files were offered, installed, or cached")
	}

	// A changed copy in the cache is replaced by the reviewed files.
	fakeCatalog(t, testEntry("alpha", "Frontend", good))
	writeFile(t, filepath.Join(cacheDir(t), good, "alpha", "SKILL.md"), skillMD("alpha", "changed"))
	code, out, errOut := runCmd(t, "add")
	if code != 0 || strings.Contains(out, "Using the cached copy") {
		t.Fatalf("exit code = %d, stderr = %q, output:\n%s", code, errOut, out)
	}
	for _, path := range []string{filepath.Join(home, ".agents", "skills", "alpha", "SKILL.md"), filepath.Join(cacheDir(t), good, "alpha", "SKILL.md")} {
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

// A canceled install writes nothing, not even to the cache.
func TestBrowseCancelWritesNothing(t *testing.T) {
	home := newHome(t)
	fakeAgents(t, "codex")
	saveAgents(t, "codex")
	head := sha1
	fakeGitHub(t, &head, map[string][]byte{sha1: repoZip(t, "1", map[string]string{"skills/alpha/SKILL.md": skillMD("alpha", "v1")})})
	fakeCatalog(t, testEntry("alpha", "Frontend", hashOf(t, "alpha", map[string]string{"SKILL.md": skillMD("alpha", "v1")})))
	fakeCategory(t, "Frontend")
	fakeImports(t, pickEntries("alpha"))
	fakeConfirm(t, false)

	code, out, errOut := runCmd(t, "add")
	if code != 0 || !strings.Contains(out, "Canceled. Nothing was installed.") {
		t.Fatalf("exit code = %d, stderr = %q, output:\n%s", code, errOut, out)
	}
	if exists(cacheDir(t)) || exists(filepath.Join(home, ".agents", "skills", "alpha")) {
		t.Error("a canceled install wrote files")
	}
	// The same holds when the records already have the skill.
	fakeConfirm(t, true)
	if code, out, errOut := runCmd(t, "add", "o/r"); code != 0 {
		t.Fatalf("add o/r: exit code = %d, stderr = %q, output:\n%s", code, errOut, out)
	}
	fakeConfirm(t, false)
	runCmd(t, "add")
	if exists(cacheDir(t)) {
		t.Error("a canceled install wrote to the cache")
	}
}

// A link in the archive cannot make Skillparcel move a folder of the user.
func TestBrowseRefusesArchiveLinks(t *testing.T) {
	home := newHome(t)
	fakeAgents(t, "codex")
	saveAgents(t, "codex")
	outside := filepath.Join(home, "outside")
	writeFile(t, filepath.Join(outside, "alpha", "SKILL.md"), skillMD("alpha", "v1"))
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	fh := &zip.FileHeader{Name: "o-r-1/skills"}
	fh.SetMode(fs.ModeSymlink | 0o777)
	w, err := zw.CreateHeader(fh)
	if err != nil {
		t.Fatal(err)
	}
	w.Write([]byte(outside))
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	head := sha1
	fakeGitHub(t, &head, map[string][]byte{sha1: buf.Bytes()})
	fakeCatalog(t, testEntry("alpha", "Frontend", hashOf(t, "alpha", map[string]string{"SKILL.md": skillMD("alpha", "v1")})))
	fakeCategory(t, "Frontend")
	fakeImports(t, pickEntries("alpha"))
	asked := fakeConfirm(t, true)

	code, _, errOut := runCmd(t, "add")
	if code != 1 || !strings.Contains(errOut, "commit 111111111111 has no folder skills/alpha") {
		t.Errorf("exit code = %d, stderr = %q", code, errOut)
	}
	if *asked != 0 || !exists(filepath.Join(outside, "alpha", "SKILL.md")) {
		t.Error("the folder behind the link was moved, or the install went on")
	}
}

// A record whose copy is gone does not count as installed.
func TestBrowseMarksMissingCopies(t *testing.T) {
	home := newHome(t)
	fakeAgents(t, "codex")
	saveAgents(t, "codex")
	head := sha1
	fakeGitHub(t, &head, map[string][]byte{sha1: repoZip(t, "1", map[string]string{"skills/alpha/SKILL.md": skillMD("alpha", "v1")})})
	fakeCatalog(t, testEntry("alpha", "Frontend", hashOf(t, "alpha", map[string]string{"SKILL.md": skillMD("alpha", "v1")})))
	fakeCategory(t, "Frontend")
	fakeImports(t, pickEntries("alpha"))
	fakeConfirm(t, true)
	if code, out, errOut := runCmd(t, "add"); code != 0 {
		t.Fatalf("exit code = %d, stderr = %q, output:\n%s", code, errOut, out)
	}

	old := interactive
	t.Cleanup(func() { interactive = old })
	interactive = func() bool { return false }
	if _, out, _ := runCmd(t, "add"); !strings.Contains(out, "  alpha  (installed)\n") {
		t.Errorf("alpha is not marked as installed:\n%s", out)
	}
	copy := filepath.Join(home, ".agents", "skills", "alpha")
	writeFile(t, filepath.Join(copy, "SKILL.md"), skillMD("alpha", "edited"))
	if _, out, _ := runCmd(t, "add"); !strings.Contains(out, "  alpha  (a skill with this name is in ~/.agents/skills)\n") {
		t.Errorf("an edited copy is marked as installed:\n%s", out)
	}
	if err := os.RemoveAll(copy); err != nil {
		t.Fatal(err)
	}
	if _, out, _ := runCmd(t, "add"); !strings.Contains(out, "  alpha\n") {
		t.Errorf("alpha is still marked after its copy was removed:\n%s", out)
	}
}

// A task search lists the fitting skills of the real catalog without a
// terminal, and says clearly when no skill fits.
func TestSearchOffline(t *testing.T) {
	newHome(t)
	old := interactive
	t.Cleanup(func() { interactive = old })
	interactive = func() bool { return false }

	code, out, errOut := runCmd(t, "add", "speed", "up", "Postgres", "queries")
	if code != 0 || errOut != "" {
		t.Fatalf("exit code = %d, stderr = %q", code, errOut)
	}
	for _, want := range []string{
		"Skills for \"speed up Postgres queries\"\n",
		"  postgres-best-practices\n",
		"  supabase-postgres-best-practices\n",
		"Run this command in a terminal to install a skill.",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "frontend-design") || strings.Contains(out, "mongodb") {
		t.Errorf("the results show a skill that does not fit:\n%s", out)
	}

	// The example of the command table.
	code, out, _ = runCmd(t, "add", "react", "forms")
	if r, c := strings.Index(out, "  vercel-react-best-practices\n"), strings.Index(out, "  vercel-composition-patterns\n"); code != 0 || r < 0 || c < r {
		t.Errorf("react forms: exit code = %d, output:\n%s", code, out)
	}

	code, out, _ = runCmd(t, "add", "bake", "sourdough", "bread")
	if code != 1 || !strings.Contains(out, `No reviewed skill fits "bake sourdough bread".`) ||
		!strings.Contains(out, "'skillparcel add owner/repo'") {
		t.Errorf("unrelated query: exit code = %d, output:\n%s", code, out)
	}
}

// --sort stars puts the skills of the most starred repositories first.
func TestSearchSortsByStars(t *testing.T) {
	newHome(t)
	old := interactive
	t.Cleanup(func() { interactive = old })
	interactive = func() bool { return false }
	few, many := testEntry("few", "Backend", ""), testEntry("many", "Backend", "")
	few.Tags, few.Task = []string{"postgres"}, "Tune Postgres queries."
	many.Tags, many.Stars = []string{"postgres"}, 99999
	fakeCatalog(t, few, many)

	code, out, _ := runCmd(t, "add", "postgres", "queries")
	if f, m := strings.Index(out, "  few\n"), strings.Index(out, "  many\n"); code != 0 || f < 0 || m < 0 || f > m {
		t.Errorf("the best fit is not first: exit code = %d, output:\n%s", code, out)
	}
	code, out, _ = runCmd(t, "add", "--sort", "stars", "postgres", "queries")
	if f, m := strings.Index(out, "  few\n"), strings.Index(out, "  many\n"); code != 0 || f < 0 || m < 0 || m > f {
		t.Errorf("the most starred skill is not first: exit code = %d, output:\n%s", code, out)
	}
}

// In a terminal, the user installs a skill from the search results.
func TestSearchInstalls(t *testing.T) {
	home := newHome(t)
	fakeAgents(t, "codex")
	saveAgents(t, "codex")
	files := map[string]string{"skills/alpha/SKILL.md": skillMD("alpha", "v1"), "skills/beta/SKILL.md": skillMD("beta", "v1")}
	head := sha1
	fakeGitHub(t, &head, map[string][]byte{sha1: repoZip(t, "1", files)})
	alpha := testEntry("alpha", "Backend", hashOf(t, "alpha", map[string]string{"SKILL.md": skillMD("alpha", "v1")}))
	beta := testEntry("beta", "Frontend", hashOf(t, "beta", map[string]string{"SKILL.md": skillMD("beta", "v1")}))
	alpha.Tags, beta.Tags = []string{"postgres"}, []string{"react"}
	fakeCatalog(t, alpha, beta)
	fakeImports(t, pickEntries("alpha"))
	fakeConfirm(t, true)

	code, out, errOut := runCmd(t, "add", "postgres")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr = %q, output:\n%s", code, errOut, out)
	}
	if strings.Contains(out, "beta") {
		t.Errorf("the results show a skill that does not fit:\n%s", out)
	}
	if data, _ := os.ReadFile(filepath.Join(home, ".agents", "skills", "alpha", "SKILL.md")); string(data) != skillMD("alpha", "v1") {
		t.Errorf("alpha = %q, want the reviewed version", data)
	}
	if !exists(filepath.Join(cacheDir(t), alpha.Hash, "alpha", "SKILL.md")) {
		t.Error("alpha is not in the cache")
	}
}

// In a terminal, a search without results offers the categories.
func TestSearchWithoutFitOffersCategories(t *testing.T) {
	newHome(t)
	saveAgents(t, "codex")
	fakeCatalog(t, testEntry("alpha", "Backend", ""))
	var shown []string
	oldInteractive, oldCategory := interactive, chooseCategory
	t.Cleanup(func() { interactive, chooseCategory = oldInteractive, oldCategory })
	interactive = func() bool { return true }
	chooseCategory = func(_ string, list []string) (string, bool, error) { shown = list; return "", false, nil }

	code, out, _ := runCmd(t, "add", "bake", "bread")
	if code != 0 || !strings.Contains(out, `No reviewed skill fits "bake bread".`) || !slices.Equal(shown, []string{"Backend", searchChoice}) {
		t.Errorf("exit code = %d, categories = %v, output:\n%s", code, shown, out)
	}
}

// Without saved agents, a search without results in a terminal gives the
// hint and opens no menu.
func TestSearchWithoutFitNeedsAgents(t *testing.T) {
	newHome(t)
	fakeCatalog(t, testEntry("alpha", "Backend", ""))
	asked := 0
	oldInteractive, oldCategory := interactive, chooseCategory
	t.Cleanup(func() { interactive, chooseCategory = oldInteractive, oldCategory })
	interactive = func() bool { return true }
	chooseCategory = func(string, []string) (string, bool, error) { asked++; return "", false, nil }

	code, out, _ := runCmd(t, "add", "bake", "bread")
	if code != 1 || asked != 0 || !strings.Contains(out, "'skillparcel add owner/repo'") {
		t.Errorf("exit code = %d, menus = %d, output:\n%s", code, asked, out)
	}
}

// The category list also offers a search by task.
func TestBrowseSearchesByTask(t *testing.T) {
	newHome(t)
	saveAgents(t, "codex")
	alpha, beta := testEntry("alpha", "Backend", ""), testEntry("beta", "Frontend", "")
	alpha.Tags = []string{"postgres"}
	fakeCatalog(t, alpha, beta)
	fakeCategory(t, searchChoice)
	oldAsk := askTask
	t.Cleanup(func() { askTask = oldAsk })
	askTask = func() (string, bool, error) { return "postgres", true, nil }
	var offered []string
	fakeImports(t, func(options []skillOption) []string {
		for _, o := range options {
			name, _, _ := strings.Cut(o.Label, "  ")
			offered = append(offered, name)
		}
		return nil // Cancel.
	})
	oldInteractive := interactive
	t.Cleanup(func() { interactive = oldInteractive })
	interactive = func() bool { return true }

	code, out, _ := runCmd(t, "add")
	if code != 0 || !slices.Equal(offered, []string{"alpha"}) {
		t.Errorf("exit code = %d, offered %v, output:\n%s", code, offered, out)
	}
}

// The first use guides the user through three numbered steps, and the skill
// list shows the facts of each skill.
func TestFirstUseGuide(t *testing.T) {
	newHome(t)
	fakeAgents(t, "codex")
	fakeCatalog(t, testEntry("alpha", "Frontend", ""), testEntry("beta", "Backend", ""))
	var titles []string
	fakeTerminal(t,
		func([]agentOption) ([]string, bool, error) { return []string{"codex"}, true, nil },
		func([]string) (string, bool, error) { return menuQuit, true, nil })
	oldAgents := chooseAgents
	chooseAgents = func(title string, options []agentOption) ([]string, bool, error) {
		titles = append(titles, title)
		return oldAgents(title, options)
	}
	var categories []string
	chooseCategory = func(title string, list []string) (string, bool, error) {
		titles = append(titles, title)
		categories = list
		return allChoice, true, nil
	}
	var offered []skillOption
	old := chooseList
	t.Cleanup(func() { chooseList = old })
	chooseList = func(title string, options []skillOption, _ func([]string) error) ([]string, bool, error) {
		titles = append(titles, title)
		offered = options
		return nil, false, nil
	}

	code, out, errOut := runCmd(t)
	if code != 0 {
		t.Fatalf("exit code = %d, stderr = %q", code, errOut)
	}
	want := []string{"Step 1 of 3 · Choose your agents", "Step 2 of 3 · What do you build?", "Step 3 of 3 · Pick the skills to install."}
	if !slices.Equal(titles, want) {
		t.Errorf("titles = %q, want %q", titles, want)
	}
	if !slices.Equal(categories, []string{"Frontend", "Backend", allChoice, searchChoice}) {
		t.Errorf("categories = %q", categories)
	}
	if len(offered) != 2 || !strings.HasPrefix(offered[1].Label, "beta   Backend") ||
		!strings.Contains(offered[1].Detail, "Helps with beta.\nWhy: It fits.\no/r · MIT · 1,234 stars · reviewed 2026-12-16") {
		t.Errorf("offered = %+v", offered)
	}
	for _, s := range []string{"Setup has 3 steps", "Setup is complete."} {
		if !strings.Contains(out, s) {
			t.Errorf("output lacks %q:\n%s", s, out)
		}
	}
}

// The main menu opens the other commands.
func TestMenuCommands(t *testing.T) {
	newHome(t)
	fakeAgents(t, "codex")
	saveAgents(t, "codex")
	choices := []string{menuList, menuSync, menuQuit}
	fakeTerminal(t, nil, func([]string) (string, bool, error) {
		c := choices[0]
		choices = choices[1:]
		return c, true, nil
	})
	code, out, errOut := runCmd(t)
	if code != 0 || len(choices) != 0 {
		t.Fatalf("exit code = %d, menu choices left = %q, stderr = %q", code, choices, errOut)
	}
	if !strings.Contains(out, "has not installed any skills yet") || !strings.Contains(out, "Nothing to repair.") {
		t.Errorf("output lacks the list and sync results:\n%s", out)
	}
}

func TestCompact(t *testing.T) {
	for n, want := range map[int]string{76: "76", 1234: "1.2k", 1992: "1.9k", 9999: "9.9k", 35989: "35k", 208569: "208k"} {
		if got := compact(n); got != want {
			t.Errorf("compact(%d) = %q, want %q", n, got, want)
		}
	}
}

// A failed step 3 in the first use, and a failed menu action, return to
// the menu. The exit code at quit is then 1.
func TestFailureReturnsToMenu(t *testing.T) {
	newHome(t)
	fakeAgents(t, "codex")
	fakeCatalog(t, testEntry("alpha", "Frontend", ""))
	choices := []string{menuBrowse, menuQuit}
	fakeTerminal(t,
		func([]agentOption) ([]string, bool, error) { return []string{"codex"}, true, nil },
		func([]string) (string, bool, error) {
			c := choices[0]
			choices = choices[1:]
			return c, true, nil
		})
	chooseCategory = func(string, []string) (string, bool, error) { return allChoice, true, nil }
	lists := 0
	old := chooseList
	t.Cleanup(func() { chooseList = old })
	chooseList = func(string, []skillOption, func([]string) error) ([]string, bool, error) {
		lists++
		return nil, false, errors.New("broken terminal")
	}
	code, out, _ := runCmd(t)
	if code != 1 || lists != 2 || len(choices) != 0 {
		t.Errorf("exit code = %d, lists = %d, menu choices left = %q", code, lists, choices)
	}
	if !strings.Contains(out, "Setup is complete.") {
		t.Errorf("output lacks the setup end:\n%s", out)
	}
}

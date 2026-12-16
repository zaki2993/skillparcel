package cli

import (
	"archive/zip"
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zaki2993/skillparcel/internal/github"
)

const (
	sha1 = "1111111111111111111111111111111111111111"
	sha2 = "2222222222222222222222222222222222222222"
	sha3 = "3333333333333333333333333333333333333333"
)

// repoZip returns a GitHub-style archive that holds files under the top
// folder of the commit version.
func repoZip(t *testing.T, version string, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, data := range files {
		w, err := zw.Create("o-r-" + version + "/" + name)
		if err != nil {
			t.Fatal(err)
		}
		w.Write([]byte(data))
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func skillMD(name, version string) string {
	return "---\nname: " + name + "\ndescription: Test skill.\n---\n# " + name + " " + version + "\n"
}

// fakeGitHub serves the repository o/r. head is the commit that HEAD
// resolves to. zips maps each commit to its archive. *fetched counts the
// archive downloads.
func fakeGitHub(t *testing.T, head *string, zips map[string][]byte) (fetched *[]string) {
	t.Helper()
	fetched = new([]string)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// GitHub names ignore case.
		r.URL.Path = strings.ToLower(r.URL.Path)
		switch {
		case r.URL.Path == "/repos/o/r/commits/head":
			w.Write([]byte(*head))
		case strings.HasPrefix(r.URL.Path, "/repos/o/r/zipball/"):
			sha := strings.TrimPrefix(r.URL.Path, "/repos/o/r/zipball/")
			*fetched = append(*fetched, sha)
			w.Write(zips[sha])
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	old := github.BaseURL
	github.BaseURL = srv.URL
	t.Cleanup(func() { github.BaseURL = old })
	return fetched
}

// pickNames selects the options for the skills in names.
func pickNames(names ...string) func([]skillOption) []string {
	return func(options []skillOption) []string {
		var ids []string
		for _, o := range options {
			for _, n := range names {
				if strings.HasPrefix(o.Label, n+"  ") {
					ids = append(ids, o.ID)
				}
			}
		}
		return ids
	}
}

// The phase example: choose two of five skills. A new upstream commit
// after the preview does not change what installs.
func TestAddRepoInstallsApprovedVersion(t *testing.T) {
	home := newHome(t)
	fakeAgents(t, "codex", "claude")
	saveAgents(t, "codex", "claude")
	names := []string{"alpha", "beta", "gamma", "delta", "epsilon"}
	v1, v2 := map[string]string{}, map[string]string{}
	for _, n := range names {
		v1["skills/"+n+"/SKILL.md"] = skillMD(n, "v1")
		v2["skills/"+n+"/SKILL.md"] = skillMD(n, "v2")
	}
	head := sha1
	zips := map[string][]byte{sha1: repoZip(t, "1", v1), sha2: repoZip(t, "2", v2)}
	fetched := fakeGitHub(t, &head, zips)
	fakeImports(t, pickNames("beta", "delta"))
	oldInteractive, oldConfirm := interactive, confirm
	t.Cleanup(func() { interactive, confirm = oldInteractive, oldConfirm })
	interactive = func() bool { return true }
	confirm = func(question, _ string) (bool, error) {
		if question != "Install beta, delta?" {
			t.Errorf("question = %q", question)
		}
		head = sha2 // The repository changes after the preview.
		return true, nil
	}

	code, out, errOut := runCmd(t, "add", "https://github.com/o/r")
	if code != 0 {
		t.Fatalf("exit code = %d, stderr = %q, output:\n%s", code, errOut, out)
	}
	for _, want := range []string{
		"Commit:      " + sha1,
		"  alpha    skills/alpha\n",
		"Source:       https://github.com/o/r/tree/HEAD/skills/beta\nCommit:       " + sha1 + "\n",
		"Added delta to Skillparcel's records.",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if len(*fetched) != 1 || (*fetched)[0] != sha1 {
		t.Errorf("archive downloads = %v, want only %s", *fetched, sha1)
	}
	for _, n := range names {
		for _, folder := range []string{filepath.Join(home, ".agents", "skills"), filepath.Join(home, ".claude", "skills")} {
			data, err := os.ReadFile(filepath.Join(folder, n, "SKILL.md"))
			switch {
			case n == "beta" || n == "delta":
				if string(data) != skillMD(n, "v1") {
					t.Errorf("%s in %s = %q, %v, want version 1", n, folder, data, err)
				}
			case err == nil:
				t.Errorf("%s was installed in %s", n, folder)
			}
		}
	}
	state, _ := loadState(t)
	if len(state.Skills) != 2 || len(state.Skills[0].Owned) != 2 || state.Skills[0].Revision != sha1 {
		t.Errorf("records = %+v", state.Skills)
	}

	// A later commit with the same files updates the records. It adds none,
	// also if the user writes the name in other case.
	zips[sha3] = repoZip(t, "3", v1)
	head = sha3
	confirm = func(string, string) (bool, error) { return true, nil }
	if code, out, errOut := runCmd(t, "add", "O/R"); code != 0 {
		t.Fatalf("second add: exit code = %d, stderr = %q, output:\n%s", code, errOut, out)
	}
	state, _ = loadState(t)
	if len(state.Skills) != 2 || len(state.Skills[1].Owned) != 2 || state.Skills[0].Revision != sha3 || state.Skills[1].Revision != sha3 {
		t.Errorf("records after a later commit = %+v", state.Skills)
	}
}

// Invalid skills and a skill at the top folder are listed. Without a
// terminal nothing is installed.
func TestAddRepoListsSkills(t *testing.T) {
	home := newHome(t)
	fakeAgents(t, "codex")
	saveAgents(t, "codex")
	head := sha1
	fakeGitHub(t, &head, map[string][]byte{sha1: repoZip(t, "1", map[string]string{
		"SKILL.md":                 skillMD("top", "v1"),
		"skills/bad/SKILL.md":      skillMD("other", "v1"),
		"examples#1/demo/SKILL.md": skillMD("demo", "v1"),
	})})

	code, out, errOut := runCmd(t, "add", "o/r")
	if code != 1 || !strings.Contains(out, "  top   (top folder)\n") ||
		!strings.Contains(out, `skills/bad: the name "other" must match the folder name "bad"`) ||
		!strings.Contains(errOut, "needs a terminal") {
		t.Errorf("exit code = %d, stderr = %q, output:\n%s", code, errOut, out)
	}
	if exists(filepath.Join(home, ".agents", "skills", "top")) {
		t.Error("add installed without approval")
	}

	// The preview shows a source URL that opens the right folder.
	fakeImports(t, pickNames("demo", "top"))
	fakeConfirm(t, false)
	code, out, _ = runCmd(t, "add", "o/r")
	if code != 0 || !strings.Contains(out, "Source:       https://github.com/o/r/tree/HEAD/examples%231/demo\n") ||
		!strings.Contains(out, "Source:       https://github.com/o/r\n") || !strings.Contains(out, "Canceled.") {
		t.Errorf("preview: exit code = %d, output:\n%s", code, out)
	}

	code, _, errOut = runCmd(t, "add", "o/missing")
	if code != 1 || !strings.Contains(errOut, "GitHub has no public repository o/missing. Nothing was installed.") {
		t.Errorf("missing repository: exit code = %d, stderr = %q", code, errOut)
	}

	// A folder with the same name as a repository is not guessed.
	t.Chdir(t.TempDir())
	if err := os.MkdirAll(filepath.Join("o", "r"), 0o755); err != nil {
		t.Fatal(err)
	}
	code, _, errOut = runCmd(t, "add", "o/r")
	if code != 2 || !strings.Contains(errOut, "Use ./o/r for the folder, or https://github.com/o/r for the repository") {
		t.Errorf("folder and repository: exit code = %d, stderr = %q", code, errOut)
	}
}

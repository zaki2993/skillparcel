package cli

import (
	"bytes"
	"io/fs"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zaki2993/skillparcel/internal/github"
	"github.com/zaki2993/skillparcel/internal/parcel"
	"github.com/zaki2993/skillparcel/internal/store"
)

func mustRun(t *testing.T, wantCode int, args ...string) string {
	t.Helper()
	var stdout, stderr bytes.Buffer
	if code := Run(args, &stdout, &stderr); code != wantCode {
		t.Fatalf("%v: exit %d, want %d\n%s%s", args, code, wantCode, stdout.String(), stderr.String())
	}
	return stdout.String() + stderr.String()
}

func tree(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		data, err := os.ReadFile(p)
		rel, _ := filepath.Rel(dir, p)
		out[rel] = string(data)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func TestPackAndOpen(t *testing.T) {
	sha := strings.Repeat("1", 40)
	archive := makeRepoZip(t, "acme-repo", []zipEntry{
		{name: "skills/one/SKILL.md", content: "---\nname: one\ndescription: First.\n---\n"},
		{name: "skills/one/ref.md", content: "text\n"},
		{name: "skills/two/SKILL.md", content: "---\nname: two\ndescription: Second.\n---\n"},
		{name: "skills/three/SKILL.md", content: "---\nname: three\ndescription: Third.\n---\n"},
	})
	startFakeGitHub(t, "acme", "repo", sha, archive)

	// The first computer.
	homeA := setupAgents(t, "codex")
	mustRun(t, 0, "add", "acme/repo", "--yes")
	local := writeSkillDir(t, t.TempDir(), "local", "A folder skill.", nil, nil)
	mustRun(t, 0, "add", local, "--yes")
	skillsA := filepath.Join(homeA, ".agents", "skills")
	writeSkillDir(t, skillsA, "mine", "Personal.", nil, nil)
	if err := os.WriteFile(filepath.Join(skillsA, "three", "SKILL.md"), []byte("---\nname: three\ndescription: Changed.\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mustRun(t, 0, "parcel", "save", "web", "two", "one", "three", "mine", "local", "--yes")

	file := filepath.Join(t.TempDir(), "web.parcel.json")
	out := mustRun(t, 0, "pack", "web", "-o", file)
	for _, want := range []string{"mine  personal, no source", "local  installed from a local folder",
		"three  edited on this computer", "with 2 skills."} {
		if !strings.Contains(out, want) {
			t.Errorf("pack output lacks %q:\n%s", want, out)
		}
	}
	first, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(first), homeA) {
		t.Errorf("the file holds a local path:\n%s", first)
	}
	var printed, notes bytes.Buffer
	if code := Run([]string{"pack", "web", "-o", "-"}, &printed, &notes); code != 0 || printed.String() != string(first) {
		t.Errorf("pack -o -: exit %d\n%s", code, printed.String())
	}
	if out := mustRun(t, 0, "pack", "web", "-o", file); !strings.Contains(out, "--yes") {
		t.Errorf("no question for an existing file:\n%s", out)
	}
	withTTY(t, "n\n")
	if out := mustRun(t, 0, "pack", "web", "-o", file); !strings.Contains(out, "Nothing changed.") {
		t.Errorf("declined replace:\n%s", out)
	}
	interactiveFn = func() bool { return false }
	empty := filepath.Join(t.TempDir(), "empty.json")
	mustRun(t, 0, "parcel", "save", "private", "mine", "--yes")
	mustRun(t, 1, "pack", "private", "-o", empty)
	if _, err := os.Stat(empty); !os.IsNotExist(err) {
		t.Errorf("pack made a file with nothing in it")
	}
	target := filepath.Join(t.TempDir(), "target.txt")
	if err := os.WriteFile(target, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(t.TempDir(), "web.parcel.json")
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
	mustRun(t, 1, "pack", "web", "-o", link, "--yes")
	if data, _ := os.ReadFile(target); string(data) != "keep" {
		t.Errorf("pack wrote through a link: %s", data)
	}
	want := map[string]map[string]string{}
	for _, name := range []string{"one", "two"} {
		want[name] = tree(t, filepath.Join(skillsA, name))
	}

	// The second computer.
	homeB := setupAgents(t, "codex")
	skillsB := filepath.Join(homeB, ".agents", "skills")
	statePath, err := store.StatePath()
	if err != nil {
		t.Fatal(err)
	}
	if out := mustRun(t, 0, "open", file); !strings.Contains(out, "Re-run with --yes") {
		t.Errorf("no question before install:\n%s", out)
	}
	if err := parcel.Save(statePath, parcel.File{Parcels: []parcel.Parcel{{Name: "web", Skills: []string{"other"}}}}); err != nil {
		t.Fatal(err)
	}
	out = mustRun(t, 0, "open", file, "--yes")
	if !strings.Contains(out, "Saved parcel web 2.") {
		t.Errorf("open output:\n%s", out)
	}
	for name, files := range want {
		got := tree(t, filepath.Join(skillsB, name))
		if len(got) != len(files) {
			t.Errorf("%s: %d files, want %d", name, len(got), len(files))
		}
		for rel, content := range files {
			if got[rel] != content {
				t.Errorf("%s/%s differs", name, rel)
			}
		}
	}
	before, err := parcel.Load(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if err := parcel.Save(statePath, parcel.File{Parcels: []parcel.Parcel{{Name: "web", Skills: []string{"other"}}}}); err != nil {
		t.Fatal(err)
	}
	if out := mustRun(t, 0, "open", file); !strings.Contains(out, "Re-run with --yes to save the parcel.") {
		t.Errorf("open without --yes:\n%s", out)
	}
	if f, err := parcel.Load(statePath); err != nil || len(f.Parcels) != 1 {
		t.Errorf("open without --yes saved the parcel: %+v, %v", f, err)
	}
	if err := parcel.Save(statePath, before); err != nil {
		t.Fatal(err)
	}
	if out := mustRun(t, 1, "open", "downloads/web.parcel.json"); !strings.Contains(out, "There is no file") {
		t.Errorf("open a file that is not there:\n%s", out)
	}
	out = mustRun(t, 0, "open", file, "--yes")
	if !strings.Contains(out, "one  already there") || !strings.Contains(out, "Saved parcel web 2.") {
		t.Errorf("second open:\n%s", out)
	}
	mustRun(t, 0, "undo", "--yes")
	if _, err := os.Stat(filepath.Join(skillsB, "one")); !os.IsNotExist(err) {
		t.Errorf("undo left the skill")
	}
	f, err := parcel.Load(statePath)
	if err != nil || len(f.Parcels) != 2 {
		t.Errorf("parcels after undo = %+v, %v", f, err)
	}

	// A local copy stays.
	writeSkillDir(t, skillsB, "one", "My own.", nil, nil)
	mine := tree(t, filepath.Join(skillsB, "one"))
	out = mustRun(t, 0, "open", file, "--yes")
	if !strings.Contains(out, "Skillparcel keeps yours.") || tree(t, filepath.Join(skillsB, "one"))["SKILL.md"] != mine["SKILL.md"] {
		t.Errorf("personal skill:\n%s", out)
	}
	mustRun(t, 0, "off", "two", "--yes")
	if out = mustRun(t, 0, "open", file, "--yes"); !strings.Contains(out, "two is off.") {
		t.Errorf("off skill:\n%s", out)
	}

	// A wrong hash and a failed download leave out only that skill.
	setupAgents(t, "codex")
	shared, err := parcel.Decode(first)
	if err != nil {
		t.Fatal(err)
	}
	shared.Skills[0].Hash = strings.Repeat("0", 64)
	gone := shared.Skills[1]
	gone.Name = "gone"
	gone.Source = "https://github.com/acme/gone/tree/" + sha + "/skills/gone"
	shared.Skills = append(shared.Skills, gone)
	bad := filepath.Join(t.TempDir(), "bad.json")
	if err := store.WriteJSON(bad, shared); err != nil {
		t.Fatal(err)
	}
	out = mustRun(t, 1, "open", bad, "--yes")
	for _, want := range []string{"one  The content does not match the parcel.", "gone  cannot download acme/gone", "✓"} {
		if !strings.Contains(out, want) {
			t.Errorf("bad parcel output lacks %q:\n%s", want, out)
		}
	}
}

// Codex and Claude Code have their own copy, and only one has an edit.
func TestPackSeesAnEditInOneCopy(t *testing.T) {
	sha := strings.Repeat("4", 40)
	startFakeGitHub(t, "acme", "repo", sha, makeRepoZip(t, "acme-repo", []zipEntry{
		{name: "one/SKILL.md", content: "---\nname: one\ndescription: First.\n---\n"},
		{name: "two/SKILL.md", content: "---\nname: two\ndescription: Second.\n---\n"},
	}))
	home := setupAgents(t, "codex", "claude")
	mustRun(t, 0, "add", "acme/repo", "--yes")
	edited := filepath.Join(home, ".claude", "skills", "one", "SKILL.md")
	if err := os.WriteFile(edited, []byte("---\nname: one\ndescription: Changed.\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out := mustRun(t, 0, "pack", "--all", "-o", filepath.Join(t.TempDir(), "all.json"))
	if !strings.Contains(out, "one  edited on this computer") || !strings.Contains(out, "with 1 skill.") {
		t.Errorf("pack:\n%s", out)
	}
}

func TestOpenFromRepository(t *testing.T) {
	sha := strings.Repeat("2", 40)
	skill := makeRepoZip(t, "acme-skills", []zipEntry{{name: "SKILL.md", content: "---\nname: solo\ndescription: Top folder.\n---\n"}})
	startFakeGitHub(t, "acme", "solo", sha, skill)
	setupAgents(t, "codex")
	mustRun(t, 0, "add", "acme/solo", "--yes")
	mustRun(t, 0, "parcel", "save", "Solo", "solo", "--yes")
	file := filepath.Join(t.TempDir(), "p.json")
	mustRun(t, 0, "pack", "solo", "-o", file)
	data, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}

	parcelZip := makeRepoZip(t, "acme-set", []zipEntry{{name: "set.parcel.json", content: string(data)}})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/acme/set/commits/HEAD":
			w.Write([]byte(sha))
		case "/repos/acme/set/zipball/" + sha:
			w.Write(parcelZip)
		case "/repos/acme/solo/zipball/" + sha:
			w.Write(skill)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	github.BaseURL = srv.URL

	for _, arg := range []string{"https://github.com/acme/set", "github.com/acme/set", "HTTPS://GitHub.com/acme/set"} {
		home := setupAgents(t, "codex")
		out := mustRun(t, 0, "open", arg, "--yes")
		if _, err := os.Stat(filepath.Join(home, ".agents", "skills", "solo", "SKILL.md")); err != nil {
			t.Errorf("%s: %v\n%s", arg, err, out)
		}
	}

	// A different copy of an agent that is not selected does not block the others.
	home := setupAgents(t, "claude")
	other := writeSkillDir(t, filepath.Join(home, ".agents", "skills"), "solo", "Mine.", nil, nil)
	before := tree(t, other)
	out := mustRun(t, 0, "open", "acme/set", "--yes")
	if _, err := os.Stat(filepath.Join(home, ".claude", "skills", "solo", "SKILL.md")); err != nil {
		t.Errorf("%v\n%s", err, out)
	}
	if after := tree(t, other); !maps.Equal(before, after) {
		t.Errorf("the other copy changed: %v", after)
	}
}

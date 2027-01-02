package history

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/zaki2993/skillparcel/internal/agents"
	"github.com/zaki2993/skillparcel/internal/off"
	"github.com/zaki2993/skillparcel/internal/skills"
	"github.com/zaki2993/skillparcel/internal/store"
)

func switchSetup(t *testing.T) (statePath, folder string, all []agents.Agent) {
	t.Helper()
	root := t.TempDir()
	folder = filepath.Join(root, "skills")
	for _, name := range []string{"alpha", "beta"} {
		if err := os.MkdirAll(filepath.Join(folder, name), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(folder, name, "SKILL.md"), []byte(name), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return filepath.Join(root, "config", "state.json"), folder, []agents.Agent{{Name: "one", Folders: []string{folder}}}
}

func there(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func undoNewest(t *testing.T, statePath string, all []agents.Agent) {
	t.Helper()
	list := List(statePath)
	if len(list) == 0 {
		t.Fatal("no entry")
	}
	res, err := Undo(statePath, list[0].ID, all)
	if err != nil || !res.Complete() {
		t.Fatalf("undo: %+v, %v", res, err)
	}
}

func TestUndoOffOnAndUse(t *testing.T) {
	statePath, folder, all := switchSetup(t)
	alpha, beta := filepath.Join(folder, "alpha"), filepath.Join(folder, "beta")

	if res := Switch(statePath, "Turn off alpha", all, []string{"alpha"}, nil); !res.Saved || len(res.Problems) > 0 {
		t.Fatalf("off: %+v", res)
	}
	undoNewest(t, statePath, all)
	if !there(alpha) {
		t.Fatal("undo of off did not turn it on")
	}

	Switch(statePath, "Turn off alpha", all, []string{"alpha"}, nil)
	Switch(statePath, "Turn on alpha", all, nil, []string{"alpha"})
	undoNewest(t, statePath, all)
	if there(alpha) {
		t.Fatal("undo of on did not turn it off")
	}

	// Use is one entry that holds both.
	n := len(List(statePath))
	if res := Switch(statePath, "Use web", all, []string{"beta"}, []string{"alpha"}); len(res.Problems) > 0 {
		t.Fatalf("use: %+v", res)
	}
	if len(List(statePath)) != n+1 || !there(alpha) || there(beta) {
		t.Fatal("use did not work as one change")
	}
	undoNewest(t, statePath, all)
	if there(alpha) || !there(beta) {
		t.Fatal("undo of use")
	}
	if ix, _ := off.Load(statePath); !ix.Has("alpha") || ix.Has("beta") {
		t.Fatalf("index: %+v", ix)
	}
}

func TestUndoLeavesASkillThatIsOff(t *testing.T) {
	e := newEnv(t)
	s := e.skill("demo", "one")
	if err := skills.Install(s, e.folder); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(e.folder, "demo")
	tx := Begin(e.statePath, "Install demo")
	tx.Created(dest, s.Hash)
	e.commit(tx, store.State{}, store.State{Skills: []store.SkillRecord{record(s, dest)}})
	install := List(e.statePath)[0].ID
	// Without an entry of its own, for example when the history could not be saved.
	if _, err := off.TurnOff(e.statePath, e.all, "demo", nil); err != nil {
		t.Fatal(err)
	}
	res, err := Undo(e.statePath, install, e.all)
	if err != nil || res.Complete() {
		t.Fatalf("undo: %+v, %v", res, err)
	}
	if ix, _ := off.Load(e.statePath); !ix.Has("demo") || find(e.state(), "demo") == nil {
		t.Fatalf("index: %+v, state: %+v", ix, e.state())
	}
}

func TestUnlinkRemovesOnlyBrokenLinksAndUndoMakesThemAgain(t *testing.T) {
	statePath, folder, all := switchSetup(t)
	broken := filepath.Join(folder, "gone")
	good := filepath.Join(folder, "good")
	for link, target := range map[string]string{broken: "../nowhere", good: "alpha"} {
		if err := os.Symlink(target, link); err != nil {
			t.Fatal(err)
		}
	}
	removed, problems, saved, err := Unlink(statePath, []string{broken, good, filepath.Join(folder, "beta")})
	if err != nil || !saved || len(removed) != 1 || len(problems) != 2 {
		t.Fatalf("%v %v %v %v", removed, problems, saved, err)
	}
	if there(broken) || !there(good) || !there(filepath.Join(folder, "beta")) {
		t.Fatal("wrong paths removed")
	}
	undoNewest(t, statePath, all)
	if target, err := os.Readlink(broken); err != nil || target != "../nowhere" {
		t.Fatalf("link = %q, %v", target, err)
	}

	// A skill with the name of the link is off.
	second := filepath.Join(filepath.Dir(folder), "second")
	all = append(all, agents.Agent{Name: "two", Folders: []string{second}})
	Switch(statePath, "Turn off alpha", all, []string{"alpha"}, nil)
	broken = filepath.Join(second, "alpha")
	if err := os.MkdirAll(second, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../nowhere", broken); err != nil {
		t.Fatal(err)
	}
	if removed, _, _, err := Unlink(statePath, []string{broken}); err != nil || len(removed) != 1 {
		t.Fatalf("%v %v", removed, err)
	}
	undoNewest(t, statePath, all)
	if !there(broken) {
		t.Fatal("undo did not make the link again")
	}
}

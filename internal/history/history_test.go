package history

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/zaki2993/skillparcel/internal/agents"
	"github.com/zaki2993/skillparcel/internal/skills"
	"github.com/zaki2993/skillparcel/internal/store"
)

type env struct {
	t         *testing.T
	root      string
	statePath string
	folder    string // codex skills folder
	all       []agents.Agent
}

func newEnv(t *testing.T) env {
	t.Helper()
	root := t.TempDir()
	folder := filepath.Join(root, "agents", "codex")
	return env{
		t: t, root: root, folder: folder,
		statePath: filepath.Join(root, "config", "state.json"),
		all:       []agents.Agent{{Name: "Codex", Command: "codex", Folders: []string{folder}}},
	}
}

func (e env) skill(name, body string) *skills.Skill {
	e.t.Helper()
	dir := filepath.Join(e.t.TempDir(), name)
	e.write(filepath.Join(dir, "SKILL.md"), "---\nname: "+name+"\ndescription: Test.\n---\n"+body+"\n")
	s, err := skills.ReadSource(dir)
	if err != nil {
		e.t.Fatal(err)
	}
	return s
}

func (e env) write(path, body string) {
	e.t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		e.t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		e.t.Fatal(err)
	}
}

func (e env) state() store.State {
	e.t.Helper()
	st, err := store.LoadState(e.statePath)
	if err != nil {
		e.t.Fatal(err)
	}
	return st
}

// commit saves after and records the change from before.
func (e env) commit(tx *Txn, before, after store.State) {
	e.t.Helper()
	if err := store.SaveState(e.statePath, after); err != nil {
		e.t.Fatal(err)
	}
	if err := tx.Commit(before, after); err != nil {
		e.t.Fatal(err)
	}
}

func record(s *skills.Skill, dest string) store.SkillRecord {
	return store.SkillRecord{
		Name: s.Name, Source: "test", Hash: s.Hash,
		Agents:  []string{"codex"},
		Owned:   []string{agents.ResolvePath(dest)},
		Results: map[string]store.Result{"codex": {Path: dest, Installed: true}},
	}
}

func (e env) install(s *skills.Skill) string {
	e.t.Helper()
	before := e.state()
	tx := Begin(e.statePath, "Install "+s.Name)
	if err := skills.Install(s, e.folder); err != nil {
		e.t.Fatal(err)
	}
	dest := filepath.Join(e.folder, s.Name)
	tx.Created(dest, s.Hash)
	after := Clone(before)
	after.Skills = append(after.Skills, record(s, dest))
	e.commit(tx, before, after)
	return dest
}

func (e env) update(next *skills.Skill) {
	e.t.Helper()
	before := e.state()
	after := Clone(before)
	i := slices.IndexFunc(after.Skills, func(r store.SkillRecord) bool { return r.Name == next.Name })
	old := after.Skills[i].Hash
	dest := filepath.Join(e.folder, next.Name)
	tx := Begin(e.statePath, "Update "+next.Name)
	if err := tx.Backup(dest, old); err != nil {
		e.t.Fatal(err)
	}
	if err := skills.Replace(next, dest, old, agents.ResolvePath(dest)); err != nil {
		e.t.Fatal(err)
	}
	tx.Replaced(dest, old, next.Hash)
	after.Skills[i].Hash = next.Hash
	e.commit(tx, before, after)
}

func (e env) remove(name string) {
	e.t.Helper()
	before := e.state()
	i := slices.IndexFunc(before.Skills, func(r store.SkillRecord) bool { return r.Name == name })
	hash := before.Skills[i].Hash
	dest := filepath.Join(e.folder, name)
	tx := Begin(e.statePath, "Remove "+name)
	if err := tx.Backup(dest, hash); err != nil {
		e.t.Fatal(err)
	}
	if err := skills.Remove(dest, hash, agents.ResolvePath(dest)); err != nil {
		e.t.Fatal(err)
	}
	tx.Removed(dest, hash)
	after := Clone(before)
	after.Skills = slices.Delete(after.Skills, i, i+1)
	e.commit(tx, before, after)
}

func (e env) undo() Result {
	e.t.Helper()
	res, err := Undo(e.statePath, List(e.statePath)[0].ID, e.all)
	if err != nil {
		e.t.Fatal(err)
	}
	return res
}

func (e env) wantCopy(path, hash string) {
	e.t.Helper()
	if st, err := skills.Compare(path, hash); err != nil || st != skills.Same {
		e.t.Fatalf("%s: state %v, err %v, want the exact copy", path, st, err)
	}
}

func wantGone(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Lstat(path); !os.IsNotExist(err) {
		t.Fatalf("%s still exists (err %v)", path, err)
	}
}

func TestUndoEachKind(t *testing.T) {
	e := newEnv(t)
	v1, v2 := e.skill("demo", "one"), e.skill("demo", "two")
	dest := e.install(v1)
	e.update(v2)
	e.remove("demo")
	if got := len(List(e.statePath)); got != 3 {
		t.Fatalf("entries = %d, want 3", got)
	}

	if res := e.undo(); !res.Complete() {
		t.Fatalf("undo remove: %+v", res)
	}
	e.wantCopy(dest, v2.Hash)
	if !sameRecord(find(e.state(), "demo"), ptr(record(v2, dest))) {
		t.Fatalf("record after undo remove: %+v", e.state())
	}
	if res := e.undo(); !res.Complete() {
		t.Fatalf("undo update: %+v", res)
	}
	e.wantCopy(dest, v1.Hash)
	if got := e.state().Skills[0].Hash; got != v1.Hash {
		t.Fatalf("record hash = %s, want the old one", got)
	}
	if res := e.undo(); !res.Complete() {
		t.Fatalf("undo install: %+v", res)
	}
	wantGone(t, dest)
	if len(e.state().Skills) != 0 || len(List(e.statePath)) != 0 {
		t.Fatalf("state %+v, entries %d", e.state(), len(List(e.statePath)))
	}
}

func ptr(r store.SkillRecord) *store.SkillRecord { return &r }

func TestUndoKeepsEditedCopyAndItsRecord(t *testing.T) {
	e := newEnv(t)
	s := e.skill("demo", "one")
	dest := e.install(s)
	e.write(filepath.Join(dest, "mine.txt"), "my edit")

	res := e.undo()
	if res.Complete() || res.Steps[0].Action != Keep || !strings.Contains(res.Steps[0].Reason, "changed") {
		t.Fatalf("result: %+v", res)
	}
	if _, err := os.Stat(filepath.Join(dest, "mine.txt")); err != nil {
		t.Fatal(err)
	}
	rec := find(e.state(), "demo")
	if rec == nil || !slices.Contains(rec.Owned, agents.ResolvePath(dest)) {
		t.Fatalf("a copy on disk lost its record: %+v", rec)
	}
	if len(List(e.statePath)) != 1 {
		t.Fatal("a partly undone entry must stay")
	}

	// When the edit is gone, the rest can be undone.
	if err := os.Remove(filepath.Join(dest, "mine.txt")); err != nil {
		t.Fatal(err)
	}
	if res := e.undo(); !res.Complete() {
		t.Fatalf("second undo: %+v", res)
	}
	wantGone(t, dest)
	if len(e.state().Skills) != 0 || len(List(e.statePath)) != 0 {
		t.Fatalf("state %+v", e.state())
	}
}

func TestUndoKeepsEditedUpdate(t *testing.T) {
	e := newEnv(t)
	v1, v2 := e.skill("demo", "one"), e.skill("demo", "two")
	dest := e.install(v1)
	e.update(v2)
	e.write(filepath.Join(dest, "mine.txt"), "my edit")

	if res := e.undo(); res.Complete() {
		t.Fatalf("result: %+v", res)
	}
	if got := e.state().Skills[0].Hash; got != v2.Hash {
		t.Fatalf("record hash = %s, want the new one", got)
	}
}

func TestUndoRemoveLeavesOccupiedPlace(t *testing.T) {
	e := newEnv(t)
	s := e.skill("demo", "one")
	dest := e.install(s)
	e.remove("demo")
	e.write(filepath.Join(dest, "SKILL.md"), "something else")

	res := e.undo()
	if res.Complete() {
		t.Fatalf("result: %+v", res)
	}
	data, err := os.ReadFile(filepath.Join(dest, "SKILL.md"))
	if err != nil || string(data) != "something else" {
		t.Fatalf("the place changed: %q %v", data, err)
	}
	if rec := find(e.state(), "demo"); rec != nil {
		t.Fatalf("nothing came back, so the skill must stay removed: %+v", rec)
	}
	if p := Plan(e.statePath, List(e.statePath)[0], e.state(), e.all); !p.Stuck() || !strings.Contains(p.StuckNote(), "deleted") {
		t.Fatalf("stuck %v, note %q", p.Stuck(), p.StuckNote())
	}

	// The saved copy is still there when the place is free again.
	if err := os.RemoveAll(dest); err != nil {
		t.Fatal(err)
	}
	if res := e.undo(); !res.Complete() {
		t.Fatalf("second undo: %+v", res)
	}
	e.wantCopy(dest, s.Hash)
}

func TestUndoRemoveWithoutTheSavedCopy(t *testing.T) {
	e := newEnv(t)
	s := e.skill("demo", "one")
	e.install(s)
	e.remove("demo")
	if err := os.RemoveAll(backupDir(e.statePath, s.Hash)); err != nil {
		t.Fatal(err)
	}
	if p := Plan(e.statePath, List(e.statePath)[0], e.state(), e.all); !p.Stuck() || len(p.Records) != 0 {
		t.Fatalf("plan: %+v", p)
	}
	if res := e.undo(); res.Complete() || find(e.state(), "demo") != nil {
		t.Fatalf("result %+v, state %+v", res, e.state())
	}
}

// A new version replaced an old record, and one of its two copies was edited.
func TestUndoPartialInstallOverAnOldRecord(t *testing.T) {
	e := newEnv(t)
	other := filepath.Join(e.root, "agents", "claude")
	e.all = append(e.all, agents.Agent{Name: "Claude", Command: "claude", Folders: []string{other}})
	v1, v2 := e.skill("demo", "one"), e.skill("demo", "two")
	before := store.State{Skills: []store.SkillRecord{record(v1, filepath.Join(e.folder, "demo"))}}
	tx := Begin(e.statePath, "Install demo")
	first, second := filepath.Join(e.folder, "demo"), filepath.Join(other, "demo")
	for _, dest := range []string{first, second} {
		if err := skills.Install(v2, filepath.Dir(dest)); err != nil {
			t.Fatal(err)
		}
		tx.Created(dest, v2.Hash)
	}
	rec := record(v2, first)
	rec.Agents = append(rec.Agents, "claude")
	rec.Owned = append(rec.Owned, agents.ResolvePath(second))
	rec.Results["claude"] = store.Result{Path: second, Installed: true}
	e.commit(tx, before, store.State{Skills: []store.SkillRecord{rec}})
	e.write(filepath.Join(second, "mine.txt"), "my edit")

	if res := e.undo(); res.Complete() {
		t.Fatalf("result: %+v", res)
	}
	wantGone(t, first)
	got := find(e.state(), "demo")
	if got == nil || got.Hash != v2.Hash || !slices.Equal(got.Agents, []string{"claude"}) || !slices.Equal(got.Owned, []string{agents.ResolvePath(second)}) {
		t.Fatalf("record: %+v", got)
	}
}

func TestUndoPartialInstallKeepsTheRightCopies(t *testing.T) {
	type place struct{ codex, claude, pi string }
	for name, c := range map[string]struct {
		change func(t *testing.T, e env, p place)
		want   []string // Agents that the record still has.
	}{
		"a link leads to another folder now": {func(t *testing.T, e env, p place) {
			link := filepath.Dir(p.claude)
			next := filepath.Join(e.root, "real-new")
			if err := errors.Join(os.MkdirAll(next, 0o755), os.Remove(link), os.Symlink(next, link)); err != nil {
				t.Fatal(err)
			}
		}, []string{"claude"}},
		"a copy is a link to the other copy now": {func(t *testing.T, e env, p place) {
			if err := errors.Join(os.RemoveAll(p.claude), os.Symlink(p.codex, p.claude)); err != nil {
				t.Fatal(err)
			}
		}, []string{"claude"}},
		"one copy is gone and one has an edit": {func(t *testing.T, e env, p place) {
			if err := os.RemoveAll(p.codex); err != nil {
				t.Fatal(err)
			}
			e.write(filepath.Join(p.claude, "mine.txt"), "my edit")
		}, []string{"claude"}},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			claude, pi, realOld := filepath.Join(e.root, "agents", "claude"), filepath.Join(e.root, "agents", "pi"), filepath.Join(e.root, "real-old")
			if err := errors.Join(os.MkdirAll(realOld, 0o755), os.MkdirAll(filepath.Dir(claude), 0o755), os.Symlink(realOld, claude)); err != nil {
				t.Fatal(err)
			}
			e.all = append(e.all, agents.Agent{Name: "Claude", Command: "claude", Folders: []string{claude}}, agents.Agent{Name: "Pi", Command: "pi", Folders: []string{pi}})
			s := e.skill("demo", "one")
			p := place{filepath.Join(e.folder, "demo"), filepath.Join(claude, "demo"), filepath.Join(pi, "demo")}
			tx := Begin(e.statePath, "Install demo")
			rec := record(s, p.codex)
			rec.Agents, rec.Owned = nil, nil
			for id, dest := range map[string]string{"codex": p.codex, "claude": p.claude, "pi": p.pi} {
				if err := skills.Install(s, filepath.Dir(dest)); err != nil {
					t.Fatal(err)
				}
				tx.Created(dest, s.Hash)
				rec.Agents = append(rec.Agents, id)
				rec.Owned = append(rec.Owned, agents.ResolvePath(dest))
				rec.Results[id] = store.Result{Path: dest, Installed: true}
			}
			owned := agents.ResolvePath(p.claude)
			e.commit(tx, store.State{}, store.State{Skills: []store.SkillRecord{rec}})
			c.change(t, e, p)

			if res := e.undo(); res.Complete() {
				t.Fatalf("result: %+v", res)
			}
			wantGone(t, p.codex)
			wantGone(t, p.pi)
			got := find(e.state(), "demo")
			if got == nil || !slices.Equal(got.Agents, c.want) || !slices.Equal(got.Owned, []string{owned}) || len(got.Results) != 1 {
				t.Fatalf("record: %+v", got)
			}
		})
	}
}

func TestStuckDoesNotDependOnAgentOrder(t *testing.T) {
	e := newEnv(t)
	s := e.skill("demo", "one")
	before := e.state()
	tx := Begin(e.statePath, "Install demo")
	if err := skills.Install(s, e.folder); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(e.folder, "demo")
	tx.Created(dest, s.Hash)
	rec := record(s, dest)
	rec.Agents = []string{"codex", "pi", "opencode"}
	for _, id := range rec.Agents {
		rec.Results[id] = store.Result{Path: dest, Installed: true}
	}
	after := Clone(before)
	after.Skills = append(after.Skills, rec)
	e.commit(tx, before, after)
	e.write(filepath.Join(dest, "mine.txt"), "my edit")
	for range 20 {
		if !Plan(e.statePath, List(e.statePath)[0], e.state(), e.all).Stuck() {
			t.Fatal("an edited copy is the only part, so the plan is stuck")
		}
	}
}

func TestUndoRefusesChangedRecord(t *testing.T) {
	e := newEnv(t)
	s := e.skill("demo", "one")
	dest := e.install(s)
	st := e.state()
	st.Skills[0].Source = "changed elsewhere"
	if err := store.SaveState(e.statePath, st); err != nil {
		t.Fatal(err)
	}

	res := e.undo()
	if res.Complete() || !slices.Equal(res.Conflicts, []string{"demo"}) {
		t.Fatalf("result: %+v", res)
	}
	e.wantCopy(dest, s.Hash)
	if got := e.state().Skills[0].Source; got != "changed elsewhere" {
		t.Fatalf("source = %q", got)
	}
}

func TestForgetReachesTheOlderChange(t *testing.T) {
	e := newEnv(t)
	first := e.skill("first", "one")
	old := e.install(first)
	dest := e.install(e.skill("demo", "one"))
	plan := func() UndoPlan { return Plan(e.statePath, List(e.statePath)[0], e.state(), e.all) }
	if plan().Stuck() {
		t.Fatal("a fresh install can be undone")
	}
	e.write(filepath.Join(dest, "mine.txt"), "my edit")
	if !plan().Stuck() {
		t.Fatalf("plan: %+v", plan())
	}

	newest, older := List(e.statePath)[0].ID, List(e.statePath)[1].ID
	if err := Forget(e.statePath, older, e.all); err == nil {
		t.Fatal("Forget must refuse an entry that is not the newest")
	}
	// The user removed the edit while the question was on screen.
	note := filepath.Join(dest, "mine.txt")
	if err := os.Remove(note); err != nil {
		t.Fatal(err)
	}
	if err := Forget(e.statePath, newest, e.all); err == nil || len(List(e.statePath)) != 2 {
		t.Fatalf("Forget must keep an entry that undo can use: %v", err)
	}
	e.write(note, "my edit")
	if err := Forget(e.statePath, newest, e.all); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dest, "mine.txt")); err != nil || find(e.state(), "demo") == nil {
		t.Fatalf("Forget changed the skill: %v", err)
	}
	if res := e.undo(); !res.Complete() {
		t.Fatalf("result: %+v", res)
	}
	wantGone(t, old)
}

func TestNewCommitOfTheSameVersionIsNoChange(t *testing.T) {
	e := newEnv(t)
	dest := e.install(e.skill("demo", "one"))
	setSource := func(source, revision string) {
		before := e.state()
		after := Clone(before)
		after.Skills[0].Source, after.Skills[0].Revision = source, revision
		e.commit(Begin(e.statePath, "Update demo"), before, after)
	}
	setSource("https://github.com/acme/repo/tree/aaa111/demo", "aaa111")
	entries := len(List(e.statePath)) // A new source is a change.
	setSource("https://github.com/acme/repo/tree/bbb222/demo", "bbb222")
	if got := len(List(e.statePath)); entries != 2 || got != 2 {
		t.Fatalf("entries = %d, then %d; want 2 and 2", entries, got)
	}
	for range 2 {
		if res := e.undo(); !res.Complete() {
			t.Fatalf("result: %+v", res)
		}
	}
	wantGone(t, dest)
}

func TestUndoPartialAction(t *testing.T) {
	// One of two copies could not be removed. Only the removed one comes back.
	e := newEnv(t)
	s := e.skill("demo", "one")
	other := filepath.Join(e.root, "agents", "claude")
	e.all = append(e.all, agents.Agent{Name: "Claude", Command: "claude", Folders: []string{other}})
	dest := e.install(s)
	if err := skills.Install(s, other); err != nil {
		t.Fatal(err)
	}
	second := filepath.Join(other, "demo")
	before := e.state()
	before.Skills[0].Owned = append(before.Skills[0].Owned, agents.ResolvePath(second))
	if err := store.SaveState(e.statePath, before); err != nil {
		t.Fatal(err)
	}
	e.write(filepath.Join(second, "mine.txt"), "my edit")

	tx := Begin(e.statePath, "Remove demo")
	if err := tx.Backup(second, s.Hash); err == nil {
		t.Fatal("Backup must refuse an edited copy")
	}
	if err := tx.Backup(dest, s.Hash); err != nil {
		t.Fatal(err)
	}
	if err := skills.Remove(dest, s.Hash, agents.ResolvePath(dest)); err != nil {
		t.Fatal(err)
	}
	tx.Removed(dest, s.Hash)
	after := Clone(before)
	after.Skills[0].Owned = []string{agents.ResolvePath(second)}
	after.Skills[0].Results = map[string]store.Result{}
	after.Skills[0].Agents = []string{}
	e.commit(tx, before, after)

	if got := len(List(e.statePath)[0].Files); got != 1 {
		t.Fatalf("files in the entry = %d, want 1", got)
	}
	if res := e.undo(); !res.Complete() {
		t.Fatalf("result: %+v", res)
	}
	e.wantCopy(dest, s.Hash)
	if _, err := os.Stat(filepath.Join(second, "mine.txt")); err != nil {
		t.Fatal(err)
	}
	if !sameRecord(find(e.state(), "demo"), &before.Skills[0]) {
		t.Fatalf("record: %+v", e.state().Skills[0])
	}
}

func TestListSkipsCorruptEntry(t *testing.T) {
	e := newEnv(t)
	e.install(e.skill("demo", "one"))
	e.write(filepath.Join(dir(e.statePath), "zzz.json"), "{not json")
	if got := List(e.statePath); len(got) != 1 || got[0].Title != "Install demo" {
		t.Fatalf("entries: %+v", got)
	}
}

func TestUndoRefusesTamperedEntry(t *testing.T) {
	e := newEnv(t)
	s := e.skill("demo", "one")
	e.install(s)
	outside := filepath.Join(e.root, "outside")
	if err := skills.Install(s, outside); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(outside, "demo")

	entry := List(e.statePath)[0]
	entry.Files[0].Path = target
	entry.Files[0].Real = agents.ResolvePath(target)
	data, err := json.Marshal(entry)
	if err != nil {
		t.Fatal(err)
	}
	e.write(entryPath(e.statePath, entry.ID), string(data))

	res := e.undo()
	if res.Complete() || !strings.Contains(res.Steps[0].Reason, "not in a skills folder") {
		t.Fatalf("result: %+v", res)
	}
	e.wantCopy(target, s.Hash)
}

func TestUndoRefusesTamperedBackup(t *testing.T) {
	e := newEnv(t)
	s := e.skill("demo", "one")
	dest := e.install(s)
	e.remove("demo")
	e.write(filepath.Join(backupDir(e.statePath, s.Hash), "demo", "SKILL.md"), "bad")

	res := e.undo()
	if res.Complete() || !strings.Contains(res.Steps[0].Reason, "damaged") {
		t.Fatalf("result: %+v", res)
	}
	wantGone(t, dest)
}

func TestHistoryKeepsTwentyEntries(t *testing.T) {
	e := newEnv(t)
	e.install(e.skill("demo", "one"))
	e.remove("demo")
	hash := List(e.statePath)[0].Files[0].Before
	// All commits can happen in the same instant, so the order comes from IDs.
	for i := range keep + 5 {
		before := e.state()
		after := Clone(before)
		after.Skills = append(after.Skills, store.SkillRecord{Name: "r" + strings.Repeat("x", i)})
		e.commit(Begin(e.statePath, "Record "+strings.Repeat("x", i)), before, after)
	}
	list := List(e.statePath)
	if len(list) != keep || list[0].Title != "Record "+strings.Repeat("x", keep+4) {
		t.Fatalf("entries = %d, newest %q", len(list), list[0].Title)
	}
	wantGone(t, backupDir(e.statePath, hash))
}

func TestNoChangeMakesNoEntry(t *testing.T) {
	e := newEnv(t)
	tx := Begin(e.statePath, "Nothing")
	st := store.State{Skills: []store.SkillRecord{{Name: "demo", Agents: []string{}}}}
	if err := tx.Commit(st, store.State{Skills: []store.SkillRecord{{Name: "demo"}}}); err != nil {
		t.Fatal(err)
	}
	if tx.Saved() || len(List(e.statePath)) != 0 {
		t.Fatal("an entry was written for no change")
	}
	var none *Txn
	if err := none.Backup("/nowhere", "x"); err != nil || none.Saved() {
		t.Fatal("a nil Txn must do nothing")
	}
}

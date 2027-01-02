package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zaki2993/skillparcel/internal/skills"
	"github.com/zaki2993/skillparcel/internal/store"
)

func runCLI(t *testing.T, args ...string) (int, string) {
	t.Helper()
	var out, errOut bytes.Buffer
	code := Run(args, &out, &errOut)
	return code, out.String() + errOut.String()
}

func savedState(t *testing.T) store.State {
	t.Helper()
	path, err := store.StatePath()
	if err != nil {
		t.Fatal(err)
	}
	st, err := store.LoadState(path)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func copyHash(t *testing.T, dir string) string {
	t.Helper()
	s, err := skills.ReadSource(dir)
	if err != nil {
		t.Fatal(err)
	}
	return s.Hash
}

func TestUndoAfterAdd(t *testing.T) {
	home := setupAgents(t, "codex")
	source := writeSkillDir(t, t.TempDir(), "demo", "Demo.", nil, nil)
	dest := filepath.Join(home, ".agents", "skills", "demo")

	if code, out := runCLI(t, "add", source, "--yes"); code != 0 {
		t.Fatal(out)
	}

	code, out := runCLI(t, "undo", "--list")
	if code != 0 || !strings.Contains(out, " 1  ") || !strings.Contains(out, "Install demo") {
		t.Fatalf("list: %d %q", code, out)
	}

	// Without a terminal, only a preview.
	code, out = runCLI(t, "undo")
	if code != 0 || !strings.Contains(out, "(delete)") || !strings.Contains(out, "--yes") {
		t.Fatalf("preview: %d %q", code, out)
	}
	if _, err := os.Stat(dest); err != nil {
		t.Fatal("the preview changed the disk")
	}

	if code, out = runCLI(t, "undo", "--forget"); code != 1 || !strings.Contains(out, "can be undone") {
		t.Fatalf("forget: %d %q", code, out)
	}

	withTTY(t, "\n")
	code, out = runCLI(t, "undo")
	if code != 0 || !strings.Contains(out, "Undo canceled.") {
		t.Fatalf("default answer: %d %q", code, out)
	}
	if _, err := os.Stat(dest); err != nil {
		t.Fatal("the default answer must be No")
	}

	withTTY(t, "y\n")
	if code, out = runCLI(t, "undo"); code != 0 || !strings.Contains(out, "Undone: Install demo.") {
		t.Fatalf("undo: %d %q", code, out)
	}
	if _, err := os.Lstat(dest); !os.IsNotExist(err) {
		t.Fatalf("copy still exists: %v", err)
	}
	if got := savedState(t).Skills; len(got) != 0 {
		t.Fatalf("state: %+v", got)
	}
	for _, args := range [][]string{{"undo", "--yes"}, {"undo", "--list"}} {
		if code, out = runCLI(t, args...); code != 0 || !strings.Contains(out, "Nothing to undo.") {
			t.Fatalf("%v: %d %q", args, code, out)
		}
	}
}

func TestUndoAddUpdateRemove(t *testing.T) {
	home := setupAgents(t, "codex")
	parent := t.TempDir()
	source := writeSkillDir(t, parent, "demo", "Demo.", nil, nil)
	dest := filepath.Join(home, ".agents", "skills", "demo")
	run := func(args ...string) {
		t.Helper()
		if code, out := runCLI(t, args...); code != 0 {
			t.Fatalf("%v: %s", args, out)
		}
	}

	run("add", source, "--yes")
	added := savedState(t)
	oldHash := copyHash(t, dest)
	writeSkillDir(t, parent, "demo", "Demo, second version.", nil, nil)
	run("update", "demo", "--yes")
	updated := savedState(t)
	newHash := copyHash(t, dest)
	if newHash == oldHash {
		t.Fatal("update did not change the copy")
	}
	run("remove", "demo", "--yes")

	run("undo", "--yes")
	if copyHash(t, dest) != newHash || savedState(t).Skills[0].Hash != updated.Skills[0].Hash {
		t.Fatal("undo remove did not restore the updated skill")
	}
	run("undo", "--yes")
	if copyHash(t, dest) != oldHash {
		t.Fatal("undo update did not restore the old copy")
	}
	got := savedState(t).Skills[0]
	want := added.Skills[0]
	if got.Hash != want.Hash || got.Revision != want.Revision || got.Source != want.Source || len(got.Owned) != 1 {
		t.Fatalf("record = %+v, want %+v", got, want)
	}
	run("undo", "--yes")
	if _, err := os.Lstat(dest); !os.IsNotExist(err) {
		t.Fatalf("copy still exists: %v", err)
	}
	if left := savedState(t).Skills; len(left) != 0 {
		t.Fatalf("state: %+v", left)
	}
}

func TestUndoNeedsForgetWhenACopyIsKept(t *testing.T) {
	home := setupAgents(t, "codex")
	source := writeSkillDir(t, t.TempDir(), "demo", "Demo.", nil, nil)
	if code, out := runCLI(t, "add", source, "--yes"); code != 0 {
		t.Fatal(out)
	}
	note := filepath.Join(home, ".agents", "skills", "demo", "mine.txt")
	if err := os.WriteFile(note, []byte("my edit"), 0o644); err != nil {
		t.Fatal(err)
	}
	if code, out := runCLI(t, "undo", "--yes"); code != 1 || !strings.Contains(out, "Re-run with --forget") {
		t.Fatalf("%d %q", code, out)
	}
	if code, out := runCLI(t, "undo", "--list"); code != 0 || !strings.Contains(out, "Install demo") {
		t.Fatalf("--yes dropped the entry: %d %q", code, out)
	}
	code, out := runCLI(t, "undo", "--forget")
	if code != 0 || !strings.Contains(out, "changed after the action") || !strings.Contains(out, "Nothing was undone") || strings.Contains(out, "records go back") {
		t.Fatalf("%d %q", code, out)
	}
	if _, err := os.Stat(note); err != nil {
		t.Fatal(err)
	}
	if len(savedState(t).Skills) != 1 {
		t.Fatal("the record must stay")
	}
	if code, out = runCLI(t, "undo", "--list"); code != 0 || !strings.Contains(out, "Nothing to undo.") {
		t.Fatalf("%d %q", code, out)
	}
}

func TestUndoPartOfAnAdd(t *testing.T) {
	home := setupAgents(t, "codex", "claude")
	source := writeSkillDir(t, t.TempDir(), "demo", "Demo.", nil, nil)
	if code, out := runCLI(t, "add", source, "--yes"); code != 0 {
		t.Fatal(out)
	}
	note := filepath.Join(home, ".claude", "skills", "demo", "mine.txt")
	if err := os.WriteFile(note, []byte("my edit"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, out := runCLI(t, "undo", "--yes")
	if code != 1 || !strings.Contains(out, `could not undo all of "Install demo"`) || !strings.Contains(out, "changed after the action") {
		t.Fatalf("%d %q", code, out)
	}
	if _, err := os.Lstat(filepath.Join(home, ".agents", "skills", "demo")); !os.IsNotExist(err) {
		t.Errorf("the copy without an edit is still there: %v", err)
	}
	if _, err := os.Stat(note); err != nil {
		t.Error(err)
	}
	if got := savedState(t).Skills; len(got) != 1 || len(got[0].Owned) != 1 {
		t.Errorf("state: %+v", got)
	}
	if _, out = runCLI(t, "undo", "--list"); !strings.Contains(out, "Install demo") {
		t.Errorf("the entry is gone: %q", out)
	}
}

func TestUndoSync(t *testing.T) {
	home := setupAgents(t, "codex")
	source := writeSkillDir(t, t.TempDir(), "demo", "Demo.", nil, nil)
	if code, out := runCLI(t, "add", source, "--yes"); code != 0 {
		t.Fatal(out)
	}
	before := savedState(t)
	dest := filepath.Join(home, ".agents", "skills", "demo")
	if err := os.RemoveAll(dest); err != nil {
		t.Fatal(err)
	}
	if code, out := runCLI(t, "sync", "--yes"); code != 0 {
		t.Fatal(out)
	}
	if copyHash(t, dest) != before.Skills[0].Hash {
		t.Fatal("sync did not put the copy back")
	}
	if code, out := runCLI(t, "undo", "--yes"); code != 0 || !strings.Contains(out, "Undone: Repair demo.") {
		t.Fatalf("%d %q", code, out)
	}
	if _, err := os.Lstat(dest); !os.IsNotExist(err) {
		t.Errorf("the copy is still there: %v", err)
	}
	if got := savedState(t); len(got.Skills) != 1 || got.Skills[0].Hash != before.Skills[0].Hash {
		t.Errorf("state: %+v", got)
	}
}

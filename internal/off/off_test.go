package off

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"testing"

	"github.com/zaki2993/skillparcel/internal/agents"
)

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// setup makes one real copy, one relative link to it, and an agent whose whole
// folder is a link to the first one.
func setup(t *testing.T) (statePath string, all []agents.Agent, shared, linked string) {
	t.Helper()
	root := t.TempDir()
	shared = filepath.Join(root, "shared")
	linked = filepath.Join(root, "linked")
	alias := filepath.Join(root, "alias")
	write(t, filepath.Join(shared, "demo", "SKILL.md"), "---\nname: demo\ndescription: Demo.\n---\n")
	write(t, filepath.Join(shared, "demo", "run.sh"), "echo no\n")
	if err := os.MkdirAll(linked, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../shared/demo", filepath.Join(linked, "demo")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(shared, alias); err != nil {
		t.Fatal(err)
	}
	all = []agents.Agent{
		{Name: "one", Folders: []string{shared}},
		{Name: "two", Folders: []string{linked}},
		{Name: "three", Folders: []string{alias}},
	}
	return filepath.Join(root, "config", "state.json"), all, shared, linked
}

// hash covers the names, modes, contents, and link targets under dirs.
func hash(t *testing.T, dirs ...string) string {
	t.Helper()
	h := sha256.New()
	for _, dir := range dirs {
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			h.Write([]byte(path + "|" + info.Mode().String() + "|"))
			if target, err := os.Readlink(path); err == nil {
				h.Write([]byte(target))
			} else if !d.IsDir() {
				data, err := os.ReadFile(path)
				if err != nil {
					return err
				}
				h.Write(data)
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

func TestOffAndOnKeepEveryByte(t *testing.T) {
	statePath, all, shared, linked := setup(t)
	before := hash(t, shared, linked)
	paths, err := TurnOff(statePath, all, "demo", nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{filepath.Join(shared, "demo"), filepath.Join(linked, "demo")}
	if !slices.Equal(paths, want) {
		t.Fatalf("paths = %v, want %v", paths, want)
	}
	for _, p := range want {
		if _, err := os.Lstat(p); !errors.Is(err, fs.ErrNotExist) {
			t.Fatalf("%s is still there", p)
		}
	}
	ix, err := Load(statePath)
	if err != nil || !ix.Has("DEMO") {
		t.Fatalf("index = %+v, %v", ix, err)
	}
	if target, err := os.Readlink(filepath.Join(Dir(statePath), ix.Skills[0].Entries[1].Stored)); err != nil || target != "../shared/demo" {
		t.Fatalf("link target = %q, %v", target, err)
	}
	done, problems, err := TurnOn(statePath, all, "demo", nil)
	if err != nil || len(problems) > 0 || len(done) != 2 {
		t.Fatalf("on = %v, %v, %v", done, problems, err)
	}
	if hash(t, shared, linked) != before {
		t.Fatal("the skill changed")
	}
	if ix, _ := Load(statePath); len(ix.Skills) != 0 {
		t.Fatalf("index = %+v", ix)
	}
}

func TestOnNeverOverwrites(t *testing.T) {
	statePath, all, shared, linked := setup(t)
	if _, err := TurnOff(statePath, all, "demo", nil); err != nil {
		t.Fatal(err)
	}
	mine := filepath.Join(linked, "demo", "SKILL.md")
	write(t, mine, "mine")
	done, problems, err := TurnOn(statePath, all, "demo", nil)
	if err != nil || len(done) != 1 || len(problems) != 1 {
		t.Fatalf("on = %v, %v, %v", done, problems, err)
	}
	if data, _ := os.ReadFile(mine); string(data) != "mine" {
		t.Fatalf("the other skill changed: %q", data)
	}
	if ix, _ := Load(statePath); !ix.Has("demo") {
		t.Fatal("the blocked entry is not off")
	}
	if _, err := os.Stat(filepath.Join(shared, "demo", "run.sh")); err != nil {
		t.Fatal(err)
	}
	// An empty folder in the place is also something else.
	if _, err := TurnOff(statePath, all, "demo", nil); err == nil {
		t.Fatal("off took a second thing for the same place")
	}
}

func TestOnRefusesAnEditedIndex(t *testing.T) {
	statePath, all, _, _ := setup(t)
	outside := t.TempDir()
	if _, err := TurnOff(statePath, all, "demo", nil); err != nil {
		t.Fatal(err)
	}
	ix, err := Load(statePath)
	if err != nil {
		t.Fatal(err)
	}
	good := ix.Skills[0].Entries[0]
	write(t, filepath.Join(filepath.Dir(statePath), "victim", "demo"), "keep")
	for name, e := range map[string]Entry{
		"other folder": {Path: filepath.Join(outside, "demo"), Stored: good.Stored},
		"other name":   {Path: filepath.Join(filepath.Dir(good.Path), "other"), Stored: good.Stored},
		"dirty path":   {Path: good.Path + "/../demo", Stored: good.Stored},
		"stored out":   {Path: good.Path, Stored: "../victim/demo"},
		"stored abs":   {Path: good.Path, Stored: filepath.Join(filepath.Dir(statePath), "victim", "demo")},
	} {
		if err := save(statePath, Index{Skills: []Skill{{Name: "demo", Entries: []Entry{e}}}}); err != nil {
			t.Fatal(err)
		}
		done, problems, err := TurnOn(statePath, all, "demo", nil)
		if err != nil || len(done) != 0 || len(problems) != 1 {
			t.Errorf("%s: on = %v, %v, %v", name, done, problems, err)
		}
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(statePath), "victim", "demo")); err != nil {
		t.Fatal(err)
	}
}

func TestReadableFollowsARelativeLinkInALinkedFolder(t *testing.T) {
	root := t.TempDir()
	real := filepath.Join(root, "dot", "deep", "skills")
	folder := filepath.Join(root, "claude", "skills")
	write(t, filepath.Join(root, "dot", "deep", "lib", "demo", "SKILL.md"), "---\nname: demo\n---\n")
	for _, err := range []error{
		os.MkdirAll(real, 0o755), os.MkdirAll(filepath.Dir(folder), 0o755),
		os.Symlink("../lib/demo", filepath.Join(real, "demo")), os.Symlink(real, folder),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	statePath := filepath.Join(root, "config", "state.json")
	if _, err := TurnOff(statePath, []agents.Agent{{Name: "A", Folders: []string{folder}}}, "demo", nil); err != nil {
		t.Fatal(err)
	}
	ix, err := Load(statePath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(Readable(statePath, ix.Skills[0].Entries[0]), "SKILL.md")); err != nil {
		t.Fatal(err)
	}
}

func TestLoadDropsAnEntryThatNeverMoved(t *testing.T) {
	statePath, all, shared, _ := setup(t)
	old := rename
	t.Cleanup(func() { rename = old })
	// A crash between the index and the move: the move never happens.
	rename = func(string, string) error { panic("crash") }
	func() {
		defer func() { _ = recover() }()
		_, _ = TurnOff(statePath, all, "demo", nil)
	}()
	data, err := os.ReadFile(indexPath(statePath))
	if err != nil || !strings.Contains(string(data), "demo") {
		t.Fatalf("index before the move: %q, %v", data, err)
	}
	if ix, err := Load(statePath); err != nil || ix.Has("demo") {
		t.Fatalf("index = %+v, %v", ix, err)
	}
	if _, err := os.Stat(filepath.Join(shared, "demo", "SKILL.md")); err != nil {
		t.Fatal(err)
	}
}

func TestOffOnAnotherDiskChangesNothing(t *testing.T) {
	statePath, all, shared, linked := setup(t)
	before := hash(t, shared, linked)
	old := rename
	t.Cleanup(func() { rename = old })
	calls := 0
	rename = func(from, to string) error {
		if calls++; calls == 2 {
			return &os.LinkError{Op: "rename", Err: syscall.EXDEV}
		}
		return old(from, to)
	}
	_, err := TurnOff(statePath, all, "demo", nil)
	if !errors.Is(err, errOtherDisk) {
		t.Fatalf("err = %v", err)
	}
	if hash(t, shared, linked) != before {
		t.Fatal("something stayed moved")
	}
	if ix, _ := Load(statePath); len(ix.Skills) != 0 {
		t.Fatalf("index = %+v", ix)
	}
}

func TestOffLeavesAFolderThatHoldsAnAgentFolder(t *testing.T) {
	statePath, all, shared, _ := setup(t)
	all = append(all, agents.Agent{Name: "inner", Folders: []string{filepath.Join(shared, "demo", "skills")}})
	if _, err := TurnOff(statePath, all, "demo", nil); err == nil {
		t.Fatal("no error")
	}
}

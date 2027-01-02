package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zaki2993/skillparcel/internal/store"
)

func run(t *testing.T, want int, args ...string) string {
	t.Helper()
	var out, errOut bytes.Buffer
	if code := Run(args, &out, &errOut); code != want {
		t.Fatalf("%v: code %d, want %d\nstdout: %s\nstderr: %s", args, code, want, out.String(), errOut.String())
	}
	text := out.String() + errOut.String()
	if strings.Contains(text, "\t") {
		t.Errorf("%v: tab in %q", args, text)
	}
	return text
}

func TestOffSkillStaysOffForOtherCommands(t *testing.T) {
	home := setupAgents(t, "codex", "claude")
	src := writeSkillDir(t, t.TempDir(), "demo", "Demo.", nil, nil)
	run(t, 0, "add", src, "--yes")
	copies := []string{filepath.Join(home, ".agents", "skills", "demo"), filepath.Join(home, ".claude", "skills", "demo")}

	cfgPath, _ := store.ConfigPath()
	statePath, _ := store.StatePath()
	read := func() string {
		a, err := os.ReadFile(cfgPath)
		if err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(statePath)
		if err != nil {
			t.Fatal(err)
		}
		return string(a) + string(b)
	}
	before := read()

	if out := run(t, 0, "off", "demo"); !strings.Contains(out, "Re-run with --yes") {
		t.Errorf("preview: %s", out)
	}
	if _, err := os.Stat(copies[0]); err != nil {
		t.Fatal("the preview moved the skill")
	}
	run(t, 0, "off", "demo", "--yes")
	if read() != before {
		t.Error("off changed config.json or state.json")
	}

	gone := func() {
		t.Helper()
		for _, dir := range copies {
			if _, err := os.Lstat(dir); err == nil {
				t.Fatalf("%s is back", dir)
			}
		}
	}
	gone()
	if out := run(t, 0, "sync"); !strings.Contains(out, "is off") {
		t.Errorf("sync: %s", out)
	}
	for _, args := range [][]string{{"update", "demo", "--yes"}, {"remove", "demo", "--yes"}, {"add", src, "--yes"}} {
		var out, errOut bytes.Buffer
		Run(args, &out, &errOut)
		if text := out.String() + errOut.String(); !strings.Contains(text, "demo is off. Turn it on first.") {
			t.Errorf("%v: %s", args, text)
		}
		gone()
	}
	if read() != before {
		t.Error("a command changed the state of an off skill")
	}

	run(t, 0, "on", "--all", "--yes")
	if read() != before {
		t.Error("on changed config.json or state.json")
	}
	for _, dir := range copies {
		if _, err := os.Stat(filepath.Join(dir, "SKILL.md")); err != nil {
			t.Fatal(err)
		}
	}
	run(t, 0, "remove", "demo", "--yes")
}

func TestParcelAndUseCommands(t *testing.T) {
	home := setupAgents(t, "codex")
	folder := filepath.Join(home, ".agents", "skills")
	for _, name := range []string{"alpha", "beta"} {
		writeSkillDir(t, folder, name, "Demo.", nil, nil)
	}
	run(t, 2, "off")
	run(t, 2, "use")
	run(t, 2, "parcel", "save", "web")
	run(t, 1, "use", "nothing")
	run(t, 1, "off", "nothing", "--yes")
	if out := run(t, 0, "parcel"); !strings.Contains(out, "No parcels yet.") {
		t.Errorf("empty: %s", out)
	}
	run(t, 0, "parcel", "save", "web", "alpha", "--yes")
	run(t, 0, "parcel", "save", "text", "beta", "--yes")
	if out := run(t, 0, "use", "web", "--yes"); !strings.Contains(out, "beta") {
		t.Errorf("use: %s", out)
	}
	if _, err := os.Stat(filepath.Join(folder, "beta")); err == nil {
		t.Fatal("beta is still on")
	}
	if out := run(t, 0, "parcel"); !strings.Contains(out, "web  1 of 1 on") || !strings.Contains(out, "text  0 of 1 on") {
		t.Errorf("list: %s", out)
	}
	run(t, 0, "undo", "--yes")
	if _, err := os.Stat(filepath.Join(folder, "beta")); err != nil {
		t.Fatal("undo did not turn beta on")
	}
	run(t, 0, "parcel", "delete", "text", "--yes")
	if _, err := os.Stat(filepath.Join(folder, "beta")); err != nil {
		t.Fatal("delete of a parcel removed a skill")
	}
}

package store

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestLoadMissing(t *testing.T) {
	c, found, err := Load(filepath.Join(t.TempDir(), "config.json"))
	if err != nil || found || c.Agents != nil {
		t.Errorf("Load = %+v, %v, %v; want empty, false, nil", c, found, err)
	}
}

func TestSaveAndLoad(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "skillparcel")
	path := filepath.Join(dir, "config.json")
	want := Config{Agents: []string{"codex", "pi"}}
	if err := Save(path, want); err != nil {
		t.Fatal(err)
	}
	got, found, err := Load(path)
	if err != nil || !found || !reflect.DeepEqual(got, want) {
		t.Errorf("Load = %+v, %v, %v; want %+v, true, nil", got, found, err, want)
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		t.Errorf("folder has %d entries, want only config.json", len(entries))
	}
}

func TestLoadInvalid(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := Load(path); err == nil {
		t.Error("Load of invalid JSON returned no error")
	}
}

func TestSaveKeepsSymlink(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "dotfiles", "config.json")
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(target, []byte(`{"agents":["codex"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "skillparcel", "config.json")
	if err := os.MkdirAll(filepath.Dir(link), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}

	want := Config{Agents: []string{"pi"}}
	if err := Save(link, want); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Fatalf("config.json is no longer a link: %v, %v", info, err)
	}
	if got, _, err := Load(target); err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("link target = %+v, %v; want %+v", got, err, want)
	}
}

func TestSaveRefusesBrokenLink(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "dotfiles"), 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "config.json")
	if err := os.Symlink(filepath.Join("dotfiles", "config.json"), link); err != nil {
		t.Fatal(err)
	}

	if err := Save(link, Config{Agents: []string{"pi"}}); err == nil {
		t.Error("Save through a broken link returned no error")
	}
	if info, err := os.Lstat(link); err != nil || info.Mode()&os.ModeSymlink == 0 {
		t.Errorf("config.json is no longer a link: %v, %v", info, err)
	}
	if entries, _ := os.ReadDir(filepath.Join(dir, "dotfiles")); len(entries) != 0 {
		t.Errorf("Save wrote %d files to the link folder, want none", len(entries))
	}
}

func TestStateMissingAndRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "skillparcel", "state.json")
	s, err := LoadState(path)
	if err != nil || len(s.Skills) != 0 {
		t.Fatalf("LoadState of a missing file = %+v, %v", s, err)
	}
	want := State{Skills: []SkillRecord{{
		Name: "demo", Source: "/src/demo", Hash: "abc",
		Agents:  []string{"codex"},
		Owned:   []string{"/home/u/.agents/skills/demo"},
		Results: map[string]Result{"codex": {Path: "/home/u/.agents/skills/demo", Installed: true}},
	}}}
	if err := SaveState(path, want); err != nil {
		t.Fatal(err)
	}
	got, err := LoadState(path)
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("LoadState = %+v, %v, want %+v", got, err, want)
	}
}

func TestSaveAndLoadCustomAgents(t *testing.T) {
	path := filepath.Join(t.TempDir(), "skillparcel", "config.json")
	want := Config{
		Agents: []string{"codex", "custom:cursor"},
		Custom: []CustomAgent{
			{ID: "custom:cursor", Name: "Cursor", Folder: "/home/u/.cursor/skills"},
		},
	}
	if err := Save(path, want); err != nil {
		t.Fatal(err)
	}
	got, found, err := Load(path)
	if err != nil || !found || !reflect.DeepEqual(got, want) {
		t.Fatalf("Load = %+v, %v, %v; want %+v, true, nil", got, found, err, want)
	}

	// Saving without custom agents omits the "custom" key for clean configs.
	plain := Config{Agents: []string{"codex"}}
	if err := Save(path, plain); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `"custom"`) {
		t.Errorf("config JSON contains custom key when empty: %s", raw)
	}

	// Legacy config JSON without "custom" loads cleanly.
	if err := os.WriteFile(path, []byte(`{"agents":["codex","pi"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	legacy, found, err := Load(path)
	if err != nil || !found {
		t.Fatalf("Load legacy = %+v, %v, %v", legacy, found, err)
	}
	if !reflect.DeepEqual(legacy.Agents, []string{"codex", "pi"}) || len(legacy.Custom) != 0 {
		t.Errorf("Load legacy = %+v, want agents [codex pi] and no custom", legacy)
	}
}

func TestStateDependsRoundTripAndOmitEmpty(t *testing.T) {
	path := filepath.Join(t.TempDir(), "skillparcel", "state.json")
	withDeps := State{Skills: []SkillRecord{{
		Name:    "phase-loop",
		Source:  "owner/repo",
		Hash:    "h1",
		Agents:  []string{"codex"},
		Owned:   []string{"/home/u/.agents/skills/phase-loop"},
		Results: map[string]Result{"codex": {Path: "/home/u/.agents/skills/phase-loop", Installed: true}},
		Depends: []string{"council", "full-stop"},
	}}}
	if err := SaveState(path, withDeps); err != nil {
		t.Fatal(err)
	}
	got, err := LoadState(path)
	if err != nil || !reflect.DeepEqual(got, withDeps) {
		t.Fatalf("LoadState = %+v, %v; want %+v", got, err, withDeps)
	}

	withoutDeps := State{Skills: []SkillRecord{{
		Name:    "solo",
		Source:  "owner/repo",
		Hash:    "h2",
		Agents:  []string{"codex"},
		Owned:   []string{"/home/u/.agents/skills/solo"},
		Results: map[string]Result{"codex": {Path: "/home/u/.agents/skills/solo", Installed: true}},
	}}}
	if err := SaveState(path, withoutDeps); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), `"depends"`) {
		t.Errorf("state JSON contains depends key when empty: %s", raw)
	}
}

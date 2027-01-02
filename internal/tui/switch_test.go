package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/zaki2993/skillparcel/internal/health"
	"github.com/zaki2993/skillparcel/internal/off"
	"github.com/zaki2993/skillparcel/internal/parcel"
	"github.com/zaki2993/skillparcel/internal/store"
)

func switchModel(t *testing.T, names ...string) (Model, string) {
	t.Helper()
	m, home := healthTestModel(t)
	for _, name := range names {
		writeFile(t, filepath.Join(home, ".claude", "skills", name, "SKILL.md"), "---\nname: "+name+"\ndescription: Demo.\n---\n")
	}
	m, _ = updateModel(m, tea.WindowSizeMsg{Width: 80, Height: 24})
	return m, home
}

func press(m Model, keys ...string) Model {
	codes := map[string]rune{"enter": tea.KeyEnter, "esc": tea.KeyEscape, "left": tea.KeyLeft, "space": tea.KeySpace, "down": tea.KeyDown}
	for _, k := range keys {
		msg := keyPress([]rune(k)[0], k, 0)
		if code, ok := codes[k]; ok {
			msg = keyPress(code, "", 0)
		}
		m, _ = updateModel(m, msg)
	}
	return m
}

func screen(m Model) string { return ansiSeq.ReplaceAllString(m.render(), "") }

func wantText(t *testing.T, m Model, texts ...string) {
	t.Helper()
	for _, text := range texts {
		if !strings.Contains(screen(m), text) {
			t.Fatalf("missing %q:\n%s", text, screen(m))
		}
	}
}

func TestInstalledTurnsOffAndOn(t *testing.T) {
	m, home := switchModel(t, "alpha", "beta")
	alpha := filepath.Join(home, ".claude", "skills", "alpha")
	m = press(m, "2", "o")
	wantText(t, m, "Turned off alpha. Press o to turn it on.", "2 skills, 1 off")
	if _, err := os.Stat(alpha); err == nil {
		t.Fatal("alpha is still there")
	}
	// Off skills come after the others.
	if m.installedItems[1].Name != "alpha" || !m.installedItems[1].Off {
		t.Fatalf("items: %+v", m.installedItems)
	}
	m.installedCursor = 1
	wantText(t, m, "off, no agent sees it", "It goes back to", "turn on")
	for _, key := range []string{"u", "s", "r", "d"} {
		m = press(m, key)
		if m.modal.kind != modalNone {
			t.Fatalf("%s opened a dialog for an off skill", key)
		}
	}
	m = press(m, "o")
	wantText(t, m, "Turned on alpha. Press o to turn it off.")
	if _, err := os.Stat(alpha); err != nil {
		t.Fatal(err)
	}
}

func TestInstalledShowsASkillThatIsPartlyOff(t *testing.T) {
	m, home := switchModel(t, "alpha")
	m = press(m, "2", "o")
	// Another program puts a new copy at the same place.
	alpha := filepath.Join(home, ".claude", "skills", "alpha")
	if err := os.MkdirAll(alpha, 0o755); err != nil {
		t.Fatal(err)
	}
	m.width = 80
	m = press(m, "o")
	wantText(t, m, "alpha stays off: something else is in its place")
	m.width = 140
	wantText(t, m, "partly off, agents see a copy", "Agents see it here", "It goes back to")
	if text := ansiSeq.ReplaceAllString(m.renderInstalledDetailCompact(60, 6), ""); !strings.Contains(text, "on   ~/.claude/skills/alpha") || !strings.Contains(text, "off  ~/.claude/skills/alpha") {
		t.Errorf("small detail:\n%s", text)
	}
}

func TestUseShowsWhatChangedAndTheProblem(t *testing.T) {
	m, home := switchModel(t, "alpha", "beta")
	m = press(m, "2", "o")
	if err := os.MkdirAll(filepath.Join(home, ".claude", "skills", "alpha"), 0o755); err != nil {
		t.Fatal(err)
	}
	m.width = 140
	m.modal = modalState{kind: modalParcelUse, parcelName: "web", turnOff: []string{"beta"}, turnOn: []string{"alpha"}}
	m.confirmList()
	wantText(t, m, "web: 0 on, 1 off.", "alpha stays off: something else is in its place")
}

func TestParcelDialogsAndDefaults(t *testing.T) {
	m, home := switchModel(t, "alpha", "beta")
	m = press(m, "5")
	wantText(t, m, "A parcel is a named group", "Press n to make one from your skills, or O to open one.")

	m = press(m, "n", "w", "e", "b", "enter", "space", "enter")
	wantText(t, m, "Saved parcel web.", "1 of 1 on")
	m = press(m, "n", "t", "x", "t", "enter", "down", "space", "enter")
	f, err := parcel.Load(m.statePath)
	if err != nil || len(f.Parcels) != 2 {
		t.Fatalf("%+v %v", f, err)
	}

	m.parcelCursor = 0
	m = press(m, "enter")
	wantText(t, m, "Use web?", "Turns on (0)", "Turns off (1)", "beta")
	m = press(m, "enter") // The default is Use.
	if ix, _ := off.Load(m.statePath); !ix.Has("beta") || ix.Has("alpha") {
		t.Fatalf("index: %+v", ix)
	}

	m = press(m, "d")
	wantText(t, m, "Delete parcel web?", "The skills stay.")
	m = press(m, "enter") // The default is Cancel.
	if f, _ = parcel.Load(m.statePath); len(f.Parcels) != 2 {
		t.Fatal("Enter deleted the parcel")
	}
	m = press(m, "d", "left", "enter")
	if f, _ = parcel.Load(m.statePath); len(f.Parcels) != 1 || f.Parcels[0].Name != "txt" {
		t.Fatalf("%+v", f)
	}
	if _, err := os.Stat(filepath.Join(home, ".claude", "skills", "alpha")); err != nil {
		t.Fatal("delete removed a skill")
	}
}

func TestHealthDialogsDefaultToCancel(t *testing.T) {
	m, home := switchModel(t)
	link := filepath.Join(home, ".claude", "skills", "gone")
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../nowhere", link); err != nil {
		t.Fatal(err)
	}
	m = scanned(t, m)
	m = press(m, "enter")
	wantText(t, m, "Remove 1 broken link", "gone")
	m = press(m, "enter")
	if _, err := os.Lstat(link); err != nil {
		t.Fatal("Enter removed the link")
	}
	m = press(m, "enter", "left", "enter")
	if _, err := os.Lstat(link); err == nil {
		t.Fatalf("the link is still there:\n%s", screen(m))
	}
}

// Skillparcel does not remove an agent folder, so it does not offer to.
func TestHealthDoesNotOfferToRemoveAnAgentFolder(t *testing.T) {
	m, home := switchModel(t)
	if err := os.RemoveAll(filepath.Join(home, ".claude")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(home, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("../nowhere", filepath.Join(home, ".claude", "skills")); err != nil {
		t.Fatal(err)
	}
	m = scanned(t, m)
	wantText(t, m, "points to a folder that is gone")
	if text := screen(m); strings.Contains(text, "remove link") || strings.Contains(text, "Press enter to remove") {
		t.Errorf("the screen offers to remove the folder:\n%s", text)
	}
}

func TestTurnOffUnusedDefaultsToCancel(t *testing.T) {
	m, home := switchModel(t, "alpha", "beta")
	alpha := filepath.Join(home, ".claude", "skills", "alpha")
	// A skill in a group folder of another agent has the same folder name.
	group := health.Issue{Kind: health.KindUnused, Paths: []string{filepath.Join(home, ".agents", "skills", "work", "alpha")}, Fix: "Remove it."}
	m.openOffUnusedDialog(group)
	if m.modal.kind != modalNone || m.healthFix(group) != "Remove it." {
		t.Fatal("the dialog offers to turn off another skill")
	}
	m.openOffUnusedDialog(health.Issue{Kind: health.KindUnused, Paths: []string{alpha}})
	wantText(t, m, "alpha")
	m = press(m, "enter")
	if _, err := os.Stat(alpha); err != nil {
		t.Fatal("Enter turned the skill off")
	}
	m.openOffUnusedDialog(health.Issue{Kind: health.KindUnused, Paths: []string{alpha}})
	m = press(m, "left", "enter")
	wantText(t, m, "Turned off 1 skill.")
	if ix, _ := off.Load(m.statePath); !ix.Has("alpha") || ix.Has("beta") {
		t.Fatalf("index: %+v", ix)
	}
}

func TestCheckUpdatesWhenAllAreOff(t *testing.T) {
	m, _ := switchModel(t, "alpha")
	m.state.Skills = []store.SkillRecord{{Name: "alpha"}}
	m = press(m, "2", "o")
	if cmd := m.startCheckAllUpdates(); cmd != nil || m.checkingUpdates {
		t.Fatal("the check started")
	}
	wantText(t, m, "All managed skills are off.")
}

func TestOffSkillThatIsALinkAndAFolder(t *testing.T) {
	m, home := switchModel(t, "alpha")
	claude := filepath.Join(home, ".claude", "skills")
	writeFile(t, filepath.Join(claude, "lax", "SKILL.md"), "No header here.")
	for _, name := range []string{"alpha", "lax"} {
		if err := os.MkdirAll(filepath.Join(home, ".agents", "skills"), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(filepath.Join("../../.claude/skills", name), filepath.Join(home, ".agents", "skills", name)); err != nil {
			t.Fatal(err)
		}
	}
	if err := parcel.Save(m.statePath, parcel.File{Parcels: []parcel.Parcel{{Name: "web", Skills: []string{"alpha", "lax"}}}}); err != nil {
		t.Fatal(err)
	}
	m.refreshParcels()
	before := m.parcelRows[0].Chars
	m.switchSkills("Turn off", []string{"alpha", "lax"}, nil)
	m.refreshParcels()
	if got := m.parcelRows[0].Chars; before != 28 || got != before {
		t.Errorf("characters: %d, then %d when off", before, got)
	}
	for _, item := range m.installedItems {
		if item.ReadableDir == "" {
			t.Errorf("%s has no files to view", item.Name)
		}
	}
}

func TestParcelScreensStayInBounds(t *testing.T) {
	m, _ := switchModel(t, "alpha", "a-skill-with-a-very-long-name-that-does-not-fit-a-small-screen")
	m = press(m, "5", "n", "w", "e", "b", "enter", "space", "down", "space", "enter")
	views := map[string]Model{
		"parcels": m,
		"use":     press(m, "enter"),
		"delete":  press(m, "d"),
		"pick":    press(m, "e"),
		"filter":  press(m, "e", "/", "z", "z"),
		"name":    press(m, "n"),
		"off":     press(m, "2", "o"),
	}
	for name, view := range views {
		for _, size := range [][2]int{{80, 24}, {40, 12}, {140, 40}, {24, 8}} {
			sized, _ := updateModel(view, tea.WindowSizeMsg{Width: size[0], Height: size[1]})
			lines := strings.Split(sized.render(), "\n")
			if len(lines) > size[1] {
				t.Errorf("%s %v: %d lines\n%s", name, size, len(lines), screen(sized))
			}
			for _, line := range lines {
				if w := lipgloss.Width(line); w > size[0] {
					t.Errorf("%s %v: width %d: %q", name, size, w, ansiSeq.ReplaceAllString(line, ""))
				}
			}
		}
	}
}

func TestInstalledShowsSkillsItCannotRead(t *testing.T) {
	m, home := switchModel(t, "alpha")
	folder := filepath.Join(home, ".claude", "skills")
	writeFile(t, filepath.Join(folder, "lax", "SKILL.md"), "---\nname: lax\ndescription: Use when: always\n---\n")
	writeFile(t, filepath.Join(home, "dev", "linked", "SKILL.md"), "---\nname: linked\ndescription: Demo.\n---\n")
	writeFile(t, filepath.Join(folder, "notes", "notes.txt"), "not a skill")
	if err := os.Symlink(filepath.Join(home, "dev", "linked"), filepath.Join(folder, "linked")); err != nil {
		t.Fatal(err)
	}
	m.refreshInstalledTab()
	var names []string
	for _, item := range m.installedItems {
		names = append(names, item.Name)
	}
	if got := strings.Join(names, " "); got != "alpha lax linked" {
		t.Fatalf("items: %s", got)
	}
	if m.installedItems[1].Problem == "" || m.installedItems[2].Problem != "" {
		t.Fatalf("problems: %q, %q", m.installedItems[1].Problem, m.installedItems[2].Problem)
	}
	m.installedCursor = 1
	m = press(m, "2", "o")
	wantText(t, m, "Turned off lax.")
	if _, err := os.Lstat(filepath.Join(folder, "lax")); err == nil {
		t.Error("lax is still there")
	}
}

package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
)

func TestDiscoverForThisFolder(t *testing.T) {
	home := t.TempDir()
	dir := filepath.Join(home, "p")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "Dockerfile"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	m := NewModel(Options{InitialTab: TabDiscover, Home: home, ProjectDir: dir, Catalog: sampleDiscoverCatalog()})
	m, _ = updateModel(m, tea.WindowSizeMsg{Width: 130, Height: 34})
	if strings.Contains(m.View().Content, folderCategory) {
		t.Fatal("folder category shows before the scan")
	}
	m, _ = updateModel(m, m.suggestCmd()())
	if m.activeDiscoverCategory() != "All" || !strings.Contains(m.View().Content, folderCategory) {
		t.Fatalf("start category = %q, view:\n%s", m.activeDiscoverCategory(), m.View().Content)
	}

	m, _ = updateModel(m, keyPress(tea.KeyLeft, "", 0))
	if m.activeDiscoverCategory() != folderCategory || len(m.discoverItems) != 1 || m.discoverItems[0].Name != "docker-deploy" {
		t.Fatalf("category=%q items=%+v", m.activeDiscoverCategory(), m.discoverItems)
	}
	if !strings.Contains(m.View().Content, "Suggested because Dockerfile is here.") {
		t.Errorf("no reason in view:\n%s", m.View().Content)
	}
	// The names come from a file that other people can write.
	m.suggestions[0].Tech.Package = "@clerk/a\x1b]52;c;eA==\a\nEXTRA"
	if notes := m.discoverNotes(m.discoverItems[0]); strings.ContainsAny(notes[0], "\x1b\a\n") {
		t.Errorf("note = %q", notes[0])
	}
	m.suggestions[0].Tech.Package = ""
	m, _ = updateModel(m, tea.WindowSizeMsg{Width: 80, Height: 24})
	if !strings.Contains(m.View().Content, "Suggested because Dockerfile is here.") {
		t.Errorf("no reason at 80x24:\n%s", m.View().Content)
	}
	m, _ = updateModel(m, keyPress(tea.KeyLeft, "", 0))
	if m.activeDiscoverCategory() != "General" {
		t.Fatalf("after wrap, category = %q", m.activeDiscoverCategory())
	}
	m, _ = updateModel(m, keyPress(tea.KeyRight, "", 0))
	m, _ = updateModel(m, keyPress(tea.KeyRight, "", 0))
	if m.activeDiscoverCategory() != "All" {
		t.Fatalf("category = %q, want All", m.activeDiscoverCategory())
	}
}

package tui

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/zaki2993/skillparcel/internal/github"
	"github.com/zaki2993/skillparcel/internal/parcel"
	"github.com/zaki2993/skillparcel/internal/skills"
	"github.com/zaki2993/skillparcel/internal/store"
)

func TestOpenAndPackParcel(t *testing.T) {
	sha := strings.Repeat("3", 40)
	md := "---\nname: one\ndescription: First.\n---\n"
	archive := makeZipArchive(t, "acme-repo", map[string]string{"skills/one/SKILL.md": md})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/acme/repo/zipball/"+sha {
			http.NotFound(w, r)
			return
		}
		w.Write(archive)
	}))
	defer srv.Close()
	oldBase := github.BaseURL
	github.BaseURL = srv.URL
	defer func() { github.BaseURL = oldBase }()

	src := filepath.Join(t.TempDir(), "one")
	if err := os.MkdirAll(src, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(src, "SKILL.md"), []byte(md), 0o644); err != nil {
		t.Fatal(err)
	}
	skill, err := skills.ReadSource(src)
	if err != nil {
		t.Fatal(err)
	}
	shared := parcel.Shared{Version: 1, Name: "web", Skills: []parcel.Entry{
		{Name: "one", Source: "https://github.com/acme/repo/tree/" + sha + "/skills/one", Hash: skill.Hash},
		{Name: "two", Source: "https://github.com/acme/repo/tree/" + sha + "/skills/two", Hash: skill.Hash},
	}}
	file := filepath.Join(t.TempDir(), "web.parcel.json")
	if err := store.WriteJSON(file, shared); err != nil {
		t.Fatal(err)
	}

	home, cfgPath, statePath, cacheDir, all, dets, lookPath := newInstallTestEnv(t, []string{"codex"})
	m := NewModel(Options{
		Home: home, ConfigPath: cfgPath, StatePath: statePath, CacheDir: cacheDir,
		Config: store.Config{Agents: []string{"codex"}}, ConfigFound: true,
		AllAgents: all, Detections: dets, LookPath: lookPath, InitialTab: TabParcels,
	})
	m, _ = updateModel(m, tea.WindowSizeMsg{Width: 100, Height: 30})
	if !strings.Contains(m.View().Content, "O to open one") {
		t.Errorf("empty state:\n%s", m.View().Content)
	}

	m, _ = updateModel(m, keyPress('O', "O", 0))
	if m.modal.kind != modalParcelOpen {
		t.Fatalf("modal = %v, want the open input", m.modal.kind)
	}
	m.modal.nameInput.SetValue(file)
	m, cmd := updateModel(m, keyPress(tea.KeyEnter, "", 0))
	m, _ = updateModel(m, cmd())
	if m.modal.kind != modalInstallPreview {
		t.Fatalf("modal = %v, want the preview; status %q", m.modal.kind, m.status)
	}
	view := m.View().Content
	for _, want := range []string{"Open parcel web?", "two: The content does not match"} {
		if !strings.Contains(view, want) {
			t.Errorf("preview lacks %q:\n%s", want, view)
		}
	}
	m, _ = updateModel(m, keyPress(tea.KeyEnter, "", 0))
	if _, err := os.Stat(filepath.Join(home, ".agents", "skills", "one", "SKILL.md")); err != nil {
		t.Fatalf("%v; status %q", err, m.status)
	}
	if f, err := parcel.Load(statePath); err != nil || f.Index("web") < 0 {
		t.Fatalf("parcels = %+v, %v", f, err)
	}

	// Your own skill stays, and the parcel is saved.
	mine := filepath.Join(home, ".agents", "skills", "one", "SKILL.md")
	if err := os.WriteFile(mine, []byte("---\nname: one\ndescription: Mine.\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := parcel.Save(statePath, parcel.File{}); err != nil {
		t.Fatal(err)
	}
	m, _ = updateModel(m, keyPress('O', "O", 0))
	m.modal.nameInput.SetValue(file)
	m, cmd = updateModel(m, keyPress(tea.KeyEnter, "", 0))
	m, _ = updateModel(m, cmd())
	m, _ = updateModel(m, keyPress(tea.KeyEnter, "", 0))
	if f, err := parcel.Load(statePath); err != nil || f.Index("web") < 0 || m.modal.kind != modalNone {
		t.Errorf("parcels = %+v, %v; status %q", f, err, m.status)
	}
	if err := os.WriteFile(mine, []byte(md), 0o644); err != nil {
		t.Fatal(err)
	}

	t.Chdir(t.TempDir())
	m, cmd = updateModel(m, keyPress('p', "p", 0))
	m, _ = updateModel(m, cmd())
	if m.modal.kind != modalParcelPack {
		t.Fatalf("modal = %v, want the pack dialog; status %q", m.modal.kind, m.status)
	}
	view = m.View().Content
	for _, want := range []string{"web.parcel.json", "1 skill in the file.", "two: not on this computer"} {
		if !strings.Contains(view, want) {
			t.Errorf("pack dialog lacks %q:\n%s", want, view)
		}
	}
	m, _ = updateModel(m, keyPress(tea.KeyEnter, "", 0))
	data, err := os.ReadFile("web.parcel.json")
	if err != nil {
		t.Fatalf("%v; status %q", err, m.status)
	}
	if got, err := parcel.Decode(data); err != nil || len(got.Skills) != 1 || got.Skills[0] != shared.Skills[0] {
		t.Errorf("packed = %+v, %v", got, err)
	}

	// An existing file needs a second choice.
	m, cmd = updateModel(m, keyPress('p', "p", 0))
	m, _ = updateModel(m, cmd())
	if m.modal.listChoice != 1 || !strings.Contains(m.View().Content, "Replace") {
		t.Errorf("choice = %d:\n%s", m.modal.listChoice, m.View().Content)
	}
}

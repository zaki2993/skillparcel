package tui

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/zaki2993/skillparcel/internal/catalog"
	"github.com/zaki2993/skillparcel/internal/github"
	"github.com/zaki2993/skillparcel/internal/store"
)

func TestDiscoverInspectorShowsCompactStatusAndDependencies(t *testing.T) {
	home, cfgPath, statePath, cacheDir, all, dets, lookPath := newInstallTestEnv(t, []string{"codex", "claude", "opencode", "agy"})
	// Pre-install babysit-pr in Codex so Dependencies shows ✓ for it and ○ for leaving-pr-comments.
	bpDir := filepath.Join(home, ".agents", "skills", "babysit-pr")
	if err := os.MkdirAll(bpDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(bpDir, "SKILL.md"), []byte("---\nname: babysit-pr\ndescription: Monitor PR.\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	cat := &catalog.Catalog{
		Entries: []catalog.Entry{{
			Name:        "full-stop",
			Repo:        "t3dotgg/tstack",
			Path:        "skills/full-stop",
			GitHubURL:   "https://github.com/t3dotgg/tstack/tree/main/skills/full-stop",
			Description: "Stop at PR gate.",
			Stars:       5300,
			Installs:    2500,
			Categories:  []string{"General"},
			Depends:     []string{"babysit-pr", "leaving-pr-comments"},
		}},
	}
	m := NewModel(Options{
		Home:         home,
		ConfigPath:   cfgPath,
		StatePath:    statePath,
		CacheDir:     cacheDir,
		Config:       store.Config{Agents: []string{"codex", "claude", "opencode", "agy"}},
		ConfigFound:  true,
		AllAgents:    all,
		Detections:   dets,
		LookPath:     lookPath,
		ActiveAgents: []string{"Codex", "Claude Code", "OpenCode", "Antigravity CLI"},
		Catalog:      cat,
	})
	m.width, m.height = 120, 30

	view := m.renderDiscoverInspector(52, 22)
	for _, want := range []string{
		"Dependencies",
		"✓ babysit-pr",
		"○ leaving-pr-comments",
		"Status",
		"○ Not installed",
		"Press enter to install for all 4 agents.",
	} {
		if !strings.Contains(view, want) {
			t.Errorf("Discover inspector missing %q:\n%s", want, view)
		}
	}
	// Must NOT dump the repetitive ~/.path wall when not installed.
	if strings.Contains(view, "~/.agents/skills/full-stop") || strings.Contains(view, "~/.gemini/config/skills/full-stop") {
		t.Errorf("Discover inspector still shows repetitive path wall:\n%s", view)
	}
	// The category line must start flush left.
	for _, line := range strings.Split(stripStyles(view), "\n") {
		if strings.HasPrefix(strings.TrimLeft(line, " "), "General") && strings.HasPrefix(line, " ") {
			t.Errorf("category General has unexpected extra indent:\n%s", view)
		}
	}
}

func TestBrowseGitHubRepoExtractsSiblingDeps(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/t3dotgg/tstack":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"full_name":        "t3dotgg/tstack",
				"default_branch":   "main",
				"stargazers_count": 5300,
			})
		case "/repos/t3dotgg/tstack/git/trees/main":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"truncated": false,
				"tree": []map[string]any{
					{"path": "skills/full-stop/SKILL.md", "type": "blob"},
					{"path": "skills/babysit-pr/SKILL.md", "type": "blob"},
				},
			})
		case "/t3dotgg/tstack/main/skills/full-stop/SKILL.md":
			_, _ = w.Write([]byte("---\nname: full-stop\ndescription: Stop at gate.\n---\nUse `babysit-pr`.\n"))
		case "/t3dotgg/tstack/main/skills/babysit-pr/SKILL.md":
			_, _ = w.Write([]byte("---\nname: babysit-pr\ndescription: Monitor PR.\n---\nWatch CI.\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	oldBase := github.BaseURL
	oldRaw := github.RawBaseURL
	github.BaseURL = srv.URL
	github.RawBaseURL = srv.URL
	t.Cleanup(func() {
		github.BaseURL = oldBase
		github.RawBaseURL = oldRaw
	})

	items, err := browseGitHubRepo(context.Background(), github.Repo{Owner: "t3dotgg", Name: "tstack"})
	if err != nil {
		t.Fatalf("browseGitHubRepo failed: %v", err)
	}
	var got []string
	for _, it := range items {
		if it.Name == "full-stop" {
			got = it.Depends
		}
	}
	if !reflect.DeepEqual(got, []string{"babysit-pr"}) {
		t.Errorf("full-stop Depends = %v, want [babysit-pr]", got)
	}
}

func TestDiscoverDepStatusRespectsConfiguredAgents(t *testing.T) {
	home, cfgPath, statePath, cacheDir, all, dets, lookPath := newInstallTestEnv(t, []string{"claude"})
	// Record babysit-pr as installed ONLY for unselected Codex.
	codexDir := filepath.Join(home, ".agents", "skills", "babysit-pr")
	if err := os.MkdirAll(codexDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(codexDir, "SKILL.md"), []byte("---\nname: babysit-pr\ndescription: PR.\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	st := store.State{Skills: []store.SkillRecord{{
		Name:    "babysit-pr",
		Source:  "t3dotgg/tstack",
		Hash:    "abc",
		Agents:  []string{"codex"},
		Owned:   []string{codexDir},
		Results: map[string]store.Result{"codex": {Path: codexDir, Installed: true}},
	}}}
	cat := &catalog.Catalog{
		Entries: []catalog.Entry{{
			Name:        "full-stop",
			Repo:        "t3dotgg/tstack",
			Path:        "skills/full-stop",
			Description: "Stop at gate.",
			Categories:  []string{"General"},
			Depends:     []string{"babysit-pr"},
		}},
	}
	m := NewModel(Options{
		Home:         home,
		ConfigPath:   cfgPath,
		StatePath:    statePath,
		CacheDir:     cacheDir,
		Config:       store.Config{Agents: []string{"claude"}},
		ConfigFound:  true,
		State:        st,
		AllAgents:    all,
		Detections:   dets,
		LookPath:     lookPath,
		ActiveAgents: []string{"Claude Code"},
		Catalog:      cat,
	})
	m.width, m.height = 120, 30
	view := m.renderDiscoverInspector(52, 22)
	if !strings.Contains(view, "○ babysit-pr") {
		t.Errorf("expected ○ babysit-pr when installed only in unselected Codex:\n%s", view)
	}
}

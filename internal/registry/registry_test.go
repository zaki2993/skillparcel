package registry

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/zaki2993/skillparcel/internal/github"
)

func TestSearch(t *testing.T) {
	status := http.StatusOK
	body := `{
		"skills": [
			{"id":"vercel-labs/agent-skills/react","source":"vercel-labs/agent-skills","skillId":"react","name":"react","installs":100},
			{"id":"Vercel-Labs/agent-skills/react","source":"Vercel-Labs/agent-skills","skillId":"react","name":"React","installs":250},
			{"id":"open.feishu.cn/lark","source":"open.feishu.cn","skillId":"lark","name":"lark","installs":999},
			{"id":"acme/tools/lint","source":"acme/tools","skillId":"lint","name":"lint","installs":50}
		]
	}`
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		if status != http.StatusOK {
			w.WriteHeader(status)
			return
		}
		if r.URL.Path != "/api/search" || r.URL.Query().Get("q") != "react" || r.URL.Query().Get("limit") != "5" {
			t.Errorf("unexpected request: %s", r.URL.RequestURI())
		}
		w.Write([]byte(body))
	}))
	defer srv.Close()

	old := BaseURL
	BaseURL = srv.URL
	t.Cleanup(func() { BaseURL = old })

	// Empty and 1-char queries return nil without calling the server.
	for _, short := range []string{"   ", "a", " é "} {
		res, err := Search(context.Background(), short, 5)
		if err != nil || res != nil {
			t.Fatalf("short Search(%q) = %+v, %v, want nil, nil", short, res, err)
		}
	}
	if calls != 0 {
		t.Fatalf("server called %d times for short queries, want 0", calls)
	}

	res, err := Search(context.Background(), "react", 5)
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 2 {
		t.Fatalf("got %d results, want 2: %+v", len(res), res)
	}
	if res[0].Installs != 250 || res[1].Source != "acme/tools" {
		t.Errorf("unexpected results: %+v", res)
	}

	status = http.StatusBadGateway
	if _, err := Search(context.Background(), "react", 5); err == nil || !strings.Contains(err.Error(), "502") {
		t.Errorf("HTTP error = %v, want 502 error", err)
	}

	status = http.StatusOK
	body = "{invalid"
	if _, err := Search(context.Background(), "react", 5); err == nil || !strings.Contains(err.Error(), "decode") {
		t.Errorf("JSON error = %v, want decode error", err)
	}
}

func TestLookup(t *testing.T) {
	ghSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/acme/exact":
			w.Write([]byte(`{"owner":{"login":"acme"},"name":"exact","default_branch":"main","stargazers_count":500,"description":"Repo desc","license":{"spdx_id":"MIT"},"topics":["docker"]}`))
		case "/repos/acme/exact/git/trees/main":
			w.Write([]byte(`{"tree":[
				{"path":"skills/deploy/SKILL.md","type":"blob"},
				{"path":"skills/other/SKILL.md","type":"blob"}
			]}`))
		case "/repos/acme/root":
			w.Write([]byte(`{"owner":{"login":"acme"},"name":"root","default_branch":"main","stargazers_count":10,"description":"Root fallback"}`))
		case "/repos/acme/root/git/trees/main":
			w.Write([]byte(`{"tree":[{"path":"SKILL.md","type":"blob"}]}`))
		case "/repos/acme/fallback":
			w.Write([]byte(`{"owner":{"login":"acme"},"name":"fallback","default_branch":"main","stargazers_count":25,"description":"Postgres helpers","license":{"spdx_id":"Apache-2.0"}}`))
		case "/repos/acme/fallback/git/trees/main":
			w.Write([]byte(`{"tree":[
				{"path":"skills/one/SKILL.md","type":"blob"},
				{"path":"skills/two/SKILL.md","type":"blob"}
			]}`))
		case "/repos/acme/frontmatter":
			w.Write([]byte(`{"owner":{"login":"acme"},"name":"frontmatter","default_branch":"main","stargazers_count":99,"description":"Repo desc"}`))
		case "/repos/acme/frontmatter/git/trees/main":
			w.Write([]byte(`{"tree":[
				{"path":".github/SKILL.md","type":"blob"},
				{"path":"tests/fake/SKILL.md","type":"blob"},
				{"path":"skills/react-best-practices/SKILL.md","type":"blob"}
			]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer ghSrv.Close()

	rawSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/acme/exact/main/skills/deploy/SKILL.md":
			w.Write([]byte("---\nname: deploy-app\ndescription: Deploy containers with Kubernetes.\n---\n"))
		case "/acme/root/main/SKILL.md":
			w.Write([]byte("---\nname: root-skill\ndescription: Root skill description.\n---\n"))
		case "/acme/frontmatter/main/skills/react-best-practices/SKILL.md":
			w.Write([]byte("---\nname: vercel-react-best-practices\ndescription: React perf guide.\n---\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer rawSrv.Close()

	oldBase, oldRaw := github.BaseURL, github.RawBaseURL
	github.BaseURL, github.RawBaseURL = ghSrv.URL, rawSrv.URL
	t.Cleanup(func() {
		github.BaseURL, github.RawBaseURL = oldBase, oldRaw
	})

	ctx := context.Background()

	d, err := Lookup(ctx, "acme/exact", "deploy")
	if err != nil {
		t.Fatal(err)
	}
	if d.Name != "deploy-app" || d.Path != "skills/deploy" ||
		d.GitHubURL != "https://github.com/acme/exact/tree/main/skills/deploy" ||
		d.Description != "Deploy containers with Kubernetes." ||
		d.Stars != 500 || d.License != "MIT" {
		t.Errorf("exact Lookup = %+v", d)
	}

	// Non-empty skillID that matches neither folder basename nor frontmatter
	// must NOT fall back to an unrelated root SKILL.md.
	noMatchRoot, err := Lookup(ctx, "acme/root", "something")
	if err != nil {
		t.Fatal(err)
	}
	if noMatchRoot.Name != "something" || noMatchRoot.Path != "." ||
		noMatchRoot.GitHubURL != "https://github.com/acme/root" ||
		noMatchRoot.Description != "Root fallback" {
		t.Errorf("mismatched root Lookup = %+v", noMatchRoot)
	}

	// Empty skillID still resolves root SKILL.md.
	root, err := Lookup(ctx, "acme/root", "")
	if err != nil {
		t.Fatal(err)
	}
	if root.Name != "root-skill" || root.Path != "." || root.GitHubURL != "https://github.com/acme/root" {
		t.Errorf("empty skillID root Lookup = %+v", root)
	}

	// Folder != skillID matches via frontmatter name while ignoring hidden/test paths.
	fm, err := Lookup(ctx, "acme/frontmatter", "vercel-react-best-practices")
	if err != nil {
		t.Fatal(err)
	}
	if fm.Name != "vercel-react-best-practices" || fm.Path != "skills/react-best-practices" ||
		fm.Description != "React perf guide." {
		t.Errorf("frontmatter Lookup = %+v", fm)
	}

	fb, err := Lookup(ctx, "acme/fallback", "missing")
	if err != nil {
		t.Fatal(err)
	}
	if fb.Name != "missing" || fb.Path != "." || fb.GitHubURL != "https://github.com/acme/fallback" || fb.Description != "Postgres helpers" {
		t.Errorf("fallback Lookup = %+v", fb)
	}

	if _, err := Lookup(ctx, "not-a-repo", "x"); err == nil {
		t.Error("invalid source succeeded, want error")
	}
	if _, err := Lookup(ctx, "acme/missing", "x"); err == nil {
		t.Error("missing repo succeeded, want error")
	}
}

func TestLookupFrontmatterBeyond25(t *testing.T) {
	type treeEntry struct {
		Path string `json:"path"`
		Type string `json:"type"`
	}
	tree := make([]treeEntry, 32)
	for i := range tree {
		tree[i] = treeEntry{
			Path: fmt.Sprintf("skills/item-%02d/SKILL.md", i),
			Type: "blob",
		}
	}
	treeJSON, err := json.Marshal(map[string]any{"tree": tree})
	if err != nil {
		t.Fatal(err)
	}

	ghSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/acme/many":
			w.Write([]byte(`{"owner":{"login":"acme"},"name":"many","default_branch":"main","stargazers_count":42,"description":"Many skills"}`))
		case "/repos/acme/many/git/trees/main":
			w.Write(treeJSON)
		case "/repos/acme/ignored":
			w.Write([]byte(`{"owner":{"login":"acme"},"name":"ignored","default_branch":"main","stargazers_count":5,"description":"Ignored only"}`))
		case "/repos/acme/ignored/git/trees/main":
			w.Write([]byte(`{"tree":[{"path":".github/SKILL.md","type":"blob"},{"path":"tests/fake/SKILL.md","type":"blob"}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer ghSrv.Close()

	rawSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/acme/many/main/skills/item-28/SKILL.md":
			w.Write([]byte("---\nname: target-beyond-cap\ndescription: Found past index 25.\n---\n"))
		case "/acme/ignored/main/.github/SKILL.md":
			w.Write([]byte("---\nname: fake\ndescription: Should stay ignored.\n---\n"))
		default:
			w.Write([]byte("---\nname: other\ndescription: Not the target.\n---\n"))
		}
	}))
	defer rawSrv.Close()

	oldBase, oldRaw := github.BaseURL, github.RawBaseURL
	github.BaseURL, github.RawBaseURL = ghSrv.URL, rawSrv.URL
	t.Cleanup(func() {
		github.BaseURL, github.RawBaseURL = oldBase, oldRaw
	})

	d, err := Lookup(context.Background(), "acme/many", "target-beyond-cap")
	if err != nil {
		t.Fatal(err)
	}
	if d.Name != "target-beyond-cap" || d.Path != "skills/item-28" || d.Description != "Found past index 25." {
		t.Errorf("Lookup beyond 25 = %+v", d)
	}

	ignored, err := Lookup(context.Background(), "acme/ignored", "fake")
	if err != nil {
		t.Fatal(err)
	}
	if ignored.Path != "." || ignored.Description != "Ignored only" {
		t.Errorf("Lookup ignored-only repo = %+v, want repo fallback", ignored)
	}
}

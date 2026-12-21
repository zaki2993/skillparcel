package registry

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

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

func TestLookupParallelAndCachedRepoSnapshot(t *testing.T) {
	var metaCalls, headTreeCalls atomic.Int32
	metaArrived := make(chan struct{})
	treeArrived := make(chan struct{})

	ghSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/acme/shared":
			if metaCalls.Add(1) == 1 {
				close(metaArrived)
				select {
				case <-treeArrived:
				case <-time.After(2 * time.Second):
					t.Error("FindSkillFiles(HEAD) did not run in parallel with FetchRepoMeta")
				}
			}
			w.Write([]byte(`{"owner":{"login":"acme"},"name":"shared","default_branch":"main","stargazers_count":321,"description":"Shared repo"}`))
		case "/repos/acme/shared/git/trees/HEAD":
			if headTreeCalls.Add(1) == 1 {
				close(treeArrived)
				select {
				case <-metaArrived:
				case <-time.After(2 * time.Second):
					t.Error("FetchRepoMeta did not run in parallel with FindSkillFiles(HEAD)")
				}
			}
			w.Write([]byte(`{"tree":[
				{"path":"skills/alpha/SKILL.md","type":"blob"},
				{"path":"skills/beta/SKILL.md","type":"blob"}
			]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer ghSrv.Close()

	rawSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/acme/shared/main/skills/alpha/SKILL.md":
			w.Write([]byte("---\nname: alpha\ndescription: Alpha skill.\n---\n"))
		case "/acme/shared/main/skills/beta/SKILL.md":
			w.Write([]byte("---\nname: beta\ndescription: Beta skill.\n---\n"))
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

	a, err := Lookup(context.Background(), "acme/shared", "alpha")
	if err != nil {
		t.Fatal(err)
	}
	b, err := Lookup(context.Background(), "acme/shared", "beta")
	if err != nil {
		t.Fatal(err)
	}
	if a.Description != "Alpha skill." || b.Description != "Beta skill." || b.Stars != 321 {
		t.Fatalf("unexpected lookup results: a=%+v b=%+v", a, b)
	}
	if metaCalls.Load() != 1 || headTreeCalls.Load() != 1 {
		t.Fatalf("expected 1 meta and 1 tree call across 2 skills in same repo, got meta=%d tree=%d", metaCalls.Load(), headTreeCalls.Load())
	}
	if !HasCachedRepoSnapshot("acme/shared") {
		t.Fatal("expected HasCachedRepoSnapshot to report true for acme/shared")
	}
}

func TestLookupSpeculativeRawFetchInParallel(t *testing.T) {
	var headRawCalls, branchRawCalls atomic.Int32
	metaStarted := make(chan struct{})
	specRawStarted := make(chan struct{})

	ghSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/acme/spec":
			close(metaStarted)
			select {
			case <-specRawStarted:
			case <-time.After(2 * time.Second):
				t.Error("speculative raw SKILL.md fetch did not run in parallel with FetchRepoMeta")
			}
			w.Write([]byte(`{"owner":{"login":"acme"},"name":"spec","default_branch":"main","stargazers_count":77,"description":"Spec repo"}`))
		case "/repos/acme/spec/git/trees/HEAD":
			w.Write([]byte(`{"tree":[{"path":"skills/fast/SKILL.md","type":"blob"}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer ghSrv.Close()

	rawSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/acme/spec/HEAD/skills/fast/SKILL.md":
			if headRawCalls.Add(1) == 1 {
				close(specRawStarted)
				select {
				case <-metaStarted:
				case <-time.After(2 * time.Second):
					t.Error("FetchRepoMeta did not run in parallel with speculative raw fetch")
				}
			}
			w.Write([]byte("---\nname: fast\ndescription: Loaded in one round trip.\n---\n"))
		case "/acme/spec/main/skills/fast/SKILL.md":
			branchRawCalls.Add(1)
			w.Write([]byte("---\nname: fast\ndescription: Branch fallback.\n---\n"))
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

	d, err := Lookup(context.Background(), "acme/spec", "fast")
	if err != nil {
		t.Fatal(err)
	}
	if d.Description != "Loaded in one round trip." || d.Stars != 77 || d.Path != "skills/fast" {
		t.Fatalf("unexpected speculative Lookup result: %+v", d)
	}
	if headRawCalls.Load() != 1 || branchRawCalls.Load() != 0 {
		t.Fatalf("headRawCalls=%d branchRawCalls=%d, want 1 and 0", headRawCalls.Load(), branchRawCalls.Load())
	}
}

func TestFetchRepoSnapshotCancelNegativeCacheAndNoRetryOn500(t *testing.T) {
	var missingCalls, err500TreeCalls atomic.Int32
	canceledSeen := make(chan struct{}, 1)

	ghSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/acme/slow", "/repos/acme/slow/git/trees/HEAD":
			select {
			case <-r.Context().Done():
				select {
				case canceledSeen <- struct{}{}:
				default:
				}
			case <-time.After(3 * time.Second):
			}
			w.WriteHeader(http.StatusRequestTimeout)
		case "/repos/acme/gone":
			missingCalls.Add(1)
			http.NotFound(w, r)
		case "/repos/acme/gone/git/trees/HEAD":
			http.NotFound(w, r)
		case "/repos/acme/broken-tree":
			w.Write([]byte(`{"owner":{"login":"acme"},"name":"broken-tree","default_branch":"main","stargazers_count":5,"description":"Broken tree"}`))
		case "/repos/acme/broken-tree/git/trees/HEAD", "/repos/acme/broken-tree/git/trees/main":
			err500TreeCalls.Add(1)
			w.WriteHeader(http.StatusInternalServerError)
		default:
			http.NotFound(w, r)
		}
	}))
	defer ghSrv.Close()

	oldBase := github.BaseURL
	github.BaseURL = ghSrv.URL
	t.Cleanup(func() { github.BaseURL = oldBase })

	// Canceling the sole waiter cancels the in-flight snapshot HTTP requests.
	ctx, cancel := context.WithTimeout(context.Background(), 40*time.Millisecond)
	defer cancel()
	if _, err := FetchRepoSnapshot(ctx, github.Repo{Owner: "acme", Name: "slow"}); err == nil {
		t.Fatal("expected canceled snapshot error")
	}
	select {
	case <-canceledSeen:
	case <-time.After(1 * time.Second):
		t.Fatal("expected server request context to cancel when sole waiter canceled")
	}

	// Sequential 404 is negative-cached so a second lookup spends 0 API calls.
	if _, err := FetchRepoSnapshotSequential(context.Background(), github.Repo{Owner: "acme", Name: "gone"}); err == nil {
		t.Fatal("expected 404 error")
	}
	if _, err := FetchRepoSnapshotSequential(context.Background(), github.Repo{Owner: "acme", Name: "gone"}); err == nil {
		t.Fatal("expected cached 404 error")
	}
	if missingCalls.Load() != 1 {
		t.Fatalf("expected 1 API call for negative-cached 404, got %d", missingCalls.Load())
	}

	// Non-404 tree error (500) must NOT retry default_branch and must mark Detail.Partial.
	d, err := Lookup(context.Background(), "acme/broken-tree", "foo")
	if err != nil {
		t.Fatalf("unexpected Lookup error on tree 500: %v", err)
	}
	if !d.Partial {
		t.Errorf("expected Partial=true when tree fetch failed: %+v", d)
	}
	if err500TreeCalls.Load() != 1 {
		t.Fatalf("expected 1 tree call (no retry on 500), got %d", err500TreeCalls.Load())
	}
	if _, ok := LookupCachedRepo(context.Background(), "acme/broken-tree", "foo"); ok {
		t.Fatal("LookupCachedRepo must return false when cached snapshot has TreeErr")
	}
	if _, ok := LookupCachedRepo(context.Background(), "acme/never-seen", "foo"); ok {
		t.Fatal("LookupCachedRepo must return false for uncached repo")
	}
}

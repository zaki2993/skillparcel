package registry

import (
	"context"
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
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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

	// Empty query returns nil without calling the server.
	res, err := Search(context.Background(), "   ", 5)
	if err != nil || res != nil {
		t.Fatalf("empty Search = %+v, %v, want nil, nil", res, err)
	}

	res, err = Search(context.Background(), "react", 5)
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

	root, err := Lookup(ctx, "acme/root", "something")
	if err != nil {
		t.Fatal(err)
	}
	if root.Name != "root-skill" || root.Path != "." || root.GitHubURL != "https://github.com/acme/root" {
		t.Errorf("root Lookup = %+v", root)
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

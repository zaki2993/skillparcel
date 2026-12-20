package main

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zaki2993/skillparcel/internal/catalog"
	"github.com/zaki2993/skillparcel/internal/github"
)

func TestRunBuildsCatalogAndSkipsMissingRepos(t *testing.T) {
	regSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/skills/all-time/0":
			w.Write([]byte(`{
				"hasMore": false,
				"skills": [
					{"source": "acme/web-skills", "skillId": "react-forms", "name": "react-forms", "installs": 1200},
					{"source": "missing/repo", "skillId": "gone", "name": "gone", "installs": 500},
					{"source": "not-a-repo", "skillId": "skip", "name": "skip", "installs": 999},
					{"source": "acme/web-skills", "skillId": "root-only", "name": "root-only", "installs": 200}
				]
			}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer regSrv.Close()

	ghSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/acme/web-skills":
			w.Write([]byte(`{"owner":{"login":"acme"},"name":"web-skills","default_branch":"main","stargazers_count":350,"description":"Web skills fallback","license":{"spdx_id":"MIT"},"topics":["react"]}`))
		case "/repos/acme/web-skills/git/trees/main":
			w.Write([]byte(`{"tree":[
				{"path":"skills/react-forms/SKILL.md","type":"blob"},
				{"path":"skills/other/SKILL.md","type":"blob"}
			]}`))
		case "/repos/anthropics/skills":
			w.Write([]byte(`{"owner":{"login":"anthropics"},"name":"skills","default_branch":"main","stargazers_count":9000,"description":"Official skills","license":{"spdx_id":"Apache-2.0"}}`))
		case "/repos/anthropics/skills/git/trees/main":
			w.Write([]byte(`{"tree":[
				{"path":"SKILL.md","type":"blob"},
				{"path":"skills/pdf/SKILL.md","type":"blob"}
			]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer ghSrv.Close()

	rawSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/acme/web-skills/main/skills/react-forms/SKILL.md":
			w.Write([]byte("---\nname: react-forms\ndescription: Build accessible React forms.\n---\n"))
		case "/anthropics/skills/main/SKILL.md":
			w.Write([]byte("---\nname: anthropic-root\ndescription: \n---\n"))
		case "/anthropics/skills/main/skills/pdf/SKILL.md":
			w.Write([]byte("---\nname: pdf\ndescription: Parse and create PDF documents.\n---\n"))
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

	out := filepath.Join(t.TempDir(), "catalog.json.gz")
	var stderr bytes.Buffer
	cfg := config{
		pages:       2,
		workers:     2,
		out:         out,
		minEntries:  3,
		registryURL: regSrv.URL,
	}
	if err := run(context.Background(), cfg, &stderr); err != nil {
		t.Fatalf("run failed: %v\nstderr:\n%s", err, stderr.String())
	}

	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	cat, err := catalog.ParseGzip(data)
	if err != nil {
		t.Fatal(err)
	}
	if len(cat.Entries) != 3 {
		t.Fatalf("got %d entries, want 3: %+v", len(cat.Entries), cat.Entries)
	}
	// Sorted by stars desc: anthropics (9000) before acme (350).
	if cat.Entries[0].Name != "anthropic-root" || cat.Entries[0].Path != "." || !cat.Entries[0].Official || cat.Entries[0].Description != "Official skills" {
		t.Errorf("entry 0 = %+v", cat.Entries[0])
	}
	if cat.Entries[1].Name != "pdf" || cat.Entries[1].GitHubURL != "https://github.com/anthropics/skills/tree/main/skills/pdf" {
		t.Errorf("entry 1 = %+v", cat.Entries[1])
	}
	if cat.Entries[2].Name != "react-forms" || cat.Entries[2].Installs != 1200 || cat.Entries[2].Official {
		t.Errorf("entry 2 = %+v", cat.Entries[2])
	}
}

func TestRunRefusesBelowMinEntries(t *testing.T) {
	regSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"hasMore":false,"skills":[]}`))
	}))
	defer regSrv.Close()

	ghSrv := httptest.NewServer(http.NotFoundHandler())
	defer ghSrv.Close()
	rawSrv := httptest.NewServer(http.NotFoundHandler())
	defer rawSrv.Close()

	oldBase, oldRaw := github.BaseURL, github.RawBaseURL
	github.BaseURL, github.RawBaseURL = ghSrv.URL, rawSrv.URL
	t.Cleanup(func() {
		github.BaseURL, github.RawBaseURL = oldBase, oldRaw
	})

	out := filepath.Join(t.TempDir(), "catalog.json.gz")
	var stderr bytes.Buffer
	err := run(context.Background(), config{
		pages:       1,
		workers:     1,
		out:         out,
		minEntries:  10,
		registryURL: regSrv.URL,
	}, &stderr)
	if err == nil || !strings.Contains(err.Error(), "fewer than minimum 10") {
		t.Fatalf("err = %v, want minimum entry guard error", err)
	}
	if _, statErr := os.Stat(out); !os.IsNotExist(statErr) {
		t.Errorf("output file was created despite failing -min check: %v", statErr)
	}
}

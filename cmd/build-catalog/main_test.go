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
	"time"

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
	if !strings.Contains(stderr.String(), "skipped repo missing/repo:") {
		t.Errorf("stderr missing skipped repo error log:\n%s", stderr.String())
	}
}

func TestRunFrontmatterMatchFilteringAndInvalidName(t *testing.T) {
	regSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{
			"hasMore": false,
			"skills": [
				{"source": "vercel-labs/agent-skills", "skillId": "vercel-react-best-practices", "name": "vercel-react-best-practices", "installs": 1000000},
				{"source": "acme/bad", "skillId": "nia", "name": "Nia", "installs": 500}
			]
		}`))
	}))
	defer regSrv.Close()

	ghSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/vercel-labs/agent-skills":
			w.Write([]byte(`{"owner":{"login":"vercel-labs"},"name":"agent-skills","default_branch":"main","stargazers_count":5000,"description":"Vercel skills"}`))
		case "/repos/vercel-labs/agent-skills/git/trees/main":
			w.Write([]byte(`{"truncated":true,"tree":[
				{"path":"skills/react-best-practices/SKILL.md","type":"blob"},
				{"path":".github/SKILL.md","type":"blob"},
				{"path":".automations/bot/SKILL.md","type":"blob"},
				{"path":"tests/fixture/SKILL.md","type":"blob"},
				{"path":"skills/template-skill/SKILL.md","type":"blob"}
			]}`))
		case "/repos/acme/bad":
			w.Write([]byte(`{"owner":{"login":"acme"},"name":"bad","default_branch":"main","stargazers_count":100,"description":"Bad names"}`))
		case "/repos/acme/bad/git/trees/main":
			w.Write([]byte(`{"tree":[{"path":"skills/nia/SKILL.md","type":"blob"}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer ghSrv.Close()

	rawSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/vercel-labs/agent-skills/main/skills/react-best-practices/SKILL.md":
			w.Write([]byte("---\nname: vercel-react-best-practices\ndescription: React best practices.\n---\n"))
		case "/acme/bad/main/skills/nia/SKILL.md":
			w.Write([]byte("---\nname: Nia\ndescription: Invalid uppercase name.\n---\n"))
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
	if err := run(context.Background(), config{
		pages:       1,
		workers:     2,
		out:         out,
		minEntries:  1,
		maxDrop:     0.25,
		registryURL: regSrv.URL,
	}, &stderr); err != nil {
		t.Fatalf("run failed: %v\nstderr:\n%s", err, stderr.String())
	}

	if !strings.Contains(stderr.String(), "warning: truncated tree for vercel-labs/agent-skills") {
		t.Errorf("stderr missing truncated tree warning:\n%s", stderr.String())
	}

	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	cat, err := catalog.ParseGzip(data)
	if err != nil {
		t.Fatal(err)
	}
	if len(cat.Entries) != 1 {
		t.Fatalf("got %d entries, want 1: %+v", len(cat.Entries), cat.Entries)
	}
	e := cat.Entries[0]
	if e.Name != "vercel-react-best-practices" || e.Path != "skills/react-best-practices" || e.Installs != 1000000 || !e.Official {
		t.Errorf("entry = %+v", e)
	}
}

func TestRunAbortsOnRateLimit(t *testing.T) {
	regSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"hasMore":false,"skills":[{"source":"acme/one","skillId":"demo","name":"demo","installs":10}]}`))
	}))
	defer regSrv.Close()

	ghSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/repos/acme/one" {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		http.NotFound(w, r)
	}))
	defer ghSrv.Close()

	oldBase := github.BaseURL
	github.BaseURL = ghSrv.URL
	t.Cleanup(func() { github.BaseURL = oldBase })

	out := filepath.Join(t.TempDir(), "catalog.json.gz")
	var stderr bytes.Buffer
	err := run(context.Background(), config{
		pages:       1,
		workers:     1,
		out:         out,
		minEntries:  0,
		maxDrop:     0.25,
		registryURL: regSrv.URL,
	}, &stderr)
	if err == nil || !strings.Contains(err.Error(), "rate limit") {
		t.Fatalf("err = %v, want rate limit abort error", err)
	}
	if _, statErr := os.Stat(out); !os.IsNotExist(statErr) {
		t.Errorf("output file created despite rate limit: %v", statErr)
	}
}

func TestRunSkipsUnchangedAndGuardsShrink(t *testing.T) {
	regSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"hasMore":false,"skills":[{"source":"acme/one","skillId":"demo","name":"demo","installs":10}]}`))
	}))
	defer regSrv.Close()

	ghSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/acme/one":
			w.Write([]byte(`{"owner":{"login":"acme"},"name":"one","default_branch":"main","stargazers_count":50,"description":"Demo"}`))
		case "/repos/acme/one/git/trees/main":
			w.Write([]byte(`{"tree":[{"path":"skills/demo/SKILL.md","type":"blob"}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer ghSrv.Close()

	rawSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/acme/one/main/skills/demo/SKILL.md" {
			w.Write([]byte("---\nname: demo\ndescription: Demo skill.\n---\n"))
			return
		}
		http.NotFound(w, r)
	}))
	defer rawSrv.Close()

	oldBase, oldRaw := github.BaseURL, github.RawBaseURL
	github.BaseURL, github.RawBaseURL = ghSrv.URL, rawSrv.URL
	t.Cleanup(func() {
		github.BaseURL, github.RawBaseURL = oldBase, oldRaw
	})

	out := filepath.Join(t.TempDir(), "catalog.json.gz")
	baseCfg := config{
		pages:       1,
		workers:     1,
		out:         out,
		minEntries:  1,
		maxDrop:     0.25,
		registryURL: regSrv.URL,
	}

	var stderr bytes.Buffer
	if err := run(context.Background(), baseCfg, &stderr); err != nil {
		t.Fatalf("first run failed: %v", err)
	}
	// Backdate mtime to prove unchanged run does not rewrite the file.
	oldTime := time.Date(2025, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := os.Chtimes(out, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}

	stderr.Reset()
	if err := run(context.Background(), baseCfg, &stderr); err != nil {
		t.Fatalf("second run failed: %v", err)
	}
	if !strings.Contains(stderr.String(), "catalog unchanged; keeping existing") {
		t.Errorf("expected unchanged log, got:\n%s", stderr.String())
	}
	info, err := os.Stat(out)
	if err != nil {
		t.Fatal(err)
	}
	if !info.ModTime().Equal(oldTime) {
		t.Errorf("unchanged catalog was rewritten: mtime=%v want=%v", info.ModTime(), oldTime)
	}

	// Write a larger existing catalog to trigger shrink guard.
	bigger := catalog.Catalog{
		GeneratedAt: "2026-01-01T00:00:00Z",
		Entries: []catalog.Entry{
			{Name: "a", Repo: "o/r", Path: "a", GitHubURL: "https://github.com/o/r", Description: "a", Categories: []string{"General"}},
			{Name: "b", Repo: "o/r", Path: "b", GitHubURL: "https://github.com/o/r", Description: "b", Categories: []string{"General"}},
			{Name: "c", Repo: "o/r", Path: "c", GitHubURL: "https://github.com/o/r", Description: "c", Categories: []string{"General"}},
			{Name: "d", Repo: "o/r", Path: "d", GitHubURL: "https://github.com/o/r", Description: "d", Categories: []string{"General"}},
		},
	}
	bigData, err := catalog.EncodeGzip(bigger)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(out, bigData, 0o644); err != nil {
		t.Fatal(err)
	}

	stderr.Reset()
	err = run(context.Background(), baseCfg, &stderr)
	if err == nil || !strings.Contains(err.Error(), "down from 4") {
		t.Fatalf("shrink guard err = %v, want shrink refusal", err)
	}

	forceCfg := baseCfg
	forceCfg.force = true
	stderr.Reset()
	if err := run(context.Background(), forceCfg, &stderr); err != nil {
		t.Fatalf("force run failed: %v", err)
	}
	newData, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	cat, err := catalog.ParseGzip(newData)
	if err != nil || len(cat.Entries) != 1 {
		t.Fatalf("after -force got %d entries, err=%v", len(cat.Entries), err)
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

func TestEntriesEqualComparesDepends(t *testing.T) {
	a := catalog.Entry{Name: "x", Depends: []string{"one"}}
	b := catalog.Entry{Name: "x", Depends: []string{"two"}}
	if entriesEqual(a, b) || !entriesEqual(a, a) {
		t.Error("entriesEqual ignores Depends")
	}
}

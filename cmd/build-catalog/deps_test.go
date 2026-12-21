package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/zaki2993/skillparcel/internal/github"
)

func TestProcessRepoPopulatesCatalogDepends(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/owner/pack":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"full_name":        "owner/pack",
				"default_branch":   "main",
				"stargazers_count": 42,
				"description":      "Pack",
			})
		case "/repos/owner/pack/git/trees/main":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"truncated": false,
				"tree": []map[string]any{
					{"path": "skills/full-stop/SKILL.md", "type": "blob"},
					{"path": "skills/babysit-pr/SKILL.md", "type": "blob"},
				},
			})
		case "/owner/pack/main/skills/full-stop/SKILL.md":
			_, _ = w.Write([]byte("---\nname: full-stop\ndescription: Stop at PR gate.\nrequires: [extra-one]\n---\nUse `babysit-pr`.\n"))
		case "/owner/pack/main/skills/babysit-pr/SKILL.md":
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

	res := processRepo(context.Background(), repoJob{
		key:  "owner/pack",
		repo: github.Repo{Owner: "owner", Name: "pack"},
		seed: true,
	})
	if res.err != nil {
		t.Fatalf("processRepo failed: %v", res.err)
	}
	var got []string
	for _, e := range res.entries {
		if e.Name == "full-stop" {
			got = e.Depends
		}
	}
	want := []string{"babysit-pr", "extra-one"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("full-stop catalog Depends = %v, want %v", got, want)
	}
}

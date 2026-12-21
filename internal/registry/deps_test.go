package registry

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"github.com/zaki2993/skillparcel/internal/github"
)

func TestLookupExtractsSiblingDepsWithoutExtraRequests(t *testing.T) {
	rawRequests := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/repos/t3dotgg/tstack":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"full_name":        "t3dotgg/tstack",
				"default_branch":   "main",
				"stargazers_count": 5300,
				"description":      "Workflow skills",
			})
		case "/repos/t3dotgg/tstack/git/trees/main":
			_ = json.NewEncoder(w).Encode(map[string]any{
				"truncated": false,
				"tree": []map[string]any{
					{"path": "skills/full-stop-dir/SKILL.md", "type": "blob"},
					{"path": "skills/babysit-pr/SKILL.md", "type": "blob"},
					{"path": "skills/leaving-pr-comments/SKILL.md", "type": "blob"},
				},
			})
		case "/t3dotgg/tstack/main/skills/full-stop-dir/SKILL.md":
			rawRequests++
			_, _ = w.Write([]byte("---\nname: full-stop\ndescription: Stop at PR gate.\n---\nOnce open, use `babysit-pr` (not `full-stop-dir`).\n"))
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

	detail, err := Lookup(context.Background(), "t3dotgg/tstack", "full-stop")
	if err != nil {
		t.Fatalf("Lookup failed: %v", err)
	}
	if !reflect.DeepEqual(detail.Depends, []string{"babysit-pr"}) {
		t.Errorf("detail.Depends = %v, want [babysit-pr]", detail.Depends)
	}
	if rawRequests != 1 {
		t.Errorf("expected exactly 1 raw SKILL.md fetch, got %d", rawRequests)
	}
}

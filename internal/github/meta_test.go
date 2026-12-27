package github

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
)

func TestListFolderFilesFiltering(t *testing.T) {
	orig := BaseURL
	t.Cleanup(func() { BaseURL = orig })

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{
			"truncated": false,
			"tree": []map[string]any{
				{"path": "skills/alpha/SKILL.md", "mode": "100644", "type": "blob"},
				{"path": "skills/alpha/bin/run", "mode": "100755", "type": "blob"},
				{"path": "skills/alpha/link", "mode": "120000", "type": "blob"},
				{"path": "skills/alphabeta/SKILL.md", "mode": "100644", "type": "blob"},
				{"path": "skills/alpha/subdir", "mode": "040000", "type": "tree"},
			},
		})
	}))
	defer srv.Close()
	BaseURL = srv.URL

	files, trunc, err := ListFolderFiles(context.Background(), Repo{Owner: "acme", Name: "demo"}, "main", "skills/alpha")
	if err != nil {
		t.Fatalf("ListFolderFiles: %v", err)
	}
	if trunc {
		t.Fatal("expected trunc=false")
	}
	want := []FolderFile{
		{Path: "skills/alpha/SKILL.md", Exec: false},
		{Path: "skills/alpha/bin/run", Exec: true},
	}
	if !slices.Equal(files, want) {
		t.Fatalf("got %+v, want %+v", files, want)
	}

	// Unsafe path and ref must be rejected.
	if _, _, err := ListFolderFiles(context.Background(), Repo{Owner: "acme", Name: "demo"}, "main", "../etc"); err == nil {
		t.Fatal("expected error for unsafe dir")
	}
	if _, _, err := ListFolderFiles(context.Background(), Repo{Owner: "acme", Name: "demo"}, "../bad", "skills/alpha"); err == nil {
		t.Fatal("expected error for unsafe ref")
	}
}

func TestFindSkillFilesSkipsSymlinks(t *testing.T) {
	orig := BaseURL
	t.Cleanup(func() { BaseURL = orig })
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(map[string]any{"tree": []map[string]any{
			{"path": "skills/real/SKILL.md", "mode": "100644", "type": "blob"},
			{"path": "skills/link/SKILL.md", "mode": "120000", "type": "blob"},
		}})
	}))
	defer srv.Close()
	BaseURL = srv.URL
	files, _, err := FindSkillFiles(context.Background(), Repo{Owner: "acme", Name: "demo"}, "main")
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(files, []string{"skills/real/SKILL.md"}) {
		t.Errorf("files = %v", files)
	}
}

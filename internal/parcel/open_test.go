package parcel

import (
	"archive/zip"
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"github.com/zaki2993/skillparcel/internal/github"
	"github.com/zaki2993/skillparcel/internal/skills"
)

func TestFetchLimitsAllBytes(t *testing.T) {
	var archive bytes.Buffer
	zw := zip.NewWriter(&archive)
	w, err := zw.Create("acme-repo/one/SKILL.md")
	if err != nil {
		t.Fatal(err)
	}
	w.Write([]byte("---\nname: one\ndescription: First.\n---\n"))
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.Write(archive.Bytes()) }))
	defer srv.Close()
	oldBase, oldMax := github.BaseURL, maxFetched
	defer func() { github.BaseURL, maxFetched = oldBase, oldMax }()
	github.BaseURL = srv.URL
	t.Setenv("TMPDIR", t.TempDir())

	shared := Shared{Version: 1, Name: "web", Skills: []Entry{{Name: "one",
		Source: "https://github.com/acme/repo/tree/" + strings.Repeat("5", 40) + "/one",
		Hash:   strings.Repeat("0", 64)}}}
	got, err := Fetch(context.Background(), shared, nil)
	if err != nil || got[0].Err != ErrMismatch {
		t.Fatalf("wrong hash: %+v, %v", got, err)
	}
	root := t.TempDir()
	if err := github.Download(context.Background(), got[0].Repo, got[0].SHA, root+"/r"); err != nil {
		t.Fatal(err)
	}
	skill, err := skills.ReadSource(root + "/r/one")
	if err != nil {
		t.Fatal(err)
	}
	shared.Skills[0].Hash = skill.Hash
	if got, err := Fetch(context.Background(), shared, nil); err != nil || got[0].Err != nil {
		t.Fatalf("fetch: %+v, %v", got, err)
	}
	maxFetched = 10
	if got, err := Fetch(context.Background(), shared, nil); err != nil || got[0].Skill != nil || got[0].Err == nil {
		t.Errorf("no limit: %+v, %v", got, err)
	}
	if left, err := os.ReadDir(os.Getenv("TMPDIR")); err != nil || len(left) != 0 {
		t.Errorf("files left in the temporary folder: %v, %v", left, err)
	}
}

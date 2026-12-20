package github

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const sha = "0123456789abcdef0123456789abcdef01234567"

// entry is one file in a test archive. A mode with fs.ModeSymlink makes a
// link to data.
type entry struct {
	name string
	data string
	mode fs.FileMode
}

func makeZip(t *testing.T, entries ...entry) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for _, e := range entries {
		h := &zip.FileHeader{Name: e.name, Method: zip.Deflate}
		mode := e.mode
		if mode == 0 {
			mode = 0o644
			if strings.HasSuffix(e.name, "/") {
				mode = fs.ModeDir | 0o755
			}
		}
		h.SetMode(mode)
		w, err := zw.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(e.data)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestParse(t *testing.T) {
	for arg, want := range map[string]string{
		"owner/repo":                         "owner/repo",
		"https://github.com/owner/repo":      "owner/repo",
		"https://github.com/owner/repo/":     "owner/repo",
		"https://github.com/owner/repo.git":  "owner/repo",
		"my-org/skills.v2":                   "my-org/skills.v2",
		"owner":                              "",
		"owner/repo/extra":                   "",
		"https://github.com/owner/repo/tree": "",
		"http://github.com/owner/repo":       "",
		"-owner/repo":                        "",
		"owner/..":                           "",
		"react forms":                        "",
	} {
		r, ok := Parse(arg)
		if got := r.String(); ok != (want != "") || (ok && got != want) {
			t.Errorf("Parse(%q) = %q, %v, want %q", arg, got, ok, want)
		}
	}
}

func TestExtract(t *testing.T) {
	dest := filepath.Join(t.TempDir(), "repo")
	data := makeZip(t,
		entry{name: "o-r-abc/"},
		entry{name: "o-r-abc/skills/demo/SKILL.md", data: "hello"},
		entry{name: "o-r-abc/skills/demo/run.sh", data: "echo", mode: 0o755},
		entry{name: "o-r-abc/skills/demo/link", data: "/etc/passwd", mode: fs.ModeSymlink | 0o777},
	)
	if err := extract(data, dest); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(dest, "skills", "demo", "SKILL.md")); err != nil || string(b) != "hello" {
		t.Errorf("SKILL.md = %q, %v", b, err)
	}
	if info, err := os.Stat(filepath.Join(dest, "skills", "demo", "run.sh")); err != nil || info.Mode().Perm() != 0o755 {
		t.Errorf("run.sh mode = %v, %v", info, err)
	}
	if target, err := os.Readlink(filepath.Join(dest, "skills", "demo", "link")); err != nil || target != "/etc/passwd" {
		t.Errorf("link = %q, %v", target, err)
	}
}

func TestExtractRefusesUnsafeArchives(t *testing.T) {
	for name, entries := range map[string][]entry{
		"parent path":     {{name: "o-r-abc/"}, {name: "o-r-abc/../evil", data: "x"}},
		"inner parent":    {{name: "o-r-abc/a/../../evil", data: "x"}},
		"absolute path":   {{name: "/etc/evil", data: "x"}},
		"parent top":      {{name: "../evil", data: "x"}},
		"backslash":       {{name: "o-r-abc/a\\..\\evil", data: "x"}},
		"two top folders": {{name: "o-r-abc/a", data: "x"}, {name: "other/b", data: "x"}},
		"same file twice": {{name: "o-r-abc/a", data: "x"}, {name: "o-r-abc/a", data: "y"}},
		"file under link": {{name: "o-r-abc/d", data: "/tmp", mode: fs.ModeSymlink | 0o777}, {name: "o-r-abc/d", data: "x"}},
		"link under link": {{name: "o-r-abc/d", data: "..", mode: fs.ModeSymlink | 0o777}, {name: "o-r-abc/d/evil", data: "x", mode: fs.ModeSymlink | 0o777}},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			dest := filepath.Join(root, "repo")
			if err := extract(makeZip(t, entries...), dest); err == nil {
				t.Error("extract succeeded")
			}
			if _, err := os.Lstat(filepath.Join(root, "evil")); err == nil {
				t.Error("extract wrote outside the folder")
			}
		})
	}
}

func TestExtractLimits(t *testing.T) {
	oldEntries, oldExtracted := maxEntries, maxExtracted
	t.Cleanup(func() { maxEntries, maxExtracted = oldEntries, oldExtracted })

	maxEntries = 2
	data := makeZip(t, entry{name: "o-r-abc/a", data: "x"}, entry{name: "o-r-abc/b", data: "x"}, entry{name: "o-r-abc/c", data: "x"})
	if err := extract(data, filepath.Join(t.TempDir(), "repo")); err == nil || !strings.Contains(err.Error(), "more than 2 entries") {
		t.Errorf("entries: err = %v", err)
	}

	maxEntries, maxExtracted = oldEntries, 10
	data = makeZip(t, entry{name: "o-r-abc/a", data: "123456"}, entry{name: "o-r-abc/b", data: "123456"})
	if err := extract(data, filepath.Join(t.TempDir(), "repo")); err == nil || !strings.Contains(err.Error(), "holds more than") {
		t.Errorf("size: err = %v", err)
	}
}

func TestResolveAndDownload(t *testing.T) {
	archive := makeZip(t, entry{name: "o-r-abc/SKILL.md", data: "hi"})
	status := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if status != http.StatusOK {
			w.WriteHeader(status)
			return
		}
		switch r.URL.Path {
		case "/repos/o/r/commits/HEAD":
			if r.Header.Get("Accept") != "application/vnd.github.sha" {
				t.Errorf("Accept = %q", r.Header.Get("Accept"))
			}
			w.Write([]byte(sha))
		case "/repos/o/r/zipball/" + sha:
			w.Write(archive)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	old := BaseURL
	BaseURL = srv.URL
	t.Cleanup(func() { BaseURL = old })

	ctx := context.Background()
	repo := Repo{"o", "r"}
	got, err := Resolve(ctx, repo)
	if err != nil || got != sha {
		t.Fatalf("Resolve = %q, %v", got, err)
	}
	dest := filepath.Join(t.TempDir(), "r")
	if err := Download(ctx, repo, sha, dest); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dest, "SKILL.md")); string(b) != "hi" {
		t.Errorf("SKILL.md = %q", b)
	}

	oldArchive := maxArchive
	maxArchive = 10
	err = Download(ctx, repo, sha, filepath.Join(t.TempDir(), "r"))
	maxArchive = oldArchive
	if err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Errorf("large archive: err = %v", err)
	}

	for code, want := range map[int]string{
		http.StatusNotFound:            "no public repository o/r",
		http.StatusForbidden:           "GitHub refused access to o/r",
		http.StatusTooManyRequests:     "60 requests per hour without a token",
		http.StatusConflict:            "has no commits",
		http.StatusInternalServerError: "GitHub answered 500",
	} {
		status = code
		_, err := Resolve(ctx, repo)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("status %d: err = %v, want %q", code, err, want)
		}
		if code == http.StatusNotFound && !errors.Is(err, ErrNotFound) {
			t.Errorf("status 404: err = %v, want ErrNotFound", err)
		}
	}
}

func TestGitHubTokenHeader(t *testing.T) {
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		w.Write([]byte(sha))
	}))
	defer srv.Close()

	old := BaseURL
	BaseURL = srv.URL
	t.Cleanup(func() { BaseURL = old })

	t.Setenv("GITHUB_TOKEN", "")
	if _, err := Resolve(context.Background(), Repo{"o", "r"}); err != nil {
		t.Fatal(err)
	}
	if gotAuth != "" {
		t.Errorf("Authorization with empty token = %q, want empty", gotAuth)
	}

	t.Setenv("GITHUB_TOKEN", "secret-token")
	if _, err := Resolve(context.Background(), Repo{"o", "r"}); err != nil {
		t.Fatal(err)
	}
	if gotAuth != "Bearer secret-token" {
		t.Errorf("Authorization with token = %q, want %q", gotAuth, "Bearer secret-token")
	}
}

func TestUnauthorizedTokenRetry(t *testing.T) {
	var auths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		auths = append(auths, auth)
		if auth != "" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Write([]byte(sha))
	}))
	defer srv.Close()

	old := BaseURL
	BaseURL = srv.URL
	t.Cleanup(func() { BaseURL = old })

	t.Setenv("GITHUB_TOKEN", "stale-token")
	got, err := Resolve(context.Background(), Repo{"o", "r"})
	if err != nil || got != sha {
		t.Fatalf("Resolve after 401 retry = %q, %v; want %q, nil", got, err, sha)
	}
	if len(auths) != 2 || auths[0] != "Bearer stale-token" || auths[1] != "" {
		t.Errorf("Authorization headers = %q, want [\"Bearer stale-token\" \"\"]", auths)
	}
}

func TestRateLimitErrorMessages(t *testing.T) {
	var (
		status  int
		headers map[string]string
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for k, v := range headers {
			w.Header().Set(k, v)
		}
		w.WriteHeader(status)
	}))
	defer srv.Close()

	old := BaseURL
	BaseURL = srv.URL
	t.Cleanup(func() { BaseURL = old })

	rateLimitedCases := []struct {
		name    string
		status  int
		headers map[string]string
	}{
		{"429", http.StatusTooManyRequests, nil},
		{"403 remaining 0", http.StatusForbidden, map[string]string{"X-RateLimit-Remaining": "0"}},
		{"403 retry-after", http.StatusForbidden, map[string]string{"Retry-After": "60"}},
	}
	for _, tc := range rateLimitedCases {
		t.Run(tc.name, func(t *testing.T) {
			status, headers = tc.status, tc.headers
			t.Setenv("GITHUB_TOKEN", "")
			_, err := Resolve(context.Background(), Repo{"o", "r"})
			if err == nil || !errors.Is(err, ErrRateLimited) || !strings.Contains(err.Error(), "60 requests per hour without a token, try again later") {
				t.Errorf("anon: err = %v", err)
			}

			t.Setenv("GITHUB_TOKEN", "valid-token")
			_, err = Resolve(context.Background(), Repo{"o", "r"})
			if err == nil || !errors.Is(err, ErrRateLimited) || !strings.Contains(err.Error(), "check GITHUB_TOKEN quota or permissions") {
				t.Errorf("auth: err = %v", err)
			}
		})
	}

	t.Run("plain 403", func(t *testing.T) {
		status, headers = http.StatusForbidden, nil
		t.Setenv("GITHUB_TOKEN", "")
		_, err := Resolve(context.Background(), Repo{"o", "r"})
		if err == nil {
			t.Fatal("expected error for plain 403")
		}
		if errors.Is(err, ErrRateLimited) {
			t.Errorf("plain 403 wrapped ErrRateLimited: %v", err)
		}
		if !strings.Contains(err.Error(), "GitHub refused access to o/r") {
			t.Errorf("plain 403 err = %v", err)
		}
	})
}

func TestSafeRejectsControlChars(t *testing.T) {
	for _, bad := range []string{"a\nb", "a\rb", "a\tb", "a\x00b", "a\x1fb", "a\x7fb"} {
		if safe(bad) {
			t.Errorf("safe(%q) = true, want false", bad)
		}
	}
	if !safe("skills/my-skill/SKILL.md") {
		t.Error("safe rejected valid path")
	}
}

func TestRepoTreeEscapesRef(t *testing.T) {
	r := Repo{Owner: "o", Name: "r"}
	got := r.Tree("feat/a#b?c", "skills/my skill")
	want := "https://github.com/o/r/tree/feat/a%23b%3Fc/skills/my%20skill"
	if got != want {
		t.Errorf("Tree = %q, want %q", got, want)
	}
	if root := r.Tree("feat/a#b?c", "."); root != "https://github.com/o/r" {
		t.Errorf("Tree(.) = %q, want repo URL", root)
	}
}

func TestFetchRepoMeta(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/Owner/Repo" {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(`{
			"owner": {"login": "Owner"},
			"name": "Repo",
			"default_branch": "main",
			"stargazers_count": 4200,
			"description": "  Great skills  ",
			"license": {"spdx_id": "MIT"},
			"topics": ["ai", "agents"]
		}`))
	}))
	defer srv.Close()

	old := BaseURL
	BaseURL = srv.URL
	t.Cleanup(func() { BaseURL = old })

	meta, err := FetchRepoMeta(context.Background(), Repo{"Owner", "Repo"})
	if err != nil {
		t.Fatal(err)
	}
	if meta.Owner != "Owner" || meta.Name != "Repo" || meta.DefaultBranch != "main" ||
		meta.Stars != 4200 || meta.Description != "Great skills" || meta.License != "MIT" ||
		strings.Join(meta.Topics, ",") != "ai,agents" {
		t.Errorf("unexpected meta: %+v", meta)
	}
}

func TestFetchRepoMetaSkipsNoAssertionLicense(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"owner":{"login":"o"},"name":"r","default_branch":"main","license":{"spdx_id":"NOASSERTION"}}`))
	}))
	defer srv.Close()

	old := BaseURL
	BaseURL = srv.URL
	t.Cleanup(func() { BaseURL = old })

	meta, err := FetchRepoMeta(context.Background(), Repo{"o", "r"})
	if err != nil {
		t.Fatal(err)
	}
	if meta.License != "" {
		t.Errorf("License = %q, want empty for NOASSERTION", meta.License)
	}
}

func TestFindSkillFiles(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/o/r/git/trees/release/v1" || r.URL.RawQuery != "recursive=1" {
			t.Errorf("unexpected request: %s", r.URL.RequestURI())
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(`{
			"truncated": true,
			"tree": [
				{"path": "skills/zeta/SKILL.md", "type": "blob"},
				{"path": "SKILL.md", "type": "blob"},
				{"path": "skills/alpha/SKILL.md", "type": "blob"},
				{"path": "skills/dir/SKILL.md", "type": "tree"},
				{"path": "skills/readme/README.md", "type": "blob"},
				{"path": "../escape/SKILL.md", "type": "blob"},
				{"path": "a\\b/SKILL.md", "type": "blob"}
			]
		}`))
	}))
	defer srv.Close()

	old := BaseURL
	BaseURL = srv.URL
	t.Cleanup(func() { BaseURL = old })

	got, truncated, err := FindSkillFiles(context.Background(), Repo{"o", "r"}, "release/v1")
	if err != nil {
		t.Fatal(err)
	}
	if !truncated {
		t.Error("FindSkillFiles truncated = false, want true")
	}
	want := "SKILL.md skills/alpha/SKILL.md skills/zeta/SKILL.md"
	if strings.Join(got, " ") != want {
		t.Errorf("FindSkillFiles = %q, want %q", strings.Join(got, " "), want)
	}
}

func TestFetchRawFile(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.EscapedPath() {
		case "/o/r/main/skills/my%20skill/SKILL.md":
			w.Write([]byte("---\nname: demo\ndescription: hi\n---\n"))
		case "/o/r/main/big/SKILL.md":
			w.Write(bytes.Repeat([]byte("a"), maxRawFile+1))
		case "/o/r/main/missing/SKILL.md":
			http.NotFound(w, r)
		default:
			t.Errorf("unexpected raw path: %s", r.URL.EscapedPath())
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	old := RawBaseURL
	RawBaseURL = srv.URL
	t.Cleanup(func() { RawBaseURL = old })

	ctx := context.Background()
	repo := Repo{"o", "r"}

	data, err := FetchRawFile(ctx, repo, "main", "skills/my skill/SKILL.md")
	if err != nil || !strings.Contains(string(data), "name: demo") {
		t.Errorf("FetchRawFile valid = %q, %v", data, err)
	}
	if _, err := FetchRawFile(ctx, repo, "main", "big/SKILL.md"); err == nil || !strings.Contains(err.Error(), "256 KB") {
		t.Errorf("FetchRawFile big = %v, want size limit error", err)
	}
	if _, err := FetchRawFile(ctx, repo, "main", "missing/SKILL.md"); err == nil {
		t.Error("FetchRawFile missing succeeded, want error")
	}
	for _, bad := range []string{"", "../secret", "/etc/passwd", `a\b`} {
		if _, err := FetchRawFile(ctx, repo, "main", bad); err == nil {
			t.Errorf("FetchRawFile(%q) succeeded, want unsafe path error", bad)
		}
	}
	if _, err := FetchRawFile(ctx, repo, "../main", "SKILL.md"); err == nil {
		t.Error("FetchRawFile with unsafe ref succeeded, want error")
	}
}

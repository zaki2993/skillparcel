// Package github resolves a public GitHub repository to one commit and
// fetches the archive of that exact commit.
package github

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"
)

// ErrRateLimited reports that GitHub rejected a request due to rate limiting
// (HTTP 429, or HTTP 403 with rate-limit headers).
var ErrRateLimited = errors.New("GitHub rate limited")

// ErrNotFound reports that GitHub has no public repository at the requested
// path (HTTP 404).
var ErrNotFound = errors.New("repository not found")

// BaseURL is the GitHub API address. Tests replace it.
var BaseURL = "https://api.github.com"

// Limits for one repository archive. They stop a huge download or a zip
// bomb. Tests lower them.
var (
	maxArchive   int64 = 100 << 20
	maxExtracted int64 = 200 << 20
	maxEntries         = 20000
)

func newHTTPClient(timeout time.Duration) *http.Client {
	tr, ok := http.DefaultTransport.(*http.Transport)
	if ok {
		cloned := tr.Clone()
		cloned.MaxIdleConns = 64
		cloned.MaxIdleConnsPerHost = 16
		cloned.IdleConnTimeout = 90 * time.Second
		cloned.ForceAttemptHTTP2 = true
		return &http.Client{Timeout: timeout, Transport: cloned}
	}
	return &http.Client{Timeout: timeout}
}

var client = newHTTPClient(2 * time.Minute)

var (
	warmMu   sync.Mutex
	lastWarm time.Time
)

const warmCooldown = 60 * time.Second

// WarmUp pre-dials TLS and HTTP/2 connections to api.github.com (/rate_limit,
// which uses zero API quota) and raw.githubusercontent.com. It runs only
// against the default public GitHub hosts and at most once per minute.
func WarmUp(ctx context.Context) {
	if BaseURL != "https://api.github.com" || RawBaseURL != "https://raw.githubusercontent.com" {
		return
	}
	warmMu.Lock()
	if time.Since(lastWarm) < warmCooldown {
		warmMu.Unlock()
		return
	}
	lastWarm = time.Now()
	warmMu.Unlock()

	warmClient := &http.Client{
		Timeout:   5 * time.Second,
		Transport: client.Transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, BaseURL+"/rate_limit", nil)
		if err != nil {
			return
		}
		req.Header.Set("User-Agent", "skillparcel")
		req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
		if token := strings.TrimSpace(os.Getenv("GITHUB_TOKEN")); token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := warmClient.Do(req)
		if err != nil {
			return
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 8<<10))
		resp.Body.Close()
	}()
	go func() {
		defer wg.Done()
		req, err := http.NewRequestWithContext(ctx, http.MethodHead, RawBaseURL+"/", nil)
		if err != nil {
			return
		}
		req.Header.Set("User-Agent", "skillparcel")
		resp, err := warmClient.Do(req)
		if err != nil {
			return
		}
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
		resp.Body.Close()
	}()
	wg.Wait()
}

var (
	ownerPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9-]{0,38}$`)
	namePattern  = regexp.MustCompile(`^[A-Za-z0-9._-]{1,100}$`)
	shaPattern   = regexp.MustCompile(`^[0-9a-f]{40}$`)
)

// Repo is a public GitHub repository.
type Repo struct {
	Owner, Name string
}

func (r Repo) String() string { return r.Owner + "/" + r.Name }

// URL returns the repository's web address.
func (r Repo) URL() string { return "https://github.com/" + r.String() }

// Tree returns the web address of the folder p at ref. For the top folder
// ".", it returns the repository's address.
func (r Repo) Tree(ref, p string) string {
	if p == "." {
		return r.URL()
	}
	return r.URL() + "/tree/" + escapeSlashPath(ref) + "/" + escapeSlashPath(p)
}

// Parse returns the repository in arg, which is owner/repo or the
// repository's https://github.com URL. ok is false for any other text.
func Parse(arg string) (r Repo, ok bool) {
	s := arg
	if rest, found := strings.CutPrefix(s, "https://github.com/"); found {
		s = strings.TrimSuffix(strings.TrimSuffix(rest, "/"), ".git")
	}
	owner, name, found := strings.Cut(s, "/")
	if !found || !ownerPattern.MatchString(owner) || !namePattern.MatchString(name) || name == "." || name == ".." {
		return Repo{}, false
	}
	return Repo{owner, name}, true
}

// Resolve returns the commit SHA of the repository's default branch now.
func Resolve(ctx context.Context, r Repo) (string, error) {
	resp, err := get(ctx, r, "/commits/HEAD", "application/vnd.github.sha")
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 100))
	if err != nil {
		return "", err
	}
	sha := strings.TrimSpace(string(body))
	if !shaPattern.MatchString(sha) {
		return "", errors.New("GitHub did not return a commit")
	}
	return sha, nil
}

// Download fetches the archive of commit sha and extracts it into dest,
// which must not exist yet. It refuses unsafe paths and large archives.
func Download(ctx context.Context, r Repo, sha, dest string) error {
	if !shaPattern.MatchString(sha) {
		return fmt.Errorf("%q is not a commit SHA", sha)
	}
	resp, err := get(ctx, r, "/zipball/"+sha, "application/vnd.github+json")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxArchive+1))
	if err != nil {
		return fmt.Errorf("cannot download the archive: %w", err)
	}
	if int64(len(data)) > maxArchive {
		return fmt.Errorf("the repository archive is larger than %d MB", maxArchive>>20)
	}
	return extract(data, dest)
}

// get sends a GET request for the repository path p and checks the status.
// If GITHUB_TOKEN is set and GitHub returns 401 Unauthorized, it retries once
// without the Authorization header so a stale token never breaks public reads.
func get(ctx context.Context, r Repo, p, accept string) (*http.Response, error) {
	token := strings.TrimSpace(os.Getenv("GITHUB_TOKEN"))
	do := func(useAuth bool) (*http.Response, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, BaseURL+"/repos/"+r.Owner+"/"+r.Name+p, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Accept", accept)
		req.Header.Set("User-Agent", "skillparcel")
		req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
		if useAuth && token != "" {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		resp, err := client.Do(req)
		if err != nil {
			return nil, fmt.Errorf("cannot reach GitHub: %w", err)
		}
		return resp, nil
	}

	usedAuth := token != ""
	resp, err := do(usedAuth)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode == http.StatusUnauthorized && usedAuth {
		resp.Body.Close()
		usedAuth = false
		resp, err = do(false)
		if err != nil {
			return nil, err
		}
	}
	if resp.StatusCode == http.StatusOK {
		return resp, nil
	}
	resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusNotFound:
		return nil, fmt.Errorf("GitHub has no public repository %s: %w", r, ErrNotFound)
	case http.StatusConflict, http.StatusUnprocessableEntity:
		return nil, fmt.Errorf("the repository %s has no commits", r)
	case http.StatusTooManyRequests:
		return nil, rateLimitError(usedAuth)
	case http.StatusForbidden:
		if resp.Header.Get("X-RateLimit-Remaining") == "0" || resp.Header.Get("Retry-After") != "" {
			return nil, rateLimitError(usedAuth)
		}
		return nil, fmt.Errorf("GitHub refused access to %s (%s)", r, resp.Status)
	default:
		return nil, fmt.Errorf("GitHub answered %s", resp.Status)
	}
}

func rateLimitError(usedToken bool) error {
	if usedToken {
		return fmt.Errorf("%w: check GITHUB_TOKEN quota or permissions", ErrRateLimited)
	}
	return fmt.Errorf("%w: GitHub allows 60 requests per hour without a token, try again later", ErrRateLimited)
}

// extract writes the archive into dest. GitHub puts every entry under one
// top folder, which extract leaves out.
func extract(data []byte, dest string) error {
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return fmt.Errorf("the archive is not a valid ZIP file: %w", err)
	}
	if len(zr.File) > maxEntries {
		return fmt.Errorf("the archive has more than %d entries", maxEntries)
	}
	if err := os.Mkdir(dest, 0o755); err != nil {
		return err
	}
	var links []*zip.File
	var top string
	var total int64
	for _, f := range zr.File {
		first, rest, _ := strings.Cut(f.Name, "/")
		if top == "" {
			top = first
		}
		rel := strings.TrimSuffix(rest, "/")
		if first != top || first == "" || first == "." || first == ".." || !safe(rel) {
			return fmt.Errorf("the archive has an unsafe path %q", f.Name)
		}
		if rel == "" {
			continue
		}
		target := filepath.Join(dest, filepath.FromSlash(rel))
		mode := f.Mode()
		switch {
		case mode.IsDir():
			err = os.MkdirAll(target, 0o755)
		case mode&fs.ModeSymlink != 0:
			links = append(links, f)
		case mode.IsRegular():
			var n int64
			n, err = writeFile(f, target, maxExtracted-total)
			total += n
		default:
			err = fmt.Errorf("the archive has a special file %q", f.Name)
		}
		if err != nil {
			return err
		}
	}
	// Make the links last, so that no file above is written through one.
	// The skill checks refuse a skill that holds a link.
	for _, f := range links {
		rel := strings.TrimSuffix(strings.SplitN(f.Name, "/", 2)[1], "/")
		rc, err := f.Open()
		if err != nil {
			return err
		}
		link, err := io.ReadAll(io.LimitReader(rc, 4096))
		rc.Close()
		if err != nil {
			return err
		}
		// A link under another link could land outside dest. On a disk that
		// ignores case, links D and d/x make the same path.
		if underLink(dest, rel) {
			return fmt.Errorf("the archive has a link inside a link %q", f.Name)
		}
		target := filepath.Join(dest, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
			return err
		}
		if err := os.Symlink(string(link), target); err != nil {
			return err
		}
	}
	return nil
}

// underLink reports whether a folder between dest and rel is a link.
func underLink(dest, rel string) bool {
	dir := dest
	for _, part := range strings.Split(path.Dir(rel), "/") {
		if part == "." {
			break
		}
		dir = filepath.Join(dir, part)
		if info, err := os.Lstat(dir); err == nil && info.Mode()&fs.ModeSymlink != 0 {
			return true
		}
	}
	return false
}

// writeFile writes the archive entry f to a new file at target. It writes
// at most limit bytes and returns the number written.
func writeFile(f *zip.File, target string, limit int64) (int64, error) {
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return 0, err
	}
	perm := fs.FileMode(0o644)
	if f.Mode()&0o111 != 0 {
		perm = 0o755
	}
	rc, err := f.Open()
	if err != nil {
		return 0, err
	}
	defer rc.Close()
	out, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return 0, err
	}
	n, err := io.Copy(out, io.LimitReader(rc, limit+1))
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err == nil && n > limit {
		err = fmt.Errorf("the archive holds more than %d MB", maxExtracted>>20)
	}
	return n, err
}

// safe reports whether rel stays inside the archive's top folder. An empty
// rel is the top folder itself.
func safe(rel string) bool {
	if rel == "" {
		return true
	}
	for _, r := range rel {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return !strings.ContainsRune(rel, '\\') && !path.IsAbs(rel) && path.Clean(rel) == rel &&
		rel != ".." && !strings.HasPrefix(rel, "../")
}

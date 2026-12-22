// Package registry searches the live skills.sh index and looks up skill
// details on GitHub.
package registry

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/zaki2993/skillparcel/internal/catalog"
	"github.com/zaki2993/skillparcel/internal/github"
	"github.com/zaki2993/skillparcel/internal/skills"
)

// BaseURL is the skills.sh API base address. Tests replace it.
var BaseURL = "https://skills.sh"

const (
	defaultSearchLimit   = 20
	maxSearchBytes       = 4 << 20
	frontmatterBatchSize = 12
	maxFrontmatterScan   = 200
	repoSnapshotTTL      = 5 * time.Minute
	repoNegativeTTL      = 60 * time.Second
	repoRateLimitTTL     = 60 * time.Second
	repoSnapshotMaxSize  = 128
	repoSnapshotTimeout  = 20 * time.Second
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

var httpClient = newHTTPClient(15 * time.Second)

var (
	warmMu   sync.Mutex
	lastWarm time.Time
)

const warmCooldown = 60 * time.Second

// WarmUp pre-dials TLS and HTTP/2 connections to skills.sh and GitHub so the
// first live search and detail lookup skip cold handshake latency. It runs
// only against the default skills.sh host and at most once per minute.
func WarmUp(ctx context.Context) {
	if BaseURL != "https://skills.sh" {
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
		Transport: httpClient.Transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		req, err := http.NewRequestWithContext(ctx, http.MethodHead, BaseURL+"/favicon.ico", nil)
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
	go func() {
		defer wg.Done()
		github.WarmUp(ctx)
	}()
	wg.Wait()
}

// HasCachedRepoSnapshot reports whether source has a fresh cached RepoSnapshot
// with a valid file tree in memory, meaning lookups for skills in that repo
// need zero GitHub API calls.
func HasCachedRepoSnapshot(source string) bool {
	repo, ok := github.Parse(source)
	if !ok {
		return false
	}
	key := repoCacheKey(repo)
	repoCacheMu.Lock()
	cached, exists := repoCache[key]
	repoCacheMu.Unlock()
	return exists && cached.err == nil && cached.snap.TreeErr == nil && time.Now().Before(cached.expiresAt)
}

// RepoSnapshot caches repository metadata and filtered SKILL.md paths for one
// GitHub repository.
type RepoSnapshot struct {
	Meta    github.RepoMeta
	Files   []string
	TreeErr error
}

type cachedRepoSnapshot struct {
	snap      RepoSnapshot
	err       error
	expiresAt time.Time
}

type repoSnapshotCall struct {
	done    chan struct{}
	cancel  context.CancelFunc
	waiters int
	snap    RepoSnapshot
	err     error
}

var (
	repoCacheMu    sync.Mutex
	repoCache      = make(map[string]cachedRepoSnapshot)
	repoInFlight   = make(map[string]*repoSnapshotCall)
	rateLimitUntil = make(map[string]time.Time)
)

func baseCacheKey() string {
	return strings.ToLower(strings.TrimRight(github.BaseURL, "/"))
}

func repoCacheKey(repo github.Repo) string {
	return baseCacheKey() + "\x00" + strings.ToLower(repo.String())
}

func cloneRepoSnapshot(s RepoSnapshot) RepoSnapshot {
	meta := s.Meta
	meta.Topics = slices.Clone(s.Meta.Topics)
	return RepoSnapshot{
		Meta:    meta,
		Files:   slices.Clone(s.Files),
		TreeErr: s.TreeErr,
	}
}

func evictRepoCacheLocked(now time.Time) {
	for k, v := range repoCache {
		if !now.Before(v.expiresAt) {
			delete(repoCache, k)
		}
	}
	for len(repoCache) >= repoSnapshotMaxSize {
		var oldestKey string
		var oldestAt time.Time
		for k, v := range repoCache {
			if oldestKey == "" || v.expiresAt.Before(oldestAt) {
				oldestKey = k
				oldestAt = v.expiresAt
			}
		}
		if oldestKey == "" {
			break
		}
		delete(repoCache, oldestKey)
	}
}

// FetchRepoSnapshot fetches repository metadata and SKILL.md paths in parallel
// and caches successful results in memory for 5 minutes.
func FetchRepoSnapshot(ctx context.Context, repo github.Repo) (RepoSnapshot, error) {
	return fetchRepoSnapshot(ctx, repo, true)
}

// FetchRepoSnapshotSequential fetches repository metadata before the file tree
// so nonexistent repositories spend only 1 GitHub API call instead of 2.
func FetchRepoSnapshotSequential(ctx context.Context, repo github.Repo) (RepoSnapshot, error) {
	return fetchRepoSnapshot(ctx, repo, false)
}

func fetchRepoSnapshot(ctx context.Context, repo github.Repo, parallel bool) (RepoSnapshot, error) {
	if err := ctx.Err(); err != nil {
		return RepoSnapshot{}, err
	}
	key := repoCacheKey(repo)
	baseKey := baseCacheKey()
	now := time.Now()

	repoCacheMu.Lock()
	if cached, ok := repoCache[key]; ok && now.Before(cached.expiresAt) {
		snap, err := cloneRepoSnapshot(cached.snap), cached.err
		repoCacheMu.Unlock()
		return snap, err
	}
	if until, ok := rateLimitUntil[baseKey]; ok && now.Before(until) {
		repoCacheMu.Unlock()
		return RepoSnapshot{}, github.ErrRateLimited
	}
	if call, ok := repoInFlight[key]; ok {
		call.waiters++
		repoCacheMu.Unlock()
		return waitRepoSnapshotCall(ctx, key, call)
	}
	fetchCtx, cancel := context.WithTimeout(context.Background(), repoSnapshotTimeout)
	call := &repoSnapshotCall{
		done:    make(chan struct{}),
		cancel:  cancel,
		waiters: 1,
	}
	repoInFlight[key] = call
	repoCacheMu.Unlock()

	go func() {
		defer cancel()

		var (
			meta    github.RepoMeta
			metaErr error
			files   []string
			treeErr error
		)
		if parallel {
			var wg sync.WaitGroup
			wg.Add(2)
			go func() {
				defer wg.Done()
				meta, metaErr = github.FetchRepoMeta(fetchCtx, repo)
			}()
			go func() {
				defer wg.Done()
				files, _, treeErr = github.FindSkillFiles(fetchCtx, repo, "HEAD")
			}()
			wg.Wait()
		} else {
			meta, metaErr = github.FetchRepoMeta(fetchCtx, repo)
			if metaErr == nil {
				canonical := github.Repo{Owner: meta.Owner, Name: meta.Name}
				ref := cmp.Or(meta.DefaultBranch, "HEAD")
				files, _, treeErr = github.FindSkillFiles(fetchCtx, canonical, ref)
			}
		}

		if metaErr != nil {
			call.err = metaErr
		} else {
			canonical := github.Repo{Owner: meta.Owner, Name: meta.Name}
			// Fall back to the explicit default branch only when HEAD itself is
			// missing (HTTP 404), never on timeouts, rate limits, or server errors.
			if parallel && errors.Is(treeErr, github.ErrNotFound) && meta.DefaultBranch != "" && meta.DefaultBranch != "HEAD" {
				files, _, treeErr = github.FindSkillFiles(fetchCtx, canonical, meta.DefaultBranch)
			}
			var filtered []string
			if treeErr == nil {
				filtered = filterSkillFiles(files)
			}
			call.snap = RepoSnapshot{
				Meta:    meta,
				Files:   filtered,
				TreeErr: treeErr,
			}
		}

		doneAt := time.Now()
		repoCacheMu.Lock()
		if repoInFlight[key] == call {
			delete(repoInFlight, key)
		}
		if errors.Is(call.err, github.ErrRateLimited) || errors.Is(call.snap.TreeErr, github.ErrRateLimited) {
			rateLimitUntil[baseKey] = doneAt.Add(repoRateLimitTTL)
		} else if call.err == nil && call.snap.TreeErr == nil {
			evictRepoCacheLocked(doneAt)
			entry := cachedRepoSnapshot{
				snap:      call.snap,
				expiresAt: doneAt.Add(repoSnapshotTTL),
			}
			repoCache[key] = entry
			canonKey := repoCacheKey(github.Repo{Owner: call.snap.Meta.Owner, Name: call.snap.Meta.Name})
			if canonKey != key {
				repoCache[canonKey] = entry
			}
		} else if errors.Is(call.err, github.ErrNotFound) {
			evictRepoCacheLocked(doneAt)
			repoCache[key] = cachedRepoSnapshot{
				err:       call.err,
				expiresAt: doneAt.Add(repoNegativeTTL),
			}
		} else if call.err == nil && call.snap.TreeErr != nil && !errors.Is(call.snap.TreeErr, context.Canceled) && !errors.Is(call.snap.TreeErr, context.DeadlineExceeded) {
			evictRepoCacheLocked(doneAt)
			repoCache[key] = cachedRepoSnapshot{
				snap:      call.snap,
				expiresAt: doneAt.Add(repoNegativeTTL),
			}
		}
		repoCacheMu.Unlock()
		close(call.done)
	}()

	return waitRepoSnapshotCall(ctx, key, call)
}

func waitRepoSnapshotCall(ctx context.Context, key string, call *repoSnapshotCall) (RepoSnapshot, error) {
	select {
	case <-call.done:
		if call.err != nil {
			return RepoSnapshot{}, call.err
		}
		return cloneRepoSnapshot(call.snap), nil
	case <-ctx.Done():
		repoCacheMu.Lock()
		call.waiters--
		if call.waiters <= 0 && repoInFlight[key] == call {
			delete(repoInFlight, key)
			call.cancel()
		}
		repoCacheMu.Unlock()
		return RepoSnapshot{}, ctx.Err()
	}
}

// Result is one matching skill returned by skills.sh live search.
type Result struct {
	ID       string `json:"id"`
	Source   string `json:"source"`
	SkillID  string `json:"skillId"`
	Name     string `json:"name"`
	Installs int    `json:"installs"`
}

type searchResponse struct {
	Skills []Result `json:"skills"`
}

// Search queries skills.sh for query, filtering to valid owner/repo GitHub
// sources and deduplicating by (lower(source), lower(name)). Queries shorter
// than 2 runes return nil without calling skills.sh.
func Search(ctx context.Context, query string, limit int) ([]Result, error) {
	q := strings.TrimSpace(query)
	if utf8.RuneCountInString(q) < 2 {
		return nil, nil
	}
	if limit <= 0 {
		limit = defaultSearchLimit
	}
	params := url.Values{}
	params.Set("q", q)
	params.Set("limit", strconv.Itoa(limit))
	endpoint := strings.TrimRight(BaseURL, "/") + "/api/search?" + params.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "skillparcel")

	resp, err := httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("cannot reach skills.sh: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("skills.sh answered %s", resp.Status)
	}

	var body searchResponse
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxSearchBytes)).Decode(&body); err != nil {
		return nil, fmt.Errorf("cannot decode skills.sh search response: %w", err)
	}

	out := make([]Result, 0, len(body.Skills))
	index := make(map[string]int, len(body.Skills))
	for _, item := range body.Skills {
		r, ok := github.Parse(item.Source)
		if !ok {
			continue
		}
		item.Source = r.String()
		key := strings.ToLower(item.Source) + "\x00" + strings.ToLower(item.Name)
		if i, exists := index[key]; exists {
			if item.Installs > out[i].Installs {
				out[i] = item
			}
			continue
		}
		index[key] = len(out)
		out = append(out, item)
	}
	return out, nil
}

// Detail holds enriched GitHub metadata for a skill found via live search.
type Detail struct {
	Name        string
	Repo        string
	Path        string
	GitHubURL   string
	Description string
	Stars       int
	License     string
	Categories  []string
	Depends     []string
	Partial     bool
}

// LookupCachedRepo enriches skillID using only an already-cached RepoSnapshot
// and a single folder-name match on raw.githubusercontent.com. It makes zero
// GitHub API calls and skips multi-file frontmatter scans.
func LookupCachedRepo(ctx context.Context, source, skillID string) (Detail, bool) {
	repo, ok := github.Parse(source)
	if !ok {
		return Detail{}, false
	}
	key := repoCacheKey(repo)
	repoCacheMu.Lock()
	cached, exists := repoCache[key]
	repoCacheMu.Unlock()
	if !exists || cached.err != nil || cached.snap.TreeErr != nil || !time.Now().Before(cached.expiresAt) {
		return Detail{}, false
	}
	snap := cloneRepoSnapshot(cached.snap)
	meta := snap.Meta
	canonical := github.Repo{Owner: meta.Owner, Name: meta.Name}
	want := strings.ToLower(strings.TrimSpace(skillID))
	if want == "" || len(snap.Files) == 0 {
		return Detail{}, false
	}
	matched := matchByBase(snap.Files, canonical.Name, want)
	if matched == "" {
		return Detail{}, false
	}
	rawMD, err := github.FetchRawFile(ctx, canonical, meta.DefaultBranch, matched)
	if err != nil {
		return Detail{}, false
	}
	fmName, fmDesc := skills.ParseFrontmatter(rawMD)
	detail := Detail{
		Name:        cmp.Or(fmName, strings.TrimSpace(skillID), canonical.Name),
		Repo:        canonical.String(),
		Path:        path.Dir(matched),
		GitHubURL:   canonical.Tree(meta.DefaultBranch, path.Dir(matched)),
		Description: cmp.Or(catalog.CleanDescription(fmDesc), catalog.CleanDescription(meta.Description)),
		Stars:       meta.Stars,
		License:     meta.License,
	}
	siblings := siblingNamesFromPaths(snap.Files, canonical.Name, matched)
	detail.Depends = skills.ResolveSkillDeps(detail.Name, rawMD, siblings)
	detail.Categories = catalog.Classify(detail.Name, detail.Description, detail.Repo, meta.Topics)
	return detail, true
}

// Lookup fetches GitHub metadata and, when present, the matching SKILL.md
// frontmatter for source and skillID. It falls back to repository-level URL
// and description, with an empty Path, when no specific SKILL.md matches.
func Lookup(ctx context.Context, source, skillID string) (Detail, error) {
	repo, ok := github.Parse(source)
	if !ok {
		return Detail{}, fmt.Errorf("invalid GitHub repository %q", source)
	}

	// On a cold repo lookup, speculatively fetch the standard skills/<id>/SKILL.md
	// path from raw.githubusercontent.com in parallel with the GitHub API calls
	// so cold lookups finish in one round trip instead of two.
	trimmedID := strings.TrimSpace(skillID)
	specPath := ""
	var (
		specDone   chan struct{}
		specRaw    []byte
		specErr    error
		specCancel context.CancelFunc
	)
	if trimmedID != "" && trimmedID != "." && trimmedID != ".." && !strings.ContainsAny(trimmedID, "/\\") && !HasCachedRepoSnapshot(source) {
		specPath = "skills/" + trimmedID + "/SKILL.md"
		var specCtx context.Context
		specCtx, specCancel = context.WithCancel(ctx)
		specDone = make(chan struct{})
		defer func() {
			specCancel()
			<-specDone
		}()
		go func() {
			defer close(specDone)
			specRaw, specErr = github.FetchRawFile(specCtx, repo, "HEAD", specPath)
		}()
	}

	snap, err := FetchRepoSnapshot(ctx, repo)
	if err != nil {
		return Detail{}, err
	}
	meta := snap.Meta
	canonical := github.Repo{Owner: meta.Owner, Name: meta.Name}
	detail := Detail{
		Name:        cmp.Or(trimmedID, canonical.Name),
		Repo:        canonical.String(),
		GitHubURL:   canonical.URL(),
		Description: catalog.CleanDescription(meta.Description),
		Stars:       meta.Stars,
		License:     meta.License,
		Partial:     snap.TreeErr != nil,
	}

	if snap.TreeErr == nil && len(snap.Files) > 0 {
		filtered := snap.Files
		matched, fmName, fmDesc, rawMD, fetched := findMatchingSkill(ctx, canonical, meta.DefaultBranch, filtered, skillID)
		if matched != "" {
			if !fetched && specDone != nil && strings.EqualFold(matched, specPath) {
				select {
				case <-specDone:
					if specErr == nil && len(specRaw) > 0 {
						rawMD = specRaw
						fmName, fmDesc = skills.ParseFrontmatter(specRaw)
						fetched = true
					}
				case <-ctx.Done():
				}
			}
			if !fetched {
				if specCancel != nil {
					specCancel()
				}
				if raw, err := github.FetchRawFile(ctx, canonical, meta.DefaultBranch, matched); err == nil {
					rawMD = raw
					fmName, fmDesc = skills.ParseFrontmatter(raw)
				}
			}
			if fmName != "" {
				detail.Name = fmName
			}
			if cleaned := catalog.CleanDescription(fmDesc); cleaned != "" {
				detail.Description = cleaned
			}
			if len(rawMD) > 0 {
				siblings := siblingNamesFromPaths(filtered, canonical.Name, matched)
				detail.Depends = skills.ResolveSkillDeps(detail.Name, rawMD, siblings)
			}
			dir := path.Dir(matched)
			detail.Path = dir
			detail.GitHubURL = canonical.Tree(meta.DefaultBranch, dir)
		}
	}

	detail.Categories = catalog.Classify(detail.Name, detail.Description, detail.Repo, meta.Topics)
	return detail, nil
}

func siblingNamesFromPaths(files []string, repoName, excludePath string) []string {
	out := make([]string, 0, len(files))
	seen := make(map[string]bool, len(files))
	for _, f := range files {
		if f == excludePath {
			continue
		}
		dir := path.Dir(f)
		base := path.Base(dir)
		if dir == "." {
			base = repoName
		}
		low := strings.ToLower(strings.TrimSpace(base))
		if low == "" || seen[low] {
			continue
		}
		seen[low] = true
		out = append(out, base)
	}
	return out
}

func findMatchingSkill(ctx context.Context, repo github.Repo, ref string, files []string, skillID string) (matched, fmName, fmDesc string, rawMD []byte, fetched bool) {
	want := strings.ToLower(strings.TrimSpace(skillID))
	if want == "" {
		for _, f := range files {
			if f == "SKILL.md" {
				return f, "", "", nil, false
			}
		}
		if len(files) == 1 {
			return files[0], "", "", nil, false
		}
		return "", "", "", nil, false
	}

	if matched := matchByBase(files, repo.Name, want); matched != "" {
		return matched, "", "", nil, false
	}

	ordered := slices.Clone(files)
	slices.SortFunc(ordered, func(a, b string) int {
		if n := cmp.Compare(strings.Count(a, "/"), strings.Count(b, "/")); n != 0 {
			return n
		}
		return cmp.Compare(a, b)
	})

	if len(ordered) > maxFrontmatterScan {
		ordered = ordered[:maxFrontmatterScan]
	}

	type fmResult struct {
		path string
		name string
		desc string
		raw  []byte
		ok   bool
	}
	for start := 0; start < len(ordered); start += frontmatterBatchSize {
		if ctx.Err() != nil {
			break
		}
		batch := ordered[start:min(start+frontmatterBatchSize, len(ordered))]
		results := make([]fmResult, len(batch))
		var wg sync.WaitGroup
		for i, f := range batch {
			wg.Add(1)
			go func() {
				defer wg.Done()
				raw, err := github.FetchRawFile(ctx, repo, ref, f)
				if err != nil {
					return
				}
				name, desc := skills.ParseFrontmatter(raw)
				if strings.EqualFold(name, want) {
					results[i] = fmResult{path: f, name: name, desc: desc, raw: raw, ok: true}
				}
			}()
		}
		wg.Wait()
		for _, res := range results {
			if res.ok {
				return res.path, res.name, res.desc, res.raw, true
			}
		}
	}
	return "", "", "", nil, false
}

func matchByBase(files []string, repoName, want string) string {
	var best string
	bestDepth := 0
	for _, f := range files {
		dir := path.Dir(f)
		base := strings.ToLower(path.Base(dir))
		if dir == "." {
			base = strings.ToLower(repoName)
		}
		if base != want {
			continue
		}
		depth := strings.Count(f, "/")
		if best == "" || depth < bestDepth || (depth == bestDepth && f < best) {
			best = f
			bestDepth = depth
		}
	}
	return best
}

func filterSkillFiles(files []string) []string {
	out := make([]string, 0, len(files))
	for _, f := range files {
		if !catalog.IgnoredSkillPath(f) {
			out = append(out, f)
		}
	}
	return out
}

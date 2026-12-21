// Package registry searches the live skills.sh index and looks up skill
// details on GitHub.
package registry

import (
	"cmp"
	"context"
	"encoding/json"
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
	frontmatterBatchSize = 6
	maxFrontmatterScan   = 200
)

var httpClient = &http.Client{Timeout: 15 * time.Second}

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
}

// Lookup fetches GitHub metadata and, when present, the matching SKILL.md
// frontmatter for source and skillID. It falls back to repository-level URL
// and description when no specific SKILL.md matches.
func Lookup(ctx context.Context, source, skillID string) (Detail, error) {
	repo, ok := github.Parse(source)
	if !ok {
		return Detail{}, fmt.Errorf("invalid GitHub repository %q", source)
	}
	meta, err := github.FetchRepoMeta(ctx, repo)
	if err != nil {
		return Detail{}, err
	}
	canonical := github.Repo{Owner: meta.Owner, Name: meta.Name}
	detail := Detail{
		Name:        cmp.Or(strings.TrimSpace(skillID), canonical.Name),
		Repo:        canonical.String(),
		Path:        ".",
		GitHubURL:   canonical.URL(),
		Description: catalog.CleanDescription(meta.Description),
		Stars:       meta.Stars,
		License:     meta.License,
	}

	if files, _, err := github.FindSkillFiles(ctx, canonical, meta.DefaultBranch); err == nil && len(files) > 0 {
		filtered := filterSkillFiles(files)
		if len(filtered) > 0 {
			matched, fmName, fmDesc, rawMD, fetched := findMatchingSkill(ctx, canonical, meta.DefaultBranch, filtered, skillID)
			if matched != "" {
				if !fetched {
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
					sibSet := make(map[string]bool, len(siblings))
					for _, s := range siblings {
						sibSet[strings.ToLower(s)] = true
					}
					var aliasMatched []string
					for _, a := range skills.AliasDepNames(detail.Name, rawMD) {
						if sibSet[strings.ToLower(a)] {
							aliasMatched = append(aliasMatched, a)
						}
					}
					detail.Depends = skills.MergeDepNames(
						skills.DeclaredDepNames(detail.Name, rawMD),
						skills.MergeDepNames(aliasMatched, skills.SiblingMentions(detail.Name, rawMD, siblings)),
					)
				}
				dir := path.Dir(matched)
				detail.Path = dir
				detail.GitHubURL = canonical.Tree(meta.DefaultBranch, dir)
			}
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

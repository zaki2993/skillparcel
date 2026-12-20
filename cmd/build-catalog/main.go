// Command build-catalog fetches top skills from skills.sh and official seed
// repositories, enriches them with GitHub metadata and SKILL.md descriptions,
// and writes a compressed catalog JSON file.
package main

import (
	"cmp"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/zaki2993/skillparcel/internal/catalog"
	"github.com/zaki2993/skillparcel/internal/github"
	"github.com/zaki2993/skillparcel/internal/skills"
)

var seedRepos = []string{
	"anthropics/skills",
	"vercel-labs/agent-skills",
	"supabase/agent-skills",
	"vercel-labs/skills",
}

type config struct {
	pages       int
	workers     int
	out         string
	minEntries  int
	registryURL string
}

type leaderboardResponse struct {
	Skills  []leaderboardSkill `json:"skills"`
	HasMore bool               `json:"hasMore"`
}

type leaderboardSkill struct {
	Source     string `json:"source"`
	SkillID    string `json:"skillId"`
	Name       string `json:"name"`
	Installs   int    `json:"installs"`
	IsOfficial bool   `json:"isOfficial"`
}

type repoJob struct {
	key        string
	repo       github.Repo
	seed       bool
	candidates map[string]leaderboardSkill
}

type repoResult struct {
	entries       []catalog.Entry
	skippedRepo   bool
	skippedSkills int
}

func main() {
	var cfg config
	// skills.sh includes non-GitHub entries on some pages, so 12 pages reliably
	// yields ~1,000+ valid GitHub skills.
	flag.IntVar(&cfg.pages, "pages", 12, "number of skills.sh leaderboard pages to fetch")
	flag.IntVar(&cfg.workers, "workers", 6, "number of concurrent GitHub workers")
	flag.StringVar(&cfg.out, "out", "internal/catalog/catalog.json.gz", "output gzip catalog path")
	flag.IntVar(&cfg.minEntries, "min", 500, "minimum valid entries required to write output")
	flag.StringVar(&cfg.registryURL, "registry-url", "https://skills.sh", "skills.sh base URL")
	flag.Parse()

	if err := run(context.Background(), cfg, os.Stderr); err != nil {
		fmt.Fprintf(os.Stderr, "build-catalog: %v\n", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, cfg config, stderr io.Writer) error {
	if cfg.pages < 0 {
		return fmt.Errorf("pages must be >= 0, got %d", cfg.pages)
	}
	if cfg.workers <= 0 {
		cfg.workers = 1
	}

	jobs, err := collectJobs(ctx, cfg.registryURL, cfg.pages, seedRepos)
	if err != nil {
		return err
	}
	fmt.Fprintf(stderr, "fetched leaderboard for %d unique repositories\n", len(jobs))

	jobCh := make(chan repoJob, len(jobs))
	resCh := make(chan repoResult, len(jobs))
	for _, j := range jobs {
		jobCh <- j
	}
	close(jobCh)

	var wg sync.WaitGroup
	workers := min(cfg.workers, max(1, len(jobs)))
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for job := range jobCh {
				resCh <- processRepo(ctx, job)
			}
		}()
	}
	wg.Wait()
	close(resCh)

	var rawEntries []catalog.Entry
	skippedRepos := 0
	skippedSkills := 0
	for res := range resCh {
		if res.skippedRepo {
			skippedRepos++
		}
		skippedSkills += res.skippedSkills
		rawEntries = append(rawEntries, res.entries...)
	}

	entries := dedupeAndSort(rawEntries)
	fmt.Fprintf(stderr, "built %d entries from %d repos (skipped %d repos, %d skills)\n",
		len(entries), len(jobs)-skippedRepos, skippedRepos, skippedSkills)

	if len(entries) < cfg.minEntries {
		return fmt.Errorf("built %d entries, fewer than minimum %d; refusing to write %s",
			len(entries), cfg.minEntries, cfg.out)
	}

	cat := catalog.Catalog{
		GeneratedAt: time.Now().UTC().Format(time.RFC3339),
		Entries:     entries,
	}
	data, err := catalog.EncodeGzip(cat)
	if err != nil {
		return err
	}
	if err := writeAtomic(cfg.out, data); err != nil {
		return err
	}
	fmt.Fprintf(stderr, "wrote %s (%d bytes)\n", cfg.out, len(data))
	return nil
}

func collectJobs(ctx context.Context, registryURL string, pages int, seeds []string) ([]repoJob, error) {
	httpClient := &http.Client{Timeout: 30 * time.Second}
	base := strings.TrimRight(registryURL, "/")
	byRepo := make(map[string]*repoJob)

	ensureJob := func(r github.Repo) *repoJob {
		key := strings.ToLower(r.String())
		j, ok := byRepo[key]
		if !ok {
			j = &repoJob{
				key:        key,
				repo:       r,
				candidates: make(map[string]leaderboardSkill),
			}
			byRepo[key] = j
		}
		return j
	}

	for page := range pages {
		endpoint := fmt.Sprintf("%s/api/skills/all-time/%d", base, page)
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("User-Agent", "skillparcel-build-catalog")

		resp, err := httpClient.Do(req)
		if err != nil {
			return nil, fmt.Errorf("fetch leaderboard page %d: %w", page, err)
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			return nil, fmt.Errorf("leaderboard page %d answered %s", page, resp.Status)
		}

		var body leaderboardResponse
		err = json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&body)
		resp.Body.Close()
		if err != nil {
			return nil, fmt.Errorf("decode leaderboard page %d: %w", page, err)
		}

		for _, s := range body.Skills {
			r, ok := github.Parse(s.Source)
			if !ok {
				continue
			}
			j := ensureJob(r)
			candKey := strings.ToLower(cmp.Or(s.SkillID, s.Name))
			if candKey == "" {
				continue
			}
			if prev, exists := j.candidates[candKey]; !exists || s.Installs > prev.Installs {
				if exists && prev.IsOfficial {
					s.IsOfficial = true
				}
				j.candidates[candKey] = s
			}
		}

		if !body.HasMore {
			break
		}
	}

	for _, raw := range seeds {
		r, ok := github.Parse(raw)
		if !ok {
			continue
		}
		j := ensureJob(r)
		j.seed = true
	}

	jobs := make([]repoJob, 0, len(byRepo))
	for _, j := range byRepo {
		jobs = append(jobs, *j)
	}
	slices.SortFunc(jobs, func(a, b repoJob) int {
		return cmp.Compare(a.key, b.key)
	})
	return jobs, nil
}

func processRepo(ctx context.Context, job repoJob) repoResult {
	meta, err := github.FetchRepoMeta(ctx, job.repo)
	if err != nil {
		return repoResult{skippedRepo: true}
	}
	canonical := github.Repo{Owner: meta.Owner, Name: meta.Name}
	skillFiles, err := github.FindSkillFiles(ctx, canonical, meta.DefaultBranch)
	if err != nil || len(skillFiles) == 0 {
		return repoResult{skippedRepo: true}
	}

	type target struct {
		skillID  string
		name     string
		installs int
		official bool
	}
	targets := make(map[string]target)

	candKeys := make([]string, 0, len(job.candidates))
	for k := range job.candidates {
		candKeys = append(candKeys, k)
	}
	slices.Sort(candKeys)

	var res repoResult
	for _, k := range candKeys {
		cand := job.candidates[k]
		matched := matchSkillFile(skillFiles, canonical.Name, cand.SkillID, cand.Name)
		if matched == "" {
			res.skippedSkills++
			continue
		}
		prev, exists := targets[matched]
		if !exists || cand.Installs > prev.installs {
			targets[matched] = target{
				skillID:  cand.SkillID,
				name:     cand.Name,
				installs: cand.Installs,
				official: cand.IsOfficial || job.seed || prev.official,
			}
		} else if cand.IsOfficial || job.seed {
			prev.official = true
			targets[matched] = prev
		}
	}

	if job.seed {
		for _, f := range skillFiles {
			if t, exists := targets[f]; exists {
				t.official = true
				targets[f] = t
				continue
			}
			dir := path.Dir(f)
			id := path.Base(dir)
			if dir == "." {
				id = canonical.Name
			}
			targets[f] = target{
				skillID:  id,
				name:     id,
				official: true,
			}
		}
	}

	paths := make([]string, 0, len(targets))
	for p := range targets {
		paths = append(paths, p)
	}
	slices.Sort(paths)

	repoDesc := catalog.CleanDescription(meta.Description)
	repoName := canonical.String()
	for _, skillFile := range paths {
		t := targets[skillFile]
		raw, err := github.FetchRawFile(ctx, canonical, meta.DefaultBranch, skillFile)
		if err != nil {
			res.skippedSkills++
			continue
		}
		fmName, fmDesc := skills.ParseFrontmatter(raw)
		dir := path.Dir(skillFile)
		fallbackName := path.Base(dir)
		if dir == "." {
			fallbackName = canonical.Name
		}
		name := cmp.Or(strings.TrimSpace(fmName), strings.TrimSpace(t.name), strings.TrimSpace(t.skillID), fallbackName)
		desc := catalog.CleanDescription(fmDesc)
		if desc == "" {
			desc = repoDesc
		}
		if desc == "" {
			res.skippedSkills++
			continue
		}

		res.entries = append(res.entries, catalog.Entry{
			Name:        name,
			Repo:        repoName,
			Path:        dir,
			GitHubURL:   canonical.Tree(meta.DefaultBranch, dir),
			Description: desc,
			Stars:       meta.Stars,
			Installs:    t.installs,
			License:     meta.License,
			Official:    t.official,
			Categories:  catalog.Classify(name, desc, repoName, meta.Topics),
		})
	}
	return res
}

func matchSkillFile(files []string, repoName, skillID, name string) string {
	for _, want := range []string{skillID, name} {
		want = strings.ToLower(strings.TrimSpace(want))
		if want == "" {
			continue
		}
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
		if best != "" {
			return best
		}
	}
	if len(files) == 1 {
		return files[0]
	}
	return ""
}

func dedupeAndSort(raw []catalog.Entry) []catalog.Entry {
	byKey := make(map[string]catalog.Entry, len(raw))
	for _, e := range raw {
		key := strings.ToLower(e.Repo) + "\x00" + e.Path
		prev, exists := byKey[key]
		if !exists {
			byKey[key] = e
			continue
		}
		official := prev.Official || e.Official
		if e.Installs > prev.Installs || (e.Installs == prev.Installs && e.Stars > prev.Stars) {
			e.Official = official
			byKey[key] = e
		} else {
			prev.Official = official
			byKey[key] = prev
		}
	}

	out := make([]catalog.Entry, 0, len(byKey))
	for _, e := range byKey {
		out = append(out, e)
	}
	slices.SortFunc(out, func(a, b catalog.Entry) int {
		if n := cmp.Compare(b.Stars, a.Stars); n != 0 {
			return n
		}
		if n := cmp.Compare(b.Installs, a.Installs); n != 0 {
			return n
		}
		if n := cmp.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name)); n != 0 {
			return n
		}
		if n := cmp.Compare(strings.ToLower(a.Repo), strings.ToLower(b.Repo)); n != 0 {
			return n
		}
		return cmp.Compare(a.Path, b.Path)
	})
	return out
}

func writeAtomic(dest string, data []byte) error {
	dir := filepath.Dir(dest)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".catalog-*.tmp")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			os.Remove(tmpName)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o644); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmpName, dest); err != nil {
		return err
	}
	cleanup = false
	return nil
}

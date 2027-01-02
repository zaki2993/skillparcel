// Package update checks upstream GitHub and local skill sources for updates,
// computes diffs and new safety risks, and atomically replaces unchanged copies.
package update

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"

	"github.com/zaki2993/skillparcel/internal/agents"
	"github.com/zaki2993/skillparcel/internal/catalog"
	"github.com/zaki2993/skillparcel/internal/github"
	"github.com/zaki2993/skillparcel/internal/history"
	"github.com/zaki2993/skillparcel/internal/skills"
	"github.com/zaki2993/skillparcel/internal/store"
)

// CheckStatus classifies the result of checking one managed skill for updates.
type CheckStatus int

const (
	StatusUpToDate CheckStatus = iota
	StatusUpdateAvailable
	StatusNoSkillChanges
	StatusUnsupported
	StatusError
)

// TargetAction describes what an update will do to one managed copy on disk.
type TargetAction int

const (
	ActionUpdate TargetAction = iota
	ActionSkipEdited
	ActionSkipLink
	ActionSkipMissing
	ActionSkipBlocked
)

// TargetPlan describes the planned action for one copy path of a managed skill.
type TargetPlan struct {
	Path   string
	Real   string
	Agents []agents.Agent
	Action TargetAction
	Reason string
}

// Plan holds the check result, diff summary, and planned target actions for one managed skill.
type Plan struct {
	Record         store.SkillRecord
	Status         CheckStatus
	SourceKind     string // "github" or "local"
	OldRevision    string
	NewRevision    string
	OldSkill       *skills.Skill
	NewSkill       *skills.Skill
	Diff           skills.DiffSummary
	Targets        []TargetPlan
	NewMissingDeps []string
	Err            error
}

// UpdatableCount returns the number of targets that will be replaced on disk.
func (p Plan) UpdatableCount() int {
	n := 0
	for _, t := range p.Targets {
		if t.Action == ActionUpdate {
			n++
		}
	}
	return n
}

// ApplyResult reports the outcome of applying one Plan.
type ApplyResult struct {
	Updated       int
	Skipped       int
	Failed        int
	Details       []string
	UpdatedAgents []agents.Agent
	StateChanged  bool
}

// NormalizeGitHubLink gives a pasted github.com link, with or without https://
// and in any letter case, its standard prefix. Other text stays unchanged.
func NormalizeGitHubLink(s string) string {
	const host = "github.com/"
	rest := s
	if p := "https://"; len(s) >= len(p) && strings.EqualFold(s[:len(p)], p) {
		rest = s[len(p):]
	}
	if len(rest) >= len(host) && strings.EqualFold(rest[:len(host)], host) {
		return "https://" + host + rest[len(host):]
	}
	return s
}

// ParseGitHubSource extracts a GitHub repository and relative folder path from
// a stored skill source URL (https://github.com/owner/repo or
// https://github.com/owner/repo/tree/<ref>/<path>) or owner/repo shorthand.
func ParseGitHubSource(src string) (repo github.Repo, relPath string, ok bool) {
	trimmed := strings.TrimSpace(src)
	if trimmed == "" {
		return github.Repo{}, "", false
	}
	if r, parsed := github.Parse(trimmed); parsed {
		return r, ".", true
	}
	rest, found := strings.CutPrefix(trimmed, "https://github.com/")
	if !found {
		return github.Repo{}, "", false
	}
	parts := strings.Split(strings.TrimSuffix(rest, "/"), "/")
	if len(parts) < 2 {
		return github.Repo{}, "", false
	}
	r, parsed := github.Parse(parts[0] + "/" + parts[1])
	if !parsed {
		return github.Repo{}, "", false
	}
	if len(parts) >= 4 && parts[2] == "tree" {
		// parts[3] is ref/SHA; parts[4:] is the folder path.
		if len(parts) == 4 {
			return r, ".", true
		}
		segs := make([]string, 0, len(parts)-4)
		for _, seg := range parts[4:] {
			dec, err := url.PathUnescape(seg)
			if err != nil || dec == "" || dec == "." || dec == ".." || strings.ContainsAny(dec, "/\\") {
				return r, ".", true
			}
			segs = append(segs, dec)
		}
		if len(segs) > 0 {
			return r, path.Clean(strings.Join(segs, "/")), true
		}
	}
	return r, ".", true
}

// FindApprovedCopy loads the previously approved copy of rec from cacheDir or
// any matching owned/agent folder on disk.
func FindApprovedCopy(rec store.SkillRecord, allAgents []agents.Agent, cacheDir string) *skills.Skill {
	if cacheDir != "" && rec.Hash != "" {
		cachePath := filepath.Join(cacheDir, rec.Hash, rec.Name)
		if s, err := skills.ReadSource(cachePath); err == nil && s.Hash == rec.Hash {
			return s
		}
	}
	var candidates []string
	candidates = append(candidates, rec.Owned...)
	for _, a := range allAgents {
		for _, folder := range a.Folders {
			candidates = append(candidates, filepath.Join(folder, rec.Name))
		}
	}
	seen := make(map[string]bool)
	for _, c := range candidates {
		if c == "" {
			continue
		}
		real := agents.ResolvePath(c)
		if seen[real] {
			continue
		}
		seen[real] = true
		if s, err := skills.ReadSource(c); err == nil && s.Hash == rec.Hash {
			return s
		}
	}
	return nil
}

// CheckOne checks a single managed skill for upstream updates.
func CheckOne(ctx context.Context, rec store.SkillRecord, allAgents, selectedAgents []agents.Agent, cacheDir, home string) Plan {
	plans := CheckAll(ctx, []store.SkillRecord{rec}, allAgents, selectedAgents, cacheDir, home)
	if len(plans) == 0 {
		return Plan{Record: rec, Status: StatusError, Err: errors.New("no plan produced")}
	}
	return plans[0]
}

// CheckAll checks every managed skill in records for upstream updates, grouping
// GitHub repositories so each unique repo resolves HEAD and downloads at most once.
func CheckAll(ctx context.Context, records []store.SkillRecord, allAgents, selectedAgents []agents.Agent, cacheDir, home string) []Plan {
	plans := make([]Plan, len(records))
	activeAgents := selectedAgents
	if len(activeAgents) == 0 {
		activeAgents = allAgents
	}
	presentDeps := presentSkillSet(allAgents, activeAgents)

	type ghJob struct {
		idx     int
		rec     store.SkillRecord
		relPath string
	}
	type ghGroup struct {
		repo github.Repo
		jobs []ghJob
	}
	var groups []ghGroup
	groupIdx := make(map[string]int)

	for i, rec := range records {
		if repo, relPath, ok := ParseGitHubSource(rec.Source); ok {
			key := strings.ToLower(repo.String())
			if gi, exists := groupIdx[key]; exists {
				groups[gi].jobs = append(groups[gi].jobs, ghJob{idx: i, rec: rec, relPath: relPath})
			} else {
				groupIdx[key] = len(groups)
				groups = append(groups, ghGroup{
					repo: repo,
					jobs: []ghJob{{idx: i, rec: rec, relPath: relPath}},
				})
			}
			continue
		}
		plans[i] = checkLocalRecord(rec, allAgents, presentDeps, cacheDir, home)
	}

	for _, g := range groups {
		if err := ctx.Err(); err != nil {
			for _, job := range g.jobs {
				plans[job.idx] = Plan{
					Record:      job.rec,
					Status:      StatusError,
					SourceKind:  "github",
					OldRevision: job.rec.Revision,
					Err:         err,
				}
			}
			continue
		}
		latestSHA, err := github.Resolve(ctx, g.repo)
		if err != nil {
			for _, job := range g.jobs {
				plans[job.idx] = Plan{
					Record:      job.rec,
					Status:      StatusError,
					SourceKind:  "github",
					OldRevision: job.rec.Revision,
					Err:         fmt.Errorf("cannot resolve %s: %w", g.repo, err),
				}
			}
			continue
		}

		var needDownload []ghJob
		for _, job := range g.jobs {
			if job.rec.Revision != "" && strings.EqualFold(latestSHA, job.rec.Revision) {
				plans[job.idx] = Plan{
					Record:      job.rec,
					Status:      StatusUpToDate,
					SourceKind:  "github",
					OldRevision: job.rec.Revision,
					NewRevision: latestSHA,
				}
				continue
			}
			needDownload = append(needDownload, job)
		}
		if len(needDownload) == 0 {
			continue
		}

		tmpRoot, err := os.MkdirTemp("", "skillparcel-update-check-*")
		if err != nil {
			for _, job := range needDownload {
				plans[job.idx] = Plan{Record: job.rec, Status: StatusError, SourceKind: "github", OldRevision: job.rec.Revision, NewRevision: latestSHA, Err: err}
			}
			continue
		}
		dest := filepath.Join(tmpRoot, "repo")
		if err := github.Download(ctx, g.repo, latestSHA, dest); err != nil {
			os.RemoveAll(tmpRoot)
			for _, job := range needDownload {
				plans[job.idx] = Plan{
					Record:      job.rec,
					Status:      StatusError,
					SourceKind:  "github",
					OldRevision: job.rec.Revision,
					NewRevision: latestSHA,
					Err:         fmt.Errorf("cannot download %s: %w", g.repo, err),
				}
			}
			continue
		}
		realRoot, rerr := filepath.EvalSymlinks(dest)
		if rerr != nil {
			os.RemoveAll(tmpRoot)
			for _, job := range needDownload {
				plans[job.idx] = Plan{Record: job.rec, Status: StatusError, SourceKind: "github", OldRevision: job.rec.Revision, NewRevision: latestSHA, Err: rerr}
			}
			continue
		}

		for _, job := range needDownload {
			plans[job.idx] = checkGitHubJob(dest, realRoot, g.repo, latestSHA, job.rec, job.relPath, allAgents, presentDeps, cacheDir)
		}
		os.RemoveAll(tmpRoot)
	}

	return plans
}

func checkGitHubJob(repoRoot, realRoot string, repo github.Repo, sha string, rec store.SkillRecord, relPath string, allAgents []agents.Agent, presentDeps map[string]string, cacheDir string) Plan {
	base := Plan{
		Record:      rec,
		SourceKind:  "github",
		OldRevision: rec.Revision,
		NewRevision: sha,
	}

	var targetDir, cleanRel string
	var err error
	if relPath != "" && relPath != "." {
		targetDir, cleanRel, err = ResolveSafeRepoDir(repoRoot, realRoot, relPath)
	}
	if targetDir == "" || err != nil {
		targetDir, cleanRel, err = findSkillInRepo(repoRoot, realRoot, rec.Name)
		if err != nil {
			base.Status = StatusError
			base.Err = fmt.Errorf("skill %q not found in %s at %s", rec.Name, repo, shortSHA(sha))
			return base
		}
	}

	// The skill may have moved. Follow it only on an exact name match, so a
	// renamed skill still stops at the rename check.
	if !strings.EqualFold(skills.Name(targetDir), rec.Name) {
		if dir, rel, ferr := findSkillInRepo(repoRoot, realRoot, rec.Name); ferr == nil && strings.EqualFold(skills.Name(dir), rec.Name) {
			targetDir, cleanRel = dir, rel
		}
	}

	newSkill, err := skills.ReadSource(targetDir)
	if err != nil {
		base.Status = StatusError
		base.Err = fmt.Errorf("invalid updated skill %q: %w", rec.Name, err)
		return base
	}
	newSkill.Source = repo.Tree(sha, cleanRel)
	newSkill.Revision = sha
	depGraph := skills.ResolveRepoDeps(repoRoot, []string{targetDir}, catalog.IgnoredSkillPath)
	newSkill.Depends = slices.Clone(depGraph.DepsBySkill[strings.ToLower(newSkill.Name)])

	return finalizePlan(base, newSkill, allAgents, presentDeps, cacheDir)
}

func checkLocalRecord(rec store.SkillRecord, allAgents []agents.Agent, presentDeps map[string]string, cacheDir, home string) Plan {
	base := Plan{
		Record:     rec,
		SourceKind: "local",
	}
	src := strings.TrimSpace(rec.Source)
	if src == "" {
		base.Status = StatusUnsupported
		base.Err = errors.New("no tracked source recorded for this skill")
		return base
	}
	info, err := os.Stat(src)
	if err != nil || !info.IsDir() {
		base.Status = StatusError
		base.Err = fmt.Errorf("local source folder %s is unavailable", src)
		return base
	}
	newSkill, err := skills.ReadSource(src)
	if err != nil {
		base.Status = StatusError
		base.Err = fmt.Errorf("cannot read local source %s: %w", src, err)
		return base
	}
	if absDir, aerr := filepath.Abs(src); aerr == nil {
		graph := skills.ResolveLocalSiblingDeps(absDir, filepath.Dir(absDir), home)
		if graph.DepsBySkill != nil {
			newSkill.Depends = slices.Clone(graph.DepsBySkill[strings.ToLower(newSkill.Name)])
		}
	}
	return finalizePlan(base, newSkill, allAgents, presentDeps, cacheDir)
}

func finalizePlan(base Plan, newSkill *skills.Skill, allAgents []agents.Agent, presentDeps map[string]string, cacheDir string) Plan {
	if !strings.EqualFold(newSkill.Name, base.Record.Name) {
		base.Status = StatusError
		base.Err = fmt.Errorf("upstream skill renamed from %q to %q; refusing automatic replacement", base.Record.Name, newSkill.Name)
		return base
	}
	base.NewSkill = newSkill
	base.Targets = PlanTargets(base.Record, allAgents)

	if newSkill.Hash == base.Record.Hash {
		if base.SourceKind == "github" && base.NewRevision != "" && base.NewRevision != base.OldRevision {
			base.Status = StatusNoSkillChanges
		} else {
			base.Status = StatusUpToDate
		}
		return base
	}

	oldSkill := FindApprovedCopy(base.Record, allAgents, cacheDir)
	base.OldSkill = oldSkill
	base.Diff = skills.Diff(oldSkill, newSkill)
	base.Status = StatusUpdateAvailable

	prevDeps := make(map[string]bool)
	for _, d := range base.Record.Depends {
		prevDeps[strings.ToLower(d)] = true
	}
	if oldSkill != nil {
		for _, d := range oldSkill.Depends {
			prevDeps[strings.ToLower(d)] = true
		}
	}
	for _, ds := range skills.CheckDeps(newSkill.Name, newSkill.Depends, presentDeps) {
		if !ds.Present && !prevDeps[strings.ToLower(ds.Name)] {
			base.NewMissingDeps = append(base.NewMissingDeps, ds.Name)
		}
	}
	return base
}

// PlanTargets inspects every owned copy path of rec without modifying disk.
// Missing owned copies are never recreated.
func PlanTargets(rec store.SkillRecord, allAgents []agents.Agent) []TargetPlan {
	var paths []string
	seen := make(map[string]bool)
	addPath := func(p string) {
		if strings.TrimSpace(p) == "" {
			return
		}
		key := agents.ResolvePath(p)
		if seen[key] {
			return
		}
		seen[key] = true
		paths = append(paths, p)
	}
	for _, p := range rec.Owned {
		addPath(p)
	}

	var out []TargetPlan
	for _, p := range paths {
		realPath := agents.ResolvePath(p)
		var readers []agents.Agent
		for _, a := range allAgents {
			if agents.Reads(a, filepath.Dir(p)) {
				readers = append(readers, a)
			}
		}
		st, err := skills.Compare(p, rec.Hash)
		tp := TargetPlan{
			Path:   p,
			Real:   realPath,
			Agents: readers,
		}
		switch {
		case err != nil:
			tp.Action = ActionSkipBlocked
			tp.Reason = err.Error()
		case st == skills.Same:
			tp.Action = ActionUpdate
		case st == skills.Changed:
			tp.Action = ActionSkipEdited
			tp.Reason = "locally edited; left untouched"
		case st == skills.Link:
			tp.Action = ActionSkipLink
			tp.Reason = "symbolic link; left untouched"
		default:
			tp.Action = ActionSkipMissing
			tp.Reason = "removed from disk; not recreated"
		}
		out = append(out, tp)
	}
	return out
}

// Apply executes plan on disk and updates the matching record in state in memory.
// Callers are responsible for persisting state via store.SaveState when StateChanged is true.
// Each replaced copy is saved in tx first, so that it can be undone. A nil tx records nothing.
func Apply(plan Plan, state *store.State, cacheDir string, tx *history.Txn) ApplyResult {
	var res ApplyResult
	if state == nil {
		return res
	}
	recIdx := slices.IndexFunc(state.Skills, func(r store.SkillRecord) bool {
		return r.Name == plan.Record.Name && r.Hash == plan.Record.Hash && r.Source == plan.Record.Source
	})
	if recIdx < 0 {
		res.Failed = 1
		res.Details = append(res.Details, fmt.Sprintf("%s changed in saved state since the update check", plan.Record.Name))
		return res
	}

	if plan.Status == StatusNoSkillChanges {
		if plan.NewRevision != "" && state.Skills[recIdx].Revision != plan.NewRevision {
			// Refresh Revision only when at least one owned copy still matches Hash.
			if slices.ContainsFunc(plan.Targets, func(t TargetPlan) bool { return t.Action == ActionUpdate }) {
				state.Skills[recIdx].Revision = plan.NewRevision
				if plan.NewSkill != nil && plan.NewSkill.Source != "" {
					state.Skills[recIdx].Source = plan.NewSkill.Source
				}
				res.StateChanged = true
			}
		}
		return res
	}

	if plan.Status != StatusUpdateAvailable || plan.NewSkill == nil {
		return res
	}

	rec := state.Skills[recIdx]
	rec.Owned = slices.Clone(rec.Owned)
	rec.Agents = slices.Clone(rec.Agents)
	resultsCopy := make(map[string]store.Result, len(rec.Results))
	for k, v := range rec.Results {
		resultsCopy[k] = v
	}
	rec.Results = resultsCopy

	agentSeen := make(map[string]bool)
	alreadyNew := 0
	for _, t := range plan.Targets {
		if t.Action != ActionUpdate {
			// If a prior partial apply or failed state save already wrote the exact
			// new version to this copy, count it as reconciled rather than edited.
			if t.Action == ActionSkipEdited {
				realOK := t.Real == ""
				if !realOK {
					if now, err := filepath.EvalSymlinks(t.Path); err == nil && now == t.Real {
						realOK = true
					}
				}
				if realOK {
					if st, err := skills.Compare(t.Path, plan.NewSkill.Hash); err == nil && st == skills.Same {
						alreadyNew++
						res.Updated++
						for _, a := range t.Agents {
							rec.Results[a.Command] = store.Result{Path: t.Path, Installed: true}
							if !agentSeen[a.Command] {
								agentSeen[a.Command] = true
								res.UpdatedAgents = append(res.UpdatedAgents, a)
							}
						}
						continue
					}
				}
			}
			res.Skipped++
			if t.Reason != "" {
				res.Details = append(res.Details, fmt.Sprintf("skipped %s (%s)", t.Path, t.Reason))
			}
			continue
		}
		err := tx.Backup(t.Path, plan.Record.Hash)
		if err == nil {
			err = skills.Replace(plan.NewSkill, t.Path, plan.Record.Hash, t.Real)
		}
		if err != nil {
			res.Failed++
			res.Details = append(res.Details, fmt.Sprintf("failed %s: %v", t.Path, err))
			for _, a := range t.Agents {
				rec.Results[a.Command] = store.Result{Path: t.Path, Installed: false, Reason: err.Error()}
			}
			continue
		}
		tx.Replaced(t.Path, plan.Record.Hash, plan.NewSkill.Hash)
		res.Updated++
		for _, a := range t.Agents {
			rec.Results[a.Command] = store.Result{Path: t.Path, Installed: true}
			if !agentSeen[a.Command] {
				agentSeen[a.Command] = true
				res.UpdatedAgents = append(res.UpdatedAgents, a)
			}
		}
	}

	if (res.Updated > 0 || alreadyNew > 0) && res.Failed == 0 {
		cacheApprovedCopy(cacheDir, plan.NewSkill)
		rec.Hash = plan.NewSkill.Hash
		if plan.NewSkill.Source != "" {
			rec.Source = plan.NewSkill.Source
		}
		rec.Revision = plan.NewSkill.Revision
		rec.Depends = slices.Clone(plan.NewSkill.Depends)
		state.Skills[recIdx] = rec
		res.StateChanged = true
	}
	return res
}

func cacheApprovedCopy(cacheDir string, s *skills.Skill) {
	if cacheDir == "" || s == nil || s.Hash == "" {
		return
	}
	cacheFolder := filepath.Join(cacheDir, s.Hash)
	if status, _ := skills.Check(s, cacheFolder); status == skills.New {
		_ = skills.Install(s, cacheFolder)
	}
}

func presentSkillSet(allAgents, activeAgents []agents.Agent) map[string]string {
	var folders []string
	seen := make(map[string]bool)
	for _, a := range allAgents {
		for _, f := range a.Folders {
			if f == "" || seen[f] {
				continue
			}
			seen[f] = true
			folders = append(folders, f)
		}
	}
	found := skills.Scan(folders)
	return skills.PresentSkillPaths(activeAgents, found)
}

func shortSHA(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

// ResolveSafeRepoDir returns the folder rawPath inside a repository checkout.
// It refuses paths and links that leave the checkout.
func ResolveSafeRepoDir(repoRoot, realRoot, rawPath string) (targetDir, cleanRel string, err error) {
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" || trimmed == "." {
		return repoRoot, ".", nil
	}
	for _, r := range trimmed {
		if r < 0x20 || r == 0x7f {
			return "", "", fmt.Errorf("unsafe skill path %q", rawPath)
		}
	}
	if strings.ContainsRune(trimmed, '\\') || path.IsAbs(trimmed) || filepath.IsAbs(trimmed) {
		return "", "", fmt.Errorf("unsafe skill path %q", rawPath)
	}
	cleaned := path.Clean(trimmed)
	if cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "/") {
		return "", "", fmt.Errorf("skill path %q escapes repo root", rawPath)
	}
	candidate := filepath.Join(repoRoot, filepath.FromSlash(cleaned))
	resolved, err := filepath.EvalSymlinks(candidate)
	if err != nil {
		return "", "", err
	}
	rel, err := filepath.Rel(realRoot, resolved)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", "", fmt.Errorf("skill path %q escapes repo root", rawPath)
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.IsDir() {
		return "", "", fmt.Errorf("skill path %q is not a folder", rawPath)
	}
	return resolved, cleaned, nil
}

func findSkillInRepo(repoRoot, realRoot, want string) (targetDir, cleanRel string, err error) {
	type cand struct {
		realDir  string
		relDir   string
		fmName   string
		baseName string
	}
	var cands []cand
	_ = filepath.WalkDir(repoRoot, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.Type()&fs.ModeSymlink != 0 || d.IsDir() || d.Name() != "SKILL.md" {
			return nil
		}
		relFile, err := filepath.Rel(repoRoot, p)
		if err != nil {
			return nil
		}
		slashFile := filepath.ToSlash(relFile)
		if catalog.IgnoredSkillPath(slashFile) {
			return nil
		}
		dir := filepath.Dir(p)
		realDir, err := filepath.EvalSymlinks(dir)
		if err != nil {
			return nil
		}
		relCheck, err := filepath.Rel(realRoot, realDir)
		if err != nil || relCheck == ".." || strings.HasPrefix(relCheck, ".."+string(filepath.Separator)) {
			return nil
		}
		relDir := path.Dir(slashFile)
		if relDir == "" {
			relDir = "."
		}
		f, err := os.Open(p)
		if err != nil {
			return nil
		}
		raw, err := io.ReadAll(io.LimitReader(f, 64<<10))
		f.Close()
		if err != nil {
			return nil
		}
		fmName, _ := skills.ParseFrontmatter(raw)
		baseName := path.Base(relDir)
		if relDir == "." {
			baseName = ""
		}
		cands = append(cands, cand{realDir: realDir, relDir: relDir, fmName: strings.TrimSpace(fmName), baseName: baseName})
		return nil
	})
	for _, c := range cands {
		if c.fmName == want {
			return c.realDir, c.relDir, nil
		}
	}
	for _, c := range cands {
		if strings.EqualFold(c.fmName, want) {
			return c.realDir, c.relDir, nil
		}
	}
	for _, c := range cands {
		if c.baseName == want || strings.EqualFold(c.baseName, want) {
			return c.realDir, c.relDir, nil
		}
	}
	return "", "", errors.New("no matching SKILL.md found")
}

package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/zaki2993/skillparcel/internal/agents"
	"github.com/zaki2993/skillparcel/internal/catalog"
	"github.com/zaki2993/skillparcel/internal/github"
	"github.com/zaki2993/skillparcel/internal/skills"
	"github.com/zaki2993/skillparcel/internal/store"
)

const addHelpText = `Usage:
  skillparcel add [flags] <source>

Install a skill from a public GitHub repository (owner/repo or HTTPS URL)
or a local skill folder.

Flags:
  --skill <name>   Install only the named skill from a repository.
  -y, --yes        Confirm and install without prompting.
  -h, --help       Show this help.
`

const addTimeout = 2 * time.Minute

type cliPreviewTarget struct {
	Folder string
	Dest   string
	Agents []agents.Agent
	Others []string
	Status skills.Status
	Reason string
}

type cliAddEntry struct {
	Skill   *skills.Skill
	Scripts int
	Targets []cliPreviewTarget
}

func runAdd(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("add", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	skillFilter := fs.String("skill", "", "")
	yes := fs.Bool("yes", false, "")
	fs.BoolVar(yes, "y", false, "")

	pos, err := parseInterspersed(fs, args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(stdout, addHelpText)
			return 0
		}
		return usageError(stderr, err.Error())
	}
	if len(pos) != 1 {
		return usageError(stderr, "add requires exactly 1 source (owner/repo, GitHub URL, or folder)")
	}
	source := strings.TrimSpace(pos[0])
	if source == "" {
		return usageError(stderr, "source cannot be empty")
	}
	skillFlagSet := false
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "skill" {
			skillFlagSet = true
		}
	})
	if skillFlagSet && strings.TrimSpace(*skillFilter) == "" {
		return usageError(stderr, "--skill cannot be empty")
	}

	home, _, all, cfg, _, code := loadAgentsConfig(stderr)
	if code != 0 {
		return code
	}
	selected := configuredAgents(all, cfg.Agents)
	if len(selected) == 0 {
		fmt.Fprintln(stderr, "skillparcel: no agents configured yet. Run 'skillparcel' to choose your agents first.")
		return 1
	}

	statePath, err := store.StatePath()
	if err != nil {
		fmt.Fprintf(stderr, "skillparcel: cannot find your config folder: %v\n", err)
		return 1
	}
	state, err := store.LoadState(statePath)
	if err != nil {
		fmt.Fprintf(stderr, "skillparcel: cannot read saved skills: %v\nFix or delete %s, then try again.\n", err, statePath)
		return 1
	}

	loaded, err := loadSkillsFromSource(source, strings.TrimSpace(*skillFilter))
	if err != nil {
		fmt.Fprintf(stderr, "skillparcel: %v\n", err)
		return 1
	}

	entries := buildAddPreview(loaded, selected, all, state)
	printAddPreview(stdout, home, entries)

	if !*yes {
		if !interactiveFn() {
			fmt.Fprintln(stdout, "Re-run with --yes to install without a prompt.")
			return 0
		}
		if !promptYesNo(stdin, stdout, "Install? [Y/n]: ", true) {
			fmt.Fprintln(stdout, "Install canceled.")
			return 0
		}
	}

	cacheDir, _ := store.CacheDir()
	return executeAdd(stdout, stderr, home, statePath, cacheDir, selected, entries)
}

func isExplicitGitHubSource(source string) bool {
	lower := strings.ToLower(source)
	return strings.HasPrefix(lower, "http://") ||
		strings.HasPrefix(lower, "https://") ||
		strings.HasPrefix(lower, "github.com/")
}

func loadSkillsFromSource(source, skillFilter string) ([]*skills.Skill, error) {
	if !isExplicitGitHubSource(source) {
		if info, err := os.Stat(source); err == nil && info.IsDir() {
			return loadLocalSkill(source, skillFilter)
		}
	}
	if repo, ok := github.Parse(source); ok {
		return loadSkillsFromGitHub(repo, skillFilter)
	}
	return loadLocalSkill(source, skillFilter)
}

func loadLocalSkill(source, skillFilter string) ([]*skills.Skill, error) {
	s, err := skills.Read(source)
	if err != nil {
		return nil, err
	}
	if skillFilter != "" && s.Name != skillFilter {
		return nil, fmt.Errorf("no skill named %q found at %s (found %q)", skillFilter, source, s.Name)
	}
	return []*skills.Skill{s}, nil
}

func loadSkillsFromGitHub(repo github.Repo, skillFilter string) ([]*skills.Skill, error) {
	ctx, cancel := context.WithTimeout(context.Background(), addTimeout)
	defer cancel()

	sha, err := github.Resolve(ctx, repo)
	if err != nil {
		return nil, fmt.Errorf("cannot resolve %s: %w", repo, err)
	}
	tmpRoot, err := os.MkdirTemp("", "skillparcel-add-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmpRoot)

	dest := filepath.Join(tmpRoot, "repo")
	if err := github.Download(ctx, repo, sha, dest); err != nil {
		return nil, fmt.Errorf("cannot download %s: %w", repo, err)
	}
	realRoot, err := filepath.EvalSymlinks(dest)
	if err != nil {
		return nil, err
	}

	return discoverRepoSkills(dest, realRoot, repo, sha, skillFilter)
}

type repoSkillCandidate struct {
	realDir  string
	relDir   string
	fmName   string
	baseName string
}

func discoverRepoSkills(repoRoot, realRoot string, repo github.Repo, sha, skillFilter string) ([]*skills.Skill, error) {
	var cands []repoSkillCandidate
	var walkErr error
	err := filepath.WalkDir(repoRoot, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		if d.IsDir() || d.Name() != "SKILL.md" {
			return nil
		}
		relFile, err := filepath.Rel(repoRoot, p)
		if err != nil {
			return err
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
		if !isInside(realDir, realRoot) {
			walkErr = fmt.Errorf("skill path %q escapes the repository root", slashFile)
			return filepath.SkipAll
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
		cands = append(cands, repoSkillCandidate{
			realDir:  realDir,
			relDir:   relDir,
			fmName:   strings.TrimSpace(fmName),
			baseName: baseName,
		})
		return nil
	})
	if walkErr != nil {
		return nil, walkErr
	}
	if err != nil {
		return nil, err
	}
	if len(cands) == 0 {
		return nil, fmt.Errorf("no SKILL.md found in %s", repo)
	}

	if skillFilter != "" {
		chosen, ok := matchRepoCandidate(cands, skillFilter)
		if !ok {
			return nil, fmt.Errorf("no skill named %q found in %s", skillFilter, repo)
		}
		s, err := skills.ReadSource(chosen.realDir)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", skillFilter, err)
		}
		s.Source = repo.Tree(sha, chosen.relDir)
		s.Revision = sha
		return []*skills.Skill{s}, nil
	}

	var out []*skills.Skill
	for _, c := range cands {
		s, err := skills.ReadSource(c.realDir)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", c.relDir, err)
		}
		s.Source = repo.Tree(sha, c.relDir)
		s.Revision = sha
		out = append(out, s)
	}
	slices.SortStableFunc(out, func(a, b *skills.Skill) int {
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	return out, nil
}

func matchRepoCandidate(cands []repoSkillCandidate, want string) (repoSkillCandidate, bool) {
	for _, c := range cands {
		if c.fmName != "" && c.fmName == want {
			return c, true
		}
	}
	for _, c := range cands {
		if c.fmName != "" && strings.EqualFold(c.fmName, want) {
			return c, true
		}
	}
	for _, c := range cands {
		if c.baseName != "" && c.baseName == want {
			return c, true
		}
	}
	for _, c := range cands {
		if c.baseName != "" && strings.EqualFold(c.baseName, want) {
			return c, true
		}
	}
	return repoSkillCandidate{}, false
}

func buildAddPreview(loaded []*skills.Skill, selected, all []agents.Agent, state store.State) []cliAddEntry {
	entries := make([]cliAddEntry, 0, len(loaded))
	seenNames := make(map[string]bool, len(loaded))
	for _, s := range loaded {
		if s == nil {
			continue
		}
		targets := skills.Targets(selected, all, skillExistsFunc(s.Name))
		var blockReason string
		if seenNames[s.Name] {
			blockReason = fmt.Sprintf("Duplicate skill %q in this install batch. Skipped.", s.Name)
		} else {
			seenNames[s.Name] = true
			if recIdx := slices.IndexFunc(state.Skills, func(r store.SkillRecord) bool {
				return r.Name == s.Name
			}); recIdx >= 0 {
				existing := state.Skills[recIdx]
				if existing.Hash != s.Hash && hasExistingOwnedCopy(existing) {
					blockReason = fmt.Sprintf("Another version of %s is already managed. Remove or delete the old copy first.", s.Name)
				}
			}
		}

		previewTargets := make([]cliPreviewTarget, 0, len(targets))
		for _, t := range targets {
			st, reason := skills.Check(s, t.Folder)
			if blockReason != "" {
				st = skills.Blocked
				reason = blockReason
			}
			previewTargets = append(previewTargets, cliPreviewTarget{
				Folder: t.Folder,
				Dest:   filepath.Join(t.Folder, s.Name),
				Agents: t.Agents,
				Others: t.Others,
				Status: st,
				Reason: reason,
			})
		}
		entries = append(entries, cliAddEntry{
			Skill:   s,
			Scripts: countScripts(s),
			Targets: previewTargets,
		})
	}
	return entries
}

func printAddPreview(out io.Writer, home string, entries []cliAddEntry) {
	for i, e := range entries {
		if i > 0 {
			fmt.Fprintln(out)
		}
		fmt.Fprintln(out, e.Skill.Name)
		src := shortPath(home, e.Skill.Source)
		if e.Skill.Revision != "" {
			src += " (" + shortSHA(e.Skill.Revision) + ")"
		}
		fmt.Fprintf(out, "  Source: %s\n", src)
		if e.Scripts > 0 {
			fmt.Fprintf(out, "  Warning: contains %d %s. Skillparcel never runs scripts; review before use.\n", e.Scripts, pluralize(e.Scripts, "script", "scripts"))
		}
		printPreviewTargets(out, home, e.Targets)
	}
}

func printPreviewTargets(out io.Writer, home string, targets []cliPreviewTarget) {
	for _, t := range targets {
		label := "new"
		switch t.Status {
		case skills.Present:
			label = "already installed"
		case skills.Blocked:
			label = "blocked"
		}
		agentDesc := joinAgentNames(t.Agents)
		if len(t.Others) > 0 {
			agentDesc += "; also read by " + strings.Join(t.Others, ", ")
		}
		line := fmt.Sprintf("  %s  %s  (%s)", label, shortPath(home, t.Dest), agentDesc)
		if t.Status == skills.Blocked && t.Reason != "" {
			line += ": " + t.Reason
		}
		fmt.Fprintln(out, line)
	}
}

func executeAdd(stdout, stderr io.Writer, home, statePath, cacheDir string, selected []agents.Agent, entries []cliAddEntry) int {
	fresh, err := store.LoadState(statePath)
	if err != nil {
		fmt.Fprintf(stderr, "skillparcel: cannot read saved skills: %v\n", err)
		return 1
	}

	seenNames := make(map[string]bool, len(entries))
	installedAgentsMap := make(map[string]bool)
	var installedAgentList []agents.Agent
	createdTotal := 0
	presentTotal := 0
	blockedTotal := 0
	stateChanged := false
	var proofs []string

	for _, entry := range entries {
		s := entry.Skill
		if s == nil {
			continue
		}
		if seenNames[s.Name] {
			blockedTotal += max(1, len(entry.Targets))
			continue
		}
		seenNames[s.Name] = true

		recIdx := slices.IndexFunc(fresh.Skills, func(r store.SkillRecord) bool {
			return r.Name == s.Name
		})
		hadExisting := recIdx >= 0
		var rec store.SkillRecord
		origHash := ""
		if hadExisting {
			rec = fresh.Skills[recIdx]
			origHash = rec.Hash
			if rec.Hash != s.Hash {
				if hasExistingOwnedCopy(rec) {
					blockedTotal += max(1, len(entry.Targets))
					proofs = append(proofs, fmt.Sprintf("%s: Another version of %s is already managed. Remove or delete the old copy first.", s.Name, s.Name))
					continue
				}
				rec.Owned = nil
				rec.Agents = nil
				rec.Results = nil
			}
		} else {
			rec = store.SkillRecord{Name: s.Name}
		}
		rec.Owned = slices.Clone(rec.Owned)
		rec.Agents = slices.Clone(rec.Agents)
		resultsCopy := make(map[string]store.Result, len(rec.Results)+len(selected))
		for k, v := range rec.Results {
			resultsCopy[k] = v
		}
		rec.Results = resultsCopy

		skillCreated := 0
		skillPresent := 0
		for _, t := range entry.Targets {
			dest := filepath.Join(t.Folder, s.Name)
			st, reason := skills.Check(s, t.Folder)
			switch st {
			case skills.New:
				if err := skills.Install(s, t.Folder); err != nil {
					blockedTotal++
					for _, a := range t.Agents {
						rec.Results[a.Command] = store.Result{Path: dest, Installed: false, Reason: err.Error()}
						proofs = append(proofs, fmt.Sprintf("%s ✗ %s (%s)", a.Name, shortPath(home, dest), sanitizeLine(err.Error())))
					}
					continue
				}
				skillCreated++
				createdTotal++
				if realPath, err := filepath.EvalSymlinks(dest); err == nil && realPath != "" {
					if !slices.Contains(rec.Owned, realPath) {
						rec.Owned = append(rec.Owned, realPath)
					}
				}
				for _, a := range t.Agents {
					rec.Results[a.Command] = store.Result{Path: dest, Installed: true}
					if !slices.Contains(rec.Agents, a.Command) {
						rec.Agents = append(rec.Agents, a.Command)
					}
					proofs = append(proofs, fmt.Sprintf("%s ✓ %s", a.Name, shortPath(home, dest)))
					if !installedAgentsMap[a.Command] {
						installedAgentsMap[a.Command] = true
						installedAgentList = append(installedAgentList, a)
					}
				}
			case skills.Present:
				skillPresent++
				presentTotal++
				for _, a := range t.Agents {
					rec.Results[a.Command] = store.Result{Path: dest, Installed: true}
					if !slices.Contains(rec.Agents, a.Command) {
						rec.Agents = append(rec.Agents, a.Command)
					}
					proofs = append(proofs, fmt.Sprintf("%s ✓ %s (already installed)", a.Name, shortPath(home, dest)))
					if !installedAgentsMap[a.Command] {
						installedAgentsMap[a.Command] = true
						installedAgentList = append(installedAgentList, a)
					}
				}
			default:
				blockedTotal++
				for _, a := range t.Agents {
					rec.Results[a.Command] = store.Result{Path: dest, Installed: false, Reason: reason}
					proofs = append(proofs, fmt.Sprintf("%s ✗ %s (%s)", a.Name, shortPath(home, dest), reason))
				}
			}
		}

		if skillCreated > 0 {
			if !hadExisting || origHash != s.Hash || rec.Source == "" {
				rec.Source = s.Source
				rec.Hash = s.Hash
				rec.Revision = s.Revision
			}
			cacheApprovedCopy(cacheDir, s)
			if hadExisting {
				fresh.Skills[recIdx] = rec
			} else {
				fresh.Skills = append(fresh.Skills, rec)
			}
			stateChanged = true
		} else if hadExisting && origHash == s.Hash && skillPresent > 0 {
			cacheApprovedCopy(cacheDir, s)
		}
	}

	if stateChanged {
		if err := store.SaveState(statePath, fresh); err != nil {
			fmt.Fprintf(stderr, "skillparcel: installed files, but cannot save state: %v\n", err)
			return 1
		}
	}

	if len(proofs) > 0 {
		fmt.Fprintln(stdout)
		for _, p := range proofs {
			fmt.Fprintln(stdout, p)
		}
	}
	if hints := collectReloadHints(installedAgentList); hints != "" {
		fmt.Fprintln(stdout, hints)
	}
	if createdTotal == 0 && presentTotal == 0 && blockedTotal > 0 {
		return 1
	}
	return 0
}

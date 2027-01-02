package cli

import (
	"bufio"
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
	"github.com/zaki2993/skillparcel/internal/history"
	"github.com/zaki2993/skillparcel/internal/off"
	"github.com/zaki2993/skillparcel/internal/skills"
	"github.com/zaki2993/skillparcel/internal/store"
	"github.com/zaki2993/skillparcel/internal/update"
)

const addHelpText = `Usage:
  skillparcel add [flags] <source>

Install a skill from a public GitHub repository (owner/repo or HTTPS URL)
or a local skill folder.

Flags:
  --skill <name>   Install only the named skill from a repository.
  --with-deps      Include missing same-repo or sibling dependencies.
                   In a terminal without this flag, add asks whether to
                   include them.
  -y, --yes        Confirm and install without prompting.
  -h, --help       Show this help.
`

const noAgentsMessage = "skillparcel: no agents configured yet. Run 'skillparcel' to choose your agents first."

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
	Skill       *skills.Skill
	Scripts     int
	ScriptPaths []string
	BinaryPaths []string
	Findings    []skills.Finding
	HighRisk    bool
	Targets     []cliPreviewTarget
	IsDep       bool
	RequiredBy  []string
	MissingDeps []skills.MissingDep
	DepCapped   bool
}

type loadedSource struct {
	Skills      []*skills.Skill
	Deps        []*skills.Skill
	DepReqBy    map[string][]string
	MissingDeps []skills.MissingDep
	DepCapped   bool
}

func runAdd(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("add", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	skillFilter := fs.String("skill", "", "")
	withDeps := fs.Bool("with-deps", false, "")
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
		fmt.Fprintln(stderr, noAgentsMessage)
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

	loaded, err := loadSkillsFromSource(source, strings.TrimSpace(*skillFilter), home)
	if err != nil {
		fmt.Fprintf(stderr, "skillparcel: %v\n", err)
		return 1
	}

	entries, optionalDeps := buildAddPreview(loaded, selected, all, state, *withDeps)
	ix, err := off.Load(statePath)
	if err != nil {
		fmt.Fprintf(stderr, "skillparcel: %s\n", sanitizeLine(err.Error()))
		return 1
	}
	blockOff(entries, ix)
	blockOff(optionalDeps, ix)
	askDeps := !*yes && len(optionalDeps) > 0 && interactiveFn()
	printAddPreview(stdout, home, entries, optionalDeps, askDeps)

	if !*yes {
		if !interactiveFn() {
			fmt.Fprintln(stdout, "Re-run with --yes to install without a prompt.")
			return 0
		}
		if askDeps {
			switch promptDepChoice(stdin, stdout, allDepsClean(optionalDeps)) {
			case depChoiceWith:
				entries = append(entries, optionalDeps...)
			case depChoiceOnly:
			default:
				fmt.Fprintln(stdout, "Install canceled.")
				return 0
			}
		} else if !promptYesNo(stdin, stdout, "Install? [Y/n]: ", true) {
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

func loadSkillsFromSource(source, skillFilter, home string) (*loadedSource, error) {
	source = update.NormalizeGitHubLink(source)
	if !isExplicitGitHubSource(source) {
		if info, err := os.Stat(source); err == nil && info.IsDir() {
			return loadLocalSkill(source, skillFilter, home)
		}
	}
	if repo, ok := github.Parse(source); ok {
		return loadSkillsFromGitHub(repo, skillFilter)
	}
	if isExplicitGitHubSource(source) {
		if repo, folder, ok := update.ParseGitHubSource(source); ok {
			if folder == "." {
				return nil, fmt.Errorf("only links to a whole GitHub repository are supported. Try: skillparcel add %s", repo)
			}
			return nil, fmt.Errorf("GitHub folder links are not supported, because add installs from the default branch. Try: skillparcel add %s --skill %s", repo, sanitizeLine(path.Base(folder)))
		}
		return nil, fmt.Errorf("%s is not a GitHub repository link. Use owner/repo or https://github.com/owner/repo", sanitizeLine(source))
	}
	return loadLocalSkill(source, skillFilter, home)
}

func loadLocalSkill(source, skillFilter, home string) (*loadedSource, error) {
	s, err := skills.ReadSource(source)
	if err != nil {
		return nil, err
	}
	if skillFilter != "" && s.Name != skillFilter {
		return nil, fmt.Errorf("no skill named %q found at %s (found %q)", skillFilter, source, s.Name)
	}
	absDir, aerr := filepath.Abs(source)
	if aerr != nil {
		return &loadedSource{Skills: []*skills.Skill{s}}, nil
	}
	graph := skills.ResolveLocalSiblingDeps(absDir, filepath.Dir(absDir), home)
	out := &loadedSource{
		Skills:      []*skills.Skill{s},
		DepReqBy:    make(map[string][]string),
		MissingDeps: graph.Missing,
		DepCapped:   graph.Capped,
	}
	// Replace raw DeclaredDepNames with resolver-confirmed names when the parent
	// folder was scanned; keep declared names when scanning was skipped ($HOME, /).
	if graph.DepsBySkill != nil {
		s.Depends = slices.Clone(graph.DepsBySkill[strings.ToLower(s.Name)])
	}
	for _, dep := range graph.Resolved {
		ds, derr := skills.ReadSource(dep.Dir)
		if derr != nil {
			for _, reqBy := range dep.RequiredBy {
				out.MissingDeps = append(out.MissingDeps, skills.MissingDep{
					Name:       dep.Name,
					Raw:        dep.RelPath + " (invalid SKILL.md)",
					Source:     "frontmatter",
					RequiredBy: reqBy,
				})
			}
			continue
		}
		ds.Depends = slices.Clone(graph.DepsBySkill[strings.ToLower(dep.Name)])
		out.Deps = append(out.Deps, ds)
		out.DepReqBy[strings.ToLower(ds.Name)] = slices.Clone(dep.RequiredBy)
	}
	return out, nil
}

func loadSkillsFromGitHub(repo github.Repo, skillFilter string) (*loadedSource, error) {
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

func discoverRepoSkills(repoRoot, realRoot string, repo github.Repo, sha, skillFilter string) (*loadedSource, error) {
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
		graph := skills.ResolveRepoDeps(repoRoot, []string{chosen.realDir}, catalog.IgnoredSkillPath)
		return buildLoadedSourceFromGraph([]*skills.Skill{s}, graph, repo, sha), nil
	}

	var out []*skills.Skill
	seedDirs := make([]string, 0, len(cands))
	for _, c := range cands {
		s, err := skills.ReadSource(c.realDir)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", c.relDir, err)
		}
		s.Source = repo.Tree(sha, c.relDir)
		s.Revision = sha
		out = append(out, s)
		seedDirs = append(seedDirs, c.realDir)
	}
	slices.SortStableFunc(out, func(a, b *skills.Skill) int {
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	graph := skills.ResolveRepoDeps(repoRoot, seedDirs, catalog.IgnoredSkillPath)
	return buildLoadedSourceFromGraph(out, graph, repo, sha), nil
}

func buildLoadedSourceFromGraph(seeds []*skills.Skill, graph skills.DepGraph, repo github.Repo, sha string) *loadedSource {
	for _, s := range seeds {
		// Replace raw DeclaredDepNames with resolver-confirmed names.
		s.Depends = slices.Clone(graph.DepsBySkill[strings.ToLower(s.Name)])
	}
	res := &loadedSource{
		Skills:      seeds,
		DepReqBy:    make(map[string][]string, len(graph.Resolved)),
		MissingDeps: graph.Missing,
		DepCapped:   graph.Capped,
	}
	for _, dep := range graph.Resolved {
		ds, derr := skills.ReadSource(dep.Dir)
		if derr != nil {
			for _, reqBy := range dep.RequiredBy {
				res.MissingDeps = append(res.MissingDeps, skills.MissingDep{
					Name:       dep.Name,
					Raw:        dep.RelPath + " (invalid SKILL.md)",
					Source:     "frontmatter",
					RequiredBy: reqBy,
				})
			}
			continue
		}
		ds.Source = repo.Tree(sha, dep.RelPath)
		ds.Revision = sha
		ds.Depends = slices.Clone(graph.DepsBySkill[strings.ToLower(dep.Name)])
		res.Deps = append(res.Deps, ds)
		res.DepReqBy[strings.ToLower(ds.Name)] = slices.Clone(dep.RequiredBy)
	}
	return res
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

func buildAddPreview(loaded *loadedSource, selected, all []agents.Agent, state store.State, withDeps bool) (entries []cliAddEntry, optionalDeps []cliAddEntry) {
	if loaded == nil {
		return nil, nil
	}
	entries = make([]cliAddEntry, 0, len(loaded.Skills)+len(loaded.Deps))
	seenNames := make(map[string]bool, len(loaded.Skills))
	seedIdx := make(map[string]int, len(loaded.Skills))

	makeEntry := func(s *skills.Skill, isDep bool, reqBy []string) (cliAddEntry, bool) {
		targets := skills.Targets(selected, all, skillExistsFunc(s.Name))
		var blockReason string
		if seenNames[s.Name] {
			if isDep {
				return cliAddEntry{}, false
			}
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

		allPresent := len(targets) > 0
		previewTargets := make([]cliPreviewTarget, 0, len(targets))
		for _, t := range targets {
			st, reason := skills.Check(s, t.Folder)
			if blockReason != "" {
				st = skills.Blocked
				reason = blockReason
			}
			if st != skills.Present {
				allPresent = false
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
		if isDep && allPresent {
			return cliAddEntry{}, false
		}
		findings := skills.Audit(s)
		scriptPaths := skills.ScriptPaths(s)
		return cliAddEntry{
			Skill:       s,
			Scripts:     len(scriptPaths),
			ScriptPaths: scriptPaths,
			BinaryPaths: skills.BinaryPaths(s),
			Findings:    findings,
			HighRisk:    skills.HasHighRisk(findings),
			Targets:     previewTargets,
			IsDep:       isDep,
			RequiredBy:  reqBy,
		}, true
	}

	for _, s := range loaded.Skills {
		if s == nil {
			continue
		}
		e, ok := makeEntry(s, false, nil)
		if !ok {
			continue
		}
		seedIdx[strings.ToLower(s.Name)] = len(entries)
		entries = append(entries, e)
	}
	depEntryIdx := make(map[string]int, len(loaded.Deps))
	depOptIdx := make(map[string]int, len(loaded.Deps))
	for _, ds := range loaded.Deps {
		if ds == nil {
			continue
		}
		e, ok := makeEntry(ds, true, loaded.DepReqBy[strings.ToLower(ds.Name)])
		if !ok {
			continue
		}
		if withDeps {
			depEntryIdx[strings.ToLower(ds.Name)] = len(entries)
			entries = append(entries, e)
		} else {
			depOptIdx[strings.ToLower(ds.Name)] = len(optionalDeps)
			optionalDeps = append(optionalDeps, e)
		}
	}
	// Attach unresolved/external dependency notes to seed, included dep, or optional dep entries.
	for _, miss := range loaded.MissingDeps {
		lowReq := strings.ToLower(miss.RequiredBy)
		if idx, ok := seedIdx[lowReq]; ok {
			entries[idx].MissingDeps = append(entries[idx].MissingDeps, miss)
		} else if idx, ok := depEntryIdx[lowReq]; ok {
			entries[idx].MissingDeps = append(entries[idx].MissingDeps, miss)
		} else if idx, ok := depOptIdx[lowReq]; ok {
			optionalDeps[idx].MissingDeps = append(optionalDeps[idx].MissingDeps, miss)
		} else if len(entries) > 0 {
			entries[0].MissingDeps = append(entries[0].MissingDeps, miss)
		}
	}
	if loaded.DepCapped && len(entries) > 0 {
		entries[0].DepCapped = true
	}
	return entries, optionalDeps
}

// blockOff marks the targets of each off skill, so the preview tells why
// nothing is written.
func blockOff(entries []cliAddEntry, ix off.Index) {
	for _, e := range entries {
		if e.Skill == nil || !ix.Has(e.Skill.Name) {
			continue
		}
		for i := range e.Targets {
			e.Targets[i].Status, e.Targets[i].Reason = skills.Blocked, off.Message(e.Skill.Name)
		}
	}
}

type depChoice int

const (
	depChoiceCancel depChoice = iota
	depChoiceWith
	depChoiceOnly
)

// allDepsClean reports whether every optional dependency has no scripts, no
// conflict on disk, and no high-severity safety findings.
func allDepsClean(deps []cliAddEntry) bool {
	for _, d := range deps {
		if d.Scripts > 0 || d.HighRisk || hasBlockedTarget(d.Targets) {
			return false
		}
	}
	return true
}

func hasBlockedTarget(targets []cliPreviewTarget) bool {
	return slices.ContainsFunc(targets, func(t cliPreviewTarget) bool { return t.Status == skills.Blocked })
}

// promptDepChoice asks whether to include missing dependencies. The default is
// "with deps" only when every dependency is clean. EOF or a read error cancels.
func promptDepChoice(in io.Reader, out io.Writer, defaultWithDeps bool) depChoice {
	prompt := "Install? [Y]es (with deps) / [o]nly requested / [n]o: "
	if !defaultWithDeps {
		prompt = "Install? [y]es (with deps) / [O]nly requested / [n]o: "
	}
	reader := bufio.NewReader(in)
	// Re-ask on a typo; only "n", EOF, or a third bad answer cancels.
	for attempt := 0; attempt < 3; attempt++ {
		fmt.Fprint(out, prompt)
		line, err := reader.ReadString('\n')
		if err != nil && line == "" {
			fmt.Fprintln(out)
			return depChoiceCancel
		}
		switch strings.ToLower(strings.TrimSpace(line)) {
		case "":
			if defaultWithDeps {
				return depChoiceWith
			}
			return depChoiceOnly
		case "y", "yes":
			return depChoiceWith
		case "o", "only":
			return depChoiceOnly
		case "n", "no":
			return depChoiceCancel
		}
		fmt.Fprintln(out, "Type y, o, or n.")
	}
	return depChoiceCancel
}

func printAddPreview(out io.Writer, home string, entries, optionalDeps []cliAddEntry, askDeps bool) {
	for i, e := range entries {
		if i > 0 {
			fmt.Fprintln(out)
		}
		title := e.Skill.Name
		if e.IsDep && len(e.RequiredBy) > 0 {
			title += " (dependency of " + strings.Join(e.RequiredBy, ", ") + ")"
		}
		fmt.Fprintln(out, title)
		src := shortPath(home, e.Skill.Source)
		if e.Skill.Revision != "" {
			src += " (" + shortSHA(e.Skill.Revision) + ")"
		}
		fmt.Fprintf(out, "  Source: %s\n", sanitizeLine(src))
		printAddAudit(out, "  ", e)
		printPreviewTargets(out, home, e.Targets)
		for _, miss := range e.MissingDeps {
			label := sanitizeLine(miss.Name)
			if label == "" {
				label = sanitizeLine(miss.Raw)
			}
			if miss.RequiredBy != "" && !strings.EqualFold(miss.RequiredBy, e.Skill.Name) {
				fmt.Fprintf(out, "  Note: unresolved dependency %s (needed by %s; not fetched automatically).\n", label, sanitizeLine(miss.RequiredBy))
			} else {
				fmt.Fprintf(out, "  Note: unresolved dependency %s (not fetched automatically).\n", label)
			}
		}
		if e.DepCapped {
			fmt.Fprintf(out, "  Note: dependency limit (%d) reached; extra dependencies were skipped.\n", skills.MaxResolvedDeps)
		}
	}
	if len(optionalDeps) > 0 {
		hasConflict := false
		for _, d := range optionalDeps {
			for _, t := range d.Targets {
				if t.Status == skills.Blocked {
					hasConflict = true
					break
				}
			}
		}
		fmt.Fprintln(out)
		switch {
		case askDeps:
			fmt.Fprintln(out, "Missing dependencies (choose below):")
		case hasConflict:
			fmt.Fprintln(out, "Additional dependencies (not included; re-run with --with-deps):")
		default:
			fmt.Fprintln(out, "Missing dependencies (not included; re-run with --with-deps):")
		}
		if askDeps {
			printDepChoices(out, home, optionalDeps)
			return
		}
		for _, d := range optionalDeps {
			line := "  " + d.Skill.Name
			if len(d.RequiredBy) > 0 {
				line += " (needed by " + strings.Join(d.RequiredBy, ", ") + ")"
			}
			if slices.ContainsFunc(d.Targets, func(t cliPreviewTarget) bool { return t.Status == skills.Blocked }) {
				line += " [conflict on disk]"
			}
			if len(d.Targets) > 0 {
				line += "  " + shortPath(home, d.Targets[0].Dest)
			}
			fmt.Fprintln(out, line)
			printAddAudit(out, "    ", d)
			for _, miss := range d.MissingDeps {
				label := sanitizeLine(miss.Name)
				if label == "" {
					label = sanitizeLine(miss.Raw)
				}
				fmt.Fprintf(out, "    Note: unresolved dependency %s (not fetched automatically).\n", label)
			}
		}
	}
}

// printDepChoices lists each missing dependency with every destination folder
// and its script or conflict warnings, for the interactive prompt.
func printDepChoices(out io.Writer, home string, deps []cliAddEntry) {
	for _, d := range deps {
		line := "  " + d.Skill.Name
		if len(d.RequiredBy) > 0 {
			line += " (needed by " + strings.Join(d.RequiredBy, ", ") + ")"
		}
		fmt.Fprintln(out, line)
		printAddAudit(out, "    ", d)
		for _, t := range d.Targets {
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
			tl := fmt.Sprintf("    %s  %s  (%s)", label, shortPath(home, t.Dest), agentDesc)
			if t.Status == skills.Blocked && t.Reason != "" {
				tl += ": " + sanitizeLine(t.Reason)
			}
			fmt.Fprintln(out, tl)
		}
		for _, miss := range d.MissingDeps {
			label := sanitizeLine(miss.Name)
			if label == "" {
				label = sanitizeLine(miss.Raw)
			}
			fmt.Fprintf(out, "    Note: unresolved dependency %s (not fetched automatically).\n", label)
		}
	}
	if !allDepsClean(deps) {
		fmt.Fprintln(out, "  Some dependencies have scripts, conflicts, or high-risk warnings, so the default installs only the requested skills.")
	}
}

const maxCLIRiskLines = 6

func printAddAudit(out io.Writer, indent string, e cliAddEntry) {
	if e.Scripts > 0 {
		names := formatShortPathList(e.ScriptPaths, 4)
		fmt.Fprintf(out, "%sWarning: contains %d %s (%s) — never run.\n",
			indent, e.Scripts, pluralize(e.Scripts, "script", "scripts"), names)
	}
	if len(e.BinaryPaths) > 0 {
		names := formatShortPathList(e.BinaryPaths, 4)
		fmt.Fprintf(out, "%sBinary:  %s\n", indent, names)
	}
	risks := skills.RiskFindings(e.Findings)
	shown := min(len(risks), maxCLIRiskLines)
	for _, f := range risks[:shown] {
		loc := sanitizeLine(f.Path)
		if f.Line > 0 {
			loc = fmt.Sprintf("%s:%d", loc, f.Line)
		}
		fmt.Fprintf(out, "%sAlert [%s]  %s  %s\n", indent, f.Severity, loc, sanitizeLine(f.Message))
	}
	if extra := len(risks) - shown; extra > 0 {
		fmt.Fprintf(out, "%s  +%d more safety %s\n", indent, extra, pluralize(extra, "alert", "alerts"))
	}
}

func formatShortPathList(paths []string, limit int) string {
	if len(paths) == 0 {
		return ""
	}
	shown := min(len(paths), limit)
	clean := make([]string, shown)
	for i := range shown {
		clean[i] = sanitizeLine(paths[i])
	}
	res := strings.Join(clean, ", ")
	if extra := len(paths) - shown; extra > 0 {
		res += fmt.Sprintf(", +%d more", extra)
	}
	return res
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
			line += ": " + sanitizeLine(t.Reason)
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
	before := history.Clone(fresh)
	tx := history.Begin(statePath, "Install")
	var installed []string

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

		if err := off.Check(statePath, s.Name); err != nil {
			blockedTotal += max(1, len(entry.Targets))
			proofs = append(proofs, sanitizeLine(err.Error()))
			continue
		}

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
				rec.Depends = nil
			}
		} else {
			rec = store.SkillRecord{Name: s.Name}
		}
		rec.Owned = slices.Clone(rec.Owned)
		rec.Agents = slices.Clone(rec.Agents)
		rec.Depends = mergeDepNames(nil, s.Depends)
		resultsCopy := make(map[string]store.Result, len(rec.Results)+len(selected))
		for k, v := range rec.Results {
			resultsCopy[k] = v
		}
		rec.Results = resultsCopy

		skillCreated := 0
		skillPresent := 0
		presentChanged := false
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
				tx.Created(dest, s.Hash)
				if !slices.Contains(installed, s.Name) {
					installed = append(installed, s.Name)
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
					want := store.Result{Path: dest, Installed: true}
					presentChanged = presentChanged || rec.Results[a.Command] != want || !slices.Contains(rec.Agents, a.Command)
					rec.Results[a.Command] = want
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
					proofs = append(proofs, fmt.Sprintf("%s ✗ %s (%s)", a.Name, shortPath(home, dest), sanitizeLine(reason)))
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
			if presentChanged || !slices.Equal(fresh.Skills[recIdx].Depends, rec.Depends) {
				fresh.Skills[recIdx] = rec
				stateChanged = true
			}
		}
	}

	tx.SetTitle(history.Title("Install", installed, entryNames(entries)))
	if stateChanged {
		if err := store.SaveState(statePath, fresh); err != nil {
			commitHistory(stderr, tx, before, before)
			fmt.Fprintf(stderr, "skillparcel: installed files, but cannot save state: %v\n", err)
			return 1
		}
	}
	commitHistory(stderr, tx, before, fresh)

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

func entryNames(entries []cliAddEntry) []string {
	var names []string
	for _, e := range entries {
		if e.Skill != nil && !slices.Contains(names, e.Skill.Name) {
			names = append(names, e.Skill.Name)
		}
	}
	return names
}

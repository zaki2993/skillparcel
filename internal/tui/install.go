package tui

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/zaki2993/skillparcel/internal/agents"
	"github.com/zaki2993/skillparcel/internal/catalog"
	"github.com/zaki2993/skillparcel/internal/github"
	"github.com/zaki2993/skillparcel/internal/history"
	"github.com/zaki2993/skillparcel/internal/off"
	"github.com/zaki2993/skillparcel/internal/parcel"
	"github.com/zaki2993/skillparcel/internal/skills"
	"github.com/zaki2993/skillparcel/internal/store"
)

const installPrepareTimeout = 2 * time.Minute

// PreparedSkill is a downloaded and validated skill ready for install preview.
type PreparedSkill struct {
	Item        DiscoverItem
	Skill       *skills.Skill
	ShortSHA    string
	IsDep       bool
	RequiredBy  []string
	MissingDeps []skills.MissingDep
	DepCapped   bool
	Keep        string // Why the local copy stays. Nothing is written for it.
}

type installPreparedMsg struct {
	seq      int
	prepared []PreparedSkill
	// unfound lists requested dependency names that the source does not have.
	unfound []string
	err     error
}

type installPreviewTarget struct {
	Folder string
	Dest   string
	Agents []agents.Agent
	Others []string
	Status skills.Status
	Reason string
}

type installPreviewEntry struct {
	Prepared    PreparedSkill
	Scripts     int
	ScriptPaths []string
	BinaryPaths []string
	Findings    []skills.Finding
	HighRisk    bool
	Targets     []installPreviewTarget
	Selected    bool // Always true for requested skills; toggle for dependencies.
}

func skillExistsFunc(name string) func(folder string) bool {
	return func(folder string) bool {
		_, err := os.Lstat(filepath.Join(folder, name))
		return err == nil
	}
}

func shortSHA(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

func countRegularFiles(s *skills.Skill) int {
	n := 0
	for _, f := range s.Files {
		if !f.Dir {
			n++
		}
	}
	return n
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

func collectReloadHints(list []agents.Agent) string {
	var seen []string
	for _, a := range list {
		hint := strings.TrimSpace(a.Reload)
		if hint == "" || slices.Contains(seen, hint) {
			continue
		}
		seen = append(seen, hint)
	}
	return strings.Join(seen, " ")
}

func prepareInstall(ctx context.Context, items []DiscoverItem) ([]PreparedSkill, error) {
	if len(items) == 0 {
		return nil, fmt.Errorf("no skills selected")
	}

	type repoGroup struct {
		repo  github.Repo
		items []int // indices into items
	}
	var groups []repoGroup
	groupIdx := make(map[string]int)

	for i, item := range items {
		rawRepo := strings.TrimSpace(item.Repo)
		repo, ok := github.Parse(rawRepo)
		if !ok {
			return nil, fmt.Errorf("invalid GitHub repository %q for %q", rawRepo, item.Name)
		}
		key := strings.ToLower(repo.String())
		if idx, exists := groupIdx[key]; exists {
			groups[idx].items = append(groups[idx].items, i)
		} else {
			groupIdx[key] = len(groups)
			groups = append(groups, repoGroup{repo: repo, items: []int{i}})
		}
	}

	tmpRoot, err := os.MkdirTemp("", "skillparcel-install-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmpRoot)

	prepared := make([]PreparedSkill, len(items))
	for gi, g := range groups {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		sha, err := github.Resolve(ctx, g.repo)
		if err != nil {
			return nil, fmt.Errorf("cannot resolve %s: %w", g.repo, err)
		}
		dest := filepath.Join(tmpRoot, fmt.Sprintf("repo-%d", gi))
		if err := github.Download(ctx, g.repo, sha, dest); err != nil {
			return nil, fmt.Errorf("cannot download %s: %w", g.repo, err)
		}
		realRoot, err := filepath.EvalSymlinks(dest)
		if err != nil {
			return nil, err
		}

		seedDirs := make([]string, 0, len(g.items))
		seedPos := make(map[string]int, len(g.items))
		for _, itemIdx := range g.items {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			item := items[itemIdx]
			var skill *skills.Skill
			var targetDir, relPath string
			if strings.TrimSpace(item.Path) != "" {
				var cleanRel string
				targetDir, cleanRel, err = resolveSafeRepoDir(dest, realRoot, item.Path)
				if err != nil {
					return nil, fmt.Errorf("%s: %w", item.Name, err)
				}
				skill, err = skills.ReadSource(targetDir)
				if err != nil {
					return nil, fmt.Errorf("%s: %w", item.Name, err)
				}
				relPath = cleanRel
			} else {
				var cleanRel string
				targetDir, cleanRel, err = findSkillInRepo(dest, realRoot, item.SkillID, item.Name)
				if err != nil {
					return nil, fmt.Errorf("%s in %s: %w", item.Name, g.repo, err)
				}
				skill, err = skills.ReadSource(targetDir)
				if err != nil {
					return nil, fmt.Errorf("%s: %w", item.Name, err)
				}
				relPath = cleanRel
			}
			skill.Source = g.repo.Tree(sha, relPath)
			skill.Revision = sha
			prepared[itemIdx] = PreparedSkill{
				Item:     item,
				Skill:    skill,
				ShortSHA: shortSHA(sha),
			}
			seedDirs = append(seedDirs, targetDir)
			seedPos[strings.ToLower(skill.Name)] = itemIdx
		}

		depGraph := skills.ResolveRepoDeps(dest, seedDirs, catalog.IgnoredSkillPath)
		for lowName, idx := range seedPos {
			if prepared[idx].Skill != nil {
				// Replace raw DeclaredDepNames with resolver-confirmed names so
				// mismatched folder names and escaped links do not leak into state.
				prepared[idx].Skill.Depends = slices.Clone(depGraph.DepsBySkill[lowName])
			}
		}

		depPos := make(map[string]int, len(depGraph.Resolved))
		for _, dep := range depGraph.Resolved {
			depSkill, derr := skills.ReadSource(dep.Dir)
			if derr != nil {
				for _, reqBy := range dep.RequiredBy {
					depGraph.Missing = append(depGraph.Missing, skills.MissingDep{
						Name:       dep.Name,
						Raw:        dep.RelPath + " (invalid SKILL.md)",
						Source:     "frontmatter",
						RequiredBy: reqBy,
					})
				}
				continue
			}
			depSkill.Source = g.repo.Tree(sha, dep.RelPath)
			depSkill.Revision = sha
			depSkill.Depends = slices.Clone(depGraph.DepsBySkill[strings.ToLower(dep.Name)])
			depItem := DiscoverItem{
				Key:         catalogKey(g.repo.String(), dep.RelPath),
				Name:        depSkill.Name,
				Repo:        g.repo.String(),
				Path:        dep.RelPath,
				Description: depSkill.Description,
			}
			idx := len(prepared)
			prepared = append(prepared, PreparedSkill{
				Item:       depItem,
				Skill:      depSkill,
				ShortSHA:   shortSHA(sha),
				IsDep:      true,
				RequiredBy: slices.Clone(dep.RequiredBy),
			})
			depPos[strings.ToLower(dep.Name)] = idx
			depPos[strings.ToLower(depSkill.Name)] = idx
		}

		// Attach unresolved/external dependency notes to both seed and dep entries.
		for _, miss := range depGraph.Missing {
			lowReq := strings.ToLower(miss.RequiredBy)
			if idx, ok := seedPos[lowReq]; ok {
				prepared[idx].MissingDeps = append(prepared[idx].MissingDeps, miss)
			} else if idx, ok := depPos[lowReq]; ok {
				prepared[idx].MissingDeps = append(prepared[idx].MissingDeps, miss)
			}
		}
		if depGraph.Capped && len(g.items) > 0 {
			prepared[g.items[0]].DepCapped = true
		}
	}
	return prepared, nil
}

func mergeDepNames(a, b []string) []string {
	var out []string
	seen := make(map[string]bool, len(a)+len(b))
	for _, list := range [][]string{a, b} {
		for _, n := range list {
			n = strings.TrimSpace(n)
			if n == "" {
				continue
			}
			low := strings.ToLower(n)
			if seen[low] {
				continue
			}
			seen[low] = true
			out = append(out, n)
		}
	}
	slices.Sort(out)
	return out
}

func resolveSafeRepoDir(repoRoot, realRoot, rawPath string) (targetDir, cleanRel string, err error) {
	trimmed := strings.TrimSpace(rawPath)
	if trimmed == "" || trimmed == "." {
		return repoRoot, ".", nil
	}
	if containsControlChars(trimmed) || strings.ContainsRune(trimmed, '\\') {
		return "", "", fmt.Errorf("unsafe skill path %q", rawPath)
	}
	if strings.HasPrefix(trimmed, "/") || path.IsAbs(trimmed) || filepath.IsAbs(trimmed) {
		return "", "", fmt.Errorf("skill path %q must be relative", rawPath)
	}
	cleaned := path.Clean(trimmed)
	if cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.HasPrefix(cleaned, "/") {
		return "", "", fmt.Errorf("skill path %q escapes the repository root", rawPath)
	}
	candidate := filepath.Join(repoRoot, filepath.FromSlash(cleaned))
	if !isRelInside(filepath.Clean(candidate), filepath.Clean(repoRoot)) {
		return "", "", fmt.Errorf("skill path %q escapes the repository root", rawPath)
	}
	resolved, err := filepath.EvalSymlinks(candidate)
	if err != nil {
		return "", "", fmt.Errorf("skill path %q not found in repository", rawPath)
	}
	if !isRelInside(resolved, realRoot) {
		return "", "", fmt.Errorf("skill path %q escapes the repository root via symlink", rawPath)
	}
	info, err := os.Stat(resolved)
	if err != nil || !info.IsDir() {
		return "", "", fmt.Errorf("skill path %q is not a folder", rawPath)
	}
	return resolved, cleaned, nil
}

func findSkillInRepo(repoRoot, realRoot, skillID, name string) (targetDir, cleanRel string, err error) {
	type candidate struct {
		dir      string
		realDir  string
		relDir   string
		fmName   string
		baseName string
	}
	var cands []candidate
	walkErr := filepath.WalkDir(repoRoot, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		if d.IsDir() || d.Name() != "SKILL.md" {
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
		if err != nil || !isRelInside(realDir, realRoot) {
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
		cands = append(cands, candidate{
			dir:      dir,
			realDir:  realDir,
			relDir:   relDir,
			fmName:   strings.TrimSpace(fmName),
			baseName: baseName,
		})
		return nil
	})
	if walkErr != nil {
		return "", "", walkErr
	}

	targets := make([]string, 0, 2)
	if t := strings.TrimSpace(skillID); t != "" {
		targets = append(targets, t)
	}
	if t := strings.TrimSpace(name); t != "" && !slices.Contains(targets, t) {
		targets = append(targets, t)
	}

	// Pass 1: exact frontmatter name match.
	for _, want := range targets {
		for _, c := range cands {
			if c.fmName != "" && c.fmName == want {
				return c.realDir, c.relDir, nil
			}
		}
	}
	// Pass 2: case-insensitive frontmatter name match.
	for _, want := range targets {
		for _, c := range cands {
			if c.fmName != "" && strings.EqualFold(c.fmName, want) {
				return c.realDir, c.relDir, nil
			}
		}
	}
	// Pass 3: exact folder basename match.
	for _, want := range targets {
		for _, c := range cands {
			if c.baseName != "" && c.baseName == want {
				return c.realDir, c.relDir, nil
			}
		}
	}
	// Pass 4: case-insensitive folder basename match.
	for _, want := range targets {
		for _, c := range cands {
			if c.baseName != "" && strings.EqualFold(c.baseName, want) {
				return c.realDir, c.relDir, nil
			}
		}
	}
	return "", "", errSkillNotInRepo
}

// errSkillNotInRepo means the repository has no SKILL.md for the requested name.
var errSkillNotInRepo = errors.New("no matching SKILL.md found")

func (m Model) selectedDiscoverItemsForInstall() []DiscoverItem {
	if len(m.discoverChecked) > 0 {
		byKey := make(map[string]DiscoverItem, len(m.discoverItems)+len(m.discoverCheckedItems))
		for k, item := range m.discoverCheckedItems {
			byKey[k] = item
		}
		for _, item := range m.discoverItems {
			byKey[item.Key] = item
		}
		for _, e := range m.catalog.Entries {
			k := catalogKey(e.Repo, e.Path)
			if _, ok := byKey[k]; !ok && m.discoverChecked[k] {
				byKey[k] = entryToDiscoverItem(e)
			}
		}
		var out []DiscoverItem
		seen := make(map[string]bool)
		// Preserve visible order first, then any checked items hidden by filters.
		for _, item := range m.discoverItems {
			if m.discoverChecked[item.Key] && !seen[item.Key] {
				out = append(out, item)
				seen[item.Key] = true
			}
		}
		var hiddenKeys []string
		for k := range m.discoverChecked {
			if !seen[k] {
				hiddenKeys = append(hiddenKeys, k)
			}
		}
		slices.Sort(hiddenKeys)
		for _, k := range hiddenKeys {
			if item, ok := byKey[k]; ok {
				out = append(out, item)
			}
		}
		return out
	}
	if len(m.discoverItems) > 0 && m.discoverCursor >= 0 && m.discoverCursor < len(m.discoverItems) {
		return []DiscoverItem{m.discoverItems[m.discoverCursor]}
	}
	return nil
}

func (m *Model) startDiscoverInstall() tea.Cmd {
	items := m.selectedDiscoverItemsForInstall()
	if len(items) == 0 {
		m.setStatus("No skills match the current filter.", statusToneWarn)
		return nil
	}
	if len(m.savedAgents) == 0 {
		m.setStatus("No agents selected. Press 3 to choose agents first.", statusToneWarn)
		return nil
	}

	names := make([]string, len(items))
	for i, it := range items {
		names[i] = it.Name
	}
	fn := m.prepareInstallFn
	if fn == nil {
		fn = prepareInstall
	}
	return m.startPrepare(installPrepareTimeout, names, "", func(ctx context.Context) ([]PreparedSkill, []string, error) {
		prepared, err := fn(ctx, items)
		return prepared, nil, err
	})
}

// startPrepare opens the loading modal and runs prep in the background. When
// prep fails and fallbackQuery is set, the result opens Discover with that
// search instead of only showing the error.
func (m *Model) startPrepare(timeout time.Duration, names []string, fallbackQuery string, prep func(ctx context.Context) ([]PreparedSkill, []string, error)) tea.Cmd {
	if m.installCancel != nil {
		m.installCancel()
		m.installCancel = nil
	}
	m.installSeq++
	seq := m.installSeq
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	m.installCancel = cancel
	m.installFallbackQuery = fallbackQuery
	m.openInstallLoadingModal(seq, names)

	return func() tea.Msg {
		prepared, unfound, err := prep(ctx)
		return installPreparedMsg{seq: seq, prepared: prepared, unfound: unfound, err: err}
	}
}

func (m *Model) cancelInstallLoading() {
	m.installSeq++
	if m.installCancel != nil {
		m.installCancel()
		m.installCancel = nil
	}
	m.closeModal()
	m.setStatus("Install canceled.", statusToneMuted)
}

func (m Model) updateInstallAsync(msg installPreparedMsg) (tea.Model, tea.Cmd) {
	if msg.seq != m.installSeq || m.modal.kind != modalInstallLoading {
		return m, nil
	}
	if m.installCancel != nil {
		m.installCancel()
		m.installCancel = nil
	}
	opened := m.modal.opened
	fallback := m.installFallbackQuery
	m.installFallbackQuery = ""
	if msg.err != nil {
		m.closeModal()
		m.setStatus(fmt.Sprintf("Install failed: %s", sanitizeOneLine(msg.err.Error())), statusToneErr)
		return m, nil
	}
	if fallback != "" {
		m.closeModal()
		return m.openDepPreview(msg.prepared, msg.unfound, nil, "Not found in the source repo")
	}
	if len(msg.prepared) == 0 {
		m.closeModal()
		m.setStatus("No valid skills found to install.", statusToneWarn)
		return m, nil
	}

	entries := m.buildInstallPreview(msg.prepared)
	if len(entries) == 0 {
		m.closeModal()
		m.setStatus("Everything is already installed for your agents.", statusToneOk)
		return m, nil
	}
	m.openInstallPreviewModal(entries)
	if opened != nil {
		m.modal.opened, m.modal.installNotes = opened, opened.notes
	}
	return m, nil
}

// openDepPreview opens the install preview for fetched missing dependencies.
// unfound names the source does not have; problems are other notes, such as
// unreadable skills. Both show in the preview and the status line. When
// nothing is left to install, it opens Discover for the first unfound name.
func (m Model) openDepPreview(prepared []PreparedSkill, unfound, problems []string, notFoundLabel string) (tea.Model, tea.Cmd) {
	entries := m.buildInstallPreview(prepared)
	var parts []string
	if len(unfound) > 0 {
		parts = append(parts, fmt.Sprintf("%s: %s.", notFoundLabel, strings.Join(unfound, ", ")))
	}
	parts = append(parts, problems...)
	unfoundNote := strings.Join(parts, " ")
	if len(entries) == 0 {
		if len(unfound) > 0 {
			return m.searchDiscoverFor(unfound[0], unfoundNote+" Pick a source in Discover.")
		}
		if unfoundNote != "" {
			m.setStatus(unfoundNote, statusToneWarn)
			return m, nil
		}
		m.setStatus("Everything is already installed for your agents.", statusToneOk)
		return m, nil
	}
	if len(unfound) > 0 {
		unfoundNote += " Search Discover for them."
	}
	var notes []string
	if unfoundNote != "" {
		notes = append(notes, "! "+unfoundNote)
	}
	if slices.ContainsFunc(prepared, func(p PreparedSkill) bool { return p.DepCapped }) {
		notes = append(notes, fmt.Sprintf("! Dependency limit (%d) reached; extra dependencies skipped.", skills.MaxResolvedDeps))
	}
	m.openInstallPreviewModal(entries)
	m.modal.installNotes = notes
	if unfoundNote != "" {
		m.setStatus(unfoundNote, statusToneWarn)
	}
	return m, nil
}

func hasExistingOwnedCopy(rec store.SkillRecord) bool {
	for _, p := range rec.Owned {
		if p == "" {
			continue
		}
		if _, err := os.Lstat(p); err == nil {
			return true
		}
	}
	return false
}

func (m Model) buildInstallPreview(prepared []PreparedSkill) []installPreviewEntry {
	selected := m.configuredAgents()
	entries := make([]installPreviewEntry, 0, len(prepared))
	seenNames := make(map[string]bool, len(prepared))
	offIndex, offErr := off.Load(m.statePath)
	for _, p := range prepared {
		if p.Skill == nil {
			continue
		}
		targets := skills.Targets(selected, m.allAgents, skillExistsFunc(p.Skill.Name))
		var blockReason string
		if seenNames[p.Skill.Name] {
			if p.IsDep {
				continue
			}
			blockReason = fmt.Sprintf("Duplicate skill %q in this install batch. Skipped.", p.Skill.Name)
		} else {
			seenNames[p.Skill.Name] = true
			if recIdx := slices.IndexFunc(m.state.Skills, func(r store.SkillRecord) bool {
				return r.Name == p.Skill.Name
			}); recIdx >= 0 {
				existing := m.state.Skills[recIdx]
				if existing.Hash != p.Skill.Hash && hasExistingOwnedCopy(existing) {
					blockReason = fmt.Sprintf("Another version of %s is already managed. Remove or delete the old copy first.", p.Skill.Name)
				}
			}
		}

		if p.Keep != "" {
			blockReason = p.Keep
		}
		switch {
		case offErr != nil:
			blockReason = sanitizeOneLine(offErr.Error())
		case offIndex.Has(p.Skill.Name):
			blockReason = off.Message(p.Skill.Name)
		}

		allPresent := len(targets) > 0
		previewTargets := make([]installPreviewTarget, 0, len(targets))
		for _, t := range targets {
			st, reason := skills.Check(p.Skill, t.Folder)
			if blockReason != "" {
				st = skills.Blocked
				reason = blockReason
			}
			if st != skills.Present {
				allPresent = false
			}
			previewTargets = append(previewTargets, installPreviewTarget{
				Folder: t.Folder,
				Dest:   filepath.Join(t.Folder, p.Skill.Name),
				Agents: t.Agents,
				Others: t.Others,
				Status: st,
				Reason: reason,
			})
		}
		// Skip dependencies that are already installed and unchanged for every selected agent.
		if p.IsDep && allPresent {
			continue
		}
		findings := skills.Audit(p.Skill)
		scriptPaths := skills.ScriptPaths(p.Skill)
		highRisk := skills.HasHighRisk(findings)
		entries = append(entries, installPreviewEntry{
			Prepared:    p,
			Scripts:     len(scriptPaths),
			ScriptPaths: scriptPaths,
			BinaryPaths: skills.BinaryPaths(p.Skill),
			Findings:    findings,
			HighRisk:    highRisk,
			Targets:     previewTargets,
			// Clean dependencies start checked; scripts, conflicts, or high-risk findings need an explicit opt-in.
			Selected: p.Keep == "" && !p.IsDep || p.IsDep && (len(scriptPaths) == 0 && !slicesHasBlocked(previewTargets) && !highRisk),
		})
	}
	uncheckOrphanDeps(entries)
	return entries
}

// uncheckOrphanDeps clears a dependency when every skill that needs it is an
// unchecked dependency in the same preview, so Enter never installs a helper
// of a skill that will not be installed.
func uncheckOrphanDeps(entries []installPreviewEntry) {
	idxByName := make(map[string]int, len(entries))
	for i, e := range entries {
		idxByName[strings.ToLower(e.Prepared.Skill.Name)] = i
	}
	for changed := true; changed; {
		changed = false
		for i, e := range entries {
			if !e.Prepared.IsDep || !e.Selected || len(e.Prepared.RequiredBy) == 0 {
				continue
			}
			needed := false
			for _, req := range e.Prepared.RequiredBy {
				j, ok := idxByName[strings.ToLower(req)]
				if !ok || entries[j].Selected {
					needed = true
					break
				}
			}
			if !needed {
				entries[i].Selected = false
				changed = true
			}
		}
	}
}

// toggleHelpersOf checks or unchecks the dependencies that only name needs,
// and their own helpers. Unchecking skips a helper that another checked skill
// still needs. Checking skips helpers with scripts, conflicts, or high-risk findings.
func toggleHelpersOf(entries []installPreviewEntry, name string, selected bool) {
	idxByName := make(map[string]int, len(entries))
	for i, e := range entries {
		idxByName[strings.ToLower(e.Prepared.Skill.Name)] = i
	}
	queue := []string{strings.ToLower(name)}
	seen := map[string]bool{strings.ToLower(name): true}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for i := range entries {
			e := &entries[i]
			key := strings.ToLower(e.Prepared.Skill.Name)
			if !e.Prepared.IsDep || seen[key] || e.Selected == selected {
				continue
			}
			if !slices.ContainsFunc(e.Prepared.RequiredBy, func(r string) bool { return strings.EqualFold(r, cur) }) {
				continue
			}
			if selected {
				if e.Scripts > 0 || e.HighRisk || slicesHasBlocked(e.Targets) {
					continue
				}
			} else if slices.ContainsFunc(e.Prepared.RequiredBy, func(r string) bool {
				j, ok := idxByName[strings.ToLower(r)]
				return !ok || entries[j].Selected
			}) {
				continue
			}
			e.Selected = selected
			seen[key] = true
			queue = append(queue, key)
		}
	}
}

func (m *Model) confirmInstall() {
	entries := m.modal.installEntries
	if len(entries) == 0 {
		m.closeModal()
		return
	}

	fresh := cloneState(m.state)
	if m.statePath != "" {
		loaded, err := store.LoadState(m.statePath)
		if err != nil {
			m.closeModal()
			m.setStatus(fmt.Sprintf("Cannot read state: %v", err), statusToneErr)
			return
		}
		fresh = loaded
	}

	before := history.Clone(fresh)
	tx := history.Begin(m.statePath, "Install")
	var created, planned []string
	var installedKeys []string
	installedAgentsMap := make(map[string]bool)
	var installedAgentList []agents.Agent
	seenNames := make(map[string]bool, len(entries))
	createdTotal := 0
	presentTotal := 0
	blockedTotal := 0
	stateChanged := false
	var skipNotes []string
	opened := m.modal.opened

	for _, entry := range entries {
		if !entry.Selected {
			continue
		}
		s := entry.Prepared.Skill
		if s == nil {
			continue
		}
		if seenNames[s.Name] {
			blockedTotal += max(1, len(entry.Targets))
			skipNotes = append(skipNotes, fmt.Sprintf("Duplicate skill %q skipped", s.Name))
			continue
		}
		seenNames[s.Name] = true
		if err := off.Check(m.statePath, s.Name); err != nil {
			blockedTotal += max(1, len(entry.Targets))
			skipNotes = append(skipNotes, sanitizeOneLine(err.Error()))
			continue
		}
		planned = append(planned, s.Name)

		recIdx := slices.IndexFunc(fresh.Skills, func(r store.SkillRecord) bool {
			return r.Name == s.Name
		})
		var rec store.SkillRecord
		hadExisting := recIdx >= 0
		origHash := ""
		if hadExisting {
			rec = fresh.Skills[recIdx]
			origHash = rec.Hash
			if rec.Hash != s.Hash {
				if hasExistingOwnedCopy(rec) {
					blockedTotal += max(1, len(entry.Targets))
					skipNotes = append(skipNotes, fmt.Sprintf("Another version of %s is already managed. Remove or delete the old copy first.", s.Name))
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
		results := make(map[string]store.Result, len(rec.Results)+len(entry.Targets))
		maps.Copy(results, rec.Results)
		rec.Results = results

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
					}
					continue
				}
				tx.Created(dest, s.Hash)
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
					if !installedAgentsMap[a.Command] {
						installedAgentsMap[a.Command] = true
						installedAgentList = append(installedAgentList, a)
					}
				}
			default: // Blocked
				blockedTotal++
				for _, a := range t.Agents {
					rec.Results[a.Command] = store.Result{Path: dest, Installed: false, Reason: reason}
				}
			}
		}

		if skillCreated > 0 {
			if !hadExisting || origHash != s.Hash || rec.Source == "" {
				rec.Source = s.Source
				rec.Hash = s.Hash
				rec.Revision = s.Revision
			}
			cacheApprovedCopy(m.cacheDir, s)
			if hadExisting {
				fresh.Skills[recIdx] = rec
			} else {
				fresh.Skills = append(fresh.Skills, rec)
			}
			stateChanged = true
		} else if hadExisting && origHash == s.Hash && skillPresent > 0 {
			cacheApprovedCopy(m.cacheDir, s)
			if presentChanged || !slices.Equal(fresh.Skills[recIdx].Depends, rec.Depends) {
				fresh.Skills[recIdx] = rec
				stateChanged = true
			}
		}
		if skillCreated > 0 {
			created = append(created, s.Name)
		}
		if skillCreated > 0 || skillPresent > 0 {
			installedKeys = append(installedKeys, entry.Prepared.Item.Key)
		}
	}

	var saveErr error
	if stateChanged && m.statePath != "" {
		saveErr = store.SaveState(m.statePath, fresh)
	}
	tx.SetTitle(history.Title("Install", created, planned))
	after := before
	if stateChanged && saveErr == nil {
		after = fresh
	}
	note := commitHistory(tx, before, after)
	// The parcel is not part of the undo entry.
	parcelNote := ""
	if opened != nil && saveErr == nil {
		if name, err := parcel.SaveOpened(m.statePath, opened.shared); err != nil {
			parcelNote = sentence(fmt.Errorf("cannot save the parcel: %w", err))
		} else {
			parcelNote = fmt.Sprintf("Saved parcel %s.", sanitizeOneLine(name))
		}
	}
	if stateChanged && saveErr == nil {
		m.dropOldUpdateBadges(fresh)
		m.state = fresh
	}

	if saveErr == nil {
		for _, k := range installedKeys {
			delete(m.discoverChecked, k)
			delete(m.discoverCheckedItems, k)
		}
	}
	m.refreshInstalledCache()
	m.refreshInstalledTab()
	m.closeModal()
	if opened != nil {
		m.refreshParcels()
	}
	if saveErr != nil {
		m.setDone(fmt.Sprintf("Installed files, but cannot save state: %v", saveErr), statusToneErr, tx, note)
		return
	}

	if createdTotal == 0 && presentTotal == 0 && len(skipNotes) > 0 {
		m.setStatus(skipNotes[0], statusToneWarn)
		return
	}

	var parts []string
	if createdTotal > 0 {
		parts = append(parts, fmt.Sprintf("✓ Installed %d %s", createdTotal, pluralize(createdTotal, "copy", "copies")))
	}
	if presentTotal > 0 {
		parts = append(parts, fmt.Sprintf("%d already present", presentTotal))
	}
	if blockedTotal > 0 {
		parts = append(parts, fmt.Sprintf("%d blocked", blockedTotal))
	}
	if len(installedAgentList) > 0 {
		names := make([]string, len(installedAgentList))
		for i, a := range installedAgentList {
			names[i] = a.Name
		}
		parts = append(parts, "for "+strings.Join(names, ", "))
	}
	msg := strings.Join(parts, " · ")
	switch {
	case msg != "":
		msg += "."
	case parcelNote == "":
		msg = "No copies installed."
	}
	if parcelNote != "" {
		msg = strings.TrimSpace(msg + " " + parcelNote)
	}
	if hints := collectReloadHints(installedAgentList); hints != "" {
		msg += " " + hints
	}

	tone := statusToneOk
	if createdTotal == 0 && presentTotal == 0 {
		tone = statusToneWarn
	} else if blockedTotal > 0 {
		tone = statusToneWarn
	}
	m.setDone(msg, tone, tx, note)
}

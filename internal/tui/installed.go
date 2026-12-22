package tui

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"charm.land/bubbles/v2/key"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/zaki2993/skillparcel/internal/agents"
	"github.com/zaki2993/skillparcel/internal/catalog"
	"github.com/zaki2993/skillparcel/internal/github"
	"github.com/zaki2993/skillparcel/internal/skills"
	"github.com/zaki2993/skillparcel/internal/store"
)

type installedAgentStatus int

const (
	agentStatusNotSelected installedAgentStatus = iota
	agentStatusPresent
	agentStatusMissing
	agentStatusModified
	agentStatusLink
	agentStatusBlocked
)

type installedAgentRow struct {
	Agent    agents.Agent
	Selected bool
	Assigned bool
	Path     string
	Status   installedAgentStatus
	Owned    bool
	Detail   string
}

type installedSkillItem struct {
	Name        string
	Managed     bool
	Description string
	Source      string
	Revision    string
	Hash        string
	Record      *store.SkillRecord
	ReadableDir string
	AgentRows   []installedAgentRow
	Deps        []skills.DepStatus
	Health      string
	CanRepair   bool
}

type removeCopyItem struct {
	Path   string
	Real   string
	Reason string // Empty for removable Same copies.
}

type removePlan struct {
	Name       string
	Hash       string
	Removable  []removeCopyItem
	Kept       []removeCopyItem
	Missing    []string // Missing owned paths to prune from state.
	Dependents []string // Installed managed or personal skills that depend on Name.
}

type repairPlan struct {
	Record  store.SkillRecord
	Skill   *skills.Skill
	Targets []installPreviewTarget
}

func (m *Model) refreshInstalledTab() {
	var focusName string
	if m.installedCursor >= 0 && m.installedCursor < len(m.installedItems) {
		focusName = m.installedItems[m.installedCursor].Name
	}

	allFolders := uniqueAgentFolders(m.allAgents)
	found := skills.Scan(allFolders)
	activeAgents := m.configuredAgents()
	if len(activeAgents) == 0 {
		activeAgents = m.allAgents
	}
	presentDeps := skills.PresentSkillPaths(activeAgents, found)
	activeSiblings := make([]string, 0, len(presentDeps))
	for name := range presentDeps {
		activeSiblings = append(activeSiblings, name)
	}
	slices.Sort(activeSiblings)

	managedNames := make(map[string]bool)
	managedReals := make(map[string]bool)
	items := make([]installedSkillItem, 0, len(m.state.Skills)+len(found))

	for i := range m.state.Skills {
		rec := m.state.Skills[i]
		if strings.TrimSpace(rec.Name) == "" {
			continue
		}
		item := m.buildManagedInstalledItem(rec, found, presentDeps)
		items = append(items, item)
		managedNames[strings.ToLower(rec.Name)] = true
		for _, p := range rec.Owned {
			managedReals[p] = true
			managedReals[agents.ResolvePath(p)] = true
		}
		for _, row := range item.AgentRows {
			if row.Status != agentStatusMissing && row.Status != agentStatusNotSelected && row.Path != "" {
				managedReals[agents.ResolvePath(row.Path)] = true
			}
		}
	}

	// Group remaining valid disk skills as personal skills.
	personalGroups := make(map[string][]skills.Found)
	var personalOrder []string
	for _, f := range found {
		if f.Skill == nil {
			continue
		}
		lowName := strings.ToLower(f.Skill.Name)
		if managedNames[lowName] || managedReals[f.Real] || managedReals[f.Path] {
			continue
		}
		if _, exists := personalGroups[lowName]; !exists {
			personalOrder = append(personalOrder, lowName)
		}
		personalGroups[lowName] = append(personalGroups[lowName], f)
	}
	for _, key := range personalOrder {
		items = append(items, m.buildPersonalInstalledItem(personalGroups[key], presentDeps, activeSiblings))
	}

	slices.SortFunc(items, func(a, b installedSkillItem) int {
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})

	m.installedItems = items
	if focusName != "" {
		if idx := slices.IndexFunc(items, func(it installedSkillItem) bool {
			return strings.EqualFold(it.Name, focusName)
		}); idx >= 0 {
			m.installedCursor = idx
			return
		}
	}
	if m.installedCursor >= len(items) {
		m.installedCursor = max(0, len(items)-1)
	}
	if m.installedCursor < 0 {
		m.installedCursor = 0
	}
}

func uniqueAgentFolders(all []agents.Agent) []string {
	var folders []string
	seen := make(map[string]bool)
	for _, a := range all {
		for _, f := range a.Folders {
			if f == "" || seen[f] {
				continue
			}
			seen[f] = true
			folders = append(folders, f)
		}
	}
	return folders
}

func (m Model) buildManagedInstalledItem(rec store.SkillRecord, found []skills.Found, presentDeps map[string]string) installedSkillItem {
	recCopy := rec
	recCopy.Agents = slices.Clone(rec.Agents)
	recCopy.Owned = slices.Clone(rec.Owned)
	recCopy.Depends = slices.Clone(rec.Depends)
	if rec.Results != nil {
		res := make(map[string]store.Result, len(rec.Results))
		for k, v := range rec.Results {
			res[k] = v
		}
		recCopy.Results = res
	}

	ownedSet := make(map[string]bool, len(rec.Owned)*2)
	var allowedLinkTargets []string
	addTarget := func(p string) {
		if p == "" {
			return
		}
		real := agents.ResolvePath(p)
		if real != "" && !slices.Contains(allowedLinkTargets, real) {
			allowedLinkTargets = append(allowedLinkTargets, real)
		}
	}
	for _, p := range rec.Owned {
		ownedSet[p] = true
		ownedSet[agents.ResolvePath(p)] = true
		addTarget(p)
	}
	for _, f := range found {
		if f.Skill != nil && strings.EqualFold(f.Skill.Name, rec.Name) {
			addTarget(f.Real)
		}
	}

	rows := make([]installedAgentRow, 0, len(m.allAgents))
	var readableDir string
	var fallbackReadable string
	var desc string

	expected := 0
	presentCount := 0
	missingCount := 0
	editedCount := 0
	linkCount := 0
	errorCount := 0
	canRepair := false

	showUnselected := len(m.savedAgents) == 0
	for _, a := range m.allAgents {
		selected := slices.Contains(m.savedAgents, a.Command)
		assigned := slices.Contains(rec.Agents, a.Command)
		dest := m.resolveManagedAgentPath(a, rec)
		st, cmpErr := skills.Compare(dest, rec.Hash)
		destCanonical := filepath.Join(agents.ResolvePath(filepath.Dir(dest)), filepath.Base(dest))
		owned := ownedSet[dest] || ownedSet[destCanonical]
		var rowStatus installedAgentStatus
		var detail string
		isEdited, isLink := false, false
		switch st {
		case skills.Same:
			rowStatus = agentStatusPresent
			if readableDir == "" {
				readableDir = dest
			}
		case skills.Changed:
			if cmpErr != nil {
				rowStatus = agentStatusBlocked
				detail = sanitizeOneLine(cmpErr.Error())
			} else {
				rowStatus = agentStatusModified
				isEdited = true
			}
			if fallbackReadable == "" {
				if s, err := skills.Read(dest); err == nil {
					fallbackReadable = dest
					if desc == "" {
						desc = s.Description
					}
				}
			}
		case skills.Link:
			if !owned && skills.ValidSymlinkTo(dest, rec.Hash, allowedLinkTargets) {
				rowStatus = agentStatusPresent
				detail = "symbolic link"
			} else {
				rowStatus = agentStatusLink
				isLink = true
				detail = "symbolic link"
			}
		default: // Missing
			if assigned || selected {
				rowStatus = agentStatusMissing
				canRepair = canRepair || needsManagedCopy(rec, assigned, selected)
			} else {
				rowStatus = agentStatusNotSelected
			}
		}

		visible := selected || assigned || (showUnselected && rowStatus != agentStatusNotSelected && rowStatus != agentStatusMissing)
		if !visible {
			continue
		}

		if assigned || selected {
			expected++
			switch rowStatus {
			case agentStatusPresent:
				presentCount++
			case agentStatusMissing:
				missingCount++
			}
		}
		if isEdited {
			editedCount++
		}
		if isLink {
			linkCount++
		}
		if rowStatus == agentStatusBlocked {
			errorCount++
		}

		rows = append(rows, installedAgentRow{
			Agent:    a,
			Selected: selected,
			Assigned: assigned,
			Path:     dest,
			Status:   rowStatus,
			Owned:    owned,
			Detail:   detail,
		})
	}

	if readableDir == "" {
		readableDir = fallbackReadable
	}

	// Read description from disk copy first, then cache.
	if desc == "" {
		for _, f := range found {
			if f.Skill != nil && strings.EqualFold(f.Skill.Name, rec.Name) && f.Skill.Description != "" {
				desc = f.Skill.Description
				if readableDir == "" {
					readableDir = f.Path
				}
				break
			}
		}
	}
	if desc == "" && m.cacheDir != "" && rec.Hash != "" {
		cacheMD := filepath.Join(m.cacheDir, rec.Hash, rec.Name, "SKILL.md")
		if raw := skills.ReadFileLimited(cacheMD, 256<<10); len(raw) > 0 {
			_, d := skills.ParseFrontmatter(raw)
			desc = strings.TrimSpace(d)
		}
	}

	depNames := slices.Clone(rec.Depends)
	// Use live SKILL.md only for pre-Phase-8 managed records with no stored depends.
	if len(depNames) == 0 {
		if readableDir != "" {
			depNames = skills.ReadSkillMDDeps(readableDir, rec.Name)
		} else if m.cacheDir != "" && rec.Hash != "" {
			depNames = skills.ReadSkillMDDeps(filepath.Join(m.cacheDir, rec.Hash, rec.Name), rec.Name)
		}
	}
	deps := skills.CheckDeps(rec.Name, depNames, presentDeps)

	health := managedHealthLabel(expected, presentCount, missingCount, editedCount, linkCount, errorCount)
	return installedSkillItem{
		Name:        rec.Name,
		Managed:     true,
		Description: catalog.CleanDescription(desc),
		Source:      rec.Source,
		Revision:    rec.Revision,
		Hash:        rec.Hash,
		Record:      &recCopy,
		ReadableDir: readableDir,
		AgentRows:   rows,
		Deps:        deps,
		Health:      health,
		CanRepair:   canRepair,
	}
}

// needsManagedCopy reports whether repair should restore rec for an agent. Agents
// recorded in rec win; selected agents count only when rec has none, as in sync.
func needsManagedCopy(rec store.SkillRecord, assigned, selected bool) bool {
	if len(rec.Agents) > 0 {
		return assigned
	}
	return selected
}

func (m Model) resolveManagedAgentPath(a agents.Agent, rec store.SkillRecord) string {
	// Prefer a folder that already has this skill's entry.
	for _, folder := range a.Folders {
		candidate := filepath.Join(folder, rec.Name)
		if _, err := os.Lstat(candidate); err == nil {
			return candidate
		}
	}
	// Next prefer recorded result path if it belongs to this agent.
	if res, ok := rec.Results[a.Command]; ok && res.Path != "" {
		if agents.Reads(a, filepath.Dir(res.Path)) {
			return res.Path
		}
	}
	return filepath.Join(agents.Destination(a, m.allAgents), rec.Name)
}

func managedHealthLabel(expected, present, missing, edited, links, errs int) string {
	if expected == 0 {
		if errs > 0 {
			return "error"
		}
		if edited > 0 {
			return "edited"
		}
		if links > 0 {
			return "link"
		}
		return "unassigned"
	}
	var parts []string
	if missing == 0 && edited == 0 && links == 0 && errs == 0 {
		return fmt.Sprintf("%d/%d", present, expected)
	}
	if missing > 0 {
		if present == 0 && edited == 0 && links == 0 && errs == 0 {
			return "missing"
		}
		parts = append(parts, fmt.Sprintf("%d missing", missing))
	}
	if edited > 0 {
		parts = append(parts, "edited")
	}
	if links > 0 {
		parts = append(parts, "link")
	}
	if errs > 0 {
		parts = append(parts, "error")
	}
	if len(parts) == 0 {
		return fmt.Sprintf("%d/%d", present, expected)
	}
	return strings.Join(parts, " · ")
}

func (m Model) buildPersonalInstalledItem(group []skills.Found, presentDeps map[string]string, siblings []string) installedSkillItem {
	first := group[0]
	name := first.Skill.Name
	desc := first.Skill.Description

	rows := make([]installedAgentRow, 0, len(m.allAgents))

	showUnselected := len(m.savedAgents) == 0
	for _, a := range m.allAgents {
		selected := slices.Contains(m.savedAgents, a.Command)
		if !selected && !showUnselected {
			continue
		}
		matchedPath, diskState := skills.PersonalStatus(a, group)
		switch diskState {
		case skills.Same:
			rows = append(rows, installedAgentRow{
				Agent:    a,
				Selected: selected,
				Assigned: selected,
				Path:     matchedPath,
				Status:   agentStatusPresent,
			})
		case skills.Link:
			rows = append(rows, installedAgentRow{
				Agent:    a,
				Selected: selected,
				Assigned: selected,
				Path:     matchedPath,
				Status:   agentStatusLink,
				Detail:   "symbolic link",
			})
		case skills.Changed:
			rows = append(rows, installedAgentRow{
				Agent:    a,
				Selected: selected,
				Assigned: selected,
				Path:     matchedPath,
				Status:   agentStatusBlocked,
				Detail:   "conflicting entry exists",
			})
		default:
			if !selected {
				continue
			}
			dest := filepath.Join(agents.Destination(a, m.allAgents), name)
			rows = append(rows, installedAgentRow{
				Agent:    a,
				Selected: selected,
				Assigned: selected,
				Path:     dest,
				Status:   agentStatusMissing,
			})
		}
	}

	depNames := slices.Clone(first.Skill.Depends)
	if raw := skills.ReadFileLimited(filepath.Join(first.Path, "SKILL.md"), 256<<10); len(raw) > 0 {
		depNames = mergeDepNames(depNames, skills.ResolveSkillDeps(name, raw, siblings))
	}
	return installedSkillItem{
		Name:        name,
		Managed:     false,
		Description: catalog.CleanDescription(desc),
		Source:      shortPath(m.home, first.Path),
		ReadableDir: first.Path,
		AgentRows:   rows,
		Deps:        skills.CheckDeps(name, depNames, presentDeps),
		Health:      "personal",
		CanRepair:   false,
	}
}

func (m Model) updateInstalled(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	switch {
	case key.Matches(msg, m.keys.Up):
		if m.installedCursor > 0 {
			m.installedCursor--
		}
	case key.Matches(msg, m.keys.Down):
		if m.installedCursor < len(m.installedItems)-1 {
			m.installedCursor++
		}
	case key.Matches(msg, m.keys.PgUp):
		if m.installedCursor > 0 {
			m.installedCursor = max(0, m.installedCursor-max(5, m.height-10))
		}
	case key.Matches(msg, m.keys.PgDown):
		if len(m.installedItems) > 0 && m.installedCursor < len(m.installedItems)-1 {
			m.installedCursor = min(len(m.installedItems)-1, m.installedCursor+max(5, m.height-10))
		}
	case key.Matches(msg, m.keys.Share):
		m.startShareFocused()
	case key.Matches(msg, m.keys.Repair):
		m.startRepairFocused()
	case key.Matches(msg, m.keys.Delete):
		m.startRemoveFocused()
	case key.Matches(msg, m.keys.View):
		m.openInstalledViewer()
	case key.Matches(msg, m.keys.Update):
		return m, m.startUpdateFocused()
	case key.Matches(msg, m.keys.CheckUpdates):
		return m, m.startCheckAllUpdates()
	case key.Matches(msg, m.keys.Cancel):
		if m.checkingUpdates {
			m.cancelUpdateCheck()
			m.setStatus("Update check canceled.", statusToneMuted)
		}
	case key.Matches(msg, m.keys.InstDeps):
		return m.startInstallMissingDeps()
	}
	return m, nil
}

func (m Model) focusedHasMissingDeps() bool {
	if m.installedCursor < 0 || m.installedCursor >= len(m.installedItems) {
		return false
	}
	return len(missingDepNames(m.installedItems[m.installedCursor])) > 0
}

func missingDepNames(item installedSkillItem) []string {
	var out []string
	for _, d := range item.Deps {
		if !d.Present {
			out = append(out, d.Name)
		}
	}
	return out
}

// repoFromSource returns the repository of a GitHub source URL such as
// https://github.com/owner/repo/tree/<sha>/<path>.
func repoFromSource(src string) (github.Repo, bool) {
	rest, ok := strings.CutPrefix(strings.TrimSpace(src), "https://github.com/")
	if !ok {
		return github.Repo{}, false
	}
	parts := strings.SplitN(rest, "/", 3)
	if len(parts) < 2 {
		return github.Repo{}, false
	}
	return github.Parse(parts[0] + "/" + parts[1])
}

// startInstallMissingDeps opens the install preview for the focused skill's
// missing dependencies. It fetches them from the skill's own GitHub repo or
// local parent folder. Otherwise it opens Discover with the first name searched.
func (m Model) startInstallMissingDeps() (tea.Model, tea.Cmd) {
	if len(m.installedItems) == 0 {
		m.setStatus("No skills installed yet.", statusToneWarn)
		return m, nil
	}
	if m.installedCursor < 0 || m.installedCursor >= len(m.installedItems) {
		return m, nil
	}
	item := m.installedItems[m.installedCursor]
	missing := missingDepNames(item)
	if len(missing) == 0 {
		m.setStatus(fmt.Sprintf("%s has no missing dependencies.", item.Name), statusToneMuted)
		return m, nil
	}

	if item.Managed {
		if repo, ok := repoFromSource(item.Source); ok {
			if len(m.savedAgents) == 0 {
				m.setStatus("No agents selected. Press 3 to choose agents first.", statusToneWarn)
				return m, nil
			}
			fn := m.prepareInstallFn
			if fn == nil {
				fn = prepareInstall
			}
			parent := item.Name
			cmd := m.startPrepare(missing, missing[0], func(ctx context.Context) ([]PreparedSkill, []string, error) {
				return fetchRepoDeps(ctx, fn, repo, parent, missing)
			})
			return m, cmd
		}
		if filepath.IsAbs(item.Source) {
			prepared, unfound, problems := prepareLocalMissingDeps(item.Source, m.home, item.Name, missing)
			if len(prepared) > 0 && len(m.savedAgents) == 0 {
				m.setStatus("No agents selected. Press 3 to choose agents first.", statusToneWarn)
				return m, nil
			}
			return m.openDepPreview(prepared, unfound, problems, fmt.Sprintf("Not found next to %s", item.Name))
		}
	} else if item.ReadableDir != "" {
		prepared, unfound, problems := prepareLocalMissingDeps(item.ReadableDir, m.home, item.Name, missing)
		if len(prepared) > 0 {
			if len(m.savedAgents) == 0 {
				m.setStatus("No agents selected. Press 3 to choose agents first.", statusToneWarn)
				return m, nil
			}
			return m.openDepPreview(prepared, unfound, problems, fmt.Sprintf("Not found next to %s", item.Name))
		}
	}
	return m.searchDiscoverFor(missing[0], fmt.Sprintf("No known source for %s. Pick one in Discover.", missing[0]))
}

// fetchRepoDeps fetches the missing dependencies from repo in one download.
// If a name is not in the repo, it fetches each name on its own so the others
// still install. unfound lists the names the repo does not have.
func fetchRepoDeps(ctx context.Context, fn func(context.Context, []DiscoverItem) ([]PreparedSkill, error), repo github.Repo, parent string, missing []string) ([]PreparedSkill, []string, error) {
	itemFor := func(name string) DiscoverItem {
		return DiscoverItem{
			Key:     "deps:" + repo.String() + "/" + name,
			Name:    name,
			Repo:    repo.String(),
			SkillID: name,
		}
	}
	var out []PreparedSkill
	var unfound []string
	pos := make(map[string]int)
	add := func(prepared []PreparedSkill) {
		for _, p := range prepared {
			if p.Skill == nil || strings.EqualFold(p.Skill.Name, parent) {
				continue
			}
			// Treat fetched skills as dependencies so scripts and conflicts stay opt-in.
			if !p.IsDep {
				p.IsDep = true
				p.RequiredBy = []string{parent}
			}
			key := strings.ToLower(p.Skill.Name)
			i, ok := pos[key]
			if !ok {
				pos[key] = len(out)
				out = append(out, p)
				continue
			}
			for _, r := range p.RequiredBy {
				if !slices.ContainsFunc(out[i].RequiredBy, func(x string) bool { return strings.EqualFold(x, r) }) {
					out[i].RequiredBy = append(out[i].RequiredBy, r)
				}
			}
			for _, miss := range p.MissingDeps {
				if !slices.ContainsFunc(out[i].MissingDeps, func(x skills.MissingDep) bool {
					return strings.EqualFold(x.Name, miss.Name) && x.Raw == miss.Raw && strings.EqualFold(x.RequiredBy, miss.RequiredBy)
				}) {
					out[i].MissingDeps = append(out[i].MissingDeps, miss)
				}
			}
			out[i].DepCapped = out[i].DepCapped || p.DepCapped
		}
	}

	items := make([]DiscoverItem, 0, len(missing))
	for _, name := range missing {
		items = append(items, itemFor(name))
	}
	prepared, err := fn(ctx, items)
	switch {
	case err == nil:
		add(prepared)
	case ctx.Err() != nil:
		return nil, nil, ctx.Err()
	case !errors.Is(err, errSkillNotInRepo):
		return nil, nil, err
	case len(missing) == 1:
		unfound = missing
	default:
		for _, name := range missing {
			prepared, err := fn(ctx, []DiscoverItem{itemFor(name)})
			if ctx.Err() != nil {
				return nil, nil, ctx.Err()
			}
			if errors.Is(err, errSkillNotInRepo) {
				unfound = append(unfound, name)
				continue
			}
			if err != nil {
				return nil, nil, err
			}
			add(prepared)
		}
	}
	return out, unfound, nil
}

// prepareLocalMissingDeps reads the missing dependencies of a local skill, and
// their own dependencies, from the skill's parent folder. unfound lists the
// missing names that are not there. problems describes skills it cannot read
// and the helpers it skips because of them.
func prepareLocalMissingDeps(skillDir, home, parent string, missing []string) (prepared []PreparedSkill, unfound, problems []string) {
	if info, err := os.Stat(skillDir); err != nil || !info.IsDir() {
		return nil, missing, nil
	}
	graph := skills.ResolveLocalSiblingDeps(skillDir, filepath.Dir(skillDir), home)
	resolved := make(map[string]skills.ResolvedDep, len(graph.Resolved))
	for _, dep := range graph.Resolved {
		resolved[strings.ToLower(dep.Name)] = dep
	}

	// Walk from the missing names through their own dependencies.
	var order []string
	seen := map[string]bool{strings.ToLower(parent): true}
	queue := slices.Clone(missing)
	for len(queue) > 0 {
		name := strings.ToLower(queue[0])
		queue = queue[1:]
		if seen[name] {
			continue
		}
		seen[name] = true
		if _, ok := resolved[name]; !ok {
			continue
		}
		order = append(order, name)
		queue = append(queue, graph.DepsBySkill[name]...)
	}
	for _, n := range missing {
		if _, ok := resolved[strings.ToLower(n)]; !ok {
			unfound = append(unfound, n)
		}
	}

	failed := make(map[string]bool)
	var invalid []string
	for _, name := range order {
		dep := resolved[name]
		ds, err := skills.ReadSource(dep.Dir)
		if err != nil {
			failed[name] = true
			invalid = append(invalid, dep.Name)
			continue
		}
		ds.Depends = slices.Clone(graph.DepsBySkill[name])
		var notes []skills.MissingDep
		for _, miss := range graph.Missing {
			if strings.EqualFold(miss.RequiredBy, ds.Name) {
				notes = append(notes, miss)
			}
		}
		prepared = append(prepared, PreparedSkill{
			Item:        DiscoverItem{Key: "local:" + dep.Dir, Name: ds.Name, Description: ds.Description},
			Skill:       ds,
			IsDep:       true,
			RequiredBy:  slices.Clone(dep.RequiredBy),
			MissingDeps: notes,
		})
	}
	// Drop helpers that only unreadable skills need, until nothing changes.
	var skipped []string
	for changed := len(failed) > 0; changed; {
		changed = false
		kept := prepared[:0]
		for _, p := range prepared {
			if len(p.RequiredBy) > 0 && !slices.ContainsFunc(p.RequiredBy, func(r string) bool { return !failed[strings.ToLower(r)] }) {
				failed[strings.ToLower(p.Skill.Name)] = true
				skipped = append(skipped, p.Skill.Name)
				changed = true
				continue
			}
			kept = append(kept, p)
		}
		prepared = kept
	}
	if len(invalid) > 0 {
		problems = append(problems, fmt.Sprintf("Invalid SKILL.md: %s.", strings.Join(invalid, ", ")))
	}
	if len(skipped) > 0 {
		problems = append(problems, fmt.Sprintf("Skipped because only an invalid skill needs them: %s.", strings.Join(skipped, ", ")))
	}
	if len(prepared) > 0 && graph.Capped {
		prepared[0].DepCapped = true
	}
	return prepared, unfound, problems
}

// searchDiscoverFor opens Discover with query in the search box.
func (m Model) searchDiscoverFor(query, status string) (tea.Model, tea.Cmd) {
	m.discoverCatIdx = 0
	m.searchInput.SetValue(query)
	searchCmd := m.onDiscoverQueryChanged()
	next, tabCmd := m.switchTab(TabDiscover)
	nm := next.(Model)
	// A plain status survives the live search result, which clears Discover-owned status.
	nm.setStatus(status, statusToneWarn)
	return nm, tea.Batch(searchCmd, tabCmd)
}

func (m *Model) startShareFocused() {
	if len(m.installedItems) == 0 {
		m.setStatus("No skills installed yet.", statusToneWarn)
		return
	}
	item := m.installedItems[m.installedCursor]
	if len(m.savedAgents) == 0 {
		m.setStatus("No agents selected. Press 3 to choose agents first.", statusToneWarn)
		return
	}

	var missingAgents []agents.Agent
	hasConflict := false
	for _, row := range item.AgentRows {
		if !row.Selected {
			continue
		}
		if row.Status == agentStatusMissing {
			missingAgents = append(missingAgents, row.Agent)
		} else if row.Status == agentStatusLink || row.Status == agentStatusBlocked {
			hasConflict = true
		}
	}
	if len(missingAgents) == 0 {
		if hasConflict {
			m.setStatus(fmt.Sprintf("Cannot share %q: a selected agent has a link or conflicting entry.", item.Name), statusToneWarn)
		} else {
			m.setStatus(fmt.Sprintf("%q is already installed for all selected agents.", item.Name), statusToneMuted)
		}
		return
	}

	var s *skills.Skill
	if item.Managed && item.Record != nil {
		s = m.findApprovedLocalCopy(*item.Record)
		if s == nil {
			m.setStatus(fmt.Sprintf("Cannot share %q: no unchanged approved copy is available.", item.Name), statusToneErr)
			return
		}
	} else {
		if item.ReadableDir == "" {
			m.setStatus(fmt.Sprintf("No readable copy of %q on disk to share.", item.Name), statusToneWarn)
			return
		}
		var err error
		s, err = skills.Read(item.ReadableDir)
		if err != nil {
			m.setStatus(fmt.Sprintf("Cannot read %q: %v", item.Name, err), statusToneErr)
			return
		}
	}

	targets := skills.Targets(missingAgents, m.allAgents, skillExistsFunc(s.Name))
	previewTargets := make([]installPreviewTarget, 0, len(targets))
	for _, t := range targets {
		st, reason := skills.Check(s, t.Folder)
		previewTargets = append(previewTargets, installPreviewTarget{
			Folder: t.Folder,
			Dest:   filepath.Join(t.Folder, s.Name),
			Agents: t.Agents,
			Others: t.Others,
			Status: st,
			Reason: reason,
		})
	}
	var missingDeps []string
	for _, d := range item.Deps {
		if !d.Present {
			missingDeps = append(missingDeps, d.Name)
		}
	}
	m.openShareModal(item, s, previewTargets, missingDeps)
}

func (m *Model) confirmShare() {
	s := m.modal.shareSkill
	targets := m.modal.shareTargets
	item := m.modal.shareItem
	if s == nil {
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

	recIdx := slices.IndexFunc(fresh.Skills, func(r store.SkillRecord) bool {
		return r.Name == s.Name
	})
	hadExisting := recIdx >= 0
	var rec store.SkillRecord
	if hadExisting {
		rec = fresh.Skills[recIdx]
		if rec.Hash != s.Hash {
			m.closeModal()
			m.refreshInstalledCache()
			m.refreshInstalledTab()
			m.setStatus(fmt.Sprintf("%q changed in state.json. Refresh and try again.", s.Name), statusToneWarn)
			return
		}
	} else {
		rec = store.SkillRecord{
			Name:    s.Name,
			Source:  s.Source,
			Hash:    s.Hash,
			Depends: mergeDepNames(nil, s.Depends),
		}
	}
	if rec.Results == nil {
		rec.Results = make(map[string]store.Result)
	}
	// Preserve resolver-confirmed Depends on managed records; populate only
	// when adopting a personal skill or backfilling a pre-Phase-8 record.
	if !hadExisting || len(rec.Depends) == 0 {
		rec.Depends = mergeDepNames(nil, s.Depends)
	}

	// Preserve existing agent locations in Results WITHOUT adding unowned
	// pre-existing personal copies to rec.Owned.
	if !hadExisting {
		for _, row := range item.AgentRows {
			if row.Status == agentStatusPresent && row.Path != "" {
				rec.Results[row.Agent.Command] = store.Result{Path: row.Path, Installed: true}
				if row.Selected && !slices.Contains(rec.Agents, row.Agent.Command) {
					rec.Agents = append(rec.Agents, row.Agent.Command)
				}
			}
		}
	}

	created := 0
	present := 0
	blocked := 0
	var installedAgents []agents.Agent
	for _, t := range targets {
		dest := filepath.Join(t.Folder, s.Name)
		st, reason := skills.Check(s, t.Folder)
		switch st {
		case skills.New:
			if err := skills.Install(s, t.Folder); err != nil {
				blocked++
				for _, a := range t.Agents {
					rec.Results[a.Command] = store.Result{Path: dest, Installed: false, Reason: err.Error()}
				}
				continue
			}
			created++
			// Only record newly created Skillparcel copies in Owned.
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
				installedAgents = append(installedAgents, a)
			}
		case skills.Present:
			present++
			for _, a := range t.Agents {
				rec.Results[a.Command] = store.Result{Path: dest, Installed: true}
				if !slices.Contains(rec.Agents, a.Command) {
					rec.Agents = append(rec.Agents, a.Command)
				}
			}
		default:
			blocked++
			for _, a := range t.Agents {
				rec.Results[a.Command] = store.Result{Path: dest, Installed: false, Reason: reason}
			}
		}
	}

	var saveErr error
	// Only persist state and cache when we created a new copy or updated an existing managed record.
	if created > 0 || hadExisting {
		cacheApprovedCopy(m.cacheDir, s)
		if hadExisting {
			fresh.Skills[recIdx] = rec
		} else {
			fresh.Skills = append(fresh.Skills, rec)
		}
		if m.statePath != "" {
			saveErr = store.SaveState(m.statePath, fresh)
		}
		if saveErr == nil {
			m.state = fresh
		}
	}

	m.refreshInstalledCache()
	m.refreshInstalledTab()
	m.closeModal()
	if saveErr != nil {
		m.setStatus(fmt.Sprintf("Shared files, but cannot save state: %v", saveErr), statusToneErr)
		return
	}

	if created == 0 {
		switch {
		case present > 0 && blocked > 0:
			m.setStatus(fmt.Sprintf("%q already present in %d %s (%d blocked).", s.Name, present, pluralize(present, "folder", "folders"), blocked), statusToneWarn)
		case blocked > 0:
			m.setStatus(fmt.Sprintf("Could not share %q (%d blocked).", s.Name, blocked), statusToneWarn)
		case present > 0:
			m.setStatus(fmt.Sprintf("%q is already installed for all selected agents.", s.Name), statusToneMuted)
		default:
			m.setStatus(fmt.Sprintf("No copies of %q to share.", s.Name), statusToneMuted)
		}
		return
	}
	names := make([]string, len(installedAgents))
	for i, a := range installedAgents {
		names[i] = a.Name
	}
	msg := fmt.Sprintf("✓ Shared %q to %s.", s.Name, strings.Join(names, ", "))
	if blocked > 0 {
		msg += fmt.Sprintf(" %d blocked.", blocked)
	}
	if hints := collectReloadHints(installedAgents); hints != "" {
		msg += " " + hints
	}
	tone := statusToneOk
	if blocked > 0 {
		tone = statusToneWarn
	}
	m.setStatus(msg, tone)
}

func (m *Model) startRepairFocused() {
	if len(m.installedItems) == 0 {
		m.setStatus("No skills installed yet.", statusToneWarn)
		return
	}
	item := m.installedItems[m.installedCursor]
	if !item.Managed || item.Record == nil {
		m.setStatus("Only managed skills can be repaired. Press s to share a personal skill.", statusToneWarn)
		return
	}
	if !item.CanRepair {
		msg := fmt.Sprintf("%q has no missing copies to repair.", item.Name)
		if slices.ContainsFunc(item.AgentRows, func(r installedAgentRow) bool {
			return r.Selected && r.Status == agentStatusMissing
		}) {
			msg += " Press s to share it with your other agents."
		}
		m.setStatus(msg, statusToneMuted)
		return
	}

	rec := *item.Record
	approved := m.findApprovedLocalCopy(rec)
	if approved == nil {
		m.setStatus(
			fmt.Sprintf("No local approved copy of %q found. Reinstall it from Discover.", rec.Name),
			statusToneErr,
		)
		return
	}

	var missingAgents []agents.Agent
	for _, row := range item.AgentRows {
		if needsManagedCopy(rec, row.Assigned, row.Selected) && row.Status == agentStatusMissing {
			missingAgents = append(missingAgents, row.Agent)
		}
	}
	if len(missingAgents) == 0 {
		m.setStatus(fmt.Sprintf("%q has no missing copies to repair.", item.Name), statusToneMuted)
		return
	}

	targets := skills.Targets(missingAgents, m.allAgents, skillExistsFunc(approved.Name))
	previewTargets := make([]installPreviewTarget, 0, len(targets))
	for _, t := range targets {
		st, reason := skills.Check(approved, t.Folder)
		previewTargets = append(previewTargets, installPreviewTarget{
			Folder: t.Folder,
			Dest:   filepath.Join(t.Folder, approved.Name),
			Agents: t.Agents,
			Others: t.Others,
			Status: st,
			Reason: reason,
		})
	}
	m.openRepairModal(repairPlan{
		Record:  rec,
		Skill:   approved,
		Targets: previewTargets,
	})
}

func (m *Model) confirmRepair() {
	plan := m.modal.repairPlan
	if plan.Skill == nil {
		m.closeModal()
		return
	}

	rec := plan.Record
	approved := plan.Skill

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
	recIdx := slices.IndexFunc(fresh.Skills, func(r store.SkillRecord) bool {
		return r.Name == rec.Name
	})
	if recIdx < 0 {
		m.closeModal()
		m.refreshInstalledCache()
		m.refreshInstalledTab()
		m.setStatus(fmt.Sprintf("%q is no longer tracked in state.json.", rec.Name), statusToneWarn)
		return
	}
	updated := fresh.Skills[recIdx]
	if updated.Hash != rec.Hash {
		m.closeModal()
		m.refreshInstalledCache()
		m.refreshInstalledTab()
		m.setStatus(fmt.Sprintf("%q changed in state.json. Refresh and try again.", rec.Name), statusToneWarn)
		return
	}
	if updated.Results == nil {
		updated.Results = make(map[string]store.Result)
	}

	cacheApprovedCopy(m.cacheDir, approved)

	repaired := 0
	present := 0
	blocked := 0
	var repairedAgents []agents.Agent

	for _, t := range plan.Targets {
		dest := filepath.Join(t.Folder, approved.Name)
		st, reason := skills.Check(approved, t.Folder)
		switch st {
		case skills.New:
			if err := skills.Install(approved, t.Folder); err != nil {
				blocked++
				for _, a := range t.Agents {
					updated.Results[a.Command] = store.Result{Path: dest, Installed: false, Reason: err.Error()}
				}
				continue
			}
			repaired++
			if realPath, err := filepath.EvalSymlinks(dest); err == nil && realPath != "" {
				if !slices.Contains(updated.Owned, realPath) {
					updated.Owned = append(updated.Owned, realPath)
				}
			}
			for _, a := range t.Agents {
				updated.Results[a.Command] = store.Result{Path: dest, Installed: true}
				if !slices.Contains(updated.Agents, a.Command) {
					updated.Agents = append(updated.Agents, a.Command)
				}
				repairedAgents = append(repairedAgents, a)
			}
		case skills.Present:
			present++
			for _, a := range t.Agents {
				updated.Results[a.Command] = store.Result{Path: dest, Installed: true}
				if !slices.Contains(updated.Agents, a.Command) {
					updated.Agents = append(updated.Agents, a.Command)
				}
			}
		default:
			blocked++
			for _, a := range t.Agents {
				updated.Results[a.Command] = store.Result{Path: dest, Installed: false, Reason: reason}
			}
		}
	}

	fresh.Skills[recIdx] = updated
	var saveErr error
	if m.statePath != "" {
		saveErr = store.SaveState(m.statePath, fresh)
	}
	if saveErr == nil {
		m.state = fresh
	}
	m.refreshInstalledCache()
	m.refreshInstalledTab()
	m.closeModal()
	if saveErr != nil {
		m.setStatus(fmt.Sprintf("Repaired files, but cannot save state: %v", saveErr), statusToneErr)
		return
	}

	if repaired == 0 {
		switch {
		case present > 0 && blocked > 0:
			m.setStatus(fmt.Sprintf("%q already present in %d %s (%d blocked).", rec.Name, present, pluralize(present, "folder", "folders"), blocked), statusToneWarn)
		case blocked > 0:
			m.setStatus(fmt.Sprintf("Could not repair %q (%d blocked).", rec.Name, blocked), statusToneWarn)
		case present > 0:
			m.setStatus(fmt.Sprintf("%q is already installed for all missing agents.", rec.Name), statusToneMuted)
		default:
			m.setStatus(fmt.Sprintf("No copies of %q to repair.", rec.Name), statusToneMuted)
		}
		return
	}
	names := make([]string, len(repairedAgents))
	for i, a := range repairedAgents {
		names[i] = a.Name
	}
	msg := fmt.Sprintf("✓ Repaired %d %s of %q", repaired, pluralize(repaired, "copy", "copies"), rec.Name)
	if len(names) > 0 {
		msg += " for " + strings.Join(names, ", ")
	}
	msg += "."
	if blocked > 0 {
		msg += fmt.Sprintf(" %d blocked.", blocked)
	}
	if hints := collectReloadHints(repairedAgents); hints != "" {
		msg += " " + hints
	}
	tone := statusToneOk
	if blocked > 0 {
		tone = statusToneWarn
	}
	m.setStatus(msg, tone)
}

func (m Model) findApprovedLocalCopy(rec store.SkillRecord) *skills.Skill {
	// 1. Check cache first.
	if m.cacheDir != "" && rec.Hash != "" {
		cacheDir := filepath.Join(m.cacheDir, rec.Hash, rec.Name)
		if s, err := skills.Read(cacheDir); err == nil && s.Hash == rec.Hash {
			return s
		}
	}
	// 2. Fall back to any matching copy on disk.
	var candidates []string
	candidates = append(candidates, rec.Owned...)
	for _, a := range m.allAgents {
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
		if s, err := skills.Read(c); err == nil && s.Hash == rec.Hash {
			return s
		}
	}
	return nil
}

func (m *Model) startRemoveFocused() {
	if len(m.installedItems) == 0 {
		m.setStatus("No skills installed yet.", statusToneWarn)
		return
	}
	item := m.installedItems[m.installedCursor]
	if !item.Managed || item.Record == nil {
		m.setStatus("Personal skills are never deleted by Skillparcel.", statusToneWarn)
		return
	}
	plan := m.buildRemovePlan(*item.Record)
	m.openRemoveModal(plan)
}

func (m Model) buildRemovePlan(rec store.SkillRecord) removePlan {
	plan := removePlan{
		Name:       rec.Name,
		Hash:       rec.Hash,
		Dependents: skills.Dependents(rec.Name, m.allInstalledSkillDeps()),
	}
	ownedSet := make(map[string]bool, len(rec.Owned)*2)
	seenOwned := make(map[string]bool)
	for _, ownedPath := range rec.Owned {
		real := agents.ResolvePath(ownedPath)
		ownedSet[ownedPath] = true
		ownedSet[real] = true
		if seenOwned[real] {
			continue
		}
		seenOwned[real] = true

		st, err := skills.Compare(ownedPath, rec.Hash)
		switch {
		case st == skills.Missing:
			plan.Missing = append(plan.Missing, ownedPath)
		case err != nil:
			plan.Kept = append(plan.Kept, removeCopyItem{Path: ownedPath, Real: real, Reason: sanitizeOneLine(err.Error())})
		case st == skills.Same:
			plan.Removable = append(plan.Removable, removeCopyItem{Path: ownedPath, Real: real})
		case st == skills.Changed:
			plan.Kept = append(plan.Kept, removeCopyItem{Path: ownedPath, Real: real, Reason: "modified locally"})
		case st == skills.Link:
			plan.Kept = append(plan.Kept, removeCopyItem{Path: ownedPath, Real: real, Reason: "symbolic link"})
		}
	}

	// Explicitly show any non-owned copies found in agent folders that will be left untouched.
	seenUnowned := make(map[string]bool)
	for _, a := range m.allAgents {
		for _, folder := range a.Folders {
			candidate := filepath.Join(folder, rec.Name)
			if _, err := os.Lstat(candidate); err != nil {
				continue
			}
			real := agents.ResolvePath(candidate)
			if ownedSet[candidate] || ownedSet[real] || seenUnowned[real] {
				continue
			}
			seenUnowned[real] = true
			plan.Kept = append(plan.Kept, removeCopyItem{Path: candidate, Real: real, Reason: "not owned by Skillparcel"})
		}
	}
	return plan
}

func (m Model) allInstalledSkillDeps() map[string][]string {
	out := make(map[string][]string)
	managedByLow := make(map[string]bool, len(m.state.Skills))
	hasStoredByLow := make(map[string]bool, len(m.state.Skills))
	for _, r := range m.state.Skills {
		if r.Name == "" {
			continue
		}
		low := strings.ToLower(r.Name)
		managedByLow[low] = true
		if len(r.Depends) > 0 {
			hasStoredByLow[low] = true
			out[r.Name] = mergeDepNames(out[r.Name], r.Depends)
		}
	}
	scanned := skills.Scan(uniqueAgentFolders(m.allAgents))
	var siblings []string
	for _, f := range scanned {
		if f.Skill != nil && f.Skill.Name != "" {
			siblings = append(siblings, f.Skill.Name)
		}
	}
	for _, f := range scanned {
		if f.Skill == nil {
			continue
		}
		low := strings.ToLower(f.Skill.Name)
		// Skip managed records that already store resolver-confirmed depends.
		if managedByLow[low] && hasStoredByLow[low] {
			continue
		}
		deps := slices.Clone(f.Skill.Depends)
		if raw := skills.ReadFileLimited(filepath.Join(f.Path, "SKILL.md"), 256<<10); len(raw) > 0 {
			deps = mergeDepNames(deps, skills.ResolveSkillDeps(f.Skill.Name, raw, siblings))
		}
		if len(deps) == 0 {
			continue
		}
		out[f.Skill.Name] = mergeDepNames(out[f.Skill.Name], deps)
	}
	return out
}

func (m *Model) confirmRemove() {
	plan := m.modal.removePlan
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

	recIdx := slices.IndexFunc(fresh.Skills, func(r store.SkillRecord) bool {
		return r.Name == plan.Name && r.Hash == plan.Hash
	})
	if recIdx < 0 {
		m.closeModal()
		m.refreshInstalledCache()
		m.refreshInstalledTab()
		m.setStatus(fmt.Sprintf("%q is no longer tracked in state.json.", plan.Name), statusToneWarn)
		return
	}

	rec := fresh.Skills[recIdx]
	removedCount := 0
	missingPruned := 0
	keptCount := 0
	var errs []string
	var removedOrPruned []string
	remainingOwned := make([]string, 0, len(rec.Owned))

	// Only delete paths approved in plan.Removable. Unpreviewed entries (such
	// as paths added to state.json after the modal opened) stay untouched.
	matchApproved := func(ownedPath string) (int, bool) {
		for i, entry := range plan.Removable {
			if ownedPath == entry.Path {
				return i, true
			}
			if entry.Real != "" && (ownedPath == entry.Real || agents.ResolvePath(ownedPath) == entry.Real) {
				return i, true
			}
		}
		return -1, false
	}

	attemptDone := make([]bool, len(plan.Removable))
	attemptRemoved := make([]bool, len(plan.Removable))

	for _, ownedPath := range rec.Owned {
		if idx, ok := matchApproved(ownedPath); ok {
			if !attemptDone[idx] {
				attemptDone[idx] = true
				entry := plan.Removable[idx]
				st, cerr := skills.Compare(entry.Path, rec.Hash)
				if cerr == nil && st == skills.Missing {
					attemptRemoved[idx] = true
					missingPruned++
				} else if rerr := skills.Remove(entry.Path, rec.Hash, entry.Real); rerr != nil {
					errs = append(errs, sanitizeOneLine(rerr.Error()))
				} else {
					attemptRemoved[idx] = true
					removedCount++
				}
			}
			if !attemptRemoved[idx] {
				remainingOwned = append(remainingOwned, ownedPath)
				keptCount++
			} else {
				removedOrPruned = append(removedOrPruned, ownedPath)
			}
			continue
		}

		// Not approved in plan.Removable: never remove from disk.
		if slices.Contains(plan.Missing, ownedPath) {
			missingPruned++
			removedOrPruned = append(removedOrPruned, ownedPath)
			continue
		}
		remainingOwned = append(remainingOwned, ownedPath)
		keptCount++
	}

	agentHasPath := func(agentID string, paths []string) bool {
		if res, ok := rec.Results[agentID]; ok && res.Path != "" {
			resReal := agents.ResolvePath(res.Path)
			for _, p := range paths {
				if p == res.Path || agents.ResolvePath(p) == resReal {
					return true
				}
			}
		}
		i := slices.IndexFunc(m.allAgents, func(a agents.Agent) bool { return a.Command == agentID })
		return i >= 0 && slices.ContainsFunc(paths, func(p string) bool {
			return agents.Reads(m.allAgents[i], filepath.Dir(p))
		})
	}
	// Forget agents that lost their only copy, so sync and repair do not restore it.
	lostCopy := func(agentID string) bool {
		return agentHasPath(agentID, removedOrPruned) && !agentHasPath(agentID, remainingOwned)
	}

	stateChanged := removedCount > 0 || missingPruned > 0 || len(remainingOwned) == 0
	if len(remainingOwned) == 0 {
		fresh.Skills = slices.Delete(fresh.Skills, recIdx, recIdx+1)
		delete(m.updateAvailable, strings.ToLower(rec.Name))
	} else if stateChanged {
		rec.Owned = remainingOwned
		nextAgents := make([]string, 0, len(rec.Agents))
		for _, agentID := range rec.Agents {
			if !lostCopy(agentID) {
				nextAgents = append(nextAgents, agentID)
			}
		}
		rec.Agents = nextAgents
		for agentID, res := range rec.Results {
			if lostCopy(agentID) {
				delete(rec.Results, agentID)
				continue
			}
			if res.Installed && res.Path != "" {
				if st, _ := skills.Compare(res.Path, rec.Hash); st == skills.Missing {
					res.Installed = false
					rec.Results[agentID] = res
				}
			}
		}
		fresh.Skills[recIdx] = rec
	}

	var saveErr error
	if stateChanged && m.statePath != "" {
		saveErr = store.SaveState(m.statePath, fresh)
	}
	if saveErr == nil {
		m.state = fresh
	}
	m.refreshInstalledCache()
	m.refreshInstalledTab()
	m.closeModal()
	if saveErr != nil {
		m.setStatus(fmt.Sprintf("Removed files, but cannot save state: %v", saveErr), statusToneErr)
		return
	}

	// Also count any unowned copies shown in the plan so the message is honest.
	unownedKept := 0
	for _, k := range plan.Kept {
		if k.Reason == "not owned by Skillparcel" {
			unownedKept++
		}
	}
	totalKept := keptCount + unownedKept

	switch {
	case len(errs) > 0:
		m.setStatus(fmt.Sprintf("Removed %d, kept %d (%s).", removedCount, totalKept, errs[0]), statusToneWarn)
	case removedCount == 0 && totalKept > 0:
		m.setStatus(fmt.Sprintf("No unchanged copies removed. %d kept untouched.", totalKept), statusToneWarn)
	case totalKept > 0:
		m.setStatus(fmt.Sprintf("✓ Removed %d %s of %q. %d kept untouched.", removedCount, pluralize(removedCount, "copy", "copies"), plan.Name, totalKept), statusToneOk)
	default:
		m.setStatus(fmt.Sprintf("✓ Removed %q.", plan.Name), statusToneOk)
	}
}

func (m Model) renderInstalled(width, height int) string {
	if width <= 0 || height <= 0 {
		return ""
	}
	lines := make([]string, 0, height)
	lines = append(lines, m.theme.title.Render(truncateWidth("Installed", width)))
	used := 1

	if height >= 5 {
		ruleLen := min(width, max(12, min(48, width/2)))
		lines = append(lines, m.theme.rule.Render(strings.Repeat("─", ruleLen)))
		used++
	}
	if height-used >= 6 {
		lines = append(lines, "")
		used++
	}

	bodyH := max(1, height-used)
	if len(m.installedItems) == 0 {
		lines = append(lines, m.theme.muted.Render(truncateWidth("No skills installed yet.", width)))
		if bodyH >= 2 {
			lines = append(lines, m.theme.accent.Render(truncateWidth("Press 1 to discover and install skills.", width)))
		}
		return fitLines(lines, height)
	}

	var body string
	if m.width >= 80 && width >= 62 {
		body = m.renderInstalledSplit(width, bodyH)
	} else {
		body = m.renderInstalledStacked(width, bodyH)
	}
	lines = append(lines, strings.Split(body, "\n")...)
	return fitLines(lines, height)
}

func (m Model) renderInstalledSplit(width, height int) string {
	gap := 2
	leftW := max(26, (width-gap)*46/100)
	rightW := max(24, width-gap-leftW)

	left := m.renderInstalledList(leftW, height)
	right := m.renderInstalledInspector(rightW, height)
	return lipgloss.JoinHorizontal(lipgloss.Top, left, strings.Repeat(" ", gap), right)
}

func (m Model) renderInstalledStacked(width, height int) string {
	if height <= 4 {
		return m.renderInstalledList(width, height)
	}
	detailH := 4
	if height >= 13 {
		detailH = 6
	} else if height >= 10 {
		detailH = 5
	}
	listH := max(2, height-detailH-1)
	if len(m.installedItems) < listH {
		listH = max(1, len(m.installedItems))
		detailH = max(1, height-listH-1)
	}
	list := m.renderInstalledList(width, listH)
	rule := m.theme.rule.Render(strings.Repeat("─", width))
	detail := m.renderInstalledDetailCompact(width, detailH)
	return lipgloss.JoinVertical(lipgloss.Left, list, rule, detail)
}

func (m Model) renderInstalledList(width, height int) string {
	if height <= 0 {
		return ""
	}
	start, end := visibleWindow(m.installedCursor, len(m.installedItems), height)
	rows := make([]string, 0, height)
	for i := start; i < end; i++ {
		rows = append(rows, m.renderInstalledRow(i, width))
	}
	return fitLines(rows, height)
}

func (m Model) renderInstalledRow(idx, width int) string {
	item := m.installedItems[idx]
	focused := idx == m.installedCursor

	pointer := "  "
	if focused {
		pointer = "▸ "
	}

	badgePlain := "personal"
	badgeStyle := m.theme.muted
	if item.Managed {
		badgePlain = "managed"
		badgeStyle = m.theme.statusCustom
	}

	healthPlain := item.Health
	healthStyle := m.installedHealthStyle(item)
	if item.Managed && m.updateAvailable[strings.ToLower(item.Name)] {
		healthPlain = "↑ update"
		healthStyle = m.theme.statusWarn
	}

	showHealth := healthPlain != "" && width >= 28 && !(healthPlain == "personal" && badgePlain == "personal")
	showBadge := width >= 36
	if showBadge && width-lipgloss.Width(pointer)-lipgloss.Width(badgePlain)-lipgloss.Width(healthPlain)-4 < 8 {
		showBadge = false
	}

	rightPartsW := 0
	if showBadge {
		rightPartsW += lipgloss.Width(badgePlain) + 2
	}
	if showHealth {
		rightPartsW += lipgloss.Width(healthPlain) + 2
	}
	maxNameW := max(1, width-lipgloss.Width(pointer)-rightPartsW)
	namePlain := truncateWidth(item.Name, maxNameW)

	used := lipgloss.Width(pointer) + lipgloss.Width(namePlain)
	if showBadge {
		used += lipgloss.Width(badgePlain)
	}
	if showHealth {
		used += lipgloss.Width(healthPlain)
		if showBadge {
			used += 2
		}
	}
	gap := max(1, width-used)
	if !showBadge && !showHealth {
		gap = 0
	}

	var b strings.Builder
	if focused {
		b.WriteString(m.theme.accent.Render(pointer))
		b.WriteString(m.theme.bodyBold.Render(namePlain))
		if gap > 0 {
			b.WriteString(m.theme.rowActive.Render(strings.Repeat(" ", gap)))
		}
		if showBadge {
			b.WriteString(badgeStyle.Render(badgePlain))
		}
		if showHealth {
			if showBadge {
				b.WriteString(m.theme.rowActive.Render("  "))
			}
			b.WriteString(healthStyle.Render(healthPlain))
		}
		return truncateStyledLine(m.theme.rowActive.Width(width).Render(b.String()), width)
	}

	b.WriteString(pointer)
	b.WriteString(m.theme.body.Render(namePlain))
	if gap > 0 {
		b.WriteString(strings.Repeat(" ", gap))
	}
	if showBadge {
		b.WriteString(badgeStyle.Render(badgePlain))
	}
	if showHealth {
		if showBadge {
			b.WriteString("  ")
		}
		b.WriteString(healthStyle.Render(healthPlain))
	}
	return truncateStyledLine(b.String(), width)
}

func (m Model) installedHealthStyle(item installedSkillItem) lipgloss.Style {
	if !item.Managed {
		return m.theme.muted
	}
	switch {
	case strings.Contains(item.Health, "missing"), strings.Contains(item.Health, "error"):
		return m.theme.statusWarn
	case strings.Contains(item.Health, "edited"), strings.Contains(item.Health, "link"):
		return m.theme.statusDetected
	case item.Health == "unassigned":
		return m.theme.muted
	default:
		return m.theme.statusInstalled
	}
}

func (m Model) renderInstalledInspector(width, height int) string {
	if width < 14 || height < 5 || len(m.installedItems) == 0 {
		return m.renderInstalledDetailCompact(width, height)
	}
	padX, padY := 2, 1
	if width < 32 || height < 10 {
		padX, padY = 1, 0
	}
	innerW := max(1, width-2-2*padX)
	innerH := max(1, height-2-2*padY)

	item := m.installedItems[m.installedCursor]
	lines := make([]string, 0, innerH)

	// Title + managed/personal badge.
	badge := m.theme.badgeBuiltin.Render("personal")
	if item.Managed {
		badge = m.theme.badgeCustom.Render("managed")
	}
	titleSpace := max(1, innerW-lipgloss.Width(badge)-1)
	nameStr := m.theme.title.Render(truncateWidth(item.Name, titleSpace))
	gap := max(1, innerW-lipgloss.Width(nameStr)-lipgloss.Width(badge))
	if lipgloss.Width(nameStr)+gap+lipgloss.Width(badge) <= innerW {
		lines = append(lines, nameStr+strings.Repeat(" ", gap)+badge)
	} else {
		lines = append(lines, nameStr)
	}
	lines = append(lines, m.theme.rule.Render(strings.Repeat("─", innerW)))

	// Description.
	if item.Description != "" && len(lines) < innerH {
		wrapped := wrapWordsHard(item.Description, innerW)
		maxDesc := min(len(wrapped), 3)
		for i := 0; i < maxDesc && len(lines) < innerH; i++ {
			line := wrapped[i]
			if i == maxDesc-1 && len(wrapped) > maxDesc {
				line = truncateWidth(line, max(1, innerW-1)) + "…"
			}
			lines = append(lines, m.theme.body.Render(truncateWidth(line, innerW)))
		}
	}

	// Source / revision or disk location.
	if item.Source != "" && len(lines) < innerH {
		if innerH >= 14 {
			lines = append(lines, "")
		}
		label := "Location"
		val := item.Source
		if item.Managed {
			label = "Source"
			if item.Revision != "" {
				val = item.Source + " (" + shortSHA(item.Revision) + ")"
			}
		}
		lines = append(lines, m.theme.sectionLabel.Render(truncateWidth(label, innerW)))
		for _, w := range wrapWordsHard(sanitizeOneLine(val), innerW) {
			if len(lines) >= innerH {
				break
			}
			lines = append(lines, m.theme.muted.Render(truncateWidth(w, innerW)))
		}
	}

	// Per-agent status and exact paths.
	if len(lines) < innerH {
		if innerH >= 14 {
			lines = append(lines, "")
		}
		lines = append(lines, m.theme.sectionLabel.Render(truncateWidth("Agents", innerW)))
		for _, row := range item.AgentRows {
			if len(lines) >= innerH {
				break
			}
			sym, text, style := m.installedAgentDisplay(row)
			var line string
			switch row.Status {
			case agentStatusPresent:
				line = fmt.Sprintf("%s %s  %s", row.Agent.Name, sym, shortPath(m.home, row.Path))
			case agentStatusNotSelected:
				line = fmt.Sprintf("%s %s %s", row.Agent.Name, sym, text)
			case agentStatusBlocked:
				line = fmt.Sprintf("%s %s %s", row.Agent.Name, sym, text)
				if row.Detail != "" {
					line += " (" + row.Detail + ")"
				}
				if row.Path != "" {
					line += "  " + shortPath(m.home, row.Path)
				}
			default:
				line = fmt.Sprintf("%s %s %s", row.Agent.Name, sym, text)
				if row.Path != "" {
					line += "  " + shortPath(m.home, row.Path)
				}
			}
			if lipgloss.Width(line) <= innerW || row.Status == agentStatusNotSelected || row.Path == "" {
				lines = append(lines, style.Render(truncateWidth(line, innerW)))
				continue
			}
			head := fmt.Sprintf("%s %s %s", row.Agent.Name, sym, text)
			if row.Status == agentStatusBlocked && row.Detail != "" {
				head += " (" + row.Detail + ")"
			}
			lines = append(lines, style.Render(truncateWidth(head, innerW)))
			if len(lines) < innerH {
				lines = append(lines, m.theme.muted.Render(truncateWidth("  "+shortPath(m.home, row.Path), innerW)))
			}
		}
	}

	// Dependencies status.
	if len(item.Deps) > 0 && len(lines) < innerH {
		if innerH >= 14 && len(lines)+2 < innerH {
			lines = append(lines, "")
		}
		lines = append(lines, m.theme.sectionLabel.Render(truncateWidth("Dependencies", innerW)))
		for _, d := range item.Deps {
			if len(lines) >= innerH {
				break
			}
			if d.Present {
				line := fmt.Sprintf("%s ✓  %s", d.Name, shortPath(m.home, d.Path))
				lines = append(lines, m.theme.statusInstalled.Render(truncateWidth(line, innerW)))
			} else {
				line := fmt.Sprintf("%s ✗ missing", d.Name)
				lines = append(lines, m.theme.statusWarn.Render(truncateWidth(line, innerW)))
			}
		}
		if len(missingDepNames(item)) > 0 && len(lines) < innerH {
			lines = append(lines, m.theme.muted.Render(truncateWidth("Press i to install missing dependencies.", innerW)))
		}
	}

	// Reload hints for present selected agents (or all present agents if none selected).
	var presentAgents []agents.Agent
	for _, row := range item.AgentRows {
		if row.Selected && (row.Status == agentStatusPresent || row.Status == agentStatusModified) {
			presentAgents = append(presentAgents, row.Agent)
		}
	}
	if len(presentAgents) == 0 {
		for _, row := range item.AgentRows {
			if row.Status == agentStatusPresent || row.Status == agentStatusModified {
				presentAgents = append(presentAgents, row.Agent)
			}
		}
	}
	if hints := collectReloadHints(presentAgents); hints != "" && len(lines) < innerH {
		if innerH >= 14 && len(lines)+2 < innerH {
			lines = append(lines, "")
		}
		lines = append(lines, m.theme.sectionLabel.Render(truncateWidth("Reload", innerW)))
		for _, w := range wrapWordsHard(hints, innerW) {
			if len(lines) >= innerH {
				break
			}
			lines = append(lines, m.theme.muted.Render(truncateWidth(w, innerW)))
		}
	}

	body := fitLines(lines, innerH)
	return m.theme.inspector.
		Padding(padY, padX).
		Width(width).
		Height(height).
		Render(body)
}

func (m Model) installedAgentDisplay(row installedAgentRow) (symbol, label string, style lipgloss.Style) {
	switch row.Status {
	case agentStatusPresent:
		return "✓", "installed", m.theme.statusInstalled
	case agentStatusMissing:
		return "✗", "missing", m.theme.statusWarn
	case agentStatusModified:
		return "~", "modified", m.theme.statusDetected
	case agentStatusLink:
		return "!", "link", m.theme.statusWarn
	case agentStatusBlocked:
		return "!", "error", m.theme.statusErr
	default:
		return "·", "not selected", m.theme.statusAbsent
	}
}

func (m Model) renderInstalledDetailCompact(width, height int) string {
	if height <= 0 || len(m.installedItems) == 0 {
		return fitLines([]string{m.theme.muted.Render(truncateWidth("No skill selected.", width))}, height)
	}
	item := m.installedItems[m.installedCursor]
	lines := make([]string, 0, height)

	kind := "personal"
	kindStyle := m.theme.muted
	if item.Managed {
		kind = "managed"
		kindStyle = m.theme.statusCustom
	}
	head := m.theme.bodyBold.Render(truncateWidth(item.Name, max(1, width-len(kind)-2))) + "  " + kindStyle.Render(kind)
	lines = append(lines, truncateStyledLine(head, width))

	if item.Description != "" && height >= 4 {
		lines = append(lines, m.theme.body.Render(truncateWidth(item.Description, width)))
	}
	for _, row := range item.AgentRows {
		if len(lines) >= height {
			break
		}
		if row.Status == agentStatusNotSelected {
			continue
		}
		sym, _, style := m.installedAgentDisplay(row)
		text := fmt.Sprintf("%s %s %s", row.Agent.Name, sym, shortPath(m.home, row.Path))
		lines = append(lines, style.Render(truncateWidth(text, width)))
	}
	if len(item.Deps) > 0 && len(lines) < height {
		parts := make([]string, 0, len(item.Deps))
		for _, d := range item.Deps {
			sym := "✗"
			if d.Present {
				sym = "✓"
			}
			parts = append(parts, d.Name+" "+sym)
		}
		lines = append(lines, m.theme.muted.Render(truncateWidth("Deps: "+strings.Join(parts, ", "), width)))
	}
	return fitLines(lines, height)
}

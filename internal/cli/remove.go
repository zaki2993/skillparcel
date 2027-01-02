package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/zaki2993/skillparcel/internal/agents"
	"github.com/zaki2993/skillparcel/internal/history"
	"github.com/zaki2993/skillparcel/internal/off"
	"github.com/zaki2993/skillparcel/internal/skills"
	"github.com/zaki2993/skillparcel/internal/store"
)

const removeHelpText = `Usage:
  skillparcel remove [flags] <name>

Remove unchanged managed copies of a skill. Locally modified copies, links,
and personal skills are left untouched.

Flags:
  -y, --yes    Confirm and remove without prompting.
  -h, --help   Show this help.
`

type cliRemoveCopy struct {
	Path   string
	Real   string
	Reason string
}

type cliRemovePlan struct {
	Name       string
	Hash       string
	Source     string
	Removable  []cliRemoveCopy
	Kept       []cliRemoveCopy
	Missing    []string
	Dependents []string
}

func runRemove(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("remove", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	yes := fs.Bool("yes", false, "")
	fs.BoolVar(yes, "y", false, "")

	pos, err := parseInterspersed(fs, args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(stdout, removeHelpText)
			return 0
		}
		return usageError(stderr, err.Error())
	}
	if len(pos) != 1 {
		return usageError(stderr, "remove requires exactly 1 skill name")
	}
	name := strings.TrimSpace(pos[0])
	if name == "" {
		return usageError(stderr, "skill name cannot be empty")
	}

	home, _, all, _, _, code := loadAgentsConfig(stderr)
	if code != 0 {
		return code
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

	// An off skill has no copy in the agent folders, so a removal would only
	// drop its record.
	if err := off.Check(statePath, name); err != nil {
		fmt.Fprintf(stderr, "skillparcel: %s\n", sanitizeLine(err.Error()))
		return 1
	}

	recIdx := slices.IndexFunc(state.Skills, func(r store.SkillRecord) bool {
		return r.Name == name
	})
	if recIdx < 0 {
		for _, r := range state.Skills {
			if strings.EqualFold(r.Name, name) {
				fmt.Fprintf(stderr, "skillparcel: No managed skill named %q. Did you mean %q?\n", name, r.Name)
				return 1
			}
		}
		found := skills.Scan(uniqueAgentFolders(all))
		for _, f := range found {
			if f.Skill != nil && strings.EqualFold(f.Skill.Name, name) {
				fmt.Fprintln(stderr, "skillparcel: Personal skills are never deleted by Skillparcel.")
				return 1
			}
		}
		fmt.Fprintf(stderr, "skillparcel: No managed skill named %s.\n", name)
		return 1
	}

	plan := buildRemovePlan(state.Skills[recIdx], all, state)
	printRemovePreview(stdout, home, plan)

	if !*yes {
		if !interactiveFn() {
			fmt.Fprintln(stdout, "Re-run with --yes to remove without a prompt.")
			return 0
		}
		if !promptYesNo(stdin, stdout, fmt.Sprintf("Remove %s? [y/N]: ", plan.Name), false) {
			fmt.Fprintln(stdout, "Removal canceled.")
			return 0
		}
	}

	return executeRemove(stdout, stderr, statePath, all, plan)
}

func buildRemovePlan(rec store.SkillRecord, all []agents.Agent, state store.State) cliRemovePlan {
	skillDeps := make(map[string][]string)
	managedByLow := make(map[string]bool, len(state.Skills))
	hasStoredByLow := make(map[string]bool, len(state.Skills))
	for _, r := range state.Skills {
		if r.Name == "" {
			continue
		}
		low := strings.ToLower(r.Name)
		managedByLow[low] = true
		if len(r.Depends) > 0 {
			hasStoredByLow[low] = true
			skillDeps[r.Name] = mergeDepNames(skillDeps[r.Name], r.Depends)
		}
	}
	scanned := skills.Scan(uniqueAgentFolders(all))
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
		skillDeps[f.Skill.Name] = mergeDepNames(skillDeps[f.Skill.Name], deps)
	}

	plan := cliRemovePlan{
		Name:       rec.Name,
		Hash:       rec.Hash,
		Source:     rec.Source,
		Dependents: skills.Dependents(rec.Name, skillDeps),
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
			plan.Kept = append(plan.Kept, cliRemoveCopy{Path: ownedPath, Real: real, Reason: sanitizeLine(err.Error())})
		case st == skills.Same:
			plan.Removable = append(plan.Removable, cliRemoveCopy{Path: ownedPath, Real: real})
		case st == skills.Changed:
			plan.Kept = append(plan.Kept, cliRemoveCopy{Path: ownedPath, Real: real, Reason: "modified locally"})
		case st == skills.Link:
			plan.Kept = append(plan.Kept, cliRemoveCopy{Path: ownedPath, Real: real, Reason: "symbolic link"})
		}
	}

	seenUnowned := make(map[string]bool)
	for _, a := range all {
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
			plan.Kept = append(plan.Kept, cliRemoveCopy{Path: candidate, Real: real, Reason: "not owned by Skillparcel"})
		}
	}
	return plan
}

func printRemovePreview(out io.Writer, home string, plan cliRemovePlan) {
	fmt.Fprintln(out, plan.Name)
	if plan.Source != "" {
		fmt.Fprintf(out, "  Source: %s\n", sanitizeLine(shortPath(home, plan.Source)))
	}
	if len(plan.Dependents) > 0 {
		fmt.Fprintf(out, "  Warning: required by installed %s: %s (%s will not be removed).\n", pluralize(len(plan.Dependents), "skill", "skills"), sanitizeLine(strings.Join(plan.Dependents, ", ")), pluralize(len(plan.Dependents), "it", "they"))
	}
	for _, c := range plan.Removable {
		fmt.Fprintf(out, "  Remove: %s\n", sanitizeLine(shortPath(home, c.Path)))
	}
	for _, c := range plan.Kept {
		fmt.Fprintf(out, "  Left untouched: %s (%s)\n", sanitizeLine(shortPath(home, c.Path)), sanitizeLine(c.Reason))
	}
	if len(plan.Removable) == 0 && len(plan.Kept) == 0 {
		fmt.Fprintln(out, "  No managed copies remain on disk.")
	}
}

func executeRemove(stdout, stderr io.Writer, statePath string, all []agents.Agent, plan cliRemovePlan) int {
	fresh, err := store.LoadState(statePath)
	if err != nil {
		fmt.Fprintf(stderr, "skillparcel: cannot read saved skills: %v\n", err)
		return 1
	}
	recIdx := slices.IndexFunc(fresh.Skills, func(r store.SkillRecord) bool {
		return r.Name == plan.Name && r.Hash == plan.Hash
	})
	if recIdx < 0 {
		fmt.Fprintf(stderr, "skillparcel: %q is no longer tracked in state.json.\n", plan.Name)
		return 1
	}

	if err := off.Check(statePath, plan.Name); err != nil {
		fmt.Fprintf(stderr, "skillparcel: %s\n", sanitizeLine(err.Error()))
		return 1
	}

	// rec shares maps with fresh, so the old state needs its own copy.
	before := history.Clone(fresh)
	tx := history.Begin(statePath, "Remove "+plan.Name)
	rec := fresh.Skills[recIdx]
	removedCount := 0
	missingPruned := 0
	keptCount := 0
	var errs []string
	var removedOrPruned []string
	remainingOwned := make([]string, 0, len(rec.Owned))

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
				} else if berr := tx.Backup(entry.Path, rec.Hash); berr != nil {
					errs = append(errs, sanitizeLine(berr.Error()))
				} else if rerr := skills.Remove(entry.Path, rec.Hash, entry.Real); rerr != nil {
					errs = append(errs, sanitizeLine(rerr.Error()))
				} else {
					tx.Removed(entry.Path, rec.Hash)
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
		if slices.Contains(plan.Missing, ownedPath) {
			missingPruned++
			removedOrPruned = append(removedOrPruned, ownedPath)
			continue
		}
		remainingOwned = append(remainingOwned, ownedPath)
		keptCount++
	}

	agentHasPath := func(agentID string, paths []string) bool {
		var a *agents.Agent
		for i := range all {
			if all[i].Command == agentID {
				a = &all[i]
				break
			}
		}
		if res, ok := rec.Results[agentID]; ok && res.Path != "" {
			resReal := agents.ResolvePath(res.Path)
			for _, p := range paths {
				if p == res.Path || agents.ResolvePath(p) == resReal {
					return true
				}
			}
		}
		if a != nil {
			for _, p := range paths {
				if agents.Reads(*a, filepath.Dir(p)) {
					return true
				}
			}
		}
		return false
	}

	stateChanged := removedCount > 0 || missingPruned > 0 || len(remainingOwned) == 0
	if stateChanged {
		if len(remainingOwned) == 0 {
			fresh.Skills = slices.Delete(fresh.Skills, recIdx, recIdx+1)
		} else {
			rec.Owned = remainingOwned
			nextAgents := make([]string, 0, len(rec.Agents))
			for _, agentID := range rec.Agents {
				if agentHasPath(agentID, removedOrPruned) && !agentHasPath(agentID, remainingOwned) {
					delete(rec.Results, agentID)
					continue
				}
				nextAgents = append(nextAgents, agentID)
			}
			rec.Agents = nextAgents
			for agentID, res := range rec.Results {
				if agentHasPath(agentID, removedOrPruned) && !agentHasPath(agentID, remainingOwned) {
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

		if err := store.SaveState(statePath, fresh); err != nil {
			commitHistory(stderr, tx, before, before)
			fmt.Fprintf(stderr, "skillparcel: removed files, but cannot save state: %v\n", err)
			return 1
		}
		commitHistory(stderr, tx, before, fresh)
	} else {
		commitHistory(stderr, tx, before, before)
	}

	unownedKept := 0
	for _, k := range plan.Kept {
		if k.Reason == "not owned by Skillparcel" {
			unownedKept++
		}
	}
	totalKept := keptCount + unownedKept

	switch {
	case len(errs) > 0:
		fmt.Fprintf(stderr, "skillparcel: removed %d, kept %d (%s).\n", removedCount, totalKept, strings.Join(errs, "; "))
		return 1
	case removedCount == 0 && totalKept > 0:
		fmt.Fprintf(stdout, "No unchanged copies removed. %d kept untouched.\n", totalKept)
	case totalKept > 0:
		fmt.Fprintf(stdout, "Removed %d %s of %s. %d kept untouched.\n", removedCount, pluralize(removedCount, "copy", "copies"), plan.Name, totalKept)
	default:
		fmt.Fprintf(stdout, "Removed %s.\n", plan.Name)
	}
	return 0
}

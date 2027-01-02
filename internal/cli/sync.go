package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"

	"github.com/zaki2993/skillparcel/internal/agents"
	"github.com/zaki2993/skillparcel/internal/history"
	"github.com/zaki2993/skillparcel/internal/off"
	"github.com/zaki2993/skillparcel/internal/skills"
	"github.com/zaki2993/skillparcel/internal/store"
)

const syncHelpText = `Usage:
  skillparcel sync [flags]

Repair missing copies of managed skills for the agents assigned to each skill
(or your configured agents if none are recorded), using a valid local approved
copy (cache or existing agent folder).

Flags:
  -y, --yes    Confirm and repair without prompting.
  -h, --help   Show this help.
`

type cliRepairPlan struct {
	Record  store.SkillRecord
	Skill   *skills.Skill
	Targets []cliPreviewTarget
}

func runSync(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("sync", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	yes := fs.Bool("yes", false, "")
	fs.BoolVar(yes, "y", false, "")

	pos, err := parseInterspersed(fs, args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(stdout, syncHelpText)
			return 0
		}
		return usageError(stderr, err.Error())
	}
	if len(pos) > 0 {
		return usageError(stderr, fmt.Sprintf("sync takes no arguments, got %q", pos[0]))
	}

	home, _, all, cfg, _, code := loadAgentsConfig(stderr)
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
	cacheDir, _ := store.CacheDir()

	ix, err := off.Load(statePath)
	if err != nil {
		fmt.Fprintf(stderr, "skillparcel: %s\n", sanitizeLine(err.Error()))
		return 1
	}
	state.Skills = slices.DeleteFunc(state.Skills, func(r store.SkillRecord) bool {
		if !ix.Has(r.Name) {
			return false
		}
		fmt.Fprintf(stdout, "%s is off. Sync skips it.\n", sanitizeLine(r.Name))
		return true
	})

	plans, unavailable := buildSyncPlans(state, cfg, all, cacheDir)
	if len(plans) == 0 && len(unavailable) == 0 {
		fmt.Fprintln(stdout, "All managed skills are already in sync.")
		return 0
	}

	printSyncPreview(stdout, home, plans, unavailable)
	if !*yes && !interactiveFn() {
		if len(plans) > 0 {
			fmt.Fprintln(stdout, "Re-run with --yes to sync without a prompt.")
		}
		return 0
	}
	if len(plans) == 0 {
		return 1
	}

	if !*yes {
		if !promptYesNo(stdin, stdout, "Repair missing copies? [Y/n]: ", true) {
			fmt.Fprintln(stdout, "Sync canceled.")
			return 0
		}
	}

	return executeSync(stdout, stderr, home, statePath, cacheDir, plans, len(unavailable))
}

func buildSyncPlans(state store.State, cfg store.Config, all []agents.Agent, cacheDir string) (plans []cliRepairPlan, unavailable []string) {
	records := slices.Clone(state.Skills)
	slices.SortStableFunc(records, func(a, b store.SkillRecord) int {
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})

	for _, rec := range records {
		if strings.TrimSpace(rec.Name) == "" {
			continue
		}
		var missingAgents []agents.Agent
		for _, a := range all {
			selected := slices.Contains(cfg.Agents, a.Command)
			assigned := slices.Contains(rec.Agents, a.Command)
			if len(rec.Agents) > 0 {
				if !assigned {
					continue
				}
			} else if !selected {
				continue
			}
			dest := resolveManagedAgentPath(a, all, rec)
			if st, _ := skills.Compare(dest, rec.Hash); st == skills.Missing {
				missingAgents = append(missingAgents, a)
			}
		}
		if len(missingAgents) == 0 {
			continue
		}

		approved := findApprovedLocalCopy(cacheDir, all, rec)
		if approved == nil {
			unavailable = append(unavailable, rec.Name)
			continue
		}
		targets := skills.Targets(missingAgents, all, skillExistsFunc(approved.Name))
		previewTargets := make([]cliPreviewTarget, 0, len(targets))
		for _, t := range targets {
			st, reason := skills.Check(approved, t.Folder)
			previewTargets = append(previewTargets, cliPreviewTarget{
				Folder: t.Folder,
				Dest:   filepath.Join(t.Folder, approved.Name),
				Agents: t.Agents,
				Others: t.Others,
				Status: st,
				Reason: reason,
			})
		}
		plans = append(plans, cliRepairPlan{
			Record:  rec,
			Skill:   approved,
			Targets: previewTargets,
		})
	}
	return plans, unavailable
}

func printSyncPreview(out io.Writer, home string, plans []cliRepairPlan, unavailable []string) {
	for i, p := range plans {
		if i > 0 {
			fmt.Fprintln(out)
		}
		fmt.Fprintln(out, p.Record.Name)
		printPreviewTargets(out, home, p.Targets)
	}
	for _, name := range unavailable {
		fmt.Fprintf(out, "No local approved copy of %s found. Reinstall it with 'skillparcel add'.\n", name)
	}
}

func executeSync(stdout, stderr io.Writer, home, statePath, cacheDir string, plans []cliRepairPlan, unavailableCount int) int {
	fresh, err := store.LoadState(statePath)
	if err != nil {
		fmt.Fprintf(stderr, "skillparcel: cannot read saved skills: %v\n", err)
		return 1
	}

	before := history.Clone(fresh)
	tx := history.Begin(statePath, "Repair")
	var repaired, planned []string
	repairedTotal := 0
	presentTotal := 0
	blockedTotal := 0
	stateChanged := false
	repairedAgentsMap := make(map[string]bool)
	var repairedAgents []agents.Agent
	var proofs []string

	for _, plan := range plans {
		rec := plan.Record
		approved := plan.Skill
		planned = append(planned, rec.Name)
		recIdx := slices.IndexFunc(fresh.Skills, func(r store.SkillRecord) bool {
			return r.Name == rec.Name
		})
		if recIdx < 0 {
			blockedTotal++
			proofs = append(proofs, fmt.Sprintf("%s: no longer tracked in state.json", rec.Name))
			continue
		}
		updated := fresh.Skills[recIdx]
		if updated.Hash != rec.Hash {
			blockedTotal++
			proofs = append(proofs, fmt.Sprintf("%s: changed in state.json; re-run sync", rec.Name))
			continue
		}
		if err := off.Check(statePath, rec.Name); err != nil {
			blockedTotal++
			proofs = append(proofs, sanitizeLine(err.Error()))
			continue
		}
		if updated.Results == nil {
			updated.Results = make(map[string]store.Result)
		}

		skillRepaired := 0
		for _, t := range plan.Targets {
			dest := filepath.Join(t.Folder, approved.Name)
			st, reason := skills.Check(approved, t.Folder)
			switch st {
			case skills.New:
				if err := skills.Install(approved, t.Folder); err != nil {
					blockedTotal++
					for _, a := range t.Agents {
						updated.Results[a.Command] = store.Result{Path: dest, Installed: false, Reason: err.Error()}
						proofs = append(proofs, fmt.Sprintf("%s ✗ %s (%s)", a.Name, shortPath(home, dest), sanitizeLine(err.Error())))
					}
					continue
				}
				tx.Created(dest, approved.Hash)
				skillRepaired++
				repairedTotal++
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
					proofs = append(proofs, fmt.Sprintf("%s ✓ %s", a.Name, shortPath(home, dest)))
					if !repairedAgentsMap[a.Command] {
						repairedAgentsMap[a.Command] = true
						repairedAgents = append(repairedAgents, a)
					}
				}
			case skills.Present:
				presentTotal++
				for _, a := range t.Agents {
					updated.Results[a.Command] = store.Result{Path: dest, Installed: true}
					if !slices.Contains(updated.Agents, a.Command) {
						updated.Agents = append(updated.Agents, a.Command)
					}
					proofs = append(proofs, fmt.Sprintf("%s ✓ %s (already installed)", a.Name, shortPath(home, dest)))
				}
			default:
				blockedTotal++
				for _, a := range t.Agents {
					updated.Results[a.Command] = store.Result{Path: dest, Installed: false, Reason: reason}
					proofs = append(proofs, fmt.Sprintf("%s ✗ %s (%s)", a.Name, shortPath(home, dest), sanitizeLine(reason)))
				}
			}
		}

		if skillRepaired > 0 {
			repaired = append(repaired, rec.Name)
			cacheApprovedCopy(cacheDir, approved)
		}
		fresh.Skills[recIdx] = updated
		stateChanged = true
	}

	tx.SetTitle(history.Title("Repair", repaired, planned))
	if stateChanged {
		if err := store.SaveState(statePath, fresh); err != nil {
			commitHistory(stderr, tx, before, before)
			fmt.Fprintf(stderr, "skillparcel: repaired files, but cannot save state: %v\n", err)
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
	if hints := collectReloadHints(repairedAgents); hints != "" {
		fmt.Fprintln(stdout, hints)
	}
	if repairedTotal == 0 && presentTotal == 0 && (blockedTotal > 0 || unavailableCount > 0) {
		return 1
	}
	return 0
}

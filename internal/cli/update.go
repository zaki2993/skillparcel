package cli

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/zaki2993/skillparcel/internal/agents"
	"github.com/zaki2993/skillparcel/internal/history"
	"github.com/zaki2993/skillparcel/internal/off"
	"github.com/zaki2993/skillparcel/internal/skills"
	"github.com/zaki2993/skillparcel/internal/store"
	"github.com/zaki2993/skillparcel/internal/update"
)

const updateHelpText = `Usage:
  skillparcel update [flags] [name]

Check managed skills against their GitHub or local sources, preview file
changes and new safety alerts, and replace only unchanged managed copies.

Flags:
  --all            Check all managed skills (default when no name is given).
  --check          Check for updates without modifying any files.
  --diff           Print unified line diffs for updated skills.
  -y, --yes        Confirm and apply updates without prompting.
  -h, --help       Show this help.
`

const updateTimeout = 2 * time.Minute

func runUpdate(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("update", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	allFlag := fs.Bool("all", false, "")
	checkOnly := fs.Bool("check", false, "")
	showDiff := fs.Bool("diff", false, "")
	yes := fs.Bool("yes", false, "")
	fs.BoolVar(yes, "y", false, "")

	pos, err := parseInterspersed(fs, args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(stdout, updateHelpText)
			return 0
		}
		return usageError(stderr, err.Error())
	}
	if len(pos) > 1 {
		return usageError(stderr, "update takes at most 1 skill name")
	}
	var targetName string
	if len(pos) == 1 {
		targetName = strings.TrimSpace(pos[0])
		if targetName == "" {
			return usageError(stderr, "skill name cannot be empty")
		}
		if *allFlag {
			return usageError(stderr, "cannot combine --all with a skill name")
		}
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

	ix, err := off.Load(statePath)
	if err != nil {
		fmt.Fprintf(stderr, "skillparcel: %s\n", sanitizeLine(err.Error()))
		return 1
	}
	selected := configuredAgents(all, cfg.Agents)
	var records []store.SkillRecord
	if targetName != "" && ix.Has(targetName) {
		fmt.Fprintf(stderr, "skillparcel: %s\n", sanitizeLine(off.Message(ix.Find(targetName).Name)))
		return 1
	}
	if targetName != "" {
		idx := slices.IndexFunc(state.Skills, func(r store.SkillRecord) bool {
			return strings.EqualFold(r.Name, targetName)
		})
		if idx < 0 {
			// Check if it exists as a personal skill so we give a clear message.
			found := skills.Scan(uniqueAgentFolders(all))
			if slices.ContainsFunc(found, func(f skills.Found) bool {
				return f.Skill != nil && strings.EqualFold(f.Skill.Name, targetName)
			}) {
				fmt.Fprintf(stderr, "skillparcel: %s is a personal skill with no tracked source.\n", sanitizeLine(targetName))
				return 1
			}
			fmt.Fprintf(stderr, "skillparcel: no managed skill named %q found.\n", sanitizeLine(targetName))
			return 1
		}
		records = []store.SkillRecord{state.Skills[idx]}
	} else {
		if len(state.Skills) == 0 {
			fmt.Fprintln(stdout, "No managed skills installed yet.")
			return 0
		}
		for _, r := range state.Skills {
			if ix.Has(r.Name) {
				fmt.Fprintf(stdout, "%s is off. Update skips it.\n", sanitizeLine(r.Name))
				continue
			}
			records = append(records, r)
		}
	}

	cacheDir, _ := store.CacheDir()
	ctx, cancel := context.WithTimeout(context.Background(), updateTimeout)
	defer cancel()

	plans := update.CheckAll(ctx, records, all, selected, cacheDir, home)

	var actionable []update.Plan
	var noChanges []update.Plan
	hadErr := false

	for _, p := range plans {
		switch p.Status {
		case update.StatusUpToDate:
			fmt.Fprintf(stdout, "✓ %s: up to date\n", sanitizeLine(p.Record.Name))
		case update.StatusNoSkillChanges:
			fmt.Fprintf(stdout, "✓ %s: no skill changes (%s → %s)\n", sanitizeLine(p.Record.Name), sanitizeLine(shortSHA(p.OldRevision)), sanitizeLine(shortSHA(p.NewRevision)))
			noChanges = append(noChanges, p)
		case update.StatusUnsupported, update.StatusError:
			hadErr = true
			msg := "cannot check for updates"
			if p.Err != nil {
				msg = sanitizeLine(p.Err.Error())
			}
			fmt.Fprintf(stderr, "✗ %s: %s\n", sanitizeLine(p.Record.Name), msg)
		case update.StatusUpdateAvailable:
			actionable = append(actionable, p)
			printUpdatePlan(stdout, home, p, *showDiff)
		}
	}

	if *checkOnly {
		if hadErr {
			return 1
		}
		return 0
	}

	if len(actionable) == 0 {
		// Refresh no-change revisions only when writing is allowed (interactive or --yes).
		if len(noChanges) > 0 && (*yes || interactiveFn()) {
			fresh, err := store.LoadState(statePath)
			if err != nil {
				fmt.Fprintf(stderr, "skillparcel: cannot read saved skills: %v\n", err)
				hadErr = true
			} else {
				changed := false
				for _, p := range noChanges {
					if off.Check(statePath, p.Record.Name) != nil {
						continue
					}
					res := update.Apply(p, &fresh, cacheDir, nil)
					if res.Failed > 0 {
						hadErr = true
						if len(res.Details) > 0 {
							fmt.Fprintf(stderr, "✗ %s: %s\n", sanitizeLine(p.Record.Name), sanitizeLine(res.Details[0]))
						}
					}
					if res.StateChanged {
						changed = true
					}
				}
				if changed {
					if err := store.SaveState(statePath, fresh); err != nil {
						fmt.Fprintf(stderr, "skillparcel: cannot save state: %v\n", err)
						hadErr = true
					}
				}
			}
		}
		if hadErr {
			return 1
		}
		return 0
	}

	if !*yes && !interactiveFn() {
		fmt.Fprintln(stdout, "\nRe-run with --yes to apply updates without a prompt.")
		if hadErr {
			return 1
		}
		return 0
	}

	var approved []update.Plan
	if *yes {
		approved = actionable
	} else {
		reader := bufio.NewReader(stdin)
		for _, p := range actionable {
			if len(actionable) > 1 {
				fmt.Fprintf(stdout, "\n%s:\n", sanitizeLine(p.Record.Name))
			}
			if promptUpdateConfirm(reader, stdout, p) {
				approved = append(approved, p)
			} else {
				fmt.Fprintf(stdout, "Skipped %s.\n", sanitizeLine(p.Record.Name))
			}
		}
	}

	if len(approved) == 0 {
		fmt.Fprintln(stdout, "Update canceled.")
		if hadErr {
			return 1
		}
		return 0
	}

	fresh, err := store.LoadState(statePath)
	if err != nil {
		fmt.Fprintf(stderr, "skillparcel: cannot read saved skills: %v\n", err)
		return 1
	}

	before := history.Clone(fresh)
	tx := history.Begin(statePath, "Update")
	var updated []string
	stateChanged := false
	totalUpdated := 0
	totalFailed := 0
	var reloadAgents []agents.Agent
	agentSeen := make(map[string]bool)

	for _, p := range noChanges {
		if off.Check(statePath, p.Record.Name) != nil {
			continue
		}
		res := update.Apply(p, &fresh, cacheDir, tx)
		if res.Failed > 0 {
			hadErr = true
			if len(res.Details) > 0 {
				fmt.Fprintf(stderr, "✗ %s: %s\n", sanitizeLine(p.Record.Name), sanitizeLine(res.Details[0]))
			}
		}
		if res.StateChanged {
			stateChanged = true
		}
	}
	for _, p := range approved {
		if err := off.Check(statePath, p.Record.Name); err != nil {
			hadErr = true
			fmt.Fprintf(stderr, "skillparcel: %s\n", sanitizeLine(err.Error()))
			continue
		}
		res := update.Apply(p, &fresh, cacheDir, tx)
		if res.Updated > 0 {
			updated = append(updated, p.Record.Name)
		}
		if res.StateChanged {
			stateChanged = true
		}
		totalUpdated += res.Updated
		totalFailed += res.Failed
		for _, a := range res.UpdatedAgents {
			if !agentSeen[a.Command] {
				agentSeen[a.Command] = true
				reloadAgents = append(reloadAgents, a)
			}
		}
		if res.Updated > 0 {
			fmt.Fprintf(stdout, "✓ Updated %s (%d %s", sanitizeLine(p.Record.Name), res.Updated, pluralize(res.Updated, "copy", "copies"))
			if res.Skipped > 0 {
				fmt.Fprintf(stdout, ", %d skipped", res.Skipped)
			}
			if res.Failed > 0 {
				fmt.Fprintf(stdout, ", %d failed — state not updated", res.Failed)
			}
			fmt.Fprintln(stdout, ")")
		} else if res.Failed > 0 {
			fmt.Fprintf(stdout, "✗ %s: %d failed — state not updated\n", sanitizeLine(p.Record.Name), res.Failed)
		} else {
			fmt.Fprintf(stdout, "· %s: no unchanged copies to update (%d skipped)\n", sanitizeLine(p.Record.Name), res.Skipped)
		}
		for _, d := range res.Details {
			fmt.Fprintf(stdout, "  %s\n", sanitizeLine(d))
		}
	}

	tx.SetTitle(history.Title("Update", updated, planNames(approved)))
	if stateChanged {
		if err := store.SaveState(statePath, fresh); err != nil {
			commitHistory(stderr, tx, before, before)
			fmt.Fprintf(stderr, "skillparcel: updated files, but cannot save state: %v\n", err)
			return 1
		}
	}
	commitHistory(stderr, tx, before, fresh)
	if hints := collectReloadHints(reloadAgents); hints != "" && totalUpdated > 0 {
		fmt.Fprintln(stdout, hints)
	}
	if hadErr || totalFailed > 0 {
		return 1
	}
	return 0
}

func printUpdatePlan(out io.Writer, home string, p update.Plan, showDiff bool) {
	fmt.Fprintf(out, "\n↑ %s", sanitizeLine(p.Record.Name))
	if p.SourceKind == "github" && p.OldRevision != "" && p.NewRevision != "" {
		fmt.Fprintf(out, "  (%s → %s)", sanitizeLine(shortSHA(p.OldRevision)), sanitizeLine(shortSHA(p.NewRevision)))
	} else {
		fmt.Fprintf(out, "  (%s)", sanitizeLine(shortPath(home, p.Record.Source)))
	}
	fmt.Fprintln(out)

	var counts []string
	if p.Diff.Added > 0 {
		counts = append(counts, fmt.Sprintf("+%d added", p.Diff.Added))
	}
	if p.Diff.Modified > 0 {
		counts = append(counts, fmt.Sprintf("~%d modified", p.Diff.Modified))
	}
	if p.Diff.Removed > 0 {
		counts = append(counts, fmt.Sprintf("-%d removed", p.Diff.Removed))
	}
	if p.Diff.ExecChanged > 0 {
		counts = append(counts, fmt.Sprintf("%d mode changed", p.Diff.ExecChanged))
	}
	if len(counts) > 0 {
		fmt.Fprintf(out, "  Changes: %s\n", strings.Join(counts, ", "))
	}
	if p.OldSkill == nil {
		fmt.Fprintln(out, "  Note: previous approved copy unavailable; showing all files as added.")
	}

	if len(p.Diff.NewScripts) > 0 {
		fmt.Fprintf(out, "  New scripts: %s (never run)\n", formatShortPathList(p.Diff.NewScripts, 4))
	}
	shownRisks := min(len(p.Diff.NewRisks), maxCLIRiskLines)
	for _, f := range p.Diff.NewRisks[:shownRisks] {
		loc := sanitizeLine(f.Path)
		if f.Line > 0 {
			loc = fmt.Sprintf("%s:%d", loc, f.Line)
		}
		fmt.Fprintf(out, "  Alert [%s]  %s  %s\n", f.Severity, loc, sanitizeLine(f.Message))
	}
	if extra := len(p.Diff.NewRisks) - shownRisks; extra > 0 {
		fmt.Fprintf(out, "    +%d more new safety %s\n", extra, pluralize(extra, "alert", "alerts"))
	}
	if len(p.NewMissingDeps) > 0 {
		cleanDeps := make([]string, len(p.NewMissingDeps))
		for i, d := range p.NewMissingDeps {
			cleanDeps[i] = sanitizeLine(d)
		}
		fmt.Fprintf(out, "  New missing dependencies: %s\n", strings.Join(cleanDeps, ", "))
	}

	for _, t := range p.Targets {
		pathStr := sanitizeLine(shortPath(home, t.Path))
		if t.Action == update.ActionUpdate {
			ag := sanitizeLine(joinAgentNames(t.Agents))
			if ag != "" {
				fmt.Fprintf(out, "  update   %s  (%s)\n", pathStr, ag)
			} else {
				fmt.Fprintf(out, "  update   %s\n", pathStr)
			}
		} else {
			fmt.Fprintf(out, "  skipped  %s  (%s)\n", pathStr, sanitizeLine(t.Reason))
		}
	}

	if showDiff {
		printUpdateDiff(out, p.Diff)
	}
}

func printUpdateDiff(out io.Writer, d skills.DiffSummary) {
	for _, fd := range d.Files {
		fmt.Fprintf(out, "  --- %s (%s)\n", sanitizeLine(fd.Path), fd.Kind)
		if fd.OldExec != fd.NewExec {
			fmt.Fprintf(out, "    mode: exec %t → %t\n", fd.OldExec, fd.NewExec)
		}
		switch {
		case fd.Kind == skills.FileExecChanged:
		case fd.Binary:
			fmt.Fprintf(out, "    binary file (%d → %d bytes)\n", fd.OldSize, fd.NewSize)
		case fd.Truncated:
			fmt.Fprintln(out, "    diff too large for inline display")
		case len(fd.Hunks) == 0 && fd.Kind == skills.FileModified:
			fmt.Fprintln(out, "    no line-level changes (encoding or line endings)")
		case len(fd.Hunks) == 0:
			fmt.Fprintln(out, "    empty file")
		default:
			for _, h := range fd.Hunks {
				fmt.Fprintf(out, "    @@ -%d,%d +%d,%d @@\n", h.OldStart, h.OldCount, h.NewStart, h.NewCount)
				for _, l := range h.Lines {
					prefix := " "
					if l.Kind == skills.DiffAdded {
						prefix = "+"
					} else if l.Kind == skills.DiffRemoved {
						prefix = "-"
					}
					fmt.Fprintf(out, "    %s%s\n", prefix, sanitizeDiffLine(l.Text))
				}
			}
		}
	}
}

const maxCLIDiffLineRunes = 512

func sanitizeDiffLine(line string) string {
	var b strings.Builder
	b.Grow(min(len(line), maxCLIDiffLineRunes))
	runes := 0
	for i := 0; i < len(line); {
		if runes >= maxCLIDiffLineRunes {
			b.WriteString("… (truncated)")
			break
		}
		c := line[i]
		if c == 0x1b {
			b.WriteString("‹ESC›")
			runes += 5
			i = skipCLIEscape(line, i)
			continue
		}
		if c == '\r' {
			b.WriteString("‹CR›")
			runes += 4
			i++
			continue
		}
		if c == '\t' {
			b.WriteString("    ")
			runes += 4
			i++
			continue
		}
		if c < 0x20 || c == 0x7f {
			fmt.Fprintf(&b, "‹0x%02X›", c)
			runes += 6
			i++
			continue
		}
		r, size := utf8.DecodeRuneInString(line[i:])
		if r == utf8.RuneError && size == 1 {
			fmt.Fprintf(&b, "‹0x%02X›", c)
			runes += 6
			i++
			continue
		}
		switch {
		case r >= 0x80 && r <= 0x9f:
			fmt.Fprintf(&b, "‹0x%02X›", r)
			runes += 6
		case skills.IsHiddenUnicode(r):
			fmt.Fprintf(&b, "<U+%04X>", r)
			runes += 8
		default:
			b.WriteRune(r)
			runes++
		}
		i += size
	}
	return b.String()
}

func promptUpdateConfirm(reader *bufio.Reader, out io.Writer, p update.Plan) bool {
	defaultYes := !p.Diff.HasHighNewRisk() && p.UpdatableCount() > 0
	prompt := "Update? [Y]es / [d]iff / [n]o: "
	if !defaultYes {
		prompt = "Update? [y]es / [d]iff / [N]o: "
	}
	for attempt := 0; attempt < 5; attempt++ {
		fmt.Fprint(out, prompt)
		line, err := reader.ReadString('\n')
		if err != nil && line == "" {
			fmt.Fprintln(out)
			return false
		}
		switch strings.ToLower(strings.TrimSpace(line)) {
		case "":
			return defaultYes
		case "y", "yes":
			return true
		case "n", "no":
			return false
		case "d", "diff":
			printUpdateDiff(out, p.Diff)
			continue
		default:
			fmt.Fprintln(out, "Type y, d, or n.")
		}
	}
	return false
}

func planNames(plans []update.Plan) []string {
	names := make([]string, len(plans))
	for i, p := range plans {
		names[i] = p.Record.Name
	}
	return names
}

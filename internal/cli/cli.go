// Package cli routes commands and renders non-interactive summaries.
package cli

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/charmbracelet/x/term"
	"github.com/zaki2993/skillparcel/internal/agents"
	"github.com/zaki2993/skillparcel/internal/catalog"
	"github.com/zaki2993/skillparcel/internal/health"
	"github.com/zaki2993/skillparcel/internal/off"
	"github.com/zaki2993/skillparcel/internal/skills"
	"github.com/zaki2993/skillparcel/internal/store"
	"github.com/zaki2993/skillparcel/internal/tui"
)

// Version is the release version. Release builds set it with
// -ldflags "-X github.com/zaki2993/skillparcel/internal/cli.Version=v1.2.3".
var Version = "dev"

// Package-level IO and interactivity seams for tests.
var (
	stdin         io.Reader = os.Stdin
	interactiveFn           = isInteractive
)

const helpText = `Skillparcel installs agent skills across your AI coding agents.

Usage:
  skillparcel            Open the full-screen interface.
  skillparcel <command>
  skillparcel [flags]

Commands:
  agents           Show detected agents and their skills folders.
  list             Show managed and personal skills with agent status.
  suggest          Show skills for the folder that you are in.
  add <source>     Install a skill from owner/repo, GitHub URL, or local folder.
  remove <name>    Remove unchanged managed copies of a skill.
  sync             Repair missing copies of managed skills.
  update [name]    Check for updates, preview diffs, and update unchanged copies.
  undo             Undo the last change to your skills.
  doctor           Show what your agents see, and what to fix.
  off <name>...    Turn skills off. Nothing is deleted.
  on <name>...     Turn skills on again. Use --all for every off skill.
  use <parcel>     Turn one group of skills on and the other groups off.
  parcel           List, save, or delete groups of skills.
  pack <parcel>    Write a file that names the skills of a parcel.
  open <file>      Install the skills of a parcel file.

Flags:
  -h, --help       Show this help.
  --version        Print the version.
`

const agentsHelpText = `Usage:
  skillparcel agents

Open the interactive Agents tab in a terminal, or print a read-only summary
of detected coding agents, their skills folders, and saved choices when run
without a terminal.

  ✓ installed   ✗ not installed   ? may be installed, see the note
`

const listHelpText = `Usage:
  skillparcel list

Show managed skills from state.json and personal skills found in agent folders,
with live per-agent disk status.
This command only reads disk state and creates no files.
`

// Run executes the command in args and returns the process exit code.
func Run(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("skillparcel", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	version := fs.Bool("version", false, "")

	if err := fs.Parse(args); err != nil {
		// flag returns ErrHelp for -h, -help, and --help because none is defined.
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(stdout, helpText)
			return 0
		}
		return usageError(stderr, err.Error())
	}
	if *version {
		fmt.Fprintf(stdout, "skillparcel %s\n", Version)
		return 0
	}

	if fs.NArg() > 0 {
		switch cmd := fs.Arg(0); cmd {
		case "agents":
			return runAgents(fs.Args()[1:], stdout, stderr)
		case "list":
			return runList(fs.Args()[1:], stdout, stderr)
		case "suggest":
			return runSuggest(fs.Args()[1:], stdout, stderr)
		case "add":
			return runAdd(fs.Args()[1:], stdout, stderr)
		case "remove":
			return runRemove(fs.Args()[1:], stdout, stderr)
		case "sync":
			return runSync(fs.Args()[1:], stdout, stderr)
		case "update":
			return runUpdate(fs.Args()[1:], stdout, stderr)
		case "undo":
			return runUndo(fs.Args()[1:], stdout, stderr)
		case "off":
			return runOff(fs.Args()[1:], stdout, stderr)
		case "on":
			return runOn(fs.Args()[1:], stdout, stderr)
		case "use":
			return runUse(fs.Args()[1:], stdout, stderr)
		case "parcel":
			return runParcel(fs.Args()[1:], stdout, stderr)
		case "pack":
			return runPack(fs.Args()[1:], stdout, stderr)
		case "open":
			return runOpen(fs.Args()[1:], stdout, stderr)
		case "doctor":
			return runDoctor(fs.Args()[1:], stdout, stderr)
		default:
			return usageError(stderr, fmt.Sprintf("unknown command %q", cmd))
		}
	}

	if !interactiveFn() {
		fmt.Fprint(stdout, helpText)
		return 0
	}
	return runTUI(stderr, tui.TabDiscover)
}

func runTUI(stderr io.Writer, initialTab tui.Tab) int {
	home, cfgPath, all, cfg, found, code := loadAgentsConfig(stderr)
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

	var catPtr *catalog.Catalog
	if cat, err := catalog.Load(); err == nil {
		catPtr = &cat
	}
	cacheDir, _ := store.CacheDir()

	projectDir, _ := os.Getwd() // Without it there are no suggestions.
	detections := agents.Detect(all, exec.LookPath)
	claudeDir, codexDir := health.LogDirs(home)
	if err := tui.Run(tui.Options{
		Home:           home,
		ConfigPath:     cfgPath,
		StatePath:      statePath,
		CacheDir:       cacheDir,
		ProjectDir:     projectDir,
		ClaudeDir:      claudeDir,
		CodexDir:       codexDir,
		Config:         cfg,
		ConfigFound:    found,
		State:          state,
		AllAgents:      all,
		Detections:     detections,
		LookPath:       exec.LookPath,
		ActiveAgents:   agentNames(all, cfg.Agents),
		InitialTab:     initialTab,
		Catalog:        catPtr,
		SearchDebounce: tui.DefaultSearchDebounce,
	}); err != nil {
		fmt.Fprintf(stderr, "skillparcel: cannot run the interface: %v\n", err)
		return 1
	}
	return 0
}

func runAgents(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("agents", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(stdout, agentsHelpText)
			return 0
		}
		return usageError(stderr, err.Error())
	}
	if fs.NArg() > 0 {
		return usageError(stderr, fmt.Sprintf("agents takes no arguments, got %q", fs.Arg(0)))
	}

	if interactiveFn() {
		return runTUI(stderr, tui.TabAgents)
	}

	home, _, all, cfg, _, code := loadAgentsConfig(stderr)
	if code != 0 {
		return code
	}

	detections := agents.Detect(all, exec.LookPath)
	var buf bytes.Buffer
	tw := tabwriter.NewWriter(&buf, 0, 0, 2, ' ', 0)
	for _, d := range detections {
		fmt.Fprintln(tw, agentLine(home, d, all))
	}
	tw.Flush()
	for _, line := range strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n") {
		fmt.Fprintln(stdout, strings.TrimRight(line, " "))
	}

	if names := agentNames(all, cfg.Agents); len(names) > 0 {
		fmt.Fprintf(stdout, "\nYour agents: %s\n", strings.Join(names, ", "))
	} else {
		fmt.Fprintln(stdout, "\nYour agents: none yet.")
	}
	return 0
}

func runList(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("list", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(stdout, listHelpText)
			return 0
		}
		return usageError(stderr, err.Error())
	}
	if fs.NArg() > 0 {
		return usageError(stderr, fmt.Sprintf("list takes no arguments, got %q", fs.Arg(0)))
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
	found := skills.Scan(uniqueAgentFolders(all))
	activeAgents := configuredAgents(all, cfg.Agents)
	if len(activeAgents) == 0 {
		activeAgents = all
	}
	presentDeps := skills.PresentSkillPaths(activeAgents, found)
	activeSiblings := make([]string, 0, len(presentDeps))
	for name := range presentDeps {
		activeSiblings = append(activeSiblings, name)
	}
	slices.Sort(activeSiblings)

	type listItem struct {
		name  string
		lines []string
	}
	managedNames := make(map[string]bool)
	managedReals := make(map[string]bool)
	var items []listItem

	for _, r := range state.Skills {
		if strings.TrimSpace(r.Name) == "" {
			continue
		}
		managedNames[strings.ToLower(r.Name)] = true
		var allowedLinkTargets []string
		for _, p := range r.Owned {
			if p == "" {
				continue
			}
			managedReals[p] = true
			real := agents.ResolvePath(p)
			managedReals[real] = true
			if real != "" && !slices.Contains(allowedLinkTargets, real) {
				allowedLinkTargets = append(allowedLinkTargets, real)
			}
		}
		for _, f := range found {
			if f.Skill != nil && strings.EqualFold(f.Skill.Name, r.Name) && f.Real != "" && !slices.Contains(allowedLinkTargets, f.Real) {
				allowedLinkTargets = append(allowedLinkTargets, f.Real)
			}
		}

		lines := []string{r.Name + " (managed)"}
		if r.Source != "" {
			src := shortPath(home, r.Source)
			if r.Revision != "" {
				src += " (" + shortSHA(r.Revision) + ")"
			}
			lines = append(lines, "  Source: "+sanitizeLine(src))
		}
		if len(r.Agents) > 0 {
			lines = append(lines, "  Agents: "+strings.Join(agentNamesOrIDs(all, r.Agents), ", "))
		}
		depNames := slices.Clone(r.Depends)
		if len(depNames) == 0 {
			for _, f := range found {
				if f.Skill != nil && strings.EqualFold(f.Skill.Name, r.Name) {
					depNames = slices.Clone(f.Skill.Depends)
					break
				}
			}
		}
		if deps := skills.CheckDeps(r.Name, depNames, presentDeps); len(deps) > 0 {
			lines = append(lines, "  Depends on: "+formatDepStatuses(deps))
		}
		if s := ix.Find(r.Name); s != nil {
			lines[0] = r.Name + " (managed, off)"
			items = append(items, listItem{name: r.Name, lines: append(lines, offLines(home, all, *s)...)})
			continue
		}
		for _, a := range all {
			selected := slices.Contains(cfg.Agents, a.Command)
			assigned := slices.Contains(r.Agents, a.Command)
			dest := resolveManagedAgentPath(a, all, r)
			st, cmpErr := skills.Compare(dest, r.Hash)
			destCanonical := filepath.Join(agents.ResolvePath(filepath.Dir(dest)), filepath.Base(dest))
			owned := slices.Contains(r.Owned, dest) || slices.Contains(r.Owned, destCanonical)
			if st != skills.Missing {
				managedReals[agents.ResolvePath(dest)] = true
			}
			if len(cfg.Agents) > 0 {
				if !selected && !assigned {
					continue
				}
			} else if !assigned && st == skills.Missing {
				continue
			}
			status := formatDiskStatus(st, cmpErr)
			if st == skills.Link && !owned && skills.ValidSymlinkTo(dest, r.Hash, allowedLinkTargets) {
				status = "✓"
			}
			lines = append(lines, fmt.Sprintf("  %s  %s  %s", a.Name, status, shortPath(home, dest)))
		}
		items = append(items, listItem{name: r.Name, lines: lines})
	}

	personalGroups := make(map[string][]skills.Found)
	var personalOrder []string
	for _, f := range found {
		if f.Skill == nil {
			continue
		}
		lowName := strings.ToLower(f.Skill.Name)
		if ix.Has(lowName) || managedNames[lowName] || managedReals[f.Real] || managedReals[f.Path] {
			continue
		}
		if _, exists := personalGroups[lowName]; !exists {
			personalOrder = append(personalOrder, lowName)
		}
		personalGroups[lowName] = append(personalGroups[lowName], f)
	}
	for _, key := range personalOrder {
		group := personalGroups[key]
		first := group[0]
		lines := []string{
			first.Skill.Name + " (personal)",
			"  Location: " + shortPath(home, first.Path),
		}
		depNames := slices.Clone(first.Skill.Depends)
		if raw := skills.ReadFileLimited(filepath.Join(first.Path, "SKILL.md"), 256<<10); len(raw) > 0 {
			depNames = mergeDepNames(depNames, skills.ResolveSkillDeps(first.Skill.Name, raw, activeSiblings))
		}
		if deps := skills.CheckDeps(first.Skill.Name, depNames, presentDeps); len(deps) > 0 {
			lines = append(lines, "  Depends on: "+formatDepStatuses(deps))
		}
		showUnselected := len(cfg.Agents) == 0
		for _, a := range all {
			selected := slices.Contains(cfg.Agents, a.Command)
			if !selected && !showUnselected {
				continue
			}
			matchedPath, st := skills.PersonalStatus(a, group)
			switch st {
			case skills.Same:
				lines = append(lines, fmt.Sprintf("  %s  ✓  %s", a.Name, shortPath(home, matchedPath)))
			case skills.Link:
				lines = append(lines, fmt.Sprintf("  %s  link  %s", a.Name, shortPath(home, matchedPath)))
			case skills.Changed:
				lines = append(lines, fmt.Sprintf("  %s  ! error  %s", a.Name, shortPath(home, matchedPath)))
			default:
				if selected {
					dest := filepath.Join(agents.Destination(a, all), first.Skill.Name)
					lines = append(lines, fmt.Sprintf("  %s  ✗ missing  %s", a.Name, shortPath(home, dest)))
				}
			}
		}
		items = append(items, listItem{name: first.Skill.Name, lines: lines})
	}

	for _, s := range ix.Skills {
		if !managedNames[strings.ToLower(s.Name)] {
			lines := append([]string{s.Name + " (personal, off)"}, offLines(home, all, s)...)
			items = append(items, listItem{name: s.Name, lines: lines})
		}
	}

	if len(items) == 0 {
		fmt.Fprintln(stdout, "No saved skills yet.")
		return 0
	}

	slices.SortStableFunc(items, func(a, b listItem) int {
		return strings.Compare(strings.ToLower(a.name), strings.ToLower(b.name))
	})
	for i, it := range items {
		if i > 0 {
			fmt.Fprintln(stdout)
		}
		for _, line := range it.lines {
			fmt.Fprintln(stdout, line)
		}
	}
	return 0
}

// offLines shows where an off skill goes back to, and any copy that is in an
// agent folder now.
func offLines(home string, all []agents.Agent, s off.Skill) []string {
	var lines []string
	for _, e := range s.Entries {
		lines = append(lines, "  off  "+sanitizeLine(shortPath(home, e.Path)))
	}
	for _, p := range off.Present(all, s.Name) {
		lines = append(lines, "  on   "+sanitizeLine(shortPath(home, p)))
	}
	return lines
}

func formatDepStatuses(deps []skills.DepStatus) string {
	parts := make([]string, 0, len(deps))
	for _, d := range deps {
		if d.Present {
			parts = append(parts, d.Name+" ✓")
		} else {
			parts = append(parts, d.Name+" ✗ missing")
		}
	}
	return strings.Join(parts, ", ")
}

func formatDiskStatus(st skills.CopyState, cmpErr error) string {
	switch st {
	case skills.Same:
		return "✓"
	case skills.Changed:
		if cmpErr != nil {
			return "! error"
		}
		return "~ modified"
	case skills.Link:
		return "link"
	default:
		return "✗ missing"
	}
}

func loadAgentsConfig(stderr io.Writer) (home, cfgPath string, all []agents.Agent, cfg store.Config, found bool, code int) {
	home, err := os.UserHomeDir()
	if err != nil {
		fmt.Fprintf(stderr, "skillparcel: cannot find your home folder: %v\n", err)
		return "", "", nil, store.Config{}, false, 1
	}
	cfgPath, err = store.ConfigPath()
	if err != nil {
		fmt.Fprintf(stderr, "skillparcel: cannot find your config folder: %v\n", err)
		return "", "", nil, store.Config{}, false, 1
	}
	cfg, found, err = store.Load(cfgPath)
	if err != nil {
		fmt.Fprintf(stderr, "skillparcel: cannot read saved agents: %v\nFix or delete %s, then try again.\n", err, cfgPath)
		return "", "", nil, store.Config{}, false, 1
	}
	return home, cfgPath, agents.All(home, os.Getenv, customSpecs(cfg.Custom)), cfg, found, 0
}

func customSpecs(in []store.CustomAgent) []agents.CustomSpec {
	if len(in) == 0 {
		return nil
	}
	out := make([]agents.CustomSpec, 0, len(in))
	for _, c := range in {
		out = append(out, agents.CustomSpec{
			ID:     c.ID,
			Name:   c.Name,
			Folder: c.Folder,
		})
	}
	return out
}

func agentNames(all []agents.Agent, ids []string) []string {
	var names []string
	for _, a := range all {
		if slices.Contains(ids, a.Command) {
			names = append(names, a.Name)
		}
	}
	return names
}

func agentNamesOrIDs(all []agents.Agent, ids []string) []string {
	names := make([]string, 0, len(ids))
	for _, id := range ids {
		name := id
		for _, a := range all {
			if a.Command == id {
				name = a.Name
				break
			}
		}
		names = append(names, name)
	}
	return names
}

func agentLine(home string, d agents.Detection, all []agents.Agent) string {
	a := d.Agent
	if d.State == agents.Absent && !a.Custom {
		return "✗\t" + a.Name + "\tnot installed\t"
	}

	dest := agents.Destination(a, all)
	var notes []string
	if a.Custom {
		notes = append(notes, "custom")
	}
	if readers := agents.Readers(dest, a.Name, all); len(readers) > 0 {
		notes = append(notes, "shared with "+strings.Join(readers, ", "))
	}
	symbol := "✓"
	switch d.State {
	case agents.Absent:
		symbol = "✗"
		notes = append(notes, "("+shortPath(home, d.Detail)+")")
	case agents.Unknown:
		symbol = "?"
		notes = append(notes, "("+shortPath(home, d.Detail)+")")
	}
	return symbol + "\t" + a.Name + "\t" + shortPath(home, dest) + "\t" + strings.Join(notes, " ")
}

func shortPath(home, s string) string {
	prefix := filepath.Clean(home) + string(filepath.Separator)
	tilde := "~" + string(filepath.Separator)
	if strings.HasPrefix(s, prefix) {
		s = tilde + s[len(prefix):]
	}
	return strings.ReplaceAll(s, " "+prefix, " "+tilde)
}

func isInteractive() bool {
	if os.Getenv("TERM") == "dumb" {
		return false
	}
	return term.IsTerminal(os.Stdin.Fd()) && term.IsTerminal(os.Stdout.Fd())
}

func usageError(stderr io.Writer, msg string) int {
	fmt.Fprintf(stderr, "skillparcel: %s\nRun 'skillparcel --help' for usage.\n", msg)
	return 2
}

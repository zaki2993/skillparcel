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
	"github.com/zaki2993/skillparcel/internal/store"
	"github.com/zaki2993/skillparcel/internal/tui"
)

// Version is the release version. Release builds set it with
// -ldflags "-X github.com/zaki2993/skillparcel/internal/cli.Version=v1.2.3".
var Version = "dev"

const helpText = `Skillparcel installs agent skills across your AI coding agents.

Usage:
  skillparcel            Open the full-screen interface.
  skillparcel <command>
  skillparcel [flags]

Commands:
  agents           Show detected agents and their skills folders.
  list             Show saved skills from state.json.
  add <source>     Install a skill (planned for v2 Phases 5-6).
  remove <name>    Remove a managed skill (planned for v2 Phases 5-6).
  sync             Repair missing managed copies (planned for v2 Phases 5-6).

Flags:
  -h, --help       Show this help.
  --version        Print the version.
`

const agentsHelpText = `Usage:
  skillparcel agents

Show detected coding agents, their skills folders, and saved choices.
This command only reads disk state and creates no files.

  ✓ installed   ✗ not installed   ? may be installed, see the note
`

const listHelpText = `Usage:
  skillparcel list

Show saved skills recorded in state.json.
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
		case "add", "remove", "sync":
			return runDeferred(cmd, fs.Args()[1:], stdout, stderr)
		default:
			return usageError(stderr, fmt.Sprintf("unknown command %q", cmd))
		}
	}

	if !isInteractive() {
		fmt.Fprint(stdout, helpText)
		return 0
	}
	return runTUI(stderr)
}

func runDeferred(cmd string, args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet(cmd, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			usage := cmd
			switch cmd {
			case "add":
				usage = "add <source>"
			case "remove":
				usage = "remove <name>"
			}
			fmt.Fprintf(stdout, "Usage: skillparcel %s\nThis command is planned for v2 Phases 5-6.\n", usage)
			return 0
		}
		return usageError(stderr, err.Error())
	}
	fmt.Fprintf(stderr, "skillparcel: %q will be wired in v2 Phases 5-6.\n", cmd)
	return 1
}

func runTUI(stderr io.Writer) int {
	_, all, cfg, code := loadAgentsConfig(stderr)
	if code != 0 {
		return code
	}

	active := agentNames(all, cfg.Agents)
	initialTab := tui.TabDiscover
	if len(active) == 0 {
		initialTab = tui.TabAgents
	}
	if err := tui.Run(tui.Options{
		ActiveAgents: active,
		InitialTab:   initialTab,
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

	home, all, cfg, code := loadAgentsConfig(stderr)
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

	home, err := os.UserHomeDir()
	if err != nil {
		fmt.Fprintf(stderr, "skillparcel: cannot find your home folder: %v\n", err)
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
	if len(state.Skills) == 0 {
		fmt.Fprintln(stdout, "No saved skills yet.")
		return 0
	}

	all := agents.Known(home, os.Getenv)
	records := slices.Clone(state.Skills)
	slices.SortStableFunc(records, func(a, b store.SkillRecord) int {
		return strings.Compare(a.Name, b.Name)
	})
	for i, r := range records {
		if i > 0 {
			fmt.Fprintln(stdout)
		}
		fmt.Fprintln(stdout, r.Name)
		if r.Source != "" {
			fmt.Fprintf(stdout, "  Source: %s\n", shortPath(home, r.Source))
		}
		if len(r.Agents) > 0 {
			fmt.Fprintf(stdout, "  Agents: %s\n", strings.Join(agentNamesOrIDs(all, r.Agents), ", "))
		}
	}
	return 0
}

func loadAgentsConfig(stderr io.Writer) (home string, all []agents.Agent, cfg store.Config, code int) {
	home, err := os.UserHomeDir()
	if err != nil {
		fmt.Fprintf(stderr, "skillparcel: cannot find your home folder: %v\n", err)
		return "", nil, store.Config{}, 1
	}
	cfgPath, err := store.ConfigPath()
	if err != nil {
		fmt.Fprintf(stderr, "skillparcel: cannot find your config folder: %v\n", err)
		return "", nil, store.Config{}, 1
	}
	cfg, _, err = store.Load(cfgPath)
	if err != nil {
		fmt.Fprintf(stderr, "skillparcel: cannot read saved agents: %v\nFix or delete %s, then try again.\n", err, cfgPath)
		return "", nil, store.Config{}, 1
	}
	return home, agents.Known(home, os.Getenv), cfg, 0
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
	if d.State == agents.Absent {
		return "✗\t" + a.Name + "\tnot installed\t"
	}

	dest := agents.Destination(a, all)
	var notes []string
	if readers := agents.Readers(dest, a.Name, all); len(readers) > 0 {
		notes = append(notes, "shared with "+strings.Join(readers, ", "))
	}
	symbol := "✓"
	if d.State == agents.Unknown {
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

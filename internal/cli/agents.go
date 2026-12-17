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

	"github.com/zaki2993/skillparcel/internal/agents"
	"github.com/zaki2993/skillparcel/internal/skills"
	"github.com/zaki2993/skillparcel/internal/store"
)

const agentsHelpText = `Usage:
  skillparcel agents

Choose the agents that get your skills. Skillparcel saves your choice.
Removing an agent from the list deletes no files. When you add an agent,
choose which of your saved skills it gets: all, a selection, or none.

Without a terminal, show each agent, whether it is installed, the folder
where Skillparcel will install its skills, and your saved choice.

  ✓ installed   ✗ not installed   ? may be installed, see the note
`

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

	s, code := loadSession(stderr)
	if code != 0 {
		return code
	}
	if !interactive() {
		s.writeReport(stdout)
		return 0
	}
	_, code = s.changeAgents(stdout, stderr)
	return code
}

// session holds the detected agents and the saved choices.
type session struct {
	home       string
	all        []agents.Agent
	detections []agents.Detection
	configPath string
	config     store.Config
	// setup is true during the guided first use. The prompts then show
	// their step number.
	setup bool
	// recorded lists the skills that the last installAll added to the
	// install records.
	recorded []*skills.Skill
}

func loadSession(stderr io.Writer) (*session, int) {
	home, err := os.UserHomeDir()
	if err != nil {
		fmt.Fprintf(stderr, "skillparcel: cannot find your home folder: %v\n", err)
		return nil, 1
	}
	path, err := store.ConfigPath()
	if err != nil {
		fmt.Fprintf(stderr, "skillparcel: cannot find your config folder: %v\n", err)
		return nil, 1
	}
	config, _, err := store.Load(path)
	if err != nil {
		fmt.Fprintf(stderr, "skillparcel: cannot read your saved agents: %v\nFix or delete %s, then try again.\n", err, path)
		return nil, 1
	}
	all := agents.Known(home, os.Getenv)
	return &session{
		home:       home,
		all:        all,
		detections: agents.Detect(all, exec.LookPath),
		configPath: path,
		config:     config,
	}, 0
}

// names returns the names of the agents whose IDs are in ids, in the
// order of the known agents.
func (s *session) names(ids []string) []string {
	var names []string
	for _, a := range s.all {
		if slices.Contains(ids, a.Command) {
			names = append(names, a.Name)
		}
	}
	return names
}

func (s *session) writeReport(stdout io.Writer) {
	var buf bytes.Buffer
	tw := tabwriter.NewWriter(&buf, 0, 0, 2, ' ', 0)
	for _, d := range s.detections {
		fmt.Fprintln(tw, agentLine(s.home, d, s.all))
	}
	tw.Flush()
	// tabwriter pads the folder column even when no notes follow it.
	for _, line := range strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n") {
		fmt.Fprintln(stdout, strings.TrimRight(line, " "))
	}

	if names := s.names(s.config.Agents); len(names) > 0 {
		fmt.Fprintf(stdout, "\nYour agents: %s\n", strings.Join(names, ", "))
	} else {
		fmt.Fprintln(stdout, "\nYour agents: none yet. Run 'skillparcel agents' in a terminal to choose.")
	}
}

// step returns title, with the step number during the guided first use.
func (s *session) step(n int, title string) string {
	if !s.setup {
		return title
	}
	return fmt.Sprintf("Step %d of 3 · %s", n, title)
}

// chosen reports whether the user has saved at least one known agent.
func (s *session) chosen() bool {
	return len(s.names(s.config.Agents)) > 0
}

// changeAgents shows the agent menu and saves the result. Before the first
// save, the installed agents start selected.
func (s *session) changeAgents(stdout, stderr io.Writer) (saved bool, code int) {
	options := make([]agentOption, len(s.detections))
	for i, d := range s.detections {
		selected := d.State == agents.Installed
		if s.chosen() {
			selected = slices.Contains(s.config.Agents, d.Agent.Command)
		}
		options[i] = agentOption{
			ID:       d.Agent.Command,
			Label:    fmt.Sprintf("%-15s  %s", d.Agent.Name, stateText(d.State)),
			Selected: selected,
		}
	}

	ids, ok, err := chooseAgents(s.step(1, "Choose your agents"), options)
	if err != nil {
		fmt.Fprintf(stderr, "skillparcel: cannot show the agent menu: %v\n", err)
		return false, 1
	}
	if !ok {
		if s.chosen() {
			fmt.Fprintln(stdout, "Canceled. Your agents did not change.")
		} else {
			fmt.Fprintln(stdout, "Canceled. Nothing was saved.")
		}
		return false, 0
	}

	var config store.Config
	for _, a := range s.all {
		if slices.Contains(ids, a.Command) {
			config.Agents = append(config.Agents, a.Command)
		}
	}
	if err := store.Save(s.configPath, config); err != nil {
		fmt.Fprintf(stderr, "skillparcel: cannot save your agents: %v\n", err)
		return false, 1
	}

	var removed, added []string
	for _, id := range s.config.Agents {
		if !slices.Contains(config.Agents, id) {
			removed = append(removed, id)
		}
	}
	for _, id := range config.Agents {
		if !slices.Contains(s.config.Agents, id) {
			added = append(added, id)
		}
	}
	s.config = config
	fmt.Fprintf(stdout, "Saved. Your agents: %s\n", strings.Join(s.names(config.Agents), ", "))
	if names := s.names(removed); len(names) > 0 {
		fmt.Fprintf(stdout, "Skillparcel deleted no files. Skills already installed for %s stay in place.\n", strings.Join(names, ", "))
	}
	if len(added) > 0 {
		return true, s.offerSaved(stdout, stderr, added)
	}
	return true, 0
}

func stateText(state agents.State) string {
	switch state {
	case agents.Installed:
		return "installed"
	case agents.Unknown:
		return "may be installed"
	}
	return "not installed"
}

// agentLine returns one line with four tab-separated cells: state, name,
// install folder, and notes. Every line has all four cells, so tabwriter
// aligns the columns across all lines.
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
		notes = append(notes, "("+short(home, d.Detail)+")")
	}
	return symbol + "\t" + a.Name + "\t" + short(home, dest) + "\t" + strings.Join(notes, " ")
}

// short replaces the home folder with "~" in paths at the start of s or after a space.
func short(home, s string) string {
	prefix := filepath.Clean(home) + string(filepath.Separator)
	tilde := "~" + string(filepath.Separator)
	if strings.HasPrefix(s, prefix) {
		s = tilde + s[len(prefix):]
	}
	return strings.ReplaceAll(s, " "+prefix, " "+tilde)
}

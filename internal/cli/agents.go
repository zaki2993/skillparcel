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
	"strings"
	"text/tabwriter"

	"github.com/zaki2993/skillparcel/internal/agents"
)

const agentsHelpText = `Usage:
  skillparcel agents

Show each supported agent, whether it is installed, and the folder where
Skillparcel will install its skills. This command changes no files.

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

	home, err := os.UserHomeDir()
	if err != nil {
		fmt.Fprintf(stderr, "skillparcel: cannot find your home folder: %v\n", err)
		return 1
	}

	all := agents.Known(home, os.Getenv)
	var buf bytes.Buffer
	tw := tabwriter.NewWriter(&buf, 0, 0, 2, ' ', 0)
	for _, d := range agents.Detect(all, exec.LookPath) {
		fmt.Fprintln(tw, agentLine(home, d, all))
	}
	tw.Flush()
	// tabwriter pads the folder column even when no notes follow it.
	for _, line := range strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n") {
		fmt.Fprintln(stdout, strings.TrimRight(line, " "))
	}
	return 0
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

package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/zaki2993/skillparcel/internal/agents"
)

const agentsHelpText = `Usage:
  skillparcel agents

Show each supported agent, whether it is installed, and the folder where
Skillparcel will install its skills. This command changes no files.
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
	for i, d := range agents.Detect(all, exec.LookPath) {
		if i > 0 {
			fmt.Fprintln(stdout)
		}
		writeAgent(stdout, home, d, all)
	}
	return 0
}

func writeAgent(w io.Writer, home string, d agents.Detection, all []agents.Agent) {
	a := d.Agent
	switch d.State {
	case agents.Installed:
		fmt.Fprintf(w, "%s: installed (%s)\n", a.Name, short(home, d.Detail))
	case agents.Unknown:
		fmt.Fprintf(w, "%s: unknown (%s)\n", a.Name, short(home, d.Detail))
	default:
		fmt.Fprintf(w, "%s: not found (%s)\n", a.Name, d.Detail)
	}

	dest := agents.Destination(a, all)
	fmt.Fprintf(w, "  Install folder: %s\n", short(home, dest))
	if readers := agents.Readers(dest, a.Name, all); len(readers) > 0 {
		fmt.Fprintf(w, "  Shared with: %s\n", strings.Join(readers, ", "))
	}

	var others []string
	for _, f := range a.Folders {
		if f != dest {
			others = append(others, short(home, f))
		}
	}
	if len(others) > 0 {
		fmt.Fprintf(w, "  Also reads: %s\n", strings.Join(others, ", "))
	}
	fmt.Fprintf(w, "  Reload: %s\n", a.Reload)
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

package cli

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"text/tabwriter"

	"github.com/zaki2993/skillparcel/internal/agents"
	"github.com/zaki2993/skillparcel/internal/skills"
	"github.com/zaki2993/skillparcel/internal/store"
)

const listHelpText = `Usage:
  skillparcel list

Show each skill that Skillparcel installed and what each agent can use.
Skillparcel reads the copies and changes nothing.

  ✓ the agent has a copy   ✗ the agent has no copy   ? uncertain, see the note

A copy on disk does not prove that an agent loaded it. If a skill does not
appear, follow the reload step for the agent.
`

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

	s, code := loadSession(stderr)
	if code != 0 {
		return code
	}
	_, state, code := loadRecords(stderr)
	if code != 0 {
		return code
	}
	if len(state.Skills) == 0 {
		fmt.Fprintln(stdout, "Skillparcel has not installed any skills yet. Run 'skillparcel add ./my-skill' to install one.")
		return 0
	}

	records := slices.Clone(state.Skills)
	slices.SortStableFunc(records, func(a, b store.SkillRecord) int { return strings.Compare(a.Name, b.Name) })
	var reload []agents.Agent
	for i, r := range records {
		if i > 0 {
			fmt.Fprintln(stdout)
		}
		fmt.Fprintln(stdout, clean(r.Name))
		fmt.Fprintf(stdout, "  Source:   %s\n", clean(short(s.home, r.Source)))
		if r.Revision != "" {
			fmt.Fprintf(stdout, "  Commit:   %s\n", clean(r.Revision))
		}
		fmt.Fprintf(stdout, "  Version:  %s\n", clean(r.Hash[:min(12, len(r.Hash))]))

		var buf bytes.Buffer
		tw := tabwriter.NewWriter(&buf, 0, 0, 2, ' ', 0)
		for _, a := range s.all {
			if !slices.Contains(r.Agents, a.Command) {
				continue
			}
			symbol, path, note := s.access(r, a)
			fmt.Fprintf(tw, "  %s\t%s\t%s\t%s\n", symbol, a.Name, clean(short(s.home, path)), clean(note))
			if symbol != "✗" && !s.absent(a) && !slices.ContainsFunc(reload, func(x agents.Agent) bool { return x.Name == a.Name }) {
				reload = append(reload, a)
			}
		}
		tw.Flush()
		// tabwriter pads the path column even when no note follows it.
		for _, line := range strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n") {
			if line != "" {
				fmt.Fprintln(stdout, strings.TrimRight(line, " "))
			}
		}
	}

	if len(reload) > 0 {
		fmt.Fprintln(stdout, "\nReload steps:")
		for _, a := range s.all {
			if slices.ContainsFunc(reload, func(x agents.Agent) bool { return x.Name == a.Name }) {
				fmt.Fprintf(stdout, "  %s: %s\n", a.Name, a.Reload)
			}
		}
	}
	return 0
}

// loadRecords reads the install records. A broken file stops the command
// before any change.
func loadRecords(stderr io.Writer) (path string, state store.State, code int) {
	path, err := store.StatePath()
	if err != nil {
		fmt.Fprintf(stderr, "skillparcel: cannot find your config folder: %v\n", err)
		return "", state, 1
	}
	state, err = store.LoadState(path)
	if err != nil {
		fmt.Fprintf(stderr, "skillparcel: cannot read your install records: %v\nFix or delete %s, then try again.\n", err, path)
		return "", state, 1
	}
	return path, state, 0
}

// access reports what agent a can use of the skill in record r: a symbol,
// the path of its copy, and a note. It reads the copy to find local edits.
func (s *session) access(r store.SkillRecord, a agents.Agent) (symbol, path, note string) {
	res, ok := r.Results[a.Command]
	symbol = "✓"
	var notes []string
	switch {
	case !ok:
		symbol = "?"
		notes = append(notes, "no install result recorded")
	case !res.Installed:
		symbol = "✗"
		notes = append(notes, "skipped: "+res.Reason)
	default:
		state, err := skills.Compare(res.Path, r.Hash)
		switch {
		case err != nil:
			symbol = "?"
			notes = append(notes, "cannot check the copy: "+err.Error())
		case state == skills.Missing:
			symbol = "✗"
			notes = append(notes, "the copy is missing")
		case state == skills.Link:
			symbol = "?"
			notes = append(notes, "a link replaced the copy")
		case !isFile(filepath.Join(res.Path, "SKILL.md")):
			symbol = "✗"
			notes = append(notes, "the copy has no SKILL.md")
		case state == skills.Changed:
			notes = append(notes, "local edits")
		}
		if symbol == "✓" && !agents.Reads(a, filepath.Dir(res.Path)) {
			symbol = "?"
			notes = append(notes, "the agent does not read this folder now")
		}
	}
	if symbol == "✓" {
		for _, d := range s.detections {
			if d.Agent.Name == a.Name && d.State != agents.Installed {
				symbol = "?"
				notes = append(notes, "agent "+stateText(d.State))
			}
		}
	}

	// The agent may also find a copy in another folder that it reads. Two
	// paths to one folder count as one copy.
	here := agents.Agent{Folders: []string{filepath.Dir(res.Path)}}
	var seen []string
	if real, err := filepath.EvalSymlinks(res.Path); err == nil {
		seen = append(seen, real)
	}
	for _, folder := range a.Folders {
		other := filepath.Join(folder, r.Name)
		if (res.Path != "" && agents.Reads(here, folder)) || !isFile(filepath.Join(other, "SKILL.md")) {
			continue
		}
		if real, err := filepath.EvalSymlinks(other); err == nil {
			if slices.Contains(seen, real) {
				continue
			}
			seen = append(seen, real)
		}
		notes = append(notes, "another copy is in "+short(s.home, other)+", the agent may load it")
		symbol = "?"
	}
	return symbol, res.Path, strings.Join(notes, ", ")
}

// absent reports whether detection found no sign of agent a.
func (s *session) absent(a agents.Agent) bool {
	return slices.ContainsFunc(s.detections, func(d agents.Detection) bool {
		return d.Agent.Name == a.Name && d.State == agents.Absent
	})
}

// isFile reports whether path leads to a regular file. It follows links.
func isFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

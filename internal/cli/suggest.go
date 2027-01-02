package cli

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"text/tabwriter"

	"github.com/zaki2993/skillparcel/internal/catalog"
	"github.com/zaki2993/skillparcel/internal/project"
)

const suggestHelpText = `Usage:
  skillparcel suggest [--json]

Show skills for the folder that you are in. Skillparcel reads known files in
this folder and in the root of its git repository, such as go.mod and
package.json. It works offline and sends nothing.
`

type suggestedSkill struct {
	Name   string `json:"name"`
	Repo   string `json:"repo"`
	Reason string `json:"reason"`
}

func runSuggest(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("suggest", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	asJSON := fs.Bool("json", false, "")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(stdout, suggestHelpText)
			return 0
		}
		return usageError(stderr, err.Error())
	}
	if fs.NArg() > 0 {
		return usageError(stderr, fmt.Sprintf("suggest takes no arguments, got %q", fs.Arg(0)))
	}

	home, err := os.UserHomeDir()
	if err != nil {
		fmt.Fprintf(stderr, "skillparcel: cannot find your home folder: %v\n", err)
		return 1
	}
	dir, err := os.Getwd()
	if err != nil {
		fmt.Fprintf(stderr, "skillparcel: cannot find this folder: %v\n", err)
		return 1
	}
	cat, err := catalog.Load()
	if err != nil {
		fmt.Fprintf(stderr, "skillparcel: %v\n", err)
		return 1
	}

	list := []suggestedSkill{}
	for _, s := range project.Suggest(project.Detect(dir, home), cat) {
		list = append(list, suggestedSkill{
			Name:   sanitizeLine(s.Entry.Name),
			Repo:   sanitizeLine(s.Entry.Repo),
			Reason: sanitizeLine(s.Tech.Reason()),
		})
	}
	add := ""
	if len(list) > 0 {
		add = fmt.Sprintf("skillparcel add %s --skill %s", list[0].Repo, list[0].Name)
	}

	if *asJSON {
		enc := json.NewEncoder(stdout)
		enc.SetIndent("", "  ")
		if err := enc.Encode(struct {
			Skills []suggestedSkill `json:"skills"`
			Add    string           `json:"add,omitempty"`
		}{list, add}); err != nil {
			fmt.Fprintf(stderr, "skillparcel: %v\n", err)
			return 1
		}
		return 0
	}
	if len(list) == 0 {
		fmt.Fprintln(stdout, "No skills to suggest for this folder.")
		return 0
	}
	// One heading for each reason keeps the lines short.
	var reasons []string
	byReason := make(map[string][]suggestedSkill)
	for _, s := range list {
		if byReason[s.Reason] == nil {
			reasons = append(reasons, s.Reason)
		}
		byReason[s.Reason] = append(byReason[s.Reason], s)
	}
	tw := tabwriter.NewWriter(stdout, 0, 0, 2, ' ', 0)
	for _, reason := range reasons {
		fmt.Fprintln(tw, reason)
		for _, s := range byReason[reason] {
			fmt.Fprintf(tw, "  %s\t%s\n", s.Name, s.Repo)
		}
		fmt.Fprintln(tw)
	}
	fmt.Fprintf(tw, "To add %s:\n  %s\n", list[0].Name, add)
	if err := tw.Flush(); err != nil {
		fmt.Fprintf(stderr, "skillparcel: %v\n", err)
		return 1
	}
	return 0
}

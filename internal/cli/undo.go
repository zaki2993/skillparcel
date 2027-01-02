package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/zaki2993/skillparcel/internal/history"
	"github.com/zaki2993/skillparcel/internal/store"
)

const undoHelpText = `Usage:
  skillparcel undo [flags]

Undo the newest change that Skillparcel made to your skills. Run it again to
undo the change before it. Copies that changed after the action are kept.
When no part of the newest change can be undone, undo offers to take it off the
list, so that you can reach the change before it.

Flags:
  --list       Show the changes you can undo, newest first.
  -y, --yes    Confirm and undo without prompting.
  --forget     Take the newest change off the list when it cannot be undone.
  -h, --help   Show this help.
`

func runUndo(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("undo", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	list := fs.Bool("list", false, "")
	yes := fs.Bool("yes", false, "")
	forget := fs.Bool("forget", false, "")
	fs.BoolVar(yes, "y", false, "")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(stdout, undoHelpText)
			return 0
		}
		return usageError(stderr, err.Error())
	}
	if fs.NArg() > 0 {
		return usageError(stderr, fmt.Sprintf("undo takes no arguments, got %q", fs.Arg(0)))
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

	entries := history.List(statePath)
	if len(entries) == 0 {
		fmt.Fprintln(stdout, "Nothing to undo.")
		return 0
	}
	if *list {
		for i, e := range entries {
			fmt.Fprintf(stdout, "%2d  %s  %s\n", i+1, e.Time.Local().Format("2006-01-02 15:04"), sanitizeLine(e.Title))
		}
		return 0
	}

	state, err := store.LoadState(statePath)
	if err != nil {
		fmt.Fprintf(stderr, "skillparcel: cannot read saved skills: %v\nFix or delete %s, then try again.\n", err, statePath)
		return 1
	}
	plan := history.Plan(statePath, entries[0], state, all)
	title := sanitizeLine(plan.Entry.Title)
	fmt.Fprintf(stdout, "Undo: %s  (%s)\n", title, plan.Entry.Time.Local().Format("2006-01-02 15:04"))
	for _, s := range plan.Steps {
		fmt.Fprintf(stdout, "  %s  (%s)\n", sanitizeLine(shortPath(home, s.Change.Path)), sanitizeLine(s.Describe()))
	}
	if len(plan.Records) > 0 {
		fmt.Fprintf(stdout, "  Saved records go back: %s\n", sanitizeLine(strings.Join(plan.Records, ", ")))
	}
	if len(plan.Conflicts) > 0 {
		fmt.Fprintf(stdout, "  Changed after the action, so left alone: %s\n", sanitizeLine(strings.Join(plan.Conflicts, ", ")))
	}

	stuck := plan.Stuck()
	question := "Undo this change? [y/N]: "
	if stuck {
		fmt.Fprintln(stdout, "No part of this change can be undone now.")
		fmt.Fprintln(stdout, plan.StuckNote())
		question = "Take it off the undo list? [y/N]: "
	} else if *forget {
		fmt.Fprintln(stderr, "skillparcel: this change can be undone. Run undo without --forget.")
		return 1
	}
	// --yes agrees to an undo, not to the loss of a saved copy.
	if agreed := *yes && !stuck || *forget; !agreed {
		if stuck && (*yes || !interactiveFn()) {
			fmt.Fprintln(stdout, "Re-run with --forget to take it off the undo list.")
			if *yes {
				return 1
			}
			return 0
		}
		if !interactiveFn() {
			fmt.Fprintln(stdout, "Re-run with --yes to undo without a prompt.")
			return 0
		}
		if !promptYesNo(stdin, stdout, question, false) {
			fmt.Fprintln(stdout, "Undo canceled.")
			return 0
		}
	}

	if stuck {
		if err := history.Forget(statePath, plan.Entry.ID, all); err != nil {
			fmt.Fprintf(stderr, "skillparcel: %s\n", sanitizeLine(err.Error()))
			return 1
		}
		fmt.Fprintf(stdout, "Took %q off the undo list. Nothing was undone.\n", title)
		return 0
	}
	res, err := history.Undo(statePath, plan.Entry.ID, all)
	if err != nil {
		fmt.Fprintf(stderr, "skillparcel: %s\n", sanitizeLine(err.Error()))
		return 1
	}
	if res.Complete() {
		fmt.Fprintf(stdout, "Undone: %s.\n", title)
		return 0
	}
	fmt.Fprintf(stderr, "skillparcel: could not undo all of %q.\n", title)
	for _, s := range res.Steps {
		if s.Action == history.Keep {
			fmt.Fprintf(stderr, "  %s  (%s)\n", sanitizeLine(shortPath(home, s.Change.Path)), sanitizeLine(s.Reason))
		}
	}
	for _, name := range res.Conflicts {
		fmt.Fprintf(stderr, "  %s  (its record changed after the action)\n", sanitizeLine(name))
	}
	return 1
}

package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"

	"github.com/zaki2993/skillparcel/internal/off"
	"github.com/zaki2993/skillparcel/internal/parcel"
	"github.com/zaki2993/skillparcel/internal/skills"
	"github.com/zaki2993/skillparcel/internal/store"
)

const packHelpText = `Usage:
  skillparcel pack PARCEL [flags]
  skillparcel pack --all [flags]

Write one small file that names the skills of a parcel and their exact
versions. Only skills from GitHub that you did not edit go into the file.

Flags:
  --all            Pack every skill on this computer.
  -o, --out FILE   Write to FILE. Use - to print the file.
  -y, --yes        Replace an existing file without a prompt.
  -h, --help       Show this help.
`

const openHelpText = `Usage:
  skillparcel open FILE [flags]
  skillparcel open OWNER/REPO [flags]

Install the skills of a parcel file and save the parcel. A repository holds the
file as skillparcel.json or as one *.parcel.json in its top folder.

Flags:
  -y, --yes    Install without a prompt.
  -h, --help   Show this help.
`

func runPack(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("pack", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var everything, yes bool
	var out string
	fs.BoolVar(&everything, "all", false, "")
	fs.BoolVar(&yes, "yes", false, "")
	fs.BoolVar(&yes, "y", false, "")
	fs.StringVar(&out, "out", "", "")
	fs.StringVar(&out, "o", "", "")
	pos, err := parseInterspersed(fs, args)
	if errors.Is(err, flag.ErrHelp) {
		fmt.Fprint(stdout, packHelpText)
		return 0
	} else if err != nil {
		return usageError(stderr, err.Error())
	}
	if everything == (len(pos) == 1) || len(pos) > 1 {
		return usageError(stderr, "pack takes one parcel name, or --all")
	}
	_, _, all, _, _, code := loadAgentsConfig(stderr)
	if code != 0 {
		return code
	}
	fail := func(err error) int {
		fmt.Fprintf(stderr, "skillparcel: %s\n", sanitizeLine(err.Error()))
		return 1
	}
	statePath, err := store.StatePath()
	if err != nil {
		return fail(err)
	}
	name, members := "all", []string(nil)
	if everything {
		if members, err = parcel.Everything(statePath, all); err != nil {
			return fail(err)
		}
	} else {
		f, err := parcel.Load(statePath)
		if err != nil {
			return fail(err)
		}
		i := f.Index(pos[0])
		if i < 0 {
			return fail(fmt.Errorf("there is no parcel %q", pos[0]))
		}
		name, members = f.Parcels[i].Name, f.Parcels[i].Skills
	}
	shared, left, err := parcel.Pack(statePath, all, name, members)
	if err != nil {
		return fail(err)
	}
	// With -o -, standard output holds only the file.
	notes := stdout
	if out == "-" {
		notes = stderr
	}
	if len(left) > 0 {
		fmt.Fprintln(notes, "Left out:")
		for _, l := range left {
			fmt.Fprintf(notes, "  %s  %s\n", sanitizeLine(l.Name), l.Reason)
		}
	}
	if len(shared.Skills) == 0 {
		return fail(errors.New("there is nothing to pack"))
	}
	if out == "-" {
		data, err := shared.Encode()
		if err != nil {
			return fail(err)
		}
		if _, err := stdout.Write(data); err != nil {
			return fail(err)
		}
		return 0
	}
	if out == "" {
		out = parcel.FileName(name)
	}
	if _, err := os.Lstat(out); err == nil && !yes {
		if !interactiveFn() {
			fmt.Fprintf(stdout, "%s is there already. Re-run with --yes to replace it.\n", sanitizeLine(out))
			return 0
		}
		if !promptYesNo(stdin, stdout, sanitizeLine(out)+" is there already. Replace it? [y/N]: ", false) {
			fmt.Fprintln(stdout, "Nothing changed.")
			return 0
		}
	}
	if err := shared.WriteFile(out); err != nil {
		return fail(err)
	}
	fmt.Fprintf(stdout, "Wrote %s with %d %s.\n", sanitizeLine(out), len(shared.Skills), pluralize(len(shared.Skills), "skill", "skills"))
	return 0
}

func runOpen(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("open", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	var yes bool
	fs.BoolVar(&yes, "yes", false, "")
	fs.BoolVar(&yes, "y", false, "")
	pos, err := parseInterspersed(fs, args)
	if errors.Is(err, flag.ErrHelp) {
		fmt.Fprint(stdout, openHelpText)
		return 0
	} else if err != nil {
		return usageError(stderr, err.Error())
	}
	if len(pos) != 1 {
		return usageError(stderr, "open takes one parcel file or OWNER/REPO")
	}
	home, _, all, cfg, _, code := loadAgentsConfig(stderr)
	if code != 0 {
		return code
	}
	selected := configuredAgents(all, cfg.Agents)
	if len(selected) == 0 {
		fmt.Fprintln(stderr, noAgentsMessage)
		return 1
	}
	fail := func(err error) int {
		fmt.Fprintf(stderr, "skillparcel: %s\n", sanitizeLine(err.Error()))
		return 1
	}
	statePath, err := store.StatePath()
	if err != nil {
		return fail(err)
	}
	state, err := store.LoadState(statePath)
	if err != nil {
		return fail(err)
	}
	ix, err := off.Load(statePath)
	if err != nil {
		return fail(err)
	}

	// Ctrl+C stops the downloads. Nothing is written before they end.
	sigCtx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	ctx, cancel := context.WithTimeout(sigCtx, parcel.FetchTimeout)
	defer cancel()
	shared, err := parcel.ReadShared(ctx, pos[0])
	var fetched []parcel.Fetched
	if err == nil {
		fmt.Fprintf(stdout, "Parcel %s: %d %s\n", sanitizeLine(shared.Name), len(shared.Skills), pluralize(len(shared.Skills), "skill", "skills"))
		fetched, err = parcel.Fetch(ctx, shared, func(f parcel.Fetched) {
			status := "ready"
			if f.Err != nil {
				status = f.Err.Error()
			} else if reason := parcel.Keep(ix, selected, state, f.Entry); reason != "" {
				status = reason
			} else if !slices.ContainsFunc(skills.Targets(selected, all, skillExistsFunc(f.Entry.Name)), func(t skills.Target) bool {
				st, _ := skills.Check(f.Skill, t.Folder)
				return st != skills.Present
			}) {
				status = "already there"
			}
			fmt.Fprintf(stdout, "  %s  %s\n", f.Entry.Name, sanitizeLine(status))
		})
	}
	if sigCtx.Err() != nil {
		return fail(errors.New("canceled, nothing changed"))
	}
	if err != nil {
		return fail(err)
	}
	stop()

	loaded := &loadedSource{}
	failed, opened := 0, 0
	for _, f := range fetched {
		if f.Err != nil {
			failed = 1
			continue
		}
		opened++
		if parcel.Keep(ix, selected, state, f.Entry) == "" {
			loaded.Skills = append(loaded.Skills, f.Skill)
			loaded.MissingDeps = append(loaded.MissingDeps, f.Missing...)
		}
	}
	if opened == 0 {
		return 1
	}

	entries, _ := buildAddPreview(loaded, selected, all, state, false)
	isNew := slices.ContainsFunc(entries, func(e cliAddEntry) bool {
		return slices.ContainsFunc(e.Targets, func(t cliPreviewTarget) bool { return t.Status == skills.New })
	})
	if len(entries) > 0 {
		fmt.Fprintln(stdout)
		printAddPreview(stdout, home, entries, nil, false)
	}
	if isNew && !yes {
		if !interactiveFn() {
			fmt.Fprintln(stdout, "Re-run with --yes to install without a prompt.")
			return failed
		}
		if !promptYesNo(stdin, stdout, "Install? [Y/n]: ", true) {
			fmt.Fprintln(stdout, "Canceled. Nothing changed.")
			return failed
		}
	}

	if !isNew && !yes && !interactiveFn() {
		if saved, err := parcel.IsSaved(statePath, shared); err != nil {
			return fail(err)
		} else if !saved {
			fmt.Fprintln(stdout, "Nothing new to install. Re-run with --yes to save the parcel.")
			return failed
		}
	}

	// A Ctrl+C now must not leave a half install.
	interrupts := make(chan os.Signal, 1)
	signal.Notify(interrupts, os.Interrupt)
	defer signal.Stop(interrupts)
	if isNew {
		cacheDir, _ := store.CacheDir()
		failed = max(failed, executeAdd(stdout, stderr, home, statePath, cacheDir, selected, entries))
	} else {
		fmt.Fprintln(stdout, "Nothing new to install.")
	}
	saved, err := parcel.SaveOpened(statePath, shared)
	if err != nil {
		return fail(fmt.Errorf("cannot save the parcel: %w", err))
	}
	fmt.Fprintf(stdout, "Saved parcel %s.\n", sanitizeLine(saved))
	return failed
}

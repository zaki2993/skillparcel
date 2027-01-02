package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/zaki2993/skillparcel/internal/agents"
	"github.com/zaki2993/skillparcel/internal/history"
	"github.com/zaki2993/skillparcel/internal/off"
	"github.com/zaki2993/skillparcel/internal/parcel"
	"github.com/zaki2993/skillparcel/internal/skills"
	"github.com/zaki2993/skillparcel/internal/store"
)

const offHelpText = `Usage:
  skillparcel off NAME... [flags]

Turn skills off. Skillparcel moves each one out of the agent folders into its
own config folder. Nothing is deleted. 'skillparcel on NAME' puts it back.

Flags:
  -y, --yes    Confirm without a prompt.
  -h, --help   Show this help.
`

const onHelpText = `Usage:
  skillparcel on NAME... [flags]
  skillparcel on --all [flags]

Put skills that are off back in their places. Skillparcel never overwrites.

Flags:
  --all        Turn on every skill that is off.
  -y, --yes    Confirm without a prompt.
  -h, --help   Show this help.
`

const useHelpText = `Usage:
  skillparcel use PARCEL [flags]

Turn on the skills of one parcel. Turn off the skills of the other parcels that
are not in it. Skills in no parcel do not change.

Flags:
  -y, --yes    Confirm without a prompt.
  -h, --help   Show this help.
`

const parcelHelpText = `Usage:
  skillparcel parcel                        List the parcels.
  skillparcel parcel save NAME SKILL...     Make or replace a parcel.
  skillparcel parcel delete NAME            Delete the group. The skills stay.

A parcel is a named group of skills.

Flags:
  -y, --yes    Confirm without a prompt.
  -h, --help   Show this help.
`

// switchCmd holds what off, on, use, and parcel have in common.
type switchCmd struct {
	stdout, stderr io.Writer
	home           string
	statePath      string
	all            []agents.Agent
	ix             off.Index
	yes            bool
	everything     bool // --all
	args           []string
}

// startSwitch reads the flags and the saved data. A false ok means that the
// command ends with code.
func startSwitch(name, help string, args []string, stdout, stderr io.Writer) (c switchCmd, code int, ok bool) {
	c = switchCmd{stdout: stdout, stderr: stderr}
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	fs.BoolVar(&c.yes, "yes", false, "")
	fs.BoolVar(&c.yes, "y", false, "")
	if name == "on" {
		fs.BoolVar(&c.everything, "all", false, "")
	}
	pos, err := parseInterspersed(fs, args)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(stdout, help)
			return c, 0, false
		}
		return c, usageError(stderr, err.Error()), false
	}
	c.args = pos
	home, _, all, _, _, code := loadAgentsConfig(stderr)
	if code != 0 {
		return c, code, false
	}
	c.home, c.all = home, all
	c.statePath, err = store.StatePath()
	if err != nil {
		fmt.Fprintf(stderr, "skillparcel: cannot find your config folder: %v\n", err)
		return c, 1, false
	}
	c.ix, err = off.Load(c.statePath)
	if err != nil {
		return c, c.fail(err), false
	}
	return c, 0, true
}

func (c switchCmd) fail(err error) int {
	fmt.Fprintf(c.stderr, "skillparcel: %s\n", sanitizeLine(err.Error()))
	return 1
}

// confirm asks the question. A false ok means that the command ends with code.
func (c switchCmd) confirm(question, canceled string) (code int, ok bool) {
	if c.yes {
		return 0, true
	}
	if !interactiveFn() {
		fmt.Fprintln(c.stdout, "Re-run with --yes to do this without a prompt.")
		return 0, false
	}
	if !promptYesNo(stdin, c.stdout, question, false) {
		fmt.Fprintln(c.stdout, canceled)
		return 0, false
	}
	return 0, true
}

func (c switchCmd) line(path, note string) {
	if note != "" {
		note = "  (" + note + ")"
	}
	fmt.Fprintf(c.stdout, "  %s%s\n", sanitizeLine(shortPath(c.home, path)), sanitizeLine(note))
}

func (c switchCmd) previewOff(names []string) {
	for _, name := range names {
		fmt.Fprintf(c.stdout, "Turn off %s:\n", sanitizeLine(name))
		for _, p := range off.Present(c.all, name) {
			c.line(p, "")
		}
	}
}

func (c switchCmd) previewOn(names []string) {
	for _, name := range names {
		s := c.ix.Find(name)
		fmt.Fprintf(c.stdout, "Turn on %s:\n", sanitizeLine(s.Name))
		for _, e := range s.Entries {
			note := off.Refuse(c.statePath, c.all, s.Name, e)
			if _, err := os.Lstat(e.Path); err == nil {
				note = "stays off: something else is in its place"
			} else if note != "" {
				note = "stays off: " + note
			}
			c.line(e.Path, note)
		}
	}
}

func (c switchCmd) run(title string, turnOff, turnOn []string) int {
	res := history.Switch(c.statePath, title, c.all, turnOff, turnOn)
	for _, name := range res.Off {
		fmt.Fprintf(c.stdout, "✓ Turned off %s\n", sanitizeLine(name))
	}
	for _, name := range res.On {
		fmt.Fprintf(c.stdout, "✓ Turned on %s\n", sanitizeLine(name))
	}
	for _, p := range res.Problems {
		fmt.Fprintf(c.stderr, "skillparcel: %s\n", sanitizeLine(p))
	}
	if res.Err != nil {
		fmt.Fprintf(c.stderr, "skillparcel: the change is done, but it cannot be undone: %s\n", sanitizeLine(res.Err.Error()))
		return 1
	}
	if len(res.Problems) > 0 {
		return 1
	}
	return 0
}

// uniqueNames drops repeats, also with another case.
func uniqueNames(names []string) []string {
	var out []string
	for _, n := range names {
		n = strings.ToLower(strings.TrimSpace(n))
		if !slices.Contains(out, n) {
			out = append(out, n)
		}
	}
	return out
}

func runOff(args []string, stdout, stderr io.Writer) int {
	c, code, ok := startSwitch("off", offHelpText, args, stdout, stderr)
	if !ok {
		return code
	}
	if len(c.args) == 0 {
		return usageError(stderr, "off requires a skill name")
	}
	var names []string
	for _, name := range uniqueNames(c.args) {
		switch {
		case !skills.ValidName(name):
			return c.fail(fmt.Errorf("%q is not a valid skill name", name))
		case len(off.Present(c.all, name)) > 0:
			names = append(names, name)
		case c.ix.Has(name):
			fmt.Fprintf(stdout, "%s is off already.\n", sanitizeLine(name))
		default:
			return c.fail(fmt.Errorf("%s is not in an agent folder", name))
		}
	}
	if len(names) == 0 {
		return 0
	}
	c.previewOff(names)
	if code, ok := c.confirm("Turn off? [y/N]: ", "Nothing changed."); !ok {
		return code
	}
	return c.run(history.Title("Turn off", names, names), names, nil)
}

func runOn(args []string, stdout, stderr io.Writer) int {
	c, code, ok := startSwitch("on", onHelpText, args, stdout, stderr)
	if !ok {
		return code
	}
	var names []string
	switch {
	case c.everything && len(c.args) > 0:
		return usageError(stderr, "cannot combine --all with a skill name")
	case c.everything:
		for _, s := range c.ix.Skills {
			names = append(names, s.Name)
		}
		if len(names) == 0 {
			fmt.Fprintln(stdout, "No skill is off.")
			return 0
		}
	case len(c.args) == 0:
		return usageError(stderr, "on requires a skill name or --all")
	default:
		for _, name := range uniqueNames(c.args) {
			switch {
			case c.ix.Has(name):
				names = append(names, c.ix.Find(name).Name)
			case len(off.Present(c.all, name)) > 0:
				fmt.Fprintf(stdout, "%s is on already.\n", sanitizeLine(name))
			default:
				return c.fail(fmt.Errorf("%s is not off", name))
			}
		}
		if len(names) == 0 {
			return 0
		}
	}
	c.previewOn(names)
	if code, ok := c.confirm("Turn on? [y/N]: ", "Nothing changed."); !ok {
		return code
	}
	return c.run(history.Title("Turn on", names, names), nil, names)
}

func runUse(args []string, stdout, stderr io.Writer) int {
	c, code, ok := startSwitch("use", useHelpText, args, stdout, stderr)
	if !ok {
		return code
	}
	if len(c.args) != 1 {
		return usageError(stderr, "use requires exactly 1 parcel name")
	}
	f, err := parcel.Load(c.statePath)
	if err != nil {
		return c.fail(err)
	}
	i := f.Index(c.args[0])
	if i < 0 {
		return c.fail(fmt.Errorf("there is no parcel %q", c.args[0]))
	}
	name := f.Parcels[i].Name
	turnOff, turnOn := f.Plan(i, c.ix, c.all)
	if len(turnOff)+len(turnOn) == 0 {
		fmt.Fprintf(stdout, "Nothing to change for parcel %s.\n", sanitizeLine(name))
		return 0
	}
	c.previewOn(turnOn)
	c.previewOff(turnOff)
	if code, ok := c.confirm(fmt.Sprintf("Use %s? [y/N]: ", sanitizeLine(name)), "Nothing changed."); !ok {
		return code
	}
	return c.run("Use "+name, turnOff, turnOn)
}

func runParcel(args []string, stdout, stderr io.Writer) int {
	c, code, ok := startSwitch("parcel", parcelHelpText, args, stdout, stderr)
	if !ok {
		return code
	}
	f, err := parcel.Load(c.statePath)
	if err != nil {
		return c.fail(err)
	}
	switch {
	case len(c.args) == 0:
		c.listParcels(f)
		return 0
	case c.args[0] == "save":
		if len(c.args) < 3 {
			return usageError(stderr, "parcel save requires a name and at least 1 skill")
		}
		return c.saveParcel(f, c.args[1], uniqueNames(c.args[2:]))
	case c.args[0] == "delete":
		if len(c.args) != 2 {
			return usageError(stderr, "parcel delete requires exactly 1 parcel name")
		}
		return c.deleteParcel(f, c.args[1])
	}
	return usageError(stderr, fmt.Sprintf("unknown parcel command %q", c.args[0]))
}

func (c switchCmd) listParcels(f parcel.File) {
	if len(f.Parcels) == 0 {
		fmt.Fprintln(c.stdout, "No parcels yet. A parcel is a named group of skills.")
		fmt.Fprintln(c.stdout, "Make one with 'skillparcel parcel save NAME SKILL...'.")
		return
	}
	words := map[parcel.Status]string{parcel.On: "on", parcel.Off: "off", parcel.Missing: "missing"}
	for _, p := range f.Parcels {
		on := 0
		var lines []string
		for _, name := range p.Skills {
			status := parcel.StatusOf(c.ix, c.all, name)
			if status == parcel.On {
				on++
			}
			lines = append(lines, fmt.Sprintf("  %s  %s", sanitizeLine(name), words[status]))
		}
		fmt.Fprintf(c.stdout, "%s  %d of %d on\n", sanitizeLine(p.Name), on, len(p.Skills))
		for _, l := range lines {
			fmt.Fprintln(c.stdout, l)
		}
	}
}

func (c switchCmd) saveParcel(f parcel.File, name string, list []string) int {
	if err := parcel.CheckName(name); err != nil {
		return c.fail(err)
	}
	verb := "Make"
	var old []string
	if i := f.Index(name); i >= 0 {
		verb, old = "Replace", f.Parcels[i].Skills
	}
	for _, s := range list {
		// A missing skill stays in a parcel that has it already.
		if !slices.Contains(old, s) && parcel.StatusOf(c.ix, c.all, s) == parcel.Missing {
			return c.fail(fmt.Errorf("there is no skill %q", s))
		}
	}
	fmt.Fprintf(c.stdout, "%s parcel %s: %s\n", verb, sanitizeLine(name), sanitizeLine(strings.Join(list, ", ")))
	if code, ok := c.confirm("Save? [y/N]: ", "Nothing changed."); !ok {
		return code
	}
	return c.changeParcels(func(f *parcel.File) error {
		return f.Put("", parcel.Parcel{Name: name, Skills: list})
	}, "✓ Saved parcel "+name)
}

func (c switchCmd) deleteParcel(f parcel.File, name string) int {
	i := f.Index(name)
	if i < 0 {
		return c.fail(fmt.Errorf("there is no parcel %q", name))
	}
	name = f.Parcels[i].Name
	fmt.Fprintf(c.stdout, "Delete parcel %s. Its skills stay.\n", sanitizeLine(name))
	if code, ok := c.confirm("Delete? [y/N]: ", "Nothing changed."); !ok {
		return code
	}
	return c.changeParcels(func(f *parcel.File) error {
		if i := f.Index(name); i >= 0 {
			f.Parcels = slices.Delete(f.Parcels, i, i+1)
		}
		return nil
	}, "✓ Deleted parcel "+name)
}

// changeParcels reads the file again, so an answer that takes long does not
// undo another change.
func (c switchCmd) changeParcels(change func(*parcel.File) error, done string) int {
	f, err := parcel.Load(c.statePath)
	if err == nil {
		err = change(&f)
	}
	if err == nil {
		err = parcel.Save(c.statePath, f)
	}
	if err != nil {
		return c.fail(err)
	}
	fmt.Fprintln(c.stdout, sanitizeLine(done))
	return 0
}

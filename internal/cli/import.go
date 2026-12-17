package cli

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"

	"github.com/zaki2993/skillparcel/internal/skills"
	"github.com/zaki2993/skillparcel/internal/store"
)

const importHelpText = `Usage:
  skillparcel import

Find the skills that are already in your agents' folders, and share the
ones you choose with your other agents. If two folders hold different
versions of one skill, Skillparcel shows both, and you choose one.

Skillparcel shows where the copies go and asks before it writes anything.
The original stays where it is, and Skillparcel never changes or removes it.
`

// candidate is one version of a skill found in the agents' folders.
type candidate struct {
	skill *skills.Skill
	paths []string // The folders that hold this version.
}

func runImport(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("import", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(stdout, importHelpText)
			return 0
		}
		return usageError(stderr, err.Error())
	}
	if fs.NArg() > 0 {
		return usageError(stderr, fmt.Sprintf("import takes no arguments, got %q", fs.Arg(0)))
	}

	s, code := loadSession(stderr)
	if code != 0 {
		return code
	}
	if !s.chosen() {
		fmt.Fprintln(stderr, "skillparcel: choose your agents first. Run 'skillparcel agents' in a terminal.")
		return 1
	}
	statePath, state, code := loadRecords(stderr)
	if code != 0 {
		return code
	}

	found, skipped := s.findSkills(state.Skills)
	if len(found) == 0 && len(skipped) == 0 {
		fmt.Fprintln(stdout, "Found no skills in your agents' folders.")
		return 0
	}
	writeFound(stdout, s.home, found, skipped)
	if len(found) == 0 {
		return 0
	}

	list := make([]*skills.Skill, len(found))
	labels := make([]string, len(found))
	for i, c := range found {
		list[i] = c.skill
		labels[i] = fmt.Sprintf("%s  %s  %s", clean(c.skill.Name), c.skill.Hash[:12], clean(short(s.home, c.paths[0])))
	}
	picked, code := pickSkills(stdout, stderr, "Choose the skills to import", "Import", list, labels)
	if picked == nil {
		return code
	}
	return s.installAll(stdout, stderr, statePath, picked, "Skillparcel records each skill. The originals stay as they are.", "Import")
}

// pickSkills lets the user choose skills from list, one version per name.
// labels holds the text for each entry. verb names the action in messages.
// If nothing was chosen, picked is nil and code is the exit code.
func pickSkills(stdout, stderr io.Writer, title, verb string, list []*skills.Skill, labels []string) (picked []*skills.Skill, code int) {
	done := strings.ToLower(verb) + "ed"
	if !interactive() {
		fmt.Fprintf(stderr, "skillparcel: Skillparcel needs a terminal to let you choose the skills. Nothing was %s.\n", done)
		return nil, 1
	}
	options := make([]skillOption, len(list))
	for i := range list {
		options[i] = skillOption{ID: strconv.Itoa(i), Label: labels[i]}
	}
	check := func(ids []string) error {
		if len(ids) == 0 {
			return errors.New("select at least one skill")
		}
		var names []string
		for _, id := range ids {
			i, err := strconv.Atoi(id)
			if err != nil || i < 0 || i >= len(list) {
				return fmt.Errorf("unknown entry %q", id)
			}
			name := list[i].Name
			if slices.Contains(names, name) {
				return fmt.Errorf("choose one version of %s", name)
			}
			names = append(names, name)
		}
		return nil
	}
	fmt.Fprintln(stdout)
	ids, ok, err := chooseList(title, options, check)
	if err != nil {
		fmt.Fprintf(stderr, "skillparcel: cannot show the skill list: %v\n", err)
		return nil, 1
	}
	if !ok {
		fmt.Fprintf(stdout, "Canceled. Nothing was %s.\n", done)
		return nil, 0
	}
	if err := check(ids); err != nil {
		fmt.Fprintf(stderr, "skillparcel: %v. Nothing was %s.\n", err, done)
		return nil, 1
	}
	for i, skill := range list {
		if slices.Contains(ids, strconv.Itoa(i)) {
			picked = append(picked, skill)
		}
	}
	return picked, 0
}

// installAll shows the preview of each skill and asks once. Then it
// installs and records each skill. note follows the previews.
func (s *session) installAll(stdout, stderr io.Writer, statePath string, picked []*skills.Skill, note, verb string) int {
	done := strings.TrimSuffix(strings.ToLower(verb), "e") + "ed"
	var names []string
	allPlans := make([][]plan, len(picked))
	for i, skill := range picked {
		fmt.Fprintln(stdout)
		allPlans[i], _, _ = s.plans(skill)
		s.writePreview(stdout, skill, allPlans[i])
		names = append(names, skill.Name)
	}
	fmt.Fprintf(stdout, "\n%s\n\n", note)
	ok, err := confirm(fmt.Sprintf("%s %s?", verb, clean(strings.Join(names, ", "))), verb)
	if err != nil {
		fmt.Fprintf(stderr, "skillparcel: cannot ask for your approval: %v\nNothing was %s.\n", err, done)
		return 1
	}
	if !ok {
		fmt.Fprintf(stdout, "Canceled. Nothing was %s.\n", done)
		return 0
	}

	failed := false
	s.recorded = nil
	for i, skill := range picked {
		results, f := s.apply(stdout, skill, allPlans[i])
		failed = failed || f
		// A record without any copy would only list skips.
		if !slices.ContainsFunc(results, func(r store.Result) bool { return r.Installed }) {
			fmt.Fprintf(stdout, "No agent got %s, so Skillparcel did not record it.\n", clean(skill.Name))
			continue
		}
		if err := saveResults(statePath, skill, allPlans[i], results, true); err != nil {
			fmt.Fprintf(stderr, "skillparcel: the files are in place, but Skillparcel cannot save its install records: %v\n", err)
			return 1
		}
		s.recorded = append(s.recorded, skill)
		fmt.Fprintf(stdout, "Added %s to Skillparcel's records.\n", clean(skill.Name))
	}
	if failed {
		fmt.Fprintln(stderr, "skillparcel: some agents did not get their skills. Fix the problems above, then try again.")
		return 1
	}
	return 0
}

// findSkills scans the folders of all known agents. It groups identical
// copies and leaves out copies that Skillparcel made. skipped lists the
// entries that are not valid skills, with the reason.
func (s *session) findSkills(records []store.SkillRecord) (found []candidate, skipped []string) {
	var owned, folders []string
	for _, r := range records {
		owned = append(owned, r.Owned...)
	}
	for _, a := range s.all {
		for _, f := range a.Folders {
			if !slices.Contains(folders, f) {
				folders = append(folders, f)
			}
		}
	}
	for _, f := range skills.Scan(folders) {
		switch {
		case f.Err != nil:
			reason, _, _ := strings.Cut(f.Err.Error(), "\n")
			skipped = append(skipped, short(s.home, f.Path)+": "+reason)
		case slices.Contains(owned, f.Real):
			// Skillparcel made this copy, so it already has a record.
		default:
			i := slices.IndexFunc(found, func(c candidate) bool {
				return c.skill.Name == f.Skill.Name && c.skill.Hash == f.Skill.Hash
			})
			if i < 0 {
				found = append(found, candidate{skill: f.Skill})
				i = len(found) - 1
			}
			found[i].paths = append(found[i].paths, f.Path)
		}
	}
	slices.SortStableFunc(found, func(a, b candidate) int { return strings.Compare(a.skill.Name, b.skill.Name) })
	return found, skipped
}

// writeFound lists the skills found, with every folder that holds each
// version, and the entries that are not valid skills.
func writeFound(stdout io.Writer, home string, found []candidate, skipped []string) {
	if len(found) > 0 {
		fmt.Fprintln(stdout, "Skills in your agents' folders:")
		var buf bytes.Buffer
		tw := tabwriter.NewWriter(&buf, 0, 0, 2, ' ', 0)
		for _, c := range found {
			var paths []string
			for _, p := range c.paths {
				paths = append(paths, short(home, p))
			}
			fmt.Fprintf(tw, "  %s\t%s\t%s\n", clean(c.skill.Name), c.skill.Hash[:12], clean(strings.Join(paths, ", ")))
		}
		tw.Flush()
		fmt.Fprint(stdout, buf.String())
		var differ []string
		for i := 1; i < len(found); i++ {
			if name := found[i].skill.Name; name == found[i-1].skill.Name && !slices.Contains(differ, name) {
				differ = append(differ, name)
				fmt.Fprintf(stdout, "The copies of %s differ. Choose one version.\n", clean(name))
			}
		}
	} else {
		fmt.Fprintln(stdout, "Found no valid skills in your agents' folders.")
	}
	if len(skipped) > 0 {
		fmt.Fprintln(stdout, "\nNot valid skills:")
		for _, line := range skipped {
			fmt.Fprintf(stdout, "  %s\n", clean(line))
		}
	}
}

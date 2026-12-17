package cli

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strings"

	"github.com/zaki2993/skillparcel/internal/agents"
	"github.com/zaki2993/skillparcel/internal/skills"
	"github.com/zaki2993/skillparcel/internal/store"
)

const removeHelpText = `Usage:
  skillparcel remove [name...]

Remove skills that Skillparcel installed. Skillparcel shows which copies it
deletes and which agents lose access, then asks before it changes anything.

It deletes only copies that it made and that nobody changed. Copies with
local edits and copies that Skillparcel did not make stay in place. Then
Skillparcel removes the skill from its records.

Without a name, choose the skills from a list.
`

// removal is the plan for one install record.
type removal struct {
	record store.SkillRecord
	copies []copyPlan
}

// copyPlan tells what happens to one copy of a skill.
type copyPlan struct {
	path   string
	real   string         // The path with links resolved, or path if the copy is gone.
	agents []agents.Agent // The recorded agents that use this copy.
	delete bool
	note   string
}

func runRemove(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("remove", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(stdout, removeHelpText)
			return 0
		}
		return usageError(stderr, err.Error())
	}

	s, code := loadSession(stderr)
	if code != 0 {
		return code
	}
	statePath, state, code := loadRecords(stderr)
	if code != 0 {
		return code
	}

	names := fs.Args()
	if len(names) == 0 {
		if !interactive() {
			return usageError(stderr, "remove needs a skill name, for example: skillparcel remove my-skill")
		}
		if len(state.Skills) == 0 {
			fmt.Fprintln(stdout, "Skillparcel has not installed any skills. Nothing to remove.")
			return 0
		}
		var options []string
		for _, r := range state.Skills {
			if !slices.Contains(options, r.Name) {
				options = append(options, r.Name)
			}
		}
		slices.Sort(options)
		picked, ok, err := chooseSkills(options)
		if err != nil {
			fmt.Fprintf(stderr, "skillparcel: cannot show the skill list: %v\n", err)
			return 1
		}
		if !ok {
			fmt.Fprintln(stdout, "Canceled. Nothing was removed.")
			return 0
		}
		names = picked
	}
	names = slices.Compact(slices.Sorted(slices.Values(names)))

	var records []store.SkillRecord
	for _, name := range names {
		found := false
		for _, r := range state.Skills {
			if r.Name == name {
				records = append(records, r)
				found = true
			}
		}
		if !found {
			fmt.Fprintf(stderr, "skillparcel: Skillparcel has no record of a skill named %q. Nothing was removed.\nRun 'skillparcel list' to see your skills.\n", clean(name))
			return 1
		}
	}
	return s.removeRecords(stdout, stderr, statePath, records)
}

// removeRecords shows what happens to the copies of each record, asks
// once, then deletes the copies and forgets the records.
func (s *session) removeRecords(stdout, stderr io.Writer, statePath string, records []store.SkillRecord) int {
	var removals []removal
	var names []string
	for _, r := range records {
		removals = append(removals, s.planRemoval(r))
		if !slices.Contains(names, r.Name) {
			names = append(names, r.Name)
		}
	}

	s.writeRemovePreview(stdout, removals)

	if !interactive() {
		fmt.Fprintln(stderr, "skillparcel: Skillparcel needs a terminal to ask for your approval. Nothing was removed.")
		return 1
	}
	fmt.Fprintln(stdout)
	ok, err := confirm(fmt.Sprintf("Remove %s?", clean(strings.Join(names, ", "))), "Remove")
	if err != nil {
		fmt.Fprintf(stderr, "skillparcel: cannot ask for your approval: %v\nNothing was removed.\n", err)
		return 1
	}
	if !ok {
		fmt.Fprintln(stdout, "Canceled. Nothing was removed.")
		return 0
	}

	done, failed := s.applyRemovals(stdout, removals)
	if err := forget(statePath, done); err != nil {
		fmt.Fprintf(stderr, "skillparcel: cannot save the install records: %v\n", err)
		return 1
	}
	for _, name := range names {
		if slices.ContainsFunc(done, func(r store.SkillRecord) bool { return r.Name == name }) {
			fmt.Fprintf(stdout, "Removed %s from Skillparcel's records.\n", clean(name))
		}
	}
	if failed {
		fmt.Fprintln(stderr, "skillparcel: Skillparcel could not delete every copy, so it kept those skills in its records. Fix the problem, then run remove again.")
		return 1
	}
	return 0
}

// planRemoval decides what happens to each copy in record r. It deletes
// only an unchanged copy that Skillparcel made in a known skills folder.
func (s *session) planRemoval(r store.SkillRecord) removal {
	rm := removal{record: r}
	// Two paths can lead to one folder, so compare real paths.
	add := func(path string) *copyPlan {
		real, err := filepath.EvalSymlinks(path)
		if err != nil {
			real = path
		}
		for i := range rm.copies {
			if rm.copies[i].real == real {
				return &rm.copies[i]
			}
		}
		rm.copies = append(rm.copies, copyPlan{path: path, real: real})
		return &rm.copies[len(rm.copies)-1]
	}
	for _, a := range s.all {
		if res, ok := r.Results[a.Command]; ok && res.Installed {
			c := add(res.Path)
			c.agents = append(c.agents, a)
		}
	}
	for _, path := range r.Owned {
		add(path)
	}

	for i := range rm.copies {
		c := &rm.copies[i]
		state, err := skills.Compare(c.path, r.Hash)
		if err == nil && state == skills.Missing {
			c.note = "already gone"
			continue
		}
		if err == nil && state == skills.Link {
			c.note = "keep, a link replaced the copy"
			continue
		}
		// A linked skills folder can lead back to the folder the skill came from.
		if src, err := filepath.EvalSymlinks(r.Source); err == nil && c.real == src {
			c.note = "keep, it is the original source folder"
			continue
		}
		// A link can lead an owned path to a folder that Skillparcel did not make.
		if !slices.Contains(r.Owned, c.real) {
			c.note = "keep, Skillparcel did not make this copy"
			continue
		}
		known := slices.ContainsFunc(s.all, func(a agents.Agent) bool { return agents.Reads(a, filepath.Dir(c.path)) })
		if !filepath.IsAbs(c.path) || filepath.Base(c.path) != r.Name || !known {
			c.note = "keep, it is not in a known skills folder"
			continue
		}
		switch {
		case err != nil:
			c.note = "keep, cannot check it: " + err.Error()
		case state == skills.Same:
			c.delete = true
			c.note = "delete"
		case state == skills.Changed:
			c.note = "keep, it has local edits"
		}
	}
	return rm
}

func (s *session) writeRemovePreview(stdout io.Writer, removals []removal) {
	var deleted []string
	for _, rm := range removals {
		for _, c := range rm.copies {
			if c.delete {
				deleted = append(deleted, c.real)
			}
		}
	}
	for i, rm := range removals {
		if i > 0 {
			fmt.Fprintln(stdout)
		}
		r := rm.record
		fmt.Fprintf(stdout, "Skill:    %s\n", clean(r.Name))
		fmt.Fprintf(stdout, "Source:   %s\n", clean(short(s.home, r.Source)))
		fmt.Fprintf(stdout, "Version:  %s\n", clean(r.Hash[:min(12, len(r.Hash))]))
		fmt.Fprintln(stdout, "Copies:")
		for _, c := range rm.copies {
			fmt.Fprintf(stdout, "  %s\n", clean(short(s.home, c.path)))
			if len(c.agents) > 0 {
				fmt.Fprintf(stdout, "    For %s: %s\n", agentNames(c.agents), clean(c.note))
			} else {
				fmt.Fprintf(stdout, "    %s\n", clean(c.note))
			}
		}
		if lost := s.loseAccess(r, deleted); len(lost) > 0 {
			fmt.Fprintf(stdout, "Agents that lose access: %s.\n", strings.Join(lost, ", "))
		} else {
			fmt.Fprintln(stdout, "No agent loses access.")
		}
	}
	fmt.Fprintln(stdout, "\nSkillparcel removes these skills from its records. The copies it keeps stay as they are.")
}

// loseAccess returns the agents that read a copy of the skill in r now and
// read none after the deletion of the copies in gone, which holds real
// paths. A copy counts only if it has a SKILL.md file. It leaves out agents
// that are not installed, unless the skill was installed for them.
func (s *session) loseAccess(r store.SkillRecord, gone []string) []string {
	var names []string
	for _, d := range s.detections {
		if d.State == agents.Absent && !slices.Contains(r.Agents, d.Agent.Command) {
			continue
		}
		before, after := false, false
		for _, folder := range d.Agent.Folders {
			file := filepath.Join(folder, r.Name, "SKILL.md")
			if !isFile(file) {
				continue
			}
			before = true
			// A link to a deleted copy, or to a file in it, gives no access after.
			real, err := filepath.EvalSymlinks(file)
			if err != nil || !slices.ContainsFunc(gone, func(g string) bool {
				return strings.HasPrefix(real, g+string(filepath.Separator))
			}) {
				after = true
			}
		}
		if before && !after {
			names = append(names, d.Agent.Name)
		}
	}
	return names
}

// applyRemovals deletes the planned copies. done lists the records whose
// copies are all gone. failed is true if any deletion failed.
func (s *session) applyRemovals(stdout io.Writer, removals []removal) (done []store.SkillRecord, failed bool) {
	for _, rm := range removals {
		ok := true
		for _, c := range rm.copies {
			if !c.delete {
				continue
			}
			if err := skills.Remove(c.path, rm.record.Hash, c.real); err != nil {
				owners := ""
				if len(c.agents) > 0 {
					owners = " for " + agentNames(c.agents)
				}
				fmt.Fprintf(stdout, "Could not delete %s%s: %s.\n", clean(short(s.home, c.path)), owners, clean(strings.TrimSuffix(err.Error(), ".")))
				ok = false
				continue
			}
			fmt.Fprintf(stdout, "Deleted %s.\n", clean(short(s.home, c.path)))
		}
		if ok {
			done = append(done, rm.record)
		} else {
			failed = true
		}
	}
	return done, failed
}

// forget removes the records in done from the state file. It reads the
// file again first, so it keeps records that another run saved meanwhile.
func forget(path string, done []store.SkillRecord) error {
	if len(done) == 0 {
		return nil
	}
	state, err := store.LoadState(path)
	if err != nil {
		return err
	}
	state.Skills = slices.DeleteFunc(state.Skills, func(r store.SkillRecord) bool {
		return slices.ContainsFunc(done, func(d store.SkillRecord) bool {
			return d.Name == r.Name && d.Source == r.Source && d.Hash == r.Hash
		})
	})
	return store.SaveState(path, state)
}

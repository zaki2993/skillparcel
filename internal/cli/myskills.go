package cli

import (
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/zaki2993/skillparcel/internal/agents"
	"github.com/zaki2993/skillparcel/internal/skills"
	"github.com/zaki2993/skillparcel/internal/store"
)

// The actions of the My skills screen.
const (
	actionShare  = "share"
	actionRepair = "repair"
	actionRemove = "remove"
	actionBack   = "back"
)

// mineRow is one row of the My skills list: a record, or a skill that
// Skillparcel did not install.
type mineRow struct {
	id, name, hash, status, detail string
}

// mySkills shows every skill in the agents' folders: the skills that
// Skillparcel recorded, and the skills that the agents had before. The user
// selects skills, then chooses an action. The list shows again after each
// action, until the user goes back.
func (s *session) mySkills(stdout, stderr io.Writer) int {
	failed := false
	for {
		statePath, state, code := loadRecords(stderr)
		if code != 0 {
			return code
		}
		records := state.Skills
		found := s.unmanaged(records)
		if len(records) == 0 && len(found) == 0 {
			fmt.Fprintln(stdout, "Your agents have no skills yet. Choose Add skills in the menu.")
			break
		}

		items, problems := s.missing(records, s.config.Agents)
		repairable := func(r store.SkillRecord) bool {
			return slices.ContainsFunc(items, func(it repairItem) bool { return sameRecord(it.record, r) })
		}
		var rows []mineRow
		for i, r := range records {
			status, detail := s.recordView(r, repairable(r), problems)
			rows = append(rows, mineRow{"r" + strconv.Itoa(i), r.Name, r.Hash, status, detail})
		}
		shareable := make([]bool, len(found))
		for i, c := range found {
			var status, detail string
			status, detail, shareable[i] = s.foundView(c, found, records)
			rows = append(rows, mineRow{"f" + strconv.Itoa(i), c.skill.Name, c.skill.Hash, status, detail})
		}

		// parse returns the record or the found skill of a row ID.
		parse := func(id string) (r *store.SkillRecord, c *candidate, i int) {
			if len(id) < 2 {
				return nil, nil, -1
			}
			i, err := strconv.Atoi(id[1:])
			switch {
			case err != nil || i < 0:
			case id[0] == 'r' && i < len(records):
				return &records[i], nil, i
			case id[0] == 'f' && i < len(found):
				return nil, &found[i], i
			}
			return nil, nil, -1
		}
		check := func(ids []string) error {
			if len(ids) == 0 {
				return errors.New("select at least one skill")
			}
			var list []*skills.Skill
			for _, id := range ids {
				if _, c, _ := parse(id); c != nil {
					list = append(list, c.skill)
				}
			}
			return oneVersion(list)
		}
		fmt.Fprintln(stdout)
		ids, ok, err := chooseList("My skills", rowOptions(rows), check)
		if err != nil {
			fmt.Fprintf(stderr, "skillparcel: cannot show the skill list: %v\n", err)
			return 1
		}
		if !ok {
			break
		}
		if err := check(ids); err != nil {
			fmt.Fprintf(stderr, "skillparcel: %v.\n", err)
			continue
		}

		var chosen []store.SkillRecord
		var picked, share []*skills.Skill
		for _, id := range ids {
			r, c, i := parse(id)
			switch {
			case r != nil:
				chosen = append(chosen, *r)
			case c != nil:
				picked = append(picked, c.skill)
				if shareable[i] {
					share = append(share, c.skill)
				}
			}
		}
		fix := slices.DeleteFunc(slices.Clone(chosen), func(r store.SkillRecord) bool { return !repairable(r) })

		var actions []skillOption
		if len(share) > 0 {
			actions = append(actions, skillOption{ID: actionShare, Label: "Share " + count(len(share)) + " with your other agents"})
		}
		if len(fix) > 0 {
			actions = append(actions, skillOption{ID: actionRepair, Label: "Repair the missing copies of " + count(len(fix))})
		}
		if len(chosen) > 0 {
			label := "Remove " + count(len(chosen))
			if len(picked) > 0 {
				label += " that Skillparcel installed"
			}
			actions = append(actions, skillOption{ID: actionRemove, Label: label})
		}
		actions = append(actions, skillOption{ID: actionBack, Label: "Back to the list"})
		action, ok, err := chooseAction("What do you want to do?", actions)
		if err != nil {
			fmt.Fprintf(stderr, "skillparcel: cannot show the actions: %v\n", err)
			return 1
		}
		if !ok || action == actionBack {
			continue
		}

		fmt.Fprintln(stdout)
		switch action {
		case actionShare:
			code = s.installAll(stdout, stderr, statePath, share, "Skillparcel records each skill. The originals stay as they are.", "Share")
		case actionRepair:
			code = s.repair(stdout, stderr, statePath, fix, s.config.Agents)
		case actionRemove:
			code = s.removeRecords(stdout, stderr, statePath, chosen)
		}
		// The action printed its result. Show the list again.
		if code != 0 {
			failed = true
		}
	}
	if failed {
		return 1
	}
	return 0
}

// rowOptions turns rows into list options, sorted by name. Huh selects
// every option with the same label at once, so each label is unique: a
// name with more than one row shows its version.
func rowOptions(rows []mineRow) []skillOption {
	rows = slices.Clone(rows)
	slices.SortStableFunc(rows, func(a, b mineRow) int { return strings.Compare(a.name, b.name) })
	names := make([]string, len(rows))
	width := 0
	for i, r := range rows {
		names[i] = clean(r.name)
		if slices.ContainsFunc(rows, func(o mineRow) bool { return o.name == r.name && o.id != r.id }) {
			names[i] += " " + r.hash[:min(7, len(r.hash))]
		}
		width = max(width, lipgloss.Width(names[i]))
	}
	var options []skillOption
	var labels []string
	for i, r := range rows {
		label := names[i] + strings.Repeat(" ", width-lipgloss.Width(names[i])) + "  " + r.status
		for n := 2; slices.Contains(labels, label); n++ {
			label = fmt.Sprintf("%s (%d)", strings.TrimSuffix(label, fmt.Sprintf(" (%d)", n-1)), n)
		}
		labels = append(labels, label)
		options = append(options, skillOption{ID: r.id, Label: label, Detail: r.detail})
	}
	return options
}

// recordView returns the row status and the detail of a recorded skill.
// repairable tells that Repair can put back a missing copy. problems are
// the repair problems of all records.
func (s *session) recordView(r store.SkillRecord, repairable bool, problems []string) (status, detail string) {
	lines := []string{"Source: " + clean(short(s.home, r.Source))}
	if r.Revision != "" {
		lines = append(lines, "Commit: "+clean(r.Revision))
	}
	lines = append(lines, "Version: "+clean(r.Hash[:min(12, len(r.Hash))]))
	have, total := 0, 0
	for _, a := range s.all {
		if !slices.Contains(r.Agents, a.Command) {
			continue
		}
		total++
		symbol, path, note := s.access(r, a)
		if symbol == "✓" {
			have++
		}
		line := fmt.Sprintf("%s %s  %s", symbol, a.Name, clean(short(s.home, path)))
		if note != "" {
			line += "  (" + clean(note) + ")"
		}
		lines = append(lines, line)
	}
	for _, p := range problems {
		if strings.HasPrefix(p, clean(r.Name)+" ") || strings.HasPrefix(p, clean(r.Name)+":") {
			lines = append(lines, "Cannot repair: "+p)
		}
	}
	switch {
	case have == total:
		status = fmt.Sprintf("✓ %d of %d agents", have, total)
	case repairable:
		status = fmt.Sprintf("%d of %d agents · repair needed", have, total)
	default:
		status = fmt.Sprintf("%d of %d agents · see details", have, total)
	}
	return status, strings.Join(lines, "\n")
}

// foundView returns the row status and the detail of a skill that
// Skillparcel did not install. shareable tells that Share gives another
// agent a new copy. found and records tell when another version exists.
func (s *session) foundView(c candidate, found []candidate, records []store.SkillRecord) (status, detail string, shareable bool) {
	var readers, paths []string
	for _, p := range c.paths {
		paths = append(paths, short(s.home, p))
		for _, a := range s.all {
			if slices.Contains(s.config.Agents, a.Command) && agents.Reads(a, filepath.Dir(p)) && !slices.Contains(readers, a.Name) {
				readers = append(readers, a.Name)
			}
		}
	}
	lines := []string{
		"Skillparcel did not install this skill. It never changes or removes it.",
		"Folder: " + clean(strings.Join(paths, ", ")),
		"Version: " + c.skill.Hash[:12],
	}
	_, newCopies, _ := s.plans(c.skill)
	shareable = newCopies > 0
	switch {
	case shareable && len(readers) > 0:
		status = "not shared · only " + strings.Join(readers, ", ")
	case shareable:
		status = "not shared · none of your agents reads it"
	case len(readers) == len(s.config.Agents):
		status = "✓ all your agents read it"
	default:
		status = "cannot share · see details"
		lines = append(lines, "Your other agents already have a different skill with this name.")
	}
	if slices.ContainsFunc(found, func(o candidate) bool { return o.skill.Name == c.skill.Name && o.skill.Hash != c.skill.Hash }) ||
		slices.ContainsFunc(records, func(r store.SkillRecord) bool { return r.Name == c.skill.Name && r.Hash != c.skill.Hash }) {
		// The row shows the version, so only the detail tells.
		lines = append(lines, "Another folder holds a different version. Share only one.")
	}
	return status, strings.Join(lines, "\n"), shareable
}

// unmanaged returns the skills in the agents' folders that Skillparcel did
// not install. It leaves out the folders that a record already names, as
// its source or as an agent's copy.
func (s *session) unmanaged(records []store.SkillRecord) []candidate {
	var known []string
	add := func(p string) {
		if p == "" {
			return
		}
		known = append(known, filepath.Clean(p))
		if real, err := filepath.EvalSymlinks(p); err == nil {
			known = append(known, real)
		}
	}
	for _, r := range records {
		add(r.Source)
		for _, res := range r.Results {
			if res.Installed {
				add(res.Path)
			}
		}
	}
	isKnown := func(p string) bool {
		real, err := filepath.EvalSymlinks(p)
		return slices.Contains(known, filepath.Clean(p)) || (err == nil && slices.Contains(known, real))
	}
	found, _ := s.findSkills(records)
	return slices.DeleteFunc(found, func(c candidate) bool {
		return !slices.ContainsFunc(c.paths, func(p string) bool { return !isKnown(p) })
	})
}

// oneVersion reports an error if list holds two versions of one skill.
func oneVersion(list []*skills.Skill) error {
	var names []string
	for _, skill := range list {
		if slices.Contains(names, skill.Name) {
			return fmt.Errorf("choose one version of %s", clean(skill.Name))
		}
		names = append(names, skill.Name)
	}
	return nil
}

// count returns "1 skill" or "n skills".
func count(n int) string {
	if n == 1 {
		return "1 skill"
	}
	return strconv.Itoa(n) + " skills"
}

// hintFound tells the user about skills that the agents had before
// Skillparcel and that another agent could get.
func (s *session) hintFound(stdout io.Writer) {
	path, err := store.StatePath()
	if err != nil {
		return
	}
	state, err := store.LoadState(path)
	if err != nil {
		return
	}
	n := 0
	for _, c := range s.unmanaged(state.Skills) {
		if _, newCopies, _ := s.plans(c.skill); newCopies > 0 {
			n++
		}
	}
	switch {
	case n == 1:
		fmt.Fprintln(stdout, "One agent already has a skill that your other agents lack. Open My skills to share it.")
	case n > 1:
		fmt.Fprintf(stdout, "Your agents already have %d skills that your other agents lack. Open My skills to share them.\n", n)
	}
}

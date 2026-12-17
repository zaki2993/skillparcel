package cli

import (
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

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

// mySkills shows every skill in the agents' folders: the skills that
// Skillparcel recorded, and the skills that the agents had before. The user
// selects skills, then chooses an action. The list shows again after each
// action, until the user goes back.
func (s *session) mySkills(stdout, stderr io.Writer) int {
	failed := false
	exit := func() int {
		if failed {
			return 1
		}
		return 0
	}
	for {
		statePath, state, code := loadRecords(stderr)
		if code != 0 {
			return code
		}
		records := slices.Clone(state.Skills)
		slices.SortStableFunc(records, func(a, b store.SkillRecord) int { return strings.Compare(a.Name, b.Name) })
		found := s.unmanaged(records)
		if len(records) == 0 && len(found) == 0 {
			fmt.Fprintln(stdout, "Your agents have no skills yet. Choose Add skills in the menu.")
			return exit()
		}

		width := 0
		for _, r := range records {
			width = max(width, len(clean(r.Name)))
		}
		for _, c := range found {
			width = max(width, len(clean(c.skill.Name)))
		}
		var options []skillOption
		for i, r := range records {
			status, detail := s.recordView(r)
			options = append(options, skillOption{
				ID:     "r" + strconv.Itoa(i),
				Label:  fmt.Sprintf("%-*s  %s", width, clean(r.Name), status),
				Detail: detail,
			})
		}
		for i, c := range found {
			status, detail := s.foundView(c, found)
			options = append(options, skillOption{
				ID:     "f" + strconv.Itoa(i),
				Label:  fmt.Sprintf("%-*s  %s", width, clean(c.skill.Name), status),
				Detail: detail,
			})
		}
		check := func(ids []string) error {
			if len(ids) == 0 {
				return errors.New("select at least one skill")
			}
			var list []*skills.Skill
			for _, id := range ids {
				if i, err := strconv.Atoi(id[1:]); err == nil && id[0] == 'f' && i < len(found) {
					list = append(list, found[i].skill)
				}
			}
			return oneVersion(list)
		}
		fmt.Fprintln(stdout)
		ids, ok, err := chooseList("My skills", options, check)
		if err != nil {
			fmt.Fprintf(stderr, "skillparcel: cannot show the skill list: %v\n", err)
			return 1
		}
		if !ok {
			return exit()
		}
		if err := check(ids); err != nil {
			fmt.Fprintf(stderr, "skillparcel: %v.\n", err)
			failed = true
			continue
		}

		var chosen []store.SkillRecord
		var names []string
		var picked []*skills.Skill
		for _, id := range ids {
			i, _ := strconv.Atoi(id[1:])
			if id[0] == 'r' {
				chosen = append(chosen, records[i])
				if !slices.Contains(names, records[i].Name) {
					names = append(names, records[i].Name)
				}
			} else {
				picked = append(picked, found[i].skill)
			}
		}

		var actions []skillOption
		if len(picked) > 0 {
			actions = append(actions, skillOption{ID: actionShare, Label: "Share " + count(len(picked)) + " with your other agents"})
		}
		if len(chosen) > 0 {
			if items, _ := s.missing(chosen, s.config.Agents); len(items) > 0 {
				actions = append(actions, skillOption{ID: actionRepair, Label: "Repair the missing copies of " + count(len(items))})
			}
			label := "Remove " + count(len(names))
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
		code = 0
		switch action {
		case actionShare:
			code = s.installAll(stdout, stderr, statePath, picked, "Skillparcel records each skill. The originals stay as they are.", "Import")
		case actionRepair:
			code = s.repair(stdout, stderr, statePath, chosen, s.config.Agents)
		case actionRemove:
			code = runRemove(names, stdout, stderr)
		}
		// The action printed its result. Show the list again.
		if code != 0 {
			failed = true
		}
	}
}

// recordView returns the row status and the detail of a recorded skill.
func (s *session) recordView(r store.SkillRecord) (status, detail string) {
	lines := []string{"Source: " + clean(short(s.home, r.Source))}
	if r.Revision != "" {
		lines = append(lines, "Commit: "+clean(r.Revision))
	}
	lines = append(lines, "Version: "+clean(r.Hash[:min(12, len(r.Hash))]))
	have, total, missing, unsure := 0, 0, 0, 0
	for _, a := range s.all {
		if !slices.Contains(r.Agents, a.Command) {
			continue
		}
		total++
		symbol, path, note := s.access(r, a)
		switch symbol {
		case "✓":
			have++
		case "✗":
			missing++
		default:
			unsure++
		}
		line := fmt.Sprintf("%s %s  %s", symbol, a.Name, clean(short(s.home, path)))
		if note != "" {
			line += "  (" + clean(note) + ")"
		}
		lines = append(lines, line)
	}
	status = fmt.Sprintf("✓ %d of %d agents", have, total)
	if missing > 0 {
		status += " · repair needed"
	} else if unsure > 0 {
		status += " · see details"
	}
	return status, strings.Join(lines, "\n")
}

// foundView returns the row status and the detail of a skill that
// Skillparcel did not install. found holds every such skill, so that the
// detail can tell when versions differ.
func (s *session) foundView(c candidate, found []candidate) (status, detail string) {
	var readers []string
	var paths []string
	for _, p := range c.paths {
		paths = append(paths, short(s.home, p))
		for _, a := range s.all {
			if slices.Contains(s.config.Agents, a.Command) && agents.Reads(a, filepath.Dir(p)) && !slices.Contains(readers, a.Name) {
				readers = append(readers, a.Name)
			}
		}
	}
	status = "not shared"
	if len(readers) > 0 {
		status += " · only " + strings.Join(readers, ", ")
	}
	lines := []string{
		"Skillparcel did not install this skill. It never changes or removes it.",
		"Folder: " + clean(strings.Join(paths, ", ")),
		"Version: " + c.skill.Hash[:12],
	}
	if slices.ContainsFunc(found, func(o candidate) bool { return o.skill.Name == c.skill.Name && o.skill.Hash != c.skill.Hash }) {
		status += " · versions differ"
		lines = append(lines, "Another folder holds a different version. Share only one.")
	}
	return status, strings.Join(lines, "\n")
}

// unmanaged returns the skills in the agents' folders that Skillparcel did
// not install. It leaves out the source folders of recorded skills: the
// record already covers them.
func (s *session) unmanaged(records []store.SkillRecord) []candidate {
	found, _ := s.findSkills(records)
	return slices.DeleteFunc(found, func(c candidate) bool {
		return !slices.ContainsFunc(c.paths, func(p string) bool {
			return !slices.ContainsFunc(records, func(r store.SkillRecord) bool {
				return r.Hash == c.skill.Hash && filepath.Clean(r.Source) == filepath.Clean(p)
			})
		})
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
// Skillparcel, if there are any.
func (s *session) hintFound(stdout io.Writer) {
	path, err := store.StatePath()
	if err != nil {
		return
	}
	state, err := store.LoadState(path)
	if err != nil {
		return
	}
	found := s.unmanaged(state.Skills)
	var names []string
	for _, c := range found {
		if !slices.Contains(names, c.skill.Name) {
			names = append(names, c.skill.Name)
		}
	}
	if len(names) > 0 {
		fmt.Fprintf(stdout, "Your agents already have %s that Skillparcel did not install. Open My skills to share them with your other agents.\n", count(len(names)))
	}
}

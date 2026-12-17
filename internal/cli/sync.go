package cli

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/zaki2993/skillparcel/internal/agents"
	"github.com/zaki2993/skillparcel/internal/catalog"
	"github.com/zaki2993/skillparcel/internal/github"
	"github.com/zaki2993/skillparcel/internal/skills"
	"github.com/zaki2993/skillparcel/internal/store"
)

const syncHelpText = `Usage:
  skillparcel sync

Give each of your agents the saved skills that it should have and does not
have now. Skillparcel installs the approved version of each skill, from its
cache or from the original source, and checks the files first.

Skillparcel shows each repair and asks before it writes anything. It skips
an agent that already reads a skill with the same name, so copies with
local edits stay as they are. Removed skills, and skills that you did not
choose for an agent, stay absent.
`

// repairItem is one install record and the agents that should have a copy
// of it and have none now.
type repairItem struct {
	record store.SkillRecord
	agents []agents.Agent
}

func runSync(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("sync", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(stdout, syncHelpText)
			return 0
		}
		return usageError(stderr, err.Error())
	}
	if fs.NArg() > 0 {
		return usageError(stderr, fmt.Sprintf("sync takes no arguments, got %q", fs.Arg(0)))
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
	return s.repair(stdout, stderr, statePath, state.Skills, s.config.Agents)
}

// missing returns, for each record, the agents in ids that should have the
// skill and read no entry with its name. An agent that reads such an entry
// keeps it, even if it differs. problems explains what Skillparcel cannot
// repair.
func (s *session) missing(records []store.SkillRecord, ids []string) (items []repairItem, problems []string) {
	for _, r := range records {
		if !validName(r.Name) {
			problems = append(problems, fmt.Sprintf("%s: its record has no valid name.", clean(r.Name)))
			continue
		}
		item := repairItem{record: r}
		for _, a := range s.all {
			if !slices.Contains(r.Agents, a.Command) || !slices.Contains(ids, a.Command) || !slices.Contains(s.config.Agents, a.Command) {
				continue
			}
			found, err := hasEntry(a, r.Name)
			if err != nil {
				problems = append(problems, fmt.Sprintf("%s for %s: %v.", clean(r.Name), a.Name, err))
			} else if !found {
				item.agents = append(item.agents, a)
			}
		}
		if len(item.agents) > 0 {
			items = append(items, item)
		}
	}
	// Two saved versions of one skill cannot share a folder. Let the user
	// choose one with add. Records with the same files from two sources
	// stay, so that fetchRepairs can try each source.
	hashes := map[string][]string{}
	for _, it := range items {
		for _, a := range it.agents {
			key := it.record.Name + "\x00" + a.Command
			if !slices.Contains(hashes[key], it.record.Hash) {
				hashes[key] = append(hashes[key], it.record.Hash)
			}
		}
	}
	for i := range items {
		name := items[i].record.Name
		items[i].agents = slices.DeleteFunc(items[i].agents, func(a agents.Agent) bool {
			key := name + "\x00" + a.Command
			if len(hashes[key]) > 1 {
				problem := fmt.Sprintf("%s for %s: %s", clean(name), a.Name, twoVersions)
				if !slices.Contains(problems, problem) {
					problems = append(problems, problem)
				}
				return true
			}
			return false
		})
	}
	items = slices.DeleteFunc(items, func(it repairItem) bool { return len(it.agents) == 0 })
	return items, problems
}

// twoVersions ends the repair problem of an agent that has two saved
// versions of one skill. My skills looks for it.
const twoVersions = "Skillparcel saved two versions. Install one with 'skillparcel add'."

// hasEntry reports whether any folder that agent a reads holds an entry
// with the given name. err tells that Skillparcel found no entry and
// cannot check a folder.
func hasEntry(a agents.Agent, name string) (found bool, err error) {
	for _, folder := range a.Folders {
		_, e := os.Lstat(filepath.Join(folder, name))
		if e == nil {
			return true, nil
		}
		if !errors.Is(e, fs.ErrNotExist) && err == nil {
			err = fmt.Errorf("cannot check %s: %w", folder, errors.Unwrap(e))
		}
	}
	return false, err
}

// repair installs the approved version of each saved skill for the agents
// in ids that should have it and have none. It shows the repairs and asks
// once.
func (s *session) repair(stdout, stderr io.Writer, statePath string, records []store.SkillRecord, ids []string) int {
	items, problems := s.missing(records, ids)
	return s.repairItems(stdout, stderr, statePath, items, problems)
}

// repairItems does the repairs that missing returned.
func (s *session) repairItems(stdout, stderr io.Writer, statePath string, items []repairItem, problems []string) int {
	if len(items) == 0 && len(problems) == 0 {
		fmt.Fprintln(stdout, "Nothing to repair. Each agent has its saved skills.")
		return 0
	}

	// Catch a signal, so that the temporary folder is removed. The prompt
	// that follows reads Ctrl+C as a key.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	list, plans, fetchProblems, err := s.fetchRepairs(ctx, stdout, items)
	canceled := ctx.Err() != nil
	stop()
	if canceled {
		fmt.Fprintln(stdout, "Canceled. Nothing was repaired.")
		return 0
	}
	if err != nil {
		fmt.Fprintf(stderr, "skillparcel: cannot make a temporary folder: %v. Nothing was repaired.\n", err)
		return 1
	}
	problems = append(problems, fetchProblems...)

	var names []string
	for i, skill := range list {
		fmt.Fprintln(stdout)
		s.writeRepair(stdout, skill, plans[i])
		names = append(names, skill.Name)
	}
	if len(problems) > 0 {
		fmt.Fprintln(stdout)
		for _, p := range problems {
			fmt.Fprintf(stdout, "Cannot repair %s\n", p)
		}
	}
	if len(list) == 0 {
		fmt.Fprintln(stdout, "Nothing was repaired.")
		fmt.Fprintln(stderr, "skillparcel: some agents still lack their skills. Fix the problems above, then run 'skillparcel sync'.")
		return 1
	}
	fmt.Fprintln(stdout)
	if !interactive() {
		fmt.Fprintln(stderr, "skillparcel: Skillparcel needs a terminal to ask for your approval. Nothing was repaired.")
		return 1
	}
	ok, err := confirm(fmt.Sprintf("Repair %s?", clean(strings.Join(names, ", "))), "Repair")
	if err != nil {
		fmt.Fprintf(stderr, "skillparcel: cannot ask for your approval: %v\nNothing was repaired.\n", err)
		return 1
	}
	if !ok {
		fmt.Fprintln(stdout, "Canceled. Nothing was repaired.")
		return 0
	}

	failed := len(problems) > 0
	var repaired []*skills.Skill
	for i, skill := range list {
		// Another run can remove the skill while this one waits.
		state, err := store.LoadState(statePath)
		if err != nil {
			fmt.Fprintf(stderr, "skillparcel: cannot read your install records: %v\n", err)
			return 1
		}
		r := findRecord(&state, skill, false)
		changed := r == nil || slices.ContainsFunc(plans[i], func(p plan) bool {
			return slices.ContainsFunc(p.target.Agents, func(a agents.Agent) bool { return !slices.Contains(r.Agents, a.Command) })
		})
		if changed {
			fmt.Fprintf(stdout, "Skipped %s: another Skillparcel run changed its record meanwhile.\n", clean(skill.Name))
			failed = true
			continue
		}
		results, f := s.apply(stdout, skill, plans[i])
		failed = failed || f
		if err := saveResults(statePath, skill, plans[i], results, false); err != nil {
			fmt.Fprintf(stderr, "skillparcel: the files are in place, but Skillparcel cannot save its install records: %v\n", err)
			return 1
		}
		repaired = append(repaired, skill)
	}
	saveCache(repaired)
	if failed {
		fmt.Fprintln(stderr, "skillparcel: some agents still lack their skills. Fix the problems above, then run 'skillparcel sync'.")
		return 1
	}
	return 0
}

// fetchRepairs gets the approved files of each item and plans the new
// copies. problems lists the items that Skillparcel cannot repair.
func (s *session) fetchRepairs(ctx context.Context, stdout io.Writer, items []repairItem) (list []*skills.Skill, plans [][]plan, problems []string, err error) {
	cacheDir, err := store.CacheDir()
	if err != nil {
		cacheDir = "" // Without a cache, each repair reads the source.
	}
	tmp, err := os.MkdirTemp("", "skillparcel-")
	if err != nil {
		return nil, nil, nil, err
	}
	defer os.RemoveAll(tmp)

	roots := map[string]string{}
	// Records with the same files from two sources need one repair. If one
	// source fails, another can still give the files.
	planned := map[string]bool{}
	key := func(name string, a agents.Agent) string { return name + "\x00" + a.Command }
	type failure struct {
		item repairItem
		err  error
	}
	var failures []failure
	for _, it := range items {
		r := it.record
		it.agents = slices.DeleteFunc(slices.Clone(it.agents), func(a agents.Agent) bool { return planned[key(r.Name, a)] })
		if len(it.agents) == 0 {
			continue
		}
		skill, err := approved(ctx, stdout, r, cacheDir, tmp, roots)
		if ctx.Err() != nil {
			return nil, nil, nil, nil
		}
		if err != nil {
			failures = append(failures, failure{it, err})
			continue
		}
		for _, a := range it.agents {
			planned[key(r.Name, a)] = true
		}
		skill.Source, skill.Revision = r.Source, r.Revision
		exists := func(folder string) bool {
			_, err := os.Lstat(filepath.Join(folder, skill.Name))
			return err == nil
		}
		var p []plan
		for _, t := range skills.Targets(it.agents, s.all, exists) {
			status, reason := skills.Check(skill, t.Folder)
			p = append(p, plan{t, filepath.Join(t.Folder, skill.Name), status, reason})
		}
		list = append(list, skill)
		plans = append(plans, p)
	}
	for _, f := range failures {
		left := slices.DeleteFunc(f.item.agents, func(a agents.Agent) bool { return planned[key(f.item.record.Name, a)] })
		if len(left) > 0 {
			problems = append(problems, fmt.Sprintf("%s for %s: %s.", clean(f.item.record.Name), agentNames(left), clean(strings.TrimSuffix(f.err.Error(), "."))))
		}
	}
	return list, plans, problems, nil
}

// approved returns the approved version of the skill in record r. It uses
// the cache if the cache holds the approved files. Otherwise it reads the
// original source and checks the files against the approved hash.
func approved(ctx context.Context, stdout io.Writer, r store.SkillRecord, cacheDir, tmp string, roots map[string]string) (*skills.Skill, error) {
	if !validName(r.Name) {
		return nil, errors.New("its record has no valid name")
	}
	if repo, path, ok := parseSource(r.Source); ok {
		if len(r.Revision) != 40 {
			return nil, errors.New("its record has no valid commit")
		}
		e := catalog.Entry{Name: r.Name, Repo: repo.String(), Path: path, Commit: r.Revision, Hash: r.Hash}
		return reviewed(ctx, stdout, e, cacheDir, tmp, roots)
	}
	if cacheDir != "" {
		if skill := readCache(filepath.Join(cacheDir, r.Hash), r.Name, r.Hash); skill != nil {
			fmt.Fprintf(stdout, "Using the cached copy of %s.\n", clean(r.Name))
			return skill, nil
		}
	}
	if !filepath.IsAbs(r.Source) {
		return nil, fmt.Errorf("the source %q is not a folder or a GitHub repository", r.Source)
	}
	skill, err := skills.Read(r.Source)
	if err != nil {
		reason, _, _ := strings.Cut(err.Error(), "\n")
		return nil, fmt.Errorf("cannot read the source: %s", reason)
	}
	if skill.Name != r.Name || skill.Hash != r.Hash {
		return nil, fmt.Errorf("the files in %s differ from the approved version", r.Source)
	}
	return skill, nil
}

// validName reports whether name is one folder name, so that a copy with
// this name stays in its folder.
func validName(name string) bool {
	return name != "" && name == filepath.Base(name) && name != "." && name != ".." && !strings.ContainsAny(name, "\\\x00")
}

// parseSource returns the repository and folder of a GitHub source in the
// form that Repo.Tree gives with the ref HEAD.
func parseSource(source string) (repo github.Repo, path string, ok bool) {
	rest, found := strings.CutPrefix(source, "https://github.com/")
	if !found {
		return github.Repo{}, "", false
	}
	parts := strings.SplitN(rest, "/", 3)
	if len(parts) < 2 {
		return github.Repo{}, "", false
	}
	repo, ok = github.Parse(parts[0] + "/" + parts[1])
	if !ok {
		return github.Repo{}, "", false
	}
	if len(parts) == 2 {
		return repo, ".", true
	}
	escaped, found := strings.CutPrefix(parts[2], "tree/HEAD/")
	if !found {
		return github.Repo{}, "", false
	}
	path, err := url.PathUnescape(escaped)
	if err != nil || path == "" {
		return github.Repo{}, "", false
	}
	// The path must stay inside the repository.
	for _, part := range strings.Split(path, "/") {
		if part == "" || part == "." || part == ".." || strings.ContainsAny(part, "\\\x00") {
			return github.Repo{}, "", false
		}
	}
	return repo, path, true
}

// writeRepair shows the source of one skill and where its new copies go.
func (s *session) writeRepair(stdout io.Writer, skill *skills.Skill, plans []plan) {
	fmt.Fprintf(stdout, "Skill:    %s\n", clean(skill.Name))
	fmt.Fprintf(stdout, "Source:   %s\n", clean(short(s.home, skill.Source)))
	if skill.Revision != "" {
		fmt.Fprintf(stdout, "Commit:   %s\n", clean(skill.Revision))
	}
	fmt.Fprintf(stdout, "Version:  %s\n", skill.Hash[:12])
	s.writeDestinations(stdout, plans)
}

// offerSaved asks which saved skills the agents in added should get, and
// remembers the choice in the install records. Then it repairs the chosen
// skills for those agents.
func (s *session) offerSaved(stdout, stderr io.Writer, added []string) int {
	statePath, state, code := loadRecords(stderr)
	if code != 0 || len(state.Skills) == 0 {
		return code
	}
	names := strings.Join(s.names(added), ", ")
	fmt.Fprintln(stdout)
	choice, ok, err := askShare(fmt.Sprintf("Give %s your saved skills?", names))
	if err != nil {
		fmt.Fprintf(stderr, "skillparcel: cannot ask about your saved skills: %v\n", err)
		return 1
	}
	if !ok {
		fmt.Fprintln(stdout, "Canceled. Your saved skills did not change.")
		return 0
	}

	if choice == shareAll {
		hashes := map[string]string{}
		for _, r := range state.Skills {
			if h, ok := hashes[r.Name]; ok && h != r.Hash {
				fmt.Fprintf(stdout, "You saved two versions of %s. Choose one version of each skill.\n", clean(r.Name))
				choice = shareSome
				break
			}
			hashes[r.Name] = r.Hash
		}
	}
	var chosen []store.SkillRecord
	switch choice {
	case shareAll:
		chosen = state.Skills
	case shareSome:
		options := make([]skillOption, len(state.Skills))
		for i, r := range state.Skills {
			options[i] = skillOption{ID: strconv.Itoa(i), Label: fmt.Sprintf("%s  %s  %s", clean(r.Name), clean(r.Hash[:min(12, len(r.Hash))]), clean(short(s.home, r.Source)))}
		}
		check := func(ids []string) error {
			picked := map[string]string{}
			for _, id := range ids {
				i, err := strconv.Atoi(id)
				if err != nil || i < 0 || i >= len(state.Skills) {
					return fmt.Errorf("unknown entry %q", id)
				}
				r := state.Skills[i]
				if h, ok := picked[r.Name]; ok && h != r.Hash {
					return fmt.Errorf("choose one version of %s", clean(r.Name))
				}
				picked[r.Name] = r.Hash
			}
			return nil
		}
		ids, ok, err := chooseList("Choose the skills to share", options, check)
		if err != nil {
			fmt.Fprintf(stderr, "skillparcel: cannot show the skill list: %v\n", err)
			return 1
		}
		if !ok {
			fmt.Fprintln(stdout, "Canceled. Your saved skills did not change.")
			return 0
		}
		if err := check(ids); err != nil {
			fmt.Fprintf(stderr, "skillparcel: %v. Your saved skills did not change.\n", err)
			return 1
		}
		for i, r := range state.Skills {
			if slices.Contains(ids, strconv.Itoa(i)) {
				chosen = append(chosen, r)
			}
		}
	}

	if err := remember(statePath, chosen, added, s.all); err != nil {
		fmt.Fprintf(stderr, "skillparcel: cannot save your choice: %v\n", err)
		return 1
	}
	if len(chosen) == 0 {
		fmt.Fprintf(stdout, "Saved. Skillparcel gives %s none of your saved skills.\n", names)
		return 0
	}
	fmt.Fprintf(stdout, "Saved. 'skillparcel sync' keeps the chosen skills for %s.\n", names)
	// The records on disk now list the new agents.
	if _, state, code = loadRecords(stderr); code != 0 {
		return code
	}
	var latest []store.SkillRecord
	for _, r := range state.Skills {
		if slices.ContainsFunc(chosen, func(c store.SkillRecord) bool { return sameRecord(c, r) }) {
			latest = append(latest, r)
		}
	}
	return s.repair(stdout, stderr, statePath, latest, added)
}

// remember saves which records the agents in added should have: each
// record in chosen gets them, and each other record loses them. Copies
// on disk stay as they are. If an agent already reads an entry with the
// skill's name, the record saves what Skillparcel found there. It reads
// the file again first, so it keeps records that another run saved
// meanwhile.
func remember(path string, chosen []store.SkillRecord, added []string, all []agents.Agent) error {
	state, err := store.LoadState(path)
	if err != nil {
		return err
	}
	for i := range state.Skills {
		r := &state.Skills[i]
		r.Agents = slices.DeleteFunc(r.Agents, func(id string) bool { return slices.Contains(added, id) })
		// Old results of these agents no longer tell the truth.
		for _, id := range added {
			delete(r.Results, id)
		}
		if !slices.ContainsFunc(chosen, func(c store.SkillRecord) bool { return sameRecord(c, *r) }) {
			continue
		}
		r.Agents = append(r.Agents, added...)
		if r.Results == nil {
			r.Results = map[string]store.Result{}
		}
		for _, a := range all {
			if !slices.Contains(added, a.Command) {
				continue
			}
			for _, folder := range a.Folders {
				// A folder that Skillparcel cannot check is left to sync.
				if _, err := os.Lstat(filepath.Join(folder, r.Name)); err != nil {
					continue
				}
				status, reason := skills.Check(&skills.Skill{Name: r.Name, Hash: r.Hash}, folder)
				r.Results[a.Command] = store.Result{Path: filepath.Join(folder, r.Name), Installed: status == skills.Present, Reason: reason}
				break
			}
		}
	}
	return store.SaveState(path, state)
}

// sameRecord reports whether a and b record one version of a skill from
// one source.
func sameRecord(a, b store.SkillRecord) bool {
	return a.Name == b.Name && a.Source == b.Source && a.Hash == b.Hash
}

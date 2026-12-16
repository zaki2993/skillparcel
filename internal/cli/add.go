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
	"unicode"

	"github.com/zaki2993/skillparcel/internal/agents"
	"github.com/zaki2993/skillparcel/internal/github"
	"github.com/zaki2993/skillparcel/internal/skills"
	"github.com/zaki2993/skillparcel/internal/store"
)

const addHelpText = `Usage:
  skillparcel add
  skillparcel add [--sort stars] <task words>
  skillparcel add <folder>
  skillparcel add <owner/repo>

Without an argument, browse the reviewed skills that come with Skillparcel.
Choose a category, or search by task, and choose skills. Skillparcel
installs the reviewed commit of each skill, even if its repository changes
later. Without a terminal, it lists every category.

Describe a task to search the reviewed skills, for example:
skillparcel add speed up Postgres queries. The best fit comes first. Use
--sort stars to put the skills from the most starred repositories first.

Install a skill for your agents from a local folder or a public GitHub
repository. Skillparcel checks the skill against the Agent Skills
specification, shows its files and where the copies go, and asks before it
writes anything. It copies the files and never runs the skill's scripts.
Existing skills with the same name stay unchanged.

Start a folder path with ./, ../, or /, for example: skillparcel add ./my-skill

For a repository, give owner/repo or its https://github.com URL. Skillparcel
reads the latest commit of the default branch, lists the skills in it, and
lets you choose several. It installs the exact files that you saw, even if
the repository changes meanwhile. A skill from the catalog is labeled
reviewed, or unreviewed if its files differ from the reviewed files.
`

// maxPreviewFiles limits the file list in the preview.
const maxPreviewFiles = 20

// plan is the install step for one target folder.
type plan struct {
	target skills.Target
	dest   string
	status skills.Status
	reason string
}

func runAdd(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("add", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	sortBy := fs.String("sort", "fit", "")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(stdout, addHelpText)
			return 0
		}
		return usageError(stderr, err.Error())
	}
	if *sortBy != "fit" && *sortBy != "stars" {
		return usageError(stderr, fmt.Sprintf("--sort takes fit or stars, not %q", *sortBy))
	}
	sorted := false
	fs.Visit(func(f *flag.Flag) { sorted = sorted || f.Name == "sort" })
	if search, code := searchArgs(fs.Args(), sorted, stderr); code != 0 {
		return code
	} else if search {
		return runSearch(strings.Join(fs.Args(), " "), *sortBy == "stars", stdout, stderr)
	}
	if sorted {
		return usageError(stderr, "--sort works only with task words, for example: skillparcel add --sort stars postgres")
	}
	if fs.NArg() == 0 {
		return runBrowse(stdout, stderr)
	}
	dir := fs.Arg(0)
	repo, isRepo := github.Parse(dir)
	if isPath(dir) {
		isRepo = false
	} else if _, err := os.Lstat(dir); err == nil && isRepo && !strings.HasPrefix(dir, "https://") {
		return usageError(stderr, fmt.Sprintf("%q is a folder here and also names a GitHub repository. Use ./%s for the folder, or https://github.com/%s for the repository", dir, dir, dir))
	}

	s, code := loadSession(stderr)
	if code != 0 {
		return code
	}
	if !s.chosen() {
		fmt.Fprintln(stderr, "skillparcel: choose your agents first. Run 'skillparcel agents' in a terminal.")
		return 1
	}
	statePath, err := store.StatePath()
	if err != nil {
		fmt.Fprintf(stderr, "skillparcel: cannot find your config folder: %v\n", err)
		return 1
	}
	// Read the records now, so a broken file stops the command before any write.
	if _, err := store.LoadState(statePath); err != nil {
		fmt.Fprintf(stderr, "skillparcel: cannot read your install records: %v\nFix or delete %s, then try again.\n", err, statePath)
		return 1
	}

	if isRepo {
		return s.addRepo(stdout, stderr, statePath, repo)
	}

	skill, err := skills.Read(dir)
	if err != nil {
		fmt.Fprintf(stderr, "skillparcel: cannot install %s. Nothing was installed.\n", dir)
		for _, line := range strings.Split(err.Error(), "\n") {
			fmt.Fprintf(stderr, "  %s\n", clean(line))
		}
		return 1
	}

	plans, newCopies, blocked := s.plans(skill)
	s.writePreview(stdout, skill, plans)

	if newCopies == 0 {
		// Nothing to write in skill folders. If the user approved this version
		// before, update its record, for example for an agent that reads an
		// existing copy. Never add a record without approval, and change
		// none without a terminal.
		if interactive() {
			results, _ := s.apply(io.Discard, skill, plans)
			if err := saveResults(statePath, skill, plans, results, false); err != nil {
				fmt.Fprintf(stderr, "skillparcel: cannot save the install records: %v\n", err)
				return 1
			}
		}
		fmt.Fprintln(stdout, "\nNothing to install.")
		if blocked > 0 {
			fmt.Fprintln(stderr, "skillparcel: some agents did not get the skill. Fix the problems above, then run the same add command again.")
			return 1
		}
		return 0
	}
	if !interactive() {
		fmt.Fprintln(stderr, "skillparcel: Skillparcel needs a terminal to ask for your approval. Nothing was installed.")
		return 1
	}
	fmt.Fprintln(stdout)
	ok, err := confirm(fmt.Sprintf("Install %s?", skill.Name), "Install")
	if err != nil {
		fmt.Fprintf(stderr, "skillparcel: cannot ask for your approval: %v\nNothing was installed.\n", err)
		return 1
	}
	if !ok {
		fmt.Fprintln(stdout, "Canceled. Nothing was installed.")
		return 0
	}

	results, failed := s.apply(stdout, skill, plans)
	if err := saveResults(statePath, skill, plans, results, true); err != nil {
		fmt.Fprintf(stderr, "skillparcel: the files are in place, but Skillparcel cannot save its install records: %v\n", err)
		return 1
	}
	if failed {
		fmt.Fprintln(stderr, "skillparcel: some agents did not get the skill. Fix the problems above, then run the same add command again.")
		return 1
	}
	return 0
}

// plans returns the install step for each folder that gives the saved
// agents a copy of skill, and counts the new and blocked copies.
func (s *session) plans(skill *skills.Skill) (plans []plan, newCopies, blocked int) {
	var selected []agents.Agent
	for _, a := range s.all {
		if slices.Contains(s.config.Agents, a.Command) {
			selected = append(selected, a)
		}
	}
	exists := func(folder string) bool {
		_, err := os.Lstat(filepath.Join(folder, skill.Name))
		return err == nil
	}
	for _, t := range skills.Targets(selected, s.all, exists) {
		status, reason := skills.Check(skill, t.Folder)
		plans = append(plans, plan{t, filepath.Join(t.Folder, skill.Name), status, reason})
		switch status {
		case skills.New:
			newCopies++
		case skills.Blocked:
			blocked++
		}
	}
	return plans, newCopies, blocked
}

// searchArgs tells whether args are task words to search for. Paths,
// repositories, and options stay out of a search. A single word that is a
// folder here is a usage error, because the user may mean the folder,
// unless sorted shows that the user wants a search.
func searchArgs(args []string, sorted bool, stderr io.Writer) (search bool, code int) {
	if len(args) == 0 {
		return false, 0
	}
	if arg := args[0]; len(args) == 1 {
		if _, isRepo := github.Parse(arg); isRepo || isPath(arg) {
			return false, 0
		}
		if strings.ContainsFunc(arg, unicode.IsSpace) {
			return true, 0 // A quoted task.
		}
		if strings.Contains(arg, "://") {
			return false, usageError(stderr, fmt.Sprintf("%q is not a GitHub repository. Use owner/repo or https://github.com/owner/repo", arg))
		}
		if strings.Contains(arg, "/") {
			return false, usageError(stderr, fmt.Sprintf("%q is not a folder path or a GitHub repository. Use ./%s for a folder in the current directory, or owner/repo for a repository", arg, arg))
		}
		if info, err := os.Lstat(arg); err == nil && info.IsDir() && !sorted {
			return false, usageError(stderr, fmt.Sprintf("%q is a folder here. Use ./%s to install the folder, or --sort fit to search", arg, arg))
		}
		return true, 0
	}
	for _, arg := range args {
		if _, isRepo := github.Parse(arg); isRepo || isPath(arg) || strings.Contains(arg, "://") {
			return false, usageError(stderr, fmt.Sprintf("%q is a path or repository. Give it alone to install it, or search with task words only", arg))
		}
		if strings.HasPrefix(arg, "-") {
			return false, usageError(stderr, fmt.Sprintf("put options such as %s before the task words", arg))
		}
	}
	return true, 0
}

// isPath reports whether arg is clearly a path and not a name to search for.
func isPath(arg string) bool {
	return arg == "." || arg == ".." || filepath.IsAbs(arg) ||
		strings.HasPrefix(arg, "./") || strings.HasPrefix(arg, "../")
}

func (s *session) writePreview(stdout io.Writer, skill *skills.Skill, plans []plan) {
	fmt.Fprintf(stdout, "Skill:        %s\n", skill.Name)
	fmt.Fprintf(stdout, "Source:       %s\n", clean(short(s.home, skill.Source)))
	if skill.Revision != "" {
		fmt.Fprintf(stdout, "Commit:       %s\n", skill.Revision)
	}
	fmt.Fprintf(stdout, "Version:      %s\n", skill.Hash[:12])
	fmt.Fprintf(stdout, "Description:  %s\n", clean(skill.Description))

	fmt.Fprintln(stdout, "\nFiles:")
	var buf bytes.Buffer
	tw := tabwriter.NewWriter(&buf, 0, 0, 2, ' ', 0)
	shown, scripts := 0, 0
	for _, f := range skill.Files {
		if f.Dir {
			continue
		}
		if f.Script() {
			scripts++
		}
		// Show every script, and other files up to the limit.
		if shown >= maxPreviewFiles && !f.Script() {
			continue
		}
		note := ""
		if f.Script() {
			note = "script, Skillparcel never runs it"
		}
		fmt.Fprintf(tw, "  %s\t%s\t%s\n", clean(f.Path), size(len(f.Data)), note)
		shown++
	}
	tw.Flush()
	// tabwriter pads the size column even when no note follows it.
	for _, line := range strings.Split(strings.TrimSuffix(buf.String(), "\n"), "\n") {
		fmt.Fprintln(stdout, strings.TrimRight(line, " "))
	}
	if total := countFiles(skill); shown < total {
		fmt.Fprintf(stdout, "  ... and %d more files\n", total-shown)
	}
	s.writeDestinations(stdout, plans)
}

// writeDestinations shows where each copy goes and for which agents.
func (s *session) writeDestinations(stdout io.Writer, plans []plan) {
	fmt.Fprintln(stdout, "\nDestinations:")
	for _, p := range plans {
		var status string
		switch p.status {
		case skills.New:
			status = "new copy"
		case skills.Present:
			status = "already installed"
		case skills.Blocked:
			status = "skip: " + p.reason
		}
		fmt.Fprintf(stdout, "  %s\n    For %s: %s\n", short(s.home, p.dest), agentNames(p.target.Agents), status)
		if len(p.target.Others) > 0 && p.status == skills.New {
			fmt.Fprintf(stdout, "    Other agents that read this folder: %s.\n", strings.Join(p.target.Others, ", "))
		}
	}
}

// apply installs the new copies and returns the result for each plan.
// failed is true if any agent did not get the skill.
func (s *session) apply(stdout io.Writer, skill *skills.Skill, plans []plan) (results []store.Result, failed bool) {
	var reload []agents.Agent
	for _, p := range plans {
		result := store.Result{Path: p.dest}
		switch p.status {
		case skills.New:
			if err := skills.Install(skill, p.target.Folder); err != nil {
				result.Reason = err.Error()
				break
			}
			result.Installed = true
			reload = append(reload, p.target.Agents...)
		case skills.Present:
			result.Installed = true
		case skills.Blocked:
			result.Reason = p.reason
		}
		results = append(results, result)

		names := agentNames(p.target.Agents)
		switch {
		case p.status == skills.Present:
			fmt.Fprintf(stdout, "Already installed for %s in %s.\n", names, short(s.home, p.dest))
		case result.Installed:
			fmt.Fprintf(stdout, "Installed for %s in %s.\n", names, short(s.home, p.dest))
		default:
			fmt.Fprintf(stdout, "Skipped %s: %s.\n", names, clean(result.Reason))
			failed = true
		}
	}
	for _, a := range reload {
		fmt.Fprintf(stdout, "%s: %s\n", a.Name, a.Reload)
	}
	return results, failed
}

// saveResults adds the results to the install records. It reads the file
// again first, so it keeps records that another Skillparcel run saved
// while this one waited for approval. If create is false, it only updates
// an existing record.
func saveResults(path string, skill *skills.Skill, plans []plan, results []store.Result, create bool) error {
	state, err := store.LoadState(path)
	if err != nil {
		return err
	}
	record := findRecord(&state, skill, create)
	if record == nil {
		return nil
	}
	for i, p := range plans {
		// Only a copy that this run made belongs to Skillparcel. Save its
		// real path, so a link added later cannot lead remove elsewhere.
		if p.status == skills.New && results[i].Installed {
			owned := p.dest
			if real, err := filepath.EvalSymlinks(p.dest); err == nil {
				owned = real
			}
			if !slices.Contains(record.Owned, owned) {
				record.Owned = append(record.Owned, owned)
			}
		}
		for _, a := range p.target.Agents {
			if !slices.Contains(record.Agents, a.Command) {
				record.Agents = append(record.Agents, a.Command)
			}
			record.Results[a.Command] = results[i]
		}
	}
	return store.SaveState(path, state)
}

// findRecord returns the record for this version of the skill from this
// source. If none exists, it adds one when create is true and returns nil
// otherwise.
func findRecord(state *store.State, skill *skills.Skill, create bool) *store.SkillRecord {
	for i, r := range state.Skills {
		if r.Name == skill.Name && r.Source == skill.Source && r.Hash == skill.Hash {
			if r.Results == nil {
				state.Skills[i].Results = map[string]store.Result{}
			}
			if skill.Revision != "" {
				state.Skills[i].Revision = skill.Revision
			}
			return &state.Skills[i]
		}
	}
	if !create {
		return nil
	}
	state.Skills = append(state.Skills, store.SkillRecord{
		Name:     skill.Name,
		Source:   skill.Source,
		Hash:     skill.Hash,
		Revision: skill.Revision,
		Results:  map[string]store.Result{},
	})
	return &state.Skills[len(state.Skills)-1]
}

func agentNames(list []agents.Agent) string {
	names := make([]string, len(list))
	for i, a := range list {
		names[i] = a.Name
	}
	return strings.Join(names, ", ")
}

func countFiles(skill *skills.Skill) int {
	n := 0
	for _, f := range skill.Files {
		if !f.Dir {
			n++
		}
	}
	return n
}

func size(n int) string {
	switch {
	case n < 1024:
		return fmt.Sprintf("%d B", n)
	case n < 1024*1024:
		return fmt.Sprintf("%.1f KB", float64(n)/1024)
	}
	return fmt.Sprintf("%.1f MB", float64(n)/(1024*1024))
}

// clean replaces control characters, so text from a skill cannot send
// commands to the terminal. Line breaks and tabs become spaces.
func clean(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\t' {
			return ' '
		}
		if unicode.IsControl(r) {
			return '?'
		}
		return r
	}, s)
}

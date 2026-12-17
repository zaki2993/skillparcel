package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"

	"github.com/zaki2993/skillparcel/internal/catalog"
	"github.com/zaki2993/skillparcel/internal/github"
	"github.com/zaki2993/skillparcel/internal/skills"
	"github.com/zaki2993/skillparcel/internal/store"
)

// The last entries of the category list. allChoice shows every category,
// and searchChoice asks for a task.
const (
	allChoice    = "All skills"
	searchChoice = "Search by task"
)

// loadCatalog returns the reviewed skills. Tests replace it.
var loadCatalog = catalog.Load

func runBrowse(stdout, stderr io.Writer) int {
	s, code := loadSession(stderr)
	if code != 0 {
		return code
	}
	return s.browse(stdout, stderr)
}

// browse shows the reviewed skills of the catalog. In a terminal, the user
// chooses a category and skills, and gets the reviewed version of each.
// Without a terminal, it lists every category.
func (s *session) browse(stdout, stderr io.Writer) int {
	cat, err := loadCatalog()
	if err != nil {
		fmt.Fprintf(stderr, "skillparcel: cannot read the catalog: %v\n", err)
		return 1
	}
	statePath, state, code := loadRecords(stderr)
	if code != 0 {
		return code
	}
	if !interactive() {
		for i, category := range cat.Categories() {
			if i > 0 {
				fmt.Fprintln(stdout)
			}
			s.writeCategory(stdout, category, cat.In(category), state)
		}
		fmt.Fprintln(stdout, "\nRun 'skillparcel add' in a terminal to install a skill, or 'skillparcel add <task words>' to search.")
		return 0
	}
	if !s.chosen() {
		fmt.Fprintln(stderr, "skillparcel: choose your agents first. Run 'skillparcel agents' in a terminal.")
		return 1
	}

	choices := cat.Categories()
	if len(choices) > 1 {
		choices = append(choices, allChoice)
	}
	category, ok, err := chooseCategory(s.step(2, "What do you build?"), append(choices, searchChoice))
	if err != nil {
		fmt.Fprintf(stderr, "skillparcel: cannot show the categories: %v\n", err)
		return 1
	}
	if ok && category == searchChoice {
		return s.askSearch(stdout, stderr)
	}
	if !ok {
		fmt.Fprintln(stdout, "Canceled. Nothing was installed.")
		return 0
	}
	if category == allChoice {
		return s.offer(stdout, stderr, statePath, state, cat.Skills, "Pick the skills to install.")
	}
	return s.offer(stdout, stderr, statePath, state, cat.In(category), "Pick the "+category+" skills to install.")
}

// askSearch asks for a task and shows the reviewed skills that fit it.
func (s *session) askSearch(stdout, stderr io.Writer) int {
	query, ok, err := askTask()
	if err != nil {
		fmt.Fprintf(stderr, "skillparcel: cannot ask for the task: %v\n", err)
		return 1
	}
	if !ok {
		fmt.Fprintln(stdout, "Canceled. Nothing was installed.")
		return 0
	}
	return s.search(stdout, stderr, query, false)
}

func runSearch(query string, byStars bool, stdout, stderr io.Writer) int {
	s, code := loadSession(stderr)
	if code != 0 {
		return code
	}
	return s.search(stdout, stderr, query, byStars)
}

// search shows the reviewed skills that fit the task in query. In a
// terminal, the user chooses skills and gets the reviewed version of each.
func (s *session) search(stdout, stderr io.Writer, query string, byStars bool) int {
	cat, err := loadCatalog()
	if err != nil {
		fmt.Fprintf(stderr, "skillparcel: cannot read the catalog: %v\n", err)
		return 1
	}
	statePath, state, code := loadRecords(stderr)
	if code != 0 {
		return code
	}
	found := cat.Search(query)
	if len(found) == 0 {
		fmt.Fprintf(stdout, "No reviewed skill fits %q.\n", query)
		if !interactive() || !s.chosen() {
			fmt.Fprintln(stdout, "Browse the categories with 'skillparcel add', or add a skill from GitHub with 'skillparcel add owner/repo'.")
			return 1
		}
		fmt.Fprintln(stdout, "Choose a category or another task, or add a skill from GitHub with 'skillparcel add owner/repo'.")
		fmt.Fprintln(stdout)
		return s.browse(stdout, stderr)
	}
	if byStars {
		slices.SortStableFunc(found, func(a, b catalog.Entry) int { return b.Stars - a.Stars })
	}
	if !interactive() {
		s.writeCategory(stdout, fmt.Sprintf("Skills for %q", query), found, state)
		fmt.Fprintln(stdout, "\nRun this command in a terminal to install a skill.")
		return 0
	}
	if !s.chosen() {
		fmt.Fprintln(stderr, "skillparcel: choose your agents first. Run 'skillparcel agents' in a terminal.")
		return 1
	}
	return s.offer(stdout, stderr, statePath, state, found, fmt.Sprintf("Pick the skills for %q.", query))
}

// offer lets the user choose skills from entries, and installs the
// reviewed version of each. The list shows the facts of the skill under
// the cursor.
func (s *session) offer(stdout, stderr io.Writer, statePath string, state store.State, entries []catalog.Entry, title string) int {
	width := 0
	mixed := false
	for _, e := range entries {
		width = max(width, len(e.Name))
		mixed = mixed || e.Category != entries[0].Category
	}
	options := make([]skillOption, len(entries))
	for i, e := range entries {
		label := fmt.Sprintf("%-*s  ", width, e.Name)
		if mixed {
			label += fmt.Sprintf("%-8s  ", e.Category)
		}
		have := s.have(e, state)
		label += fmt.Sprintf("★ %-4s  %s", compact(e.Stars), shortStatus(have))
		info := detail(e)
		if have != "" {
			info += "\nStatus: " + have
		}
		options[i] = skillOption{ID: strconv.Itoa(i), Label: strings.TrimRight(label, " "), Detail: info}
	}
	check := func(ids []string) error {
		if len(ids) == 0 {
			return errors.New("select at least one skill")
		}
		return nil
	}
	ids, ok, err := chooseList(s.step(3, title), options, check)
	if err != nil {
		fmt.Fprintf(stderr, "skillparcel: cannot show the skill list: %v\n", err)
		return 1
	}
	if !ok {
		fmt.Fprintln(stdout, "Canceled. Nothing was installed.")
		return 0
	}
	var picked []catalog.Entry
	for i, e := range entries {
		if slices.Contains(ids, strconv.Itoa(i)) {
			picked = append(picked, e)
		}
	}
	if len(picked) == 0 {
		fmt.Fprintln(stderr, "skillparcel: select at least one skill. Nothing was installed.")
		return 1
	}

	// Catch a signal, so that the temporary folder is removed. The prompts
	// that follow read Ctrl+C as a key.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	list, err := fetchReviewed(ctx, stdout, picked)
	canceled := ctx.Err() != nil
	stop()
	if canceled {
		fmt.Fprintln(stdout, "Canceled. Nothing was installed.")
		return 0
	}
	if err != nil {
		fmt.Fprintf(stderr, "skillparcel: cannot get %v. Nothing was installed.\n", err)
		return 1
	}
	s.recorded = nil
	code := s.installAll(stdout, stderr, statePath, list, "Skillparcel installs the reviewed files, from the commits shown above.", "Install")
	saveCache(s.recorded)
	return code
}

// saveCache keeps a copy of each skill that the user just installed, so
// that a later install needs no download. The cache holds only
// Skillparcel's copies. A failed write costs only a later download.
func saveCache(list []*skills.Skill) {
	cacheDir, err := store.CacheDir()
	if err != nil {
		return
	}
	for _, skill := range list {
		cached := filepath.Join(cacheDir, skill.Hash)
		if readCache(cached, skill.Name, skill.Hash) != nil {
			continue
		}
		os.RemoveAll(cached)
		if err := skills.Install(skill, cached); err != nil {
			os.RemoveAll(cached)
		}
	}
}

// readCache returns the cached copy of a skill, or nil if the cache holds no
// real folder with the reviewed files.
func readCache(cached, name, hash string) *skills.Skill {
	dir := filepath.Join(cached, name)
	if info, err := os.Lstat(dir); err != nil || !info.IsDir() {
		return nil
	}
	if skill, err := skills.Read(dir); err == nil && skill.Hash == hash {
		return skill
	}
	return nil
}

// writeCategory lists the entries of one category with the facts that
// help the user choose.
func (s *session) writeCategory(stdout io.Writer, category string, entries []catalog.Entry, state store.State) {
	fmt.Fprintf(stdout, "%s\n", category)
	for _, e := range entries {
		repo, _ := github.Parse(e.Repo)
		fmt.Fprintln(stdout)
		if have := s.have(e, state); have != "" {
			fmt.Fprintf(stdout, "  %s  (%s)\n", e.Name, have)
		} else {
			fmt.Fprintf(stdout, "  %s\n", e.Name)
		}
		fmt.Fprintf(stdout, "    %s\n", e.Purpose)
		fmt.Fprintf(stdout, "    Why:       %s\n", e.Why)
		fmt.Fprintf(stdout, "    Source:    %s\n", repo.Tree(e.Commit, e.Path))
		fmt.Fprintf(stdout, "    License:   %s\n", e.License)
		fmt.Fprintf(stdout, "    Stars:     %s on %s\n", thousands(e.Stars), e.StarsDate)
		fmt.Fprintf(stdout, "    Reviewed:  %s, commit %s\n", e.Reviewed, e.Commit[:12])
	}
}

// have tells whether the user already has the skill of e, or "" if not.
func (s *session) have(e catalog.Entry, state store.State) string {
	source := reviewedSource(e)
	other := false
	for _, r := range state.Skills {
		if r.Name == e.Name && r.Source == source && copiesSame(r) {
			if r.Hash == e.Hash {
				return "installed"
			}
			other = true
		}
	}
	if other {
		return "another version installed"
	}
	for _, a := range s.all {
		for _, f := range a.Folders {
			if _, err := os.Lstat(filepath.Join(f, e.Name)); err == nil {
				return "a skill with this name is in " + short(s.home, f)
			}
		}
	}
	return ""
}

// copiesSame tells whether every recorded copy of r still holds the files
// of r. A missing, edited, or linked copy does not count.
func copiesSame(r store.SkillRecord) bool {
	paths := slices.Clone(r.Owned)
	for _, res := range r.Results {
		if res.Installed {
			paths = append(paths, res.Path)
		}
	}
	for _, p := range paths {
		if state, err := skills.Compare(p, r.Hash); err != nil || state != skills.Same {
			return false
		}
	}
	return len(paths) > 0
}

// reviewedSource returns the source that the records keep for e. It is the
// same source that 'add owner/repo' keeps, so both share one record.
func reviewedSource(e catalog.Entry) string {
	repo, _ := github.Parse(strings.ToLower(e.Repo))
	return repo.Tree("HEAD", e.Path)
}

// fetchReviewed returns the reviewed version of each entry. It uses the
// cached copy if the cache holds the reviewed files. Otherwise it downloads
// the reviewed commit, never a newer one, and checks the files against the
// reviewed hash.
func fetchReviewed(ctx context.Context, stdout io.Writer, entries []catalog.Entry) ([]*skills.Skill, error) {
	cacheDir, err := store.CacheDir()
	if err != nil {
		cacheDir = "" // Without a cache, each install downloads.
	}
	tmp, err := os.MkdirTemp("", "skillparcel-")
	if err != nil {
		return nil, fmt.Errorf("a temporary folder: %w", err)
	}
	defer os.RemoveAll(tmp)

	roots := map[string]string{} // The extracted folder of each repository and commit.
	var list []*skills.Skill
	for _, e := range entries {
		skill, err := reviewed(ctx, stdout, e, cacheDir, tmp, roots)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", e.Name, err)
		}
		skill.Source = reviewedSource(e)
		skill.Revision = e.Commit
		list = append(list, skill)
	}
	return list, nil
}

func reviewed(ctx context.Context, stdout io.Writer, e catalog.Entry, cacheDir, tmp string, roots map[string]string) (*skills.Skill, error) {
	if cacheDir != "" {
		if skill := readCache(filepath.Join(cacheDir, e.Hash), e.Name, e.Hash); skill != nil {
			fmt.Fprintf(stdout, "Using the cached copy of %s.\n", e.Name)
			return skill, nil
		}
	}

	key := strings.ToLower(e.Repo) + "@" + e.Commit
	root, ok := roots[key]
	if !ok {
		repo, ok := github.Parse(e.Repo)
		if !ok {
			return nil, fmt.Errorf("the catalog names no valid repository")
		}
		fmt.Fprintf(stdout, "Reading %s at commit %s from GitHub...\n", e.Repo, e.Commit[:12])
		root = filepath.Join(tmp, strconv.Itoa(len(roots)))
		if err := github.Download(ctx, repo, e.Commit, root); err != nil {
			// The next repository uses the same folder name.
			os.RemoveAll(root)
			return nil, err
		}
		roots[key] = root
	}
	// The folder takes the skill's name, as the Agent Skills specification
	// asks. The name is not part of the hash.
	dir := filepath.Join(tmp, "skills", e.Name)
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		return nil, err
	}
	// A link in the archive could point outside the folder, and a rename
	// would then move a folder of the user.
	src := root
	for _, part := range strings.Split(e.Path, "/") {
		src = filepath.Join(src, part)
		if info, err := os.Lstat(src); err != nil || !info.IsDir() {
			return nil, fmt.Errorf("commit %s has no folder %s", e.Commit[:12], e.Path)
		}
	}
	if err := os.Rename(src, dir); err != nil {
		return nil, fmt.Errorf("commit %s has no folder %s", e.Commit[:12], e.Path)
	}
	// Read keeps the files in memory. Put the folder back, so that other
	// skills from this commit find their files.
	defer os.Rename(dir, src)
	skill, err := skills.Read(dir)
	if err != nil {
		reason, _, _ := strings.Cut(err.Error(), "\n")
		return nil, errors.New(reason)
	}
	if skill.Hash != e.Hash {
		return nil, fmt.Errorf("the files at commit %s differ from the approved files", e.Commit[:12])
	}
	return skill, nil
}

// detail returns the facts that help the user choose e.
func detail(e catalog.Entry) string {
	return e.Purpose + "\n" +
		"Why: " + e.Why + "\n" +
		fmt.Sprintf("%s · %s · %s stars · reviewed %s", e.Repo, e.License, thousands(e.Stars), e.Reviewed)
}

// shortStatus fits a status from have into a list row. The detail shows
// the full status.
func shortStatus(status string) string {
	if strings.HasPrefix(status, "a skill with this name") {
		return "name in use"
	}
	return status
}

// compact writes n in short form, such as 208k or 3.2k. It rounds down,
// so that 9999 is 9.9k.
func compact(n int) string {
	switch {
	case n >= 10000:
		return strconv.Itoa(n/1000) + "k"
	case n >= 1000:
		return strconv.Itoa(n/1000) + "." + strconv.Itoa(n/100%10) + "k"
	}
	return strconv.Itoa(n)
}

// thousands writes n with commas, such as 208,569.
func thousands(n int) string {
	s := strconv.Itoa(n)
	for i := len(s) - 3; i > 0; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

// Package health shows what each agent really sees: its skills, the space they
// take in its skill list, and what is wrong with them. It never writes files.
package health

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/zaki2993/skillparcel/internal/agents"
	"github.com/zaki2993/skillparcel/internal/usage"
	"go.yaml.in/yaml/v4"
)

// headerLimit is the part of SKILL.md that holds the frontmatter.
const headerLimit = 256 << 10

// Options changes what Inspect reads. The zero value is ready to use.
type Options struct {
	// ClaudeSettings is the Claude Code settings.json. Empty means
	// $CLAUDE_CONFIG_DIR/settings.json or ~/.claude/settings.json.
	ClaudeSettings string
	// Usage is the result of usage.Count. Nil means that use is not known.
	Usage map[string]usage.Use
	// Since is usage.Result.Since. An agent that is not in it has no logs.
	Since map[string]time.Time
	Now   time.Time // Empty means the current time.
}

// Seen is one skill entry that an agent reads.
type Seen struct {
	Name        string
	Path        string // The entry in the agent's folder.
	Real        string // Path with links resolved.
	Description string
	WhenToUse   string
	ManualOnly  bool // disable-model-invocation: true
	Err         error
}

// View is what one agent sees.
type View struct {
	Agent   agents.Agent
	Skills  []Seen
	Listing Listing
}

// Report is the result of Inspect.
type Report struct {
	Agents []View
	Issues []Issue
	Use    []SkillUse // Nil when Options.Usage is nil.
}

// doc is one real skill folder. Agents that share it also share this.
type doc struct {
	name, description, whenToUse string
	manual                       bool
	data                         []byte // SKILL.md, up to headerLimit.
	modTime                      time.Time
	err                          error
	severity                     Severity // Of err.
	// claude means that Claude Code loads the skill although err is set. Its
	// fields are all optional.
	claude bool
	strict error // Why a strict YAML reader refuses the header.
}

type inspector struct {
	opts      Options
	docs      map[string]*doc
	hashes    map[string]string
	overrides map[string]string
	fraction  float64
	aliases   map[string][]string // The names of a skill in the logs.
	days      map[string]int      // For each skill, the days that the logs cover.
	partial   bool                // Some logs could not be read.
	issues    collector
	links     map[string]*deadLink // Keyed by the real place of the link.
	linkOrder []string
}

type deadLink struct {
	path   string
	agents []string
}

// Inspect reads the skill folders of each agent in list.
func Inspect(list []agents.Agent, opts Options) Report {
	in, views := open(list, opts)
	return in.report(views)
}

// open reads the SKILL.md files. It is the fast part of Inspect.
func open(list []agents.Agent, opts Options) (*inspector, []View) {
	if opts.Now.IsZero() {
		opts.Now = time.Now()
	}
	in := &inspector{opts: opts, docs: map[string]*doc{}, hashes: map[string]string{}, aliases: map[string][]string{}, days: map[string]int{}, issues: collector{byKey: map[string]*Issue{}}, links: map[string]*deadLink{}}
	in.readSettings()

	var views []View
	for _, a := range list {
		view := View{Agent: a, Skills: in.read(a)}
		view.Listing = in.listing(a, view.Skills)
		views = append(views, view)
	}
	return in, views
}

// report finds the issues in views.
func (in *inspector) report(views []View) Report {
	report := Report{Agents: views}
	for _, v := range report.Agents {
		in.addUse(v)
	}
	in.brokenLinks()
	in.check(report.Agents)
	report.Use = in.use(report.Agents)
	report.Issues = in.issues.sorted()
	return report
}

// readsGroups reports whether a finds skills in a folder of skills.
func readsGroups(a agents.Agent) bool {
	return slices.Contains([]string{"codex", "pi", "opencode", "cursor"}, a.Command)
}

// read returns the skills in the folders of a, in order.
func (in *inspector) read(a agents.Agent) []Seen {
	var seen []Seen
	// One real folder counts once, also when two paths lead to it.
	done := map[string]bool{}
	folders := slices.Clone(a.Folders)
	for i := 0; i < len(folders); i++ { // A group adds a folder to the list.
		folder, inGroup := folders[i], i >= len(a.Folders)
		entries, err := os.ReadDir(folder)
		if errors.Is(err, fs.ErrNotExist) {
			if isLink(folder) {
				in.brokenLink(a, folder)
			}
			continue
		} else if err != nil {
			in.issues.add(a.Name, Issue{
				Kind: KindBroken, Severity: High, Paths: []string{folder},
				Title:  "A skills folder cannot be read",
				Detail: err.Error(),
				Fix:    "Check that this path is a folder and that you may open it.",
			}, folder)
			continue
		}
		realFolder := agents.ResolvePath(folder)
		if done[realFolder] {
			continue
		}
		done[realFolder] = true

		for _, e := range entries {
			if strings.HasPrefix(e.Name(), ".") {
				continue
			}
			path := filepath.Join(folder, e.Name())
			real, err := filepath.EvalSymlinks(path)
			if err != nil {
				if e.Type()&fs.ModeSymlink != 0 {
					in.brokenLink(a, path)
				}
				continue
			}
			info, err := os.Stat(real)
			if err != nil || !info.IsDir() || done[real] {
				continue
			}
			if !hasSkillFile(real) && (inGroup || holdsSkills(real, groupLevels)) {
				if readsGroups(a) && holdsSkills(real, groupLevels) {
					folders = append(folders, path)
				}
				continue // A group of skills, not a broken skill.
			}
			done[real] = true
			d := in.doc(real)
			name, loadErr := d.name, d.err
			if d.claude && a.Command == "claude" {
				loadErr = nil
			}
			if name == "" {
				name = e.Name()
			}
			seen = append(seen, Seen{
				Name: name, Path: path, Real: real, Description: d.description,
				WhenToUse: d.whenToUse, ManualOnly: d.manual, Err: loadErr,
			})
		}
	}
	return seen
}

func (in *inspector) brokenLink(a agents.Agent, path string) {
	key := filepath.Join(agents.ResolvePath(filepath.Dir(path)), filepath.Base(path))
	l := in.links[key]
	if l == nil {
		l = &deadLink{path: path}
		in.links[key] = l
		in.linkOrder = append(in.linkOrder, key)
	}
	if !slices.Contains(l.agents, a.Name) {
		l.agents = append(l.agents, a.Name)
	}
}

// brokenLinks makes one issue for all links that the same agents read.
func (in *inspector) brokenLinks() {
	var order []string
	groups := map[string][]*deadLink{}
	for _, key := range in.linkOrder {
		l := in.links[key]
		set := strings.Join(l.agents, "\x00")
		if groups[set] == nil {
			order = append(order, set)
		}
		groups[set] = append(groups[set], l)
	}
	for _, set := range order {
		group := groups[set]
		var names, paths []string
		for _, l := range group {
			names = append(names, filepath.Base(l.path))
			paths = append(paths, l.path)
		}
		slices.Sort(names)
		detail := strings.Join(names[:min(maxLinkNames, len(names))], ", ")
		if more := len(names) - maxLinkNames; more > 0 {
			detail += fmt.Sprintf(" and %d more", more)
		}
		issue := Issue{
			Kind: KindBrokenLink, Severity: Medium, Paths: paths, Detail: detail + ".",
			Title: fmt.Sprintf("%d links point to folders that are gone", len(group)),
			Fix:   "Remove the links, or put the folders back.",
		}
		if len(group) == 1 {
			issue.Title = "1 link points to a folder that is gone"
			issue.Fix = "Remove the link, or put the folder back."
		}
		for _, name := range group[0].agents {
			in.issues.add(name, issue, set)
		}
	}
}

func isLink(path string) bool {
	info, err := os.Lstat(path)
	return err == nil && info.Mode()&fs.ModeSymlink != 0
}

// doc reads SKILL.md in the real folder dir once.
func (in *inspector) doc(dir string) *doc {
	if d, ok := in.docs[dir]; ok {
		return d
	}
	d := &doc{severity: High}
	in.docs[dir] = d

	path := agents.ResolvePath(filepath.Join(dir, "SKILL.md"))
	info, err := os.Stat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if hasSkillFile(dir) {
			d.err = errors.New("SKILL.md points to a file that is gone")
			return d
		}
		d.err = errors.New("the folder has no SKILL.md file")
		// A file with almost the right name shows that a skill was meant.
		if !hasMisnamedSkillFile(dir) {
			d.severity = Low
		}
		return d
	case err != nil:
		d.err = err
		return d
	case !info.Mode().IsRegular():
		d.err = errors.New("SKILL.md is not a regular file")
		return d
	}
	d.modTime = info.ModTime()
	if d.data, d.err = readStart(path); d.err == nil {
		d.err = d.parse()
	}
	return d
}

// readStart reads the first part of a file.
func readStart(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, headerLimit))
}

func hasSkillFile(dir string) bool {
	_, err := os.Lstat(filepath.Join(dir, "SKILL.md"))
	return err == nil
}

// groupLevels is how deep groups of skills can be in each other.
const groupLevels = 4

// holdsSkills reports whether a folder in dir, at most levels deep, is a skill.
func holdsSkills(dir string, levels int) bool {
	entries, _ := os.ReadDir(dir)
	return slices.ContainsFunc(entries, func(e fs.DirEntry) bool {
		path := filepath.Join(dir, e.Name())
		return !strings.HasPrefix(e.Name(), ".") &&
			(hasSkillFile(path) || levels > 1 && e.IsDir() && holdsSkills(path, levels-1))
	})
}

func hasMisnamedSkillFile(dir string) bool {
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		name := strings.ToLower(e.Name())
		if !e.IsDir() && (name == "skill.md" || name == "skill.md.txt" || name == "skills.md") {
			return true
		}
	}
	return false
}

// parse reads the frontmatter. The parser in package skills does not give
// when_to_use or a clear error, so this one does.
func (d *doc) parse() error {
	text := strings.TrimPrefix(strings.ReplaceAll(string(d.data), "\r\n", "\n"), "\ufeff")
	lines := strings.Split(text, "\n")
	isFence := func(line string) bool { return strings.TrimRight(line, " \t") == "---" }
	end := 1 + slices.IndexFunc(lines[1:], isFence)
	switch {
	case !isFence(lines[0]):
		d.claude = true
		d.description = firstLine(lines)
		return errors.New("SKILL.md must start with a YAML header between --- lines")
	case end == 0:
		return errors.New("the YAML header in SKILL.md has no closing --- line")
	}

	var h struct {
		Name        string `yaml:"name"`
		Description string `yaml:"description"`
		WhenToUse   string `yaml:"when_to_use"`
		Manual      any    `yaml:"disable-model-invocation"`
	}
	err := yaml.Unmarshal([]byte(strings.Join(lines[1:end], "\n")), &h)
	if err != nil {
		// Claude Code still loads a header with, for example, an unquoted ": ".
		fields := looseFields(lines[1:end])
		h.Name, h.Description, h.WhenToUse = fields["name"], fields["description"], fields["when_to_use"]
		h.Manual = fields["disable-model-invocation"]
	}
	d.name = strings.TrimSpace(h.Name)
	d.description = strings.TrimSpace(h.Description)
	d.whenToUse = strings.TrimSpace(h.WhenToUse)
	d.manual = slices.Contains([]string{"true", "yes", "on", "1"}, strings.ToLower(fmt.Sprint(h.Manual)))
	if d.description != "" {
		d.strict = err
		return nil
	}
	d.claude = true
	d.description = firstLine(lines[end+1:])
	if err != nil {
		return fmt.Errorf("the YAML header in SKILL.md is not valid: %v", err)
	}
	return errors.New("SKILL.md has no description")
}

// firstLine is the description that Claude Code uses when there is none.
func firstLine(lines []string) string {
	for _, line := range lines {
		if line = strings.TrimSpace(line); line != "" {
			return line
		}
	}
	return ""
}

// looseFields reads the top level "key: value" lines as text. A line with an
// indent continues the value above it.
func looseFields(lines []string) map[string]string {
	fields := map[string]string{}
	key := ""
	for _, line := range lines {
		if line != "" && (line[0] == ' ' || line[0] == '\t') {
			if key != "" {
				fields[key] = strings.TrimSpace(fields[key] + " " + strings.TrimSpace(line))
			}
			continue
		}
		name, value, ok := strings.Cut(line, ":")
		if !ok {
			key = ""
			continue
		}
		key = name
		value = strings.TrimSpace(value)
		if slices.Contains([]string{"|", "|-", "|+", ">", ">-", ">+"}, value) {
			value = ""
		}
		if n := len(value); n > 1 && (value[0] == '"' || value[0] == '\'') && value[n-1] == value[0] {
			value = value[1 : n-1]
		}
		fields[key] = value
	}
	return fields
}

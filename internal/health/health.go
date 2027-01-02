// Package health shows what each agent really sees: its skills, the space they
// take in its skill list, and what is wrong with them. It never writes files.
package health

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/zaki2993/skillparcel/internal/agents"
	"github.com/zaki2993/skillparcel/internal/skills"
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
	strict                       error    // Why a strict YAML reader refuses the header.
}

type inspector struct {
	opts      Options
	docs      map[string]*doc
	hashes    map[string]string
	overrides map[string]string
	fraction  float64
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
	if opts.Now.IsZero() {
		opts.Now = time.Now()
	}
	in := &inspector{opts: opts, docs: map[string]*doc{}, hashes: map[string]string{}, issues: collector{byKey: map[string]*Issue{}}, links: map[string]*deadLink{}}
	in.readSettings()

	var report Report
	for _, a := range list {
		view := View{Agent: a, Skills: in.read(a)}
		view.Listing = in.listing(a, view.Skills)
		report.Agents = append(report.Agents, view)
	}
	in.brokenLinks()
	in.check(report.Agents)
	report.Use = in.use(report.Agents)
	report.Issues = in.issues.sorted()
	return report
}

// read returns the skills in the folders of a, in order.
func (in *inspector) read(a agents.Agent) []Seen {
	var seen []Seen
	// One real folder counts once, also when two paths lead to it.
	done := map[string]bool{}
	for _, folder := range a.Folders {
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
			done[real] = true
			d := in.doc(real)
			name := d.name
			if name == "" {
				name = e.Name()
			}
			seen = append(seen, Seen{
				Name: name, Path: path, Real: real, Description: d.description,
				WhenToUse: d.whenToUse, ManualOnly: d.manual, Err: d.err,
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

	path := filepath.Join(dir, "SKILL.md")
	info, err := os.Lstat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		d.err = errors.New("the folder has no SKILL.md file")
		// A file with almost the right name shows that a skill was meant.
		if !hasMisnamedSkillFile(dir) {
			d.severity = Low
		}
		return d
	case err != nil:
		d.err = err
		return d
	case info.Mode()&fs.ModeSymlink != 0:
		d.err = errors.New("SKILL.md is a link, so Skillparcel did not check it")
		d.severity = Low
		return d
	case !info.Mode().IsRegular():
		d.err = errors.New("SKILL.md is not a regular file")
		return d
	}
	d.modTime = info.ModTime()
	d.data = skills.ReadFileLimited(path, headerLimit)
	d.err = d.parse()
	return d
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
	lines := strings.Split(strings.ReplaceAll(string(d.data), "\r\n", "\n"), "\n")
	if strings.TrimRight(lines[0], " \t") != "---" {
		return errors.New("SKILL.md must start with a YAML header between --- lines")
	}
	for i := 1; i < len(lines); i++ {
		if strings.TrimRight(lines[i], " \t") != "---" {
			continue
		}
		var h struct {
			Name        string `yaml:"name"`
			Description string `yaml:"description"`
			WhenToUse   string `yaml:"when_to_use"`
			Manual      any    `yaml:"disable-model-invocation"`
		}
		if err := yaml.Unmarshal([]byte(strings.Join(lines[1:i], "\n")), &h); err != nil {
			// Claude Code still loads a header with, for example, an unquoted ": ".
			fields := looseFields(lines[1:i])
			if fields["name"] == "" || fields["description"] == "" {
				return fmt.Errorf("the YAML header in SKILL.md is not valid: %v", err)
			}
			d.strict = err
			h.Name, h.Description, h.WhenToUse = fields["name"], fields["description"], fields["when_to_use"]
			h.Manual = fields["disable-model-invocation"]
		}
		d.name = strings.TrimSpace(h.Name)
		d.description = strings.TrimSpace(h.Description)
		d.whenToUse = strings.TrimSpace(h.WhenToUse)
		d.manual = strings.EqualFold(fmt.Sprint(h.Manual), "true")
		if d.description == "" {
			return errors.New("SKILL.md has no description")
		}
		return nil
	}
	return errors.New("the YAML header in SKILL.md has no closing --- line")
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

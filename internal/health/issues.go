package health

import (
	"bytes"
	"cmp"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/zaki2993/skillparcel/internal/agents"
	"github.com/zaki2993/skillparcel/internal/skills"
)

// Kind is the type of an Issue.
type Kind string

const (
	KindBroken          Kind = "broken"
	KindBrokenLink      Kind = "broken-link"
	KindListFull        Kind = "list-full"
	KindTwoVersions     Kind = "two-versions"
	KindLongDescription Kind = "long-description"
	KindRisky           Kind = "risky"
	KindMissingDep      Kind = "missing-dep"
	KindUnused          Kind = "unused"
	KindStrictHeader    Kind = "strict-header"
	KindBadName         Kind = "bad-name"
)

// Severity ranks an Issue.
type Severity string

const (
	High   Severity = "High"
	Medium Severity = "Medium"
	Low    Severity = "Low"
)

// Issue is one problem, for all agents that have it.
type Issue struct {
	Kind     Kind     `json:"kind"`
	Severity Severity `json:"severity"`
	Skill    string   `json:"skill"` // Empty when the issue is not about one skill.
	Agents   []string `json:"agents"`
	Paths    []string `json:"paths"`
	Title    string   `json:"title"`
	Detail   string   `json:"detail"`
	Fix      string   `json:"fix"`
}

const (
	unusedAfter = 60 * 24 * time.Hour
	// A newer skill had no fair chance of use yet, and shorter logs say too little.
	newSkill      = 14 * 24 * time.Hour
	maxSuggestion = 5
	maxLinkNames  = 8
	// Limits for the comparison of two folders.
	maxHashFiles = 1000
	maxHashBytes = 50 << 20
)

// collector merges the same issue of several agents.
type collector struct {
	byKey map[string]*Issue
	order []string
}

// add records issue for agent. same tells apart issues with equal text.
func (c *collector) add(agent string, issue Issue, same string) {
	key := strings.Join([]string{string(issue.Kind), issue.Skill, same, issue.Detail}, "\x00")
	old, ok := c.byKey[key]
	if !ok {
		issue.Paths = slices.Clone(issue.Paths)
		old = &issue
		c.byKey[key] = old
		c.order = append(c.order, key)
	}
	if !slices.Contains(old.Agents, agent) {
		old.Agents = append(old.Agents, agent)
	}
	for _, p := range issue.Paths {
		if !slices.Contains(old.Paths, p) {
			old.Paths = append(old.Paths, p)
		}
	}
}

func (c *collector) sorted() []Issue {
	var out []Issue
	for _, key := range c.order {
		issue := *c.byKey[key]
		slices.Sort(issue.Paths)
		// Agents that share a folder give the same path more than once.
		issue.Paths = slices.Compact(issue.Paths)
		out = append(out, issue)
	}
	rank := map[Severity]int{High: 0, Medium: 1, Low: 2}
	slices.SortStableFunc(out, func(a, b Issue) int {
		return cmp.Or(
			cmp.Compare(rank[a.Severity], rank[b.Severity]),
			cmp.Compare(a.Kind, b.Kind),
			cmp.Compare(a.Skill, b.Skill),
			slices.Compare(a.Paths, b.Paths),
			cmp.Compare(a.Detail, b.Detail),
		)
	})
	return out
}

// entry is one real skill folder and the agents that read it.
type entry struct {
	seen   Seen // The first entry that leads to the folder.
	agents []string
	failed []string // The agents that do not load it.
	claude []string // The agents that cut its text in their list.
	paths  []string
	// The agents whose logs we read and that have it in their list.
	logged, loggedPaths []string
}

// check finds the issues that need the skills of the agents.
func (in *inspector) check(views []View) {
	var order []string
	entries := map[string]*entry{}
	for _, v := range views {
		for _, s := range v.Skills {
			e, ok := entries[s.Real]
			if !ok {
				e = &entry{seen: s}
				entries[s.Real] = e
				order = append(order, s.Real)
			}
			e.agents = append(e.agents, v.Agent.Name)
			e.paths = append(e.paths, s.Path)
			if s.Err != nil {
				e.failed = append(e.failed, v.Agent.Name)
			}
			if _, listed := in.cost(v.Agent, s); !listed {
				continue
			}
			if v.Agent.Command == "claude" {
				e.claude = append(e.claude, v.Agent.Name)
			}
			if in.hasLogs(v.Agent) {
				e.logged = append(e.logged, v.Agent.Name)
				e.loggedPaths = append(e.loggedPaths, s.Path)
			}
		}
	}

	findings := in.audit(order)
	for _, real := range order {
		e := entries[real]
		if len(e.failed) > 0 {
			in.broken(e)
		} else {
			in.longDescription(e)
			in.strictHeader(e)
			in.badName(e)
		}
		in.risky(e, findings[real])
	}
	for _, v := range views {
		in.listFull(v)
		in.twoVersions(v)
		in.missingDeps(v)
	}
	in.unused(order, entries)
}

// addFor records one issue about a skill folder for each agent in names.
func (in *inspector) addFor(names []string, e *entry, issue Issue) {
	issue.Skill = e.seen.Name
	issue.Paths = e.paths
	for _, name := range names {
		in.issues.add(name, issue, e.seen.Real)
	}
}

func (in *inspector) broken(e *entry) {
	d := in.docs[e.seen.Real]
	issue := Issue{
		Kind: KindBroken, Severity: d.severity,
		Title:  "An agent cannot load this skill",
		Detail: sentence(d.err.Error()),
		Fix:    "Correct the SKILL.md file, or install the skill again.",
	}
	if d.severity == Low {
		issue.Title = "This folder may not be a working skill"
		issue.Fix = "Add a normal SKILL.md file, or remove the folder if you do not need it."
	}
	if d.claude {
		issue.Severity = Medium
		issue.Title = "Some agents may not load this skill"
		issue.Fix = "Add a header with a name and a description to SKILL.md."
	}
	in.addFor(e.failed, e, issue)
}

// sentence starts text with a capital letter and ends it with a period.
func sentence(text string) string {
	r, n := utf8.DecodeRuneInString(text)
	return strings.TrimSuffix(string(unicode.ToUpper(r))+text[n:], ".") + "."
}

func (in *inspector) strictHeader(e *entry) {
	err := in.docs[e.seen.Real].strict
	if err == nil {
		return
	}
	in.addFor(e.agents, e, Issue{
		Kind: KindStrictHeader, Severity: Medium,
		Title:  "Some agents may not load this skill",
		Detail: fmt.Sprintf("A strict YAML reader refuses the header in SKILL.md: %v.", err),
		Fix:    "Put the description in quotes.",
	})
}

// badName finds a name that is not in the Agent Skills standard. Claude Code
// and Codex still load the skill, but other agents do not have to.
func (in *inspector) badName(e *entry) {
	name := in.docs[e.seen.Real].name
	folder := filepath.Base(e.seen.Path)
	issue := Issue{Kind: KindBadName, Severity: Low, Title: "Some agents may not load this skill"}
	switch {
	case name == "":
		return
	case !skills.ValidName(name):
		issue.Detail = fmt.Sprintf("The name %q is not in the standard form.", name)
		issue.Fix = "Use only small letters, digits, and single hyphens in the name, at most 64 characters."
	case name != folder && name != filepath.Base(e.seen.Real):
		issue.Detail = fmt.Sprintf("The name in SKILL.md is %q, but the folder is %q.", name, folder)
		issue.Fix = "Give the folder and the skill the same name."
	default:
		return
	}
	in.addFor(e.agents, e, issue)
}

func (in *inspector) longDescription(e *entry) {
	description := utf8.RuneCountInString(e.seen.Description)
	total := description + utf8.RuneCountInString(e.seen.WhenToUse)
	var facts []string
	var names []string
	if description > specDescriptionLimit {
		facts = append(facts, fmt.Sprintf("The description has %d characters. The Agent Skills limit is %d.", description, specDescriptionLimit))
		names = e.agents
	}
	if total > claudeTextLimit && len(e.claude) > 0 {
		facts = append(facts, fmt.Sprintf("Claude Code cuts the description and when_to_use text after %d characters. This skill has %d.", claudeTextLimit, total))
		if names == nil {
			names = e.claude
		}
	}
	if len(facts) == 0 {
		return
	}
	in.addFor(names, e, Issue{
		Kind: KindLongDescription, Severity: Low,
		Title:  "The description is too long",
		Detail: strings.Join(facts, " "),
		Fix:    "Make the description shorter. Put the most important words first.",
	})
}

// audit returns the High findings of the audit for each folder. The audit is
// the slow part, so it runs for several files at once.
func (in *inspector) audit(folders []string) map[string][]skills.Finding {
	var wg sync.WaitGroup
	limit := make(chan struct{}, runtime.NumCPU())
	perFile := make(map[string][][]skills.Finding, len(folders))
	for _, dir := range folders {
		// A folder without SKILL.md is not a skill, so its files are not read.
		if in.docs[dir].data == nil {
			continue
		}
		files, _, err := skills.ReadForView(dir)
		if err != nil {
			continue
		}
		results := make([][]skills.Finding, len(files))
		perFile[dir] = results
		for i, f := range files {
			if f.Symlink || f.TooLarge {
				continue
			}
			wg.Add(1)
			limit <- struct{}{}
			go func() {
				defer wg.Done()
				for _, finding := range skills.AuditFile(f.Path, f.Exec, f.Data) {
					// In a text file this rule only sees words that name both things.
					if finding.Severity == skills.SeverityHigh && (finding.Rule != "secret-network" || isScript(f)) {
						results[i] = append(results[i], finding)
					}
				}
				<-limit
			}()
		}
	}
	wg.Wait()

	high := make(map[string][]skills.Finding, len(perFile))
	for dir, results := range perFile {
		high[dir] = slices.Concat(results...)
	}
	return high
}

func isScript(f skills.ViewEntry) bool {
	if f.Exec || strings.HasPrefix(f.Path, "scripts/") {
		return true
	}
	switch strings.ToLower(filepath.Ext(f.Path)) {
	case ".sh", ".bash", ".zsh", ".fish", ".ps1", ".bat", ".cmd", ".py", ".rb", ".pl", ".php", ".js", ".mjs", ".cjs", ".ts", ".lua":
		return true
	}
	return false
}

func (in *inspector) risky(e *entry, high []skills.Finding) {
	if len(high) == 0 {
		return
	}
	first := high[0]
	where := first.Path
	if first.Line > 0 {
		where = fmt.Sprintf("%s, line %d", first.Path, first.Line)
	}
	detail := fmt.Sprintf("In %s: %s.", where, first.Message)
	switch more := len(high) - 1; {
	case more == 1:
		detail += " There is 1 more warning."
	case more > 1:
		detail += fmt.Sprintf(" There are %d more warnings.", more)
	}
	in.addFor(e.agents, e, Issue{
		Kind: KindRisky, Severity: Medium,
		Title:  "This skill has a risky instruction or script",
		Detail: detail,
		Fix:    "Read that file. Remove the skill if you do not trust it.",
	})
}

func (in *inspector) listFull(v View) {
	l := v.Listing
	if !l.Known || l.Chars <= l.Limit {
		return
	}
	type item struct {
		name   string
		chars  int
		unused bool
	}
	var items []item
	for _, s := range v.Skills {
		if chars, ok := in.cost(v.Agent, s); ok {
			items = append(items, item{s.Name, chars, in.opts.Usage != nil && !in.usedLately(s)})
		}
	}
	slices.SortFunc(items, func(a, b item) int {
		if a.unused != b.unused {
			if a.unused {
				return -1
			}
			return 1
		}
		return cmp.Or(cmp.Compare(b.chars, a.chars), cmp.Compare(a.name, b.name))
	})
	var names []string
	for _, it := range items[:min(maxSuggestion, len(items))] {
		names = append(names, it.name)
	}
	fix := "Remove or turn off skills that you do not need, for example: " + strings.Join(names, ", ") + "."
	if v.Agent.Command == "claude" {
		fix = "Turn off skills that you do not need, or shorten their descriptions. Start with: " + strings.Join(names, ", ") + "."
	}
	in.issues.add(v.Agent.Name, Issue{
		Kind: KindListFull, Severity: High,
		Title:  "The skill list is too long",
		Detail: fmt.Sprintf("The list needs %d characters. The limit is %d.", l.Chars, l.Limit),
		Fix:    fix,
	}, fix)
}

func (in *inspector) twoVersions(v View) {
	var order []string
	byName := map[string][]Seen{}
	for _, s := range v.Skills {
		if s.Err != nil {
			continue
		}
		key := strings.ToLower(s.Name)
		if byName[key] == nil {
			order = append(order, key)
		}
		byName[key] = append(byName[key], s)
	}
	for _, key := range order {
		group := byName[key]
		if len(group) < 2 {
			continue
		}
		var reals, paths []string
		hashes := map[string]bool{}
		for _, s := range group {
			hash := in.hash(s.Real)
			if hash == "" {
				continue
			}
			hashes[hash] = true
			reals = append(reals, s.Real)
			paths = append(paths, s.Path)
		}
		if len(hashes) < 2 {
			continue
		}
		slices.Sort(reals)
		in.issues.add(v.Agent.Name, Issue{
			Kind: KindTwoVersions, Severity: Medium, Skill: group[0].Name, Paths: paths,
			Title:  "Two different versions of one skill",
			Detail: "The agent sees two folders with this name and their content is not the same.",
			Fix:    "Keep the version that you want and remove the other one.",
		}, strings.Join(reals, "\x00"))
	}
}

// hash returns a hash of all files in the real folder dir, or "" if it cannot
// read them all.
func (in *inspector) hash(dir string) string {
	if h, ok := in.hashes[dir]; ok {
		return h
	}
	h := sha256.New()
	files, size := 0, int64(0)
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if d.Name() == ".git" {
				return filepath.SkipDir
			}
			return nil
		}
		rel, err := filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		info, err := os.Stat(path) // A link to a file counts as the file.
		if d.Type()&fs.ModeSymlink != 0 && (err != nil || !info.Mode().IsRegular()) {
			target, err := os.Readlink(path)
			fmt.Fprintf(h, "l %q %q\n", rel, target)
			return err
		}
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		files++
		size += info.Size()
		if files > maxHashFiles || size > maxHashBytes {
			return errors.New("the folder is too large")
		}
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		defer f.Close()
		fmt.Fprintf(h, "f %q %d\n", rel, info.Size())
		_, err = io.Copy(h, f)
		return err
	})
	sum := ""
	if err == nil {
		sum = hex.EncodeToString(h.Sum(nil))
	}
	in.hashes[dir] = sum
	return sum
}

// missingDeps reports only declared dependencies and skill links. A guess
// from the text is not sure enough.
func (in *inspector) missingDeps(v View) {
	var present map[string]string
	for _, s := range v.Skills {
		if s.Err != nil {
			continue
		}
		data := in.docs[s.Real].data
		// A sure dependency needs one of these words. The parse is slow.
		if !bytes.Contains(data, []byte("depends")) && !bytes.Contains(data, []byte("SKILL.md")) {
			continue
		}
		deps := skills.DeclaredDepNames(s.Name, data)
		if len(deps) == 0 {
			continue
		}
		if present == nil {
			present = presentSkills(v)
		}
		// The agent can open a link that leads to a real file.
		reachable := map[string]bool{}
		for _, ref := range skills.ParseDeps(data) {
			if ref.Source != "link" {
				continue
			}
			if _, err := os.Stat(filepath.Join(s.Real, filepath.FromSlash(ref.Raw))); err == nil {
				reachable[ref.Name] = true
			}
		}
		var missing []string
		for _, dep := range skills.CheckDeps(s.Name, deps, present) {
			if !dep.Present && !reachable[dep.Name] {
				missing = append(missing, dep.Name)
			}
		}
		if len(missing) == 0 {
			continue
		}
		in.issues.add(v.Agent.Name, Issue{
			Kind: KindMissingDep, Severity: Low, Skill: s.Name, Paths: []string{s.Path},
			Title:  "A skill needs another skill that is not there",
			Detail: "It needs: " + strings.Join(missing, ", ") + ".",
			Fix:    "Install the missing skill for this agent.",
		}, s.Real)
	}
}

// presentSkills indexes the skills of one agent by name and by folder name.
func presentSkills(v View) map[string]string {
	var found []skills.Found
	for _, s := range v.Skills {
		if s.Err != nil {
			continue
		}
		found = append(found, skills.Found{Path: s.Path, Skill: &skills.Skill{Name: s.Name}})
		if base := filepath.Base(s.Path); base != s.Name {
			found = append(found, skills.Found{Path: s.Path, Skill: &skills.Skill{Name: base}})
		}
	}
	return skills.PresentSkillPaths([]agents.Agent{v.Agent}, found)
}

func daysBetween(from, to time.Time) int { return int(to.Sub(from).Hours() / 24) }

func (in *inspector) usedLately(s Seen) bool {
	return in.useOf(s.Name).Last.After(in.opts.Now.Add(-unusedAfter))
}

// unused makes one issue for all skills without a recent use.
func (in *inspector) unused(order []string, entries map[string]*entry) {
	if in.opts.Usage == nil {
		return
	}
	var names, paths, agentNames []string
	// Claude Code deletes old logs, so they can cover less than 60 days.
	days := int(unusedAfter.Hours() / 24)
	for _, real := range order {
		e := entries[real]
		d := in.docs[real]
		if len(e.logged) == 0 || in.usedLately(e.seen) || in.opts.Now.Sub(d.modTime) <= newSkill ||
			in.days[e.seen.Name] < int(newSkill.Hours()/24) {
			continue
		}
		days = min(days, in.days[e.seen.Name])
		if !slices.Contains(names, e.seen.Name) {
			names = append(names, e.seen.Name)
		}
		paths = append(paths, e.loggedPaths...)
		agentNames = append(agentNames, e.logged...)
	}
	if len(names) == 0 {
		return
	}
	slices.Sort(names)
	issue := Issue{
		Kind: KindUnused, Severity: Low, Paths: paths,
		Title:  fmt.Sprintf("Some skills were not used in the last %d days", days),
		Detail: fmt.Sprintf("The session logs show no use of: %s.", strings.Join(names, ", ")),
		Fix:    "Remove or turn off the ones that you no longer need.",
	}
	for _, name := range agentNames {
		in.issues.add(name, issue, "")
	}
}

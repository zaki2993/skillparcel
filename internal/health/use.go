package health

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/zaki2993/skillparcel/internal/agents"
	"github.com/zaki2993/skillparcel/internal/store"
	"github.com/zaki2993/skillparcel/internal/usage"
)

// SkillUse is how often the user used one skill.
type SkillUse struct {
	Name  string    `json:"name"`
	Count int       `json:"count"`
	Last  time.Time `json:"last,omitzero"`
	// Days is how many days the logs cover, for all agents that list the skill.
	// Zero means not known.
	Days int `json:"days,omitempty"`
}

// NoUse is the text for a skill without a use. Old logs can be gone, so it does
// not say "never".
func (u SkillUse) NoUse() string {
	switch u.Days {
	case 0:
		return "no use found"
	case 1:
		return "no use in the last day"
	}
	return fmt.Sprintf("no use in the last %d days", u.Days)
}

// hasLogs reports whether there are session logs of a.
func (in *inspector) hasLogs(a agents.Agent) bool {
	_, ok := in.opts.Since[a.Command]
	return ok
}

// addUse collects what use needs to know about one agent.
func (in *inspector) addUse(v View) {
	since, ok := in.opts.Since[v.Agent.Command]
	days := max(1, daysBetween(since, in.opts.Now))
	for _, s := range v.Skills {
		if old := in.days[s.Name]; ok && !in.partial && (old == 0 || days < old) {
			in.days[s.Name] = days
		}
		// A log can name a skill by its folder.
		for _, name := range []string{s.Name, filepath.Base(s.Path)} {
			if !slices.Contains(in.aliases[s.Name], name) {
				in.aliases[s.Name] = append(in.aliases[s.Name], name)
			}
		}
	}
}

// useOf adds the uses of all names of one skill.
func (in *inspector) useOf(name string) SkillUse {
	u := SkillUse{Name: name, Days: in.days[name]}
	for _, alias := range in.aliases[name] {
		other := in.opts.Usage[alias]
		u.Count += other.Count
		if other.Last.After(u.Last) {
			u.Last = other.Last
		}
	}
	return u
}

// use lists the skills of the agents with session logs, the least used first.
// It is nil when there is nothing to show.
func (in *inspector) use(views []View) []SkillUse {
	if in.opts.Usage == nil {
		return nil
	}
	var out []SkillUse
	done := map[string]bool{}
	for _, v := range views {
		if !in.hasLogs(v.Agent) {
			continue
		}
		for _, s := range v.Skills {
			if s.Err == nil && !done[s.Name] {
				done[s.Name] = true
				out = append(out, in.useOf(s.Name))
			}
		}
	}
	slices.SortFunc(out, func(a, b SkillUse) int {
		return cmp.Or(cmp.Compare(a.Count, b.Count), a.Last.Compare(b.Last), cmp.Compare(a.Name, b.Name))
	})
	return out
}

// Scan is Inspect with the skill use from the session logs. Nil logs means that
// it does not read them. It does not give the use when there are no log files.
func Scan(ctx context.Context, list []agents.Agent, opts Options, logs *usage.Options) Report {
	in, views := open(list, opts)
	if logs != nil {
		in.countUse(ctx, views, *logs)
	}
	return in.report(views)
}

func (in *inspector) countUse(ctx context.Context, views []View, count usage.Options) {
	for _, v := range views {
		if v.Agent.Command != "claude" && v.Agent.Command != "codex" {
			continue
		}
		for _, s := range v.Skills {
			count.Names = append(count.Names, s.Name, filepath.Base(s.Path))
		}
	}
	if len(count.Names) == 0 {
		return
	}
	slices.Sort(count.Names)
	count.Names = slices.Compact(count.Names)
	res, err := usage.Count(ctx, count)
	if err == nil && res.Files > 0 {
		in.opts.Usage, in.opts.Since = res.Uses, res.Since
		in.partial = res.Skipped > 0
	}
}

// LogDirs returns the folders of Claude Code and Codex under home.
func LogDirs(home string) (claude, codex string) {
	claude = cmp.Or(os.Getenv("CLAUDE_CONFIG_DIR"), filepath.Join(home, ".claude"))
	codex = cmp.Or(os.Getenv("CODEX_HOME"), filepath.Join(home, ".codex"))
	return claude, codex
}

// choice is the content of health.json.
type choice struct {
	Usage bool `json:"usage"`
}

func choicePath(configPath string) string {
	return filepath.Join(filepath.Dir(configPath), "health.json")
}

// CountsUse reports whether the user chose to count skill use. configPath is the
// path of config.json. A missing or invalid health.json means no.
func CountsUse(configPath string) bool {
	if configPath == "" {
		return false
	}
	data, err := os.ReadFile(choicePath(configPath))
	var c choice
	return err == nil && json.Unmarshal(data, &c) == nil && c.Usage
}

// SetCountsUse saves the choice.
func SetCountsUse(configPath string, on bool) error {
	if configPath == "" {
		return errors.New("there is no settings folder")
	}
	return store.WriteJSON(choicePath(configPath), choice{Usage: on})
}

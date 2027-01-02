package health

import (
	"cmp"
	"context"
	"encoding/json"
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
	Last  time.Time `json:"last"` // Zero when there is no use.
}

// NoUse is the text for a skill without a use. Old logs can be gone, so it does
// not say "never".
func (r Report) NoUse() string {
	switch r.Days {
	case 0:
		return "no use found"
	case 1:
		return "no use in the last day"
	}
	return fmt.Sprintf("no use in the last %d days", r.Days)
}

// hasLogs reports whether usage.Count can read the session logs of a.
func hasLogs(a agents.Agent) bool { return a.Command == "claude" || a.Command == "codex" }

// use lists the skills of the agents with session logs, the least used first.
func (in *inspector) use(views []View) []SkillUse {
	if in.opts.Usage == nil {
		return nil
	}
	out := []SkillUse{}
	done := map[string]bool{}
	for _, v := range views {
		if !hasLogs(v.Agent) {
			continue
		}
		for _, s := range v.Skills {
			if s.Err != nil || done[s.Name] {
				continue
			}
			done[s.Name] = true
			u := SkillUse{Name: s.Name, Count: in.opts.Usage[s.Name].Count, Last: in.opts.Usage[s.Name].Last}
			// A log can name a skill by its folder.
			if base := filepath.Base(s.Path); base != s.Name {
				other := in.opts.Usage[base]
				u.Count += other.Count
				if other.Last.After(u.Last) {
					u.Last = other.Last
				}
			}
			out = append(out, u)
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
	report := Inspect(list, opts)
	if logs == nil {
		return report
	}
	count := *logs
	for _, v := range report.Agents {
		if !hasLogs(v.Agent) {
			continue
		}
		for _, s := range v.Skills {
			count.Names = append(count.Names, s.Name, filepath.Base(s.Path))
		}
	}
	slices.Sort(count.Names)
	count.Names = slices.Compact(count.Names)
	res, err := usage.Count(ctx, count)
	if err != nil || res.Files == 0 {
		return report
	}
	opts.Usage, opts.Since = res.Uses, res.Since
	return Inspect(list, opts)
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
	return store.WriteJSON(choicePath(configPath), choice{Usage: on})
}

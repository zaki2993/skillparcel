package cli

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"

	"github.com/zaki2993/skillparcel/internal/agents"
	"github.com/zaki2993/skillparcel/internal/health"
	"github.com/zaki2993/skillparcel/internal/store"
	"github.com/zaki2993/skillparcel/internal/usage"
)

const doctorHelpText = `Usage:
  skillparcel doctor [flags]

Show what your agents see, and what to fix. It does not change your skills.
The exit code is 1 when there is a High issue, else 0.

Flags:
  --usage      Also count how often you use each skill. This reads the session
               logs of Claude Code and Codex on this computer, for this run only.
               Nothing leaves this computer.
  --json       Print the result as JSON.
  -h, --help   Show this help.
`

type doctorAgent struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Skills     int    `json:"skills"`
	Characters int    `json:"characters"`
	Limit      int    `json:"limit"`
	LimitKnown bool   `json:"limit_known"`
	Note       string `json:"note"`
}

func runDoctor(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("doctor", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	withUsage := fs.Bool("usage", false, "")
	asJSON := fs.Bool("json", false, "")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprint(stdout, doctorHelpText)
			return 0
		}
		return usageError(stderr, err.Error())
	}
	if fs.NArg() > 0 {
		return usageError(stderr, fmt.Sprintf("doctor takes no arguments, got %q", fs.Arg(0)))
	}

	home, _, all, cfg, _, code := loadAgentsConfig(stderr)
	if code != 0 {
		return code
	}
	list := configuredAgents(all, cfg.Agents)
	if len(list) == 0 {
		for _, d := range agents.Detect(all, exec.LookPath) {
			if d.State == agents.Installed {
				list = append(list, d.Agent)
			}
		}
	}

	claudeDir, codexDir := health.LogDirs(home)
	var logs *usage.Options
	if *withUsage {
		logs = &usage.Options{ClaudeDir: claudeDir, CodexDir: codexDir}
		if dir, err := store.CacheDir(); err == nil {
			logs.CachePath = filepath.Join(dir, "usage.json")
		}
	}
	report := health.Scan(context.Background(), list,
		health.Options{ClaudeSettings: filepath.Join(claudeDir, "settings.json")}, logs)

	if *asJSON {
		printDoctorJSON(stdout, report)
	} else {
		printDoctor(stdout, home, report, *withUsage)
	}
	if slices.ContainsFunc(report.Issues, func(i health.Issue) bool { return i.Severity == health.High }) {
		return 1
	}
	return 0
}

func printDoctorJSON(w io.Writer, report health.Report) {
	out := struct {
		Agents []doctorAgent     `json:"agents"`
		Issues []health.Issue    `json:"issues"`
		Usage  []health.SkillUse `json:"usage,omitempty"`
		Days   int               `json:"usage_days,omitempty"` // Days that the logs cover.
	}{[]doctorAgent{}, []health.Issue{}, report.Use, report.Days}
	for _, v := range report.Agents {
		l := v.Listing
		out.Agents = append(out.Agents, doctorAgent{v.Agent.Command, v.Agent.Name, l.Skills, l.Chars, l.Limit, l.Known, l.Note})
	}
	out.Issues = append(out.Issues, report.Issues...)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(out)
}

func printDoctor(w io.Writer, home string, report health.Report, withUsage bool) {
	if len(report.Agents) == 0 {
		fmt.Fprintln(w, "No agents found.")
		return
	}
	width := 0
	for _, v := range report.Agents {
		width = max(width, len(v.Agent.Name))
	}
	for _, v := range report.Agents {
		l := v.Listing
		size := "limit not known"
		if l.Known {
			size = fmt.Sprintf("%d of %d characters", l.Chars, l.Limit)
		}
		fmt.Fprintf(w, "%-*s  %d %s, %s\n", width, v.Agent.Name, l.Skills, pluralize(l.Skills, "skill", "skills"), size)
	}

	if len(report.Issues) == 0 {
		fmt.Fprintln(w, "\nNo problems found.")
	}
	for _, i := range report.Issues {
		title := i.Title
		if i.Skill != "" {
			title += ": " + i.Skill
		}
		fmt.Fprintf(w, "\n[%s] %s\n", i.Severity, sanitizeLine(title))
		fmt.Fprintf(w, "  %s\n", sanitizeLine(i.Detail))
		fmt.Fprintf(w, "  Agents: %s\n", strings.Join(i.Agents, ", "))
		for _, p := range i.Paths {
			fmt.Fprintf(w, "  %s\n", sanitizeLine(shortPath(home, p)))
		}
		fmt.Fprintf(w, "  Fix: %s\n", sanitizeLine(i.Fix))
	}

	if !withUsage {
		return
	}
	if report.Use == nil {
		fmt.Fprintln(w, "\nThere are no session logs of Claude Code or Codex.")
		return
	}
	fmt.Fprintln(w, "\nUse of your skills, the least used first:")
	for _, u := range report.Use {
		use := report.NoUse()
		if u.Count > 0 {
			use = fmt.Sprintf("%d %s, last on %s", u.Count, pluralize(u.Count, "time", "times"), u.Last.Local().Format("2006-01-02"))
		}
		fmt.Fprintf(w, "  %s  %s\n", sanitizeLine(u.Name), use)
	}
}

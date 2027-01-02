package health

import (
	"encoding/json"
	"os"
	"path/filepath"
	"unicode/utf8"

	"github.com/zaki2993/skillparcel/internal/agents"
)

// Claude Code numbers: https://code.claude.com/docs/en/skills
const (
	// claudeTextLimit cuts description plus when_to_use for each skill.
	// https://code.claude.com/docs/en/skills
	claudeTextLimit = 1536
	// claudeFraction is the share of the context window for the list.
	// https://code.claude.com/docs/en/skills
	claudeFraction = 0.01
	// contextWindow is the assumed context window in tokens.
	contextWindow = 200_000
	// charsPerToken is a rough size of a token.
	// https://code.claude.com/docs/en/skills
	charsPerToken = 4
)

const (
	// codexFraction is the share of the context window for the list.
	// https://developers.openai.com/codex/skills
	codexFraction = 0.02
	// specDescriptionLimit is the Agent Skills limit for a description.
	// https://developers.openai.com/codex/skills
	specDescriptionLimit = 1024
)

const (
	claudeNote = "This is an estimate for a 200k context window. Plugin and built-in skills are not counted."
	codexNote  = "This is an estimate for a 200k context window. Codex lists only skill names and locations by default, so ask for a skill by its name."
	otherNote  = "The list limit of this agent is not known."
)

// Listing is the space that the skill list of one agent takes, in characters.
type Listing struct {
	Skills int
	Chars  int
	Limit  int
	Known  bool // Limit is known.
	Note   string
}

// readSettings reads the Claude Code settings. A missing or invalid file or
// value keeps the default.
func (in *inspector) readSettings() {
	in.fraction = claudeFraction
	path := in.opts.ClaudeSettings
	if path == "" {
		dir := os.Getenv("CLAUDE_CONFIG_DIR")
		if dir == "" {
			home, err := os.UserHomeDir()
			if err != nil {
				return
			}
			dir = filepath.Join(home, ".claude")
		}
		path = filepath.Join(dir, "settings.json")
	}
	if info, err := os.Stat(path); err != nil || !info.Mode().IsRegular() {
		return
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var raw map[string]json.RawMessage
	if json.Unmarshal(data, &raw) != nil {
		return
	}
	var overrides map[string]string
	if json.Unmarshal(raw["skillOverrides"], &overrides) == nil {
		in.overrides = overrides
	}
	var fraction float64
	if json.Unmarshal(raw["skillListingBudgetFraction"], &fraction) == nil && fraction > 0 && fraction <= 1 {
		in.fraction = fraction
	}
}

// cost returns the characters that s takes in the list of a, and whether it
// is in the list at all.
func (in *inspector) cost(a agents.Agent, s Seen) (int, bool) {
	if s.Err != nil {
		return 0, false
	}
	name := utf8.RuneCountInString(s.Name)
	description := utf8.RuneCountInString(s.Description)
	switch a.Command {
	case "claude":
		override, ok := in.overrides[s.Name]
		if !ok {
			override = in.overrides[filepath.Base(s.Path)]
		}
		switch {
		case s.ManualOnly || override == "off" || override == "user-invocable-only":
			return 0, false
		case override == "name-only":
			return name, true
		}
		return name + min(description+utf8.RuneCountInString(s.WhenToUse), claudeTextLimit), true
	case "codex":
		return name + utf8.RuneCountInString(filepath.Join(s.Path, "SKILL.md")), true
	}
	return name + description, true
}

func (in *inspector) listing(a agents.Agent, seen []Seen) Listing {
	l := Listing{Note: otherNote}
	switch a.Command {
	case "claude":
		l = Listing{Known: true, Limit: int(in.fraction * contextWindow * charsPerToken), Note: claudeNote}
	case "codex":
		l = Listing{Known: true, Limit: codexFraction * contextWindow * charsPerToken, Note: codexNote}
	}
	for _, s := range seen {
		if chars, ok := in.cost(a, s); ok {
			l.Skills++
			l.Chars += chars
		}
	}
	return l
}

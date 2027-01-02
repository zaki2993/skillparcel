package usage

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"regexp"
	"strings"
	"time"
)

// The markers are cheap to find. Only a line with one of them is decoded.
var (
	claudeTool    = []byte(`"name":"Skill"`)
	claudeCommand = []byte(`<command-name>`)
	codexPath     = []byte(`/SKILL.md`)
	codexTag      = []byte(`<skill>`)
)

var (
	// A "plugin:name" skill does not match, so it is never counted.
	skillName   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$`)
	commandName = regexp.MustCompile(`<command-name>/([^<]+)</command-name>`)
	// A skill can be in a group folder.
	skillPath    = regexp.MustCompile(`skills/(?:[A-Za-z0-9_.-]+/)*([A-Za-z0-9][A-Za-z0-9_.-]{0,63})/SKILL\.md`)
	skillMessage = regexp.MustCompile(`^\s*<skill>\s*<name>([^<]+)</name>`)
)

// scan returns the uses in one log file.
func scan(ctx context.Context, f logFile) ([]hit, error) {
	file, err := os.Open(f.path)
	if err != nil {
		return nil, err
	}
	defer file.Close()

	var hits []hit
	// A Codex session counts each skill once, at its last use.
	session := map[string]int64{}
	err = eachLine(ctx, file, func(line []byte) {
		if f.codex {
			if bytes.Contains(line, codexPath) || bytes.Contains(line, codexTag) {
				codexLine(line, f.mtime, session)
			}
		} else if bytes.Contains(line, claudeTool) || bytes.Contains(line, claudeCommand) {
			hits = claudeLine(line, f.mtime, hits)
		}
	})
	if err != nil {
		return nil, err
	}
	for name, t := range session {
		hits = append(hits, hit{Skill: name, Time: t})
	}
	sortHits(hits)
	return hits, nil
}

type contentBlock struct {
	Type  string          `json:"type"`
	ID    string          `json:"id"`
	Name  string          `json:"name"`
	Text  string          `json:"text"`
	Input json.RawMessage `json:"input"`
}

func claudeLine(line []byte, fallback time.Time, hits []hit) []hit {
	var l struct {
		Type      string `json:"type"`
		UUID      string `json:"uuid"`
		Timestamp string `json:"timestamp"`
		Message   struct {
			Content json.RawMessage `json:"content"`
		} `json:"message"`
	}
	if json.Unmarshal(line, &l) != nil || (l.Type != "assistant" && l.Type != "user") {
		return hits
	}
	var blocks []contentBlock
	var text string
	if json.Unmarshal(l.Message.Content, &text) == nil {
		blocks = []contentBlock{{Type: "text", Text: text}}
	} else if json.Unmarshal(l.Message.Content, &blocks) != nil {
		return hits
	}

	add := func(name, id string) {
		if !skillName.MatchString(name) {
			return
		}
		if id != "" {
			sum := sha256.Sum256([]byte(id))
			id = hex.EncodeToString(sum[:8])
		}
		hits = append(hits, hit{Skill: name, Time: lineTime(l.Timestamp, fallback), ID: id})
	}
	for _, b := range blocks {
		switch {
		case l.Type == "assistant" && b.Type == "tool_use" && b.Name == "Skill":
			var in struct {
				Skill string `json:"skill"`
			}
			if json.Unmarshal(b.Input, &in) != nil {
				continue
			}
			id := b.ID
			if id == "" {
				id = l.UUID
			}
			add(in.Skill, id)
		// A command line starts with its tags. Pasted text that only quotes
		// a tag does not count.
		case l.Type == "user" && b.Type == "text" && strings.HasPrefix(strings.TrimSpace(b.Text), "<command-"):
			if m := commandName.FindStringSubmatch(b.Text); m != nil {
				add(m[1], l.UUID)
			}
		}
	}
	return hits
}

// codexLine reads only tool calls and user messages. Other lines hold the list
// of all skills with their paths, which is not a use.
func codexLine(line []byte, fallback time.Time, session map[string]int64) {
	var l struct {
		Type      string `json:"type"`
		Timestamp string `json:"timestamp"`
		Payload   struct {
			Type      string          `json:"type"`
			Role      string          `json:"role"`
			Arguments json.RawMessage `json:"arguments"`
			Input     json.RawMessage `json:"input"`
			Action    json.RawMessage `json:"action"`
			Command   json.RawMessage `json:"command"`
			Content   json.RawMessage `json:"content"`
			Item      struct {
				Type      string          `json:"type"`
				Command   json.RawMessage `json:"command"`
				Arguments json.RawMessage `json:"arguments"`
			} `json:"item"`
		} `json:"payload"`
	}
	if json.Unmarshal(line, &l) != nil {
		return
	}
	add := func(name string) {
		if skillName.MatchString(name) {
			session[name] = max(session[name], lineTime(l.Timestamp, fallback))
		}
	}
	addPaths := func(values ...json.RawMessage) {
		for _, v := range values {
			for _, m := range skillPath.FindAllSubmatch(v, -1) {
				add(string(m[1]))
			}
		}
	}

	p := l.Payload
	switch {
	case p.Type == "function_call" || p.Type == "custom_tool_call" || p.Type == "local_shell_call":
		addPaths(p.Arguments, p.Input, p.Action)
	case p.Type == "exec_command_begin" || p.Type == "exec_command_end":
		addPaths(p.Command)
	case p.Type == "item_completed" && (p.Item.Type == "CommandExecution" || p.Item.Type == "McpToolCall"):
		addPaths(p.Item.Command, p.Item.Arguments)
	case p.Type == "message" && p.Role == "user":
		var blocks []contentBlock
		if json.Unmarshal(p.Content, &blocks) != nil {
			return
		}
		for _, b := range blocks {
			if m := skillMessage.FindStringSubmatch(b.Text); m != nil {
				add(m[1])
			}
		}
	}
}

// lineTime returns the time of a log line in Unix milliseconds.
func lineTime(stamp string, fallback time.Time) int64 {
	if t, err := time.Parse(time.RFC3339Nano, stamp); err == nil {
		return t.UnixMilli()
	}
	return fallback.UnixMilli()
}

package health

import (
	"cmp"
	"path/filepath"

	"github.com/zaki2993/skillparcel/internal/agents"
)

// ClaudeCost returns the characters that the skills in dirs take in the skill
// list of Claude Code. settings is its settings.json.
func ClaudeCost(settings string, dirs []string) int {
	in := &inspector{opts: Options{ClaudeSettings: settings}, docs: map[string]*doc{}}
	in.readSettings()
	total := 0
	for _, dir := range dirs {
		d := in.doc(agents.ResolvePath(dir))
		err := d.err
		if d.claude {
			err = nil
		}
		chars, _ := in.cost(agents.Agent{Command: "claude"}, Seen{
			Name: cmp.Or(d.name, filepath.Base(dir)), Path: dir, Description: d.description,
			WhenToUse: d.whenToUse, ManualOnly: d.manual, Err: err,
		})
		total += chars
	}
	return total
}

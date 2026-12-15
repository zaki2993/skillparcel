// Package agents lists the supported agents, the folders where they read
// personal skills, and whether each agent is installed.
package agents

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
)

// Agent describes one supported agent. Paths are absolute.
type Agent struct {
	Name    string
	Command string
	// ConfigDir is the agent's own config folder. It shows that the agent
	// may be installed when Command is not on PATH.
	ConfigDir string
	// Folders are the personal skills folders the agent reads, preferred first.
	Folders []string
	Reload  string
}

// Known returns the supported agents for the given home folder.
// The folders come from each agent's skills documentation.
func Known(home string, getenv func(string) string) []Agent {
	h := func(parts ...string) string {
		return filepath.Join(append([]string{home}, parts...)...)
	}
	shared := h(".agents", "skills")

	piDir := getenv("PI_CODING_AGENT_DIR")
	if piDir == "" {
		piDir = h(".pi", "agent")
	} else if abs, err := filepath.Abs(piDir); err == nil {
		piDir = abs // A relative path would point somewhere else in each folder.
	}

	return []Agent{
		{
			Name:      "Codex",
			Command:   "codex",
			ConfigDir: h(".codex"),
			Folders:   []string{shared},
			Reload:    "Codex detects new skills. Restart Codex if a skill does not appear.",
		},
		{
			Name:      "Claude Code",
			Command:   "claude",
			ConfigDir: h(".claude"),
			Folders:   []string{h(".claude", "skills")},
			Reload:    "Claude Code detects new skills. Run /reload-skills if a skill does not appear.",
		},
		{
			Name:      "Pi",
			Command:   "pi",
			ConfigDir: piDir,
			Folders:   []string{filepath.Join(piDir, "skills"), shared},
			Reload:    "Run /reload in an open Pi session.",
		},
		{
			Name:      "OpenCode",
			Command:   "opencode",
			ConfigDir: h(".config", "opencode"),
			Folders:   []string{h(".config", "opencode", "skills"), h(".claude", "skills"), shared},
			Reload:    "The OpenCode docs give no reload rule. Restart OpenCode.",
		},
		{
			Name:      "Antigravity CLI",
			Command:   "agy",
			ConfigDir: h(".gemini", "antigravity-cli"),
			Folders: []string{
				h(".gemini", "config", "skills"),
				shared,
				h(".gemini", "antigravity-cli", "skills"),
				h(".gemini", "skills"),
			},
			Reload: "Run /skills reload or start a new conversation.",
		},
	}
}

// Destination returns the folder where Skillparcel installs skills for a.
// It prefers a folder that no other agent reads.
func Destination(a Agent, all []Agent) string {
	for _, folder := range a.Folders {
		if len(Readers(folder, a.Name, all)) == 0 {
			return folder
		}
	}
	return a.Folders[0]
}

// Readers returns the names of the agents in all, other than skip, that read folder.
// It follows symlinks, so a linked folder counts as the folder it points to.
func Readers(folder, skip string, all []Agent) []string {
	var names []string
	for _, a := range all {
		if a.Name != skip && Reads(a, folder) {
			names = append(names, a.Name)
		}
	}
	return names
}

// Reads reports whether a reads skills from folder. It follows symlinks.
func Reads(a Agent, folder string) bool {
	target := resolve(folder)
	for _, f := range a.Folders {
		if resolve(f) == target {
			return true
		}
	}
	return false
}

// resolve returns path with symlinks resolved. It also works when the folder,
// or the target of a link to it, does not exist yet.
func resolve(path string) string {
	return resolveDepth(filepath.Clean(path), 40)
}

// resolveDepth stops after depth links, so a symlink loop cannot hang it.
func resolveDepth(path string, depth int) string {
	if r, err := filepath.EvalSymlinks(path); err == nil {
		return r
	}
	if depth == 0 {
		return path
	}
	// A link to a missing target: follow the link by hand. A relative target
	// starts from the resolved parent, so ".." works as the system applies it.
	if target, err := os.Readlink(path); err == nil {
		if !filepath.IsAbs(target) {
			target = filepath.Join(resolveDepth(filepath.Dir(path), depth-1), target)
		}
		return resolveDepth(filepath.Clean(target), depth-1)
	}
	// A missing folder: resolve its parent and add the name back.
	parent := filepath.Dir(path)
	if parent == path {
		return path
	}
	return filepath.Join(resolveDepth(parent, depth-1), filepath.Base(path))
}

// State tells whether an agent is installed.
type State int

const (
	Absent State = iota
	Installed
	// Unknown means the agent may be installed, but Skillparcel cannot confirm it.
	Unknown
)

// Detection is the result of a check for one agent.
type Detection struct {
	Agent  Agent
	State  State
	Detail string
}

// Detect checks each agent. It looks for the agent's command with lookPath,
// then for its config folder. It never writes files.
func Detect(all []Agent, lookPath func(string) (string, error)) []Detection {
	results := make([]Detection, 0, len(all))
	for _, a := range all {
		results = append(results, detect(a, lookPath))
	}
	return results
}

func detect(a Agent, lookPath func(string) (string, error)) Detection {
	path, err := lookPath(a.Command)
	if err == nil {
		return Detection{a, Installed, path}
	}
	if !errors.Is(err, exec.ErrNotFound) {
		return Detection{a, Unknown, fmt.Sprintf("cannot check the %s command: %v", a.Command, err)}
	}

	_, err = os.Stat(a.ConfigDir)
	switch {
	case err == nil:
		return Detection{a, Unknown, fmt.Sprintf("no %s command on PATH, but %s exists", a.Command, a.ConfigDir)}
	case !errors.Is(err, fs.ErrNotExist):
		return Detection{a, Unknown, fmt.Sprintf("cannot read %s: %v", a.ConfigDir, err)}
	}
	return Detection{a, Absent, fmt.Sprintf("no %s command on PATH", a.Command)}
}

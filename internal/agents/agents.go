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
	"slices"
	"strings"
)

// CustomSpec describes a user-defined agent before expansion into an Agent.
type CustomSpec struct {
	ID     string
	Name   string
	Folder string
}

// Agent describes one supported agent. Paths are absolute.
type Agent struct {
	Name    string
	Command string // Also the ID in config.json.
	// Aliases are other names of the command.
	Aliases []string
	// ConfigDir is the agent's own config folder or file. It shows that the agent
	// may be installed when Command is not on PATH.
	ConfigDir string
	// Folders are the personal skills folders the agent reads, preferred first.
	Folders []string
	Custom  bool
	Reload  string
	// yields marks a built-in agent that a custom agent with the same ID,
	// name, or folder replaces. Such custom agents are older than it.
	yields bool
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
		{
			// https://cursor.com/docs/skills
			Name:      "Cursor",
			Command:   "cursor",
			Aliases:   []string{"cursor-agent"},
			ConfigDir: h(".cursor"),
			Folders:   []string{h(".cursor", "skills"), shared, h(".claude", "skills")},
			Reload:    "Restart Cursor if a skill does not appear.",
			yields:    true,
		},
		{
			Name:      "GitHub Copilot CLI",
			Command:   "copilot",
			ConfigDir: h(".copilot"),
			Folders:   []string{h(".copilot", "skills"), shared},
			Reload:    "Run /skills reload in an open Copilot session.",
			yields:    true,
		},
		{
			Name:      "Gemini CLI",
			Command:   "gemini",
			ConfigDir: h(".gemini", "settings.json"),            // Antigravity CLI also uses .gemini.
			Folders:   []string{shared, h(".gemini", "skills")}, // The shared folder wins.
			Reload:    "Run /skills reload in an open Gemini session.",
			yields:    true,
		},
	}
}

// All returns the built-in agents followed by valid custom agents.
func All(home string, getenv func(string) string, specs []CustomSpec) []Agent {
	known := Known(home, getenv)
	custom := fromCustom(home, specs, fixedIDs(known))
	known = slices.DeleteFunc(known, func(a Agent) bool { return a.yields && replaced(a, custom) })
	return append(known, custom...)
}

// FromCustom converts valid custom agent specs into Agent values.
// Invalid specs and duplicates of built-in or earlier IDs are skipped.
func FromCustom(home string, specs []CustomSpec) []Agent {
	return fromCustom(home, specs, fixedIDs(Known(home, func(string) string { return "" })))
}

// fixedIDs are the IDs that a custom agent cannot take.
func fixedIDs(known []Agent) []string {
	var ids []string
	for _, a := range known {
		if !a.yields {
			ids = append(ids, a.Command)
		}
	}
	return ids
}

// replaced reports whether a custom agent stands for a. A custom agent has
// one folder, and a's own folder is the one that is not the shared one.
func replaced(a Agent, custom []Agent) bool {
	own := a.Folders[0]
	if filepath.Base(filepath.Dir(own)) == ".agents" {
		own = a.Folders[1]
	}
	return slices.ContainsFunc(custom, func(c Agent) bool {
		return strings.EqualFold(c.Command, a.Command) || strings.EqualFold(c.Name, a.Name) ||
			resolve(c.Folders[0]) == resolve(own)
	})
}

func fromCustom(home string, specs []CustomSpec, initialIDs []string) []Agent {
	seenIDs := make([]string, len(initialIDs))
	copy(seenIDs, initialIDs)
	seenSet := make(map[string]bool, len(initialIDs)+len(specs))
	for _, id := range initialIDs {
		seenSet[strings.ToLower(strings.TrimSpace(id))] = true
	}

	var out []Agent
	for _, s := range specs {
		name := strings.TrimSpace(s.Name)
		if name == "" || hasControlChars(name) {
			continue
		}
		folder, err := ExpandFolder(home, s.Folder)
		if err != nil {
			continue
		}
		id := strings.TrimSpace(s.ID)
		if id == "" {
			id = CustomID(name, seenIDs)
		} else if hasControlChars(id) || seenSet[strings.ToLower(id)] {
			continue
		}
		seenSet[strings.ToLower(id)] = true
		seenIDs = append(seenIDs, id)
		out = append(out, Agent{
			Name:      name,
			Command:   id,
			ConfigDir: folder,
			Folders:   []string{folder},
			Custom:    true,
			Reload:    "Restart the agent if a new skill does not appear.",
		})
	}
	return out
}

// CustomID returns a unique lowercase "custom:<slug>" ID for name,
// avoiding collisions with existing IDs.
func CustomID(name string, existing []string) string {
	var b strings.Builder
	lastDash := false
	for _, r := range strings.ToLower(name) {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			b.WriteRune(r)
			lastDash = false
		case !lastDash && b.Len() > 0:
			b.WriteByte('-')
			lastDash = true
		}
	}
	slug := strings.Trim(b.String(), "-")
	if slug == "" {
		slug = "agent"
	}

	seen := make(map[string]bool, len(existing))
	for _, id := range existing {
		seen[strings.ToLower(strings.TrimSpace(id))] = true
	}
	base := "custom:" + slug
	if !seen[base] {
		return base
	}
	for n := 2; ; n++ {
		candidate := fmt.Sprintf("%s-%d", base, n)
		if !seen[candidate] {
			return candidate
		}
	}
}

// ExpandFolder trims raw, rejects empty strings, ASCII control characters,
// the filesystem root, home, and parents of home, expands a leading ~ or ~/
// using home, requires an absolute path, and cleans it.
func ExpandFolder(home, raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", errors.New("folder path cannot be empty")
	}
	if hasControlChars(s) {
		return "", errors.New("folder path cannot contain control characters")
	}
	if s == "~" || strings.HasPrefix(s, "~/") || strings.HasPrefix(s, "~"+string(filepath.Separator)) {
		if home == "" {
			return "", errors.New("home folder is not set")
		}
		if s == "~" {
			s = home
		} else {
			s = filepath.Join(home, s[2:])
		}
	}
	if !filepath.IsAbs(s) {
		return "", errors.New("folder path must be absolute or start with ~/")
	}
	clean := filepath.Clean(s)
	cleanHome := ""
	if home != "" {
		cleanHome = filepath.Clean(home)
	}
	if isRootHomeOrParent(clean, cleanHome) {
		return "", errors.New("skills folder cannot be the filesystem root, your home folder, or a parent of your home folder")
	}
	resolved := ResolvePath(clean)
	resolvedHome := ""
	if cleanHome != "" {
		resolvedHome = ResolvePath(cleanHome)
	}
	if isRootHomeOrParent(resolved, resolvedHome) {
		return "", errors.New("skills folder cannot be the filesystem root, your home folder, or a parent of your home folder")
	}
	return clean, nil
}

func isRootHomeOrParent(path, home string) bool {
	if filepath.Dir(path) == path {
		return true
	}
	if home == "" {
		return false
	}
	if path == home {
		return true
	}
	rel, err := filepath.Rel(path, home)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func hasControlChars(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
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

// ResolvePath returns path with symlinks resolved. It also works when the
// folder, or the target of a link to it, does not exist yet.
func ResolvePath(path string) string {
	return resolve(path)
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
	if a.Custom {
		if len(a.Folders) == 0 {
			return Detection{a, Unknown, "no folder configured"}
		}
		info, err := os.Stat(a.Folders[0])
		switch {
		case err == nil && info.IsDir():
			return Detection{a, Installed, "custom folder exists"}
		case err == nil:
			return Detection{a, Unknown, "path exists but is not a folder"}
		case errors.Is(err, fs.ErrNotExist):
			if _, lerr := os.Lstat(a.Folders[0]); lerr == nil {
				return Detection{a, Unknown, "broken symbolic link"}
			}
			return Detection{a, Absent, "folder will be created on install"}
		default:
			return Detection{a, Unknown, fmt.Sprintf("cannot read %s: %v", a.Folders[0], err)}
		}
	}

	path, err := lookPath(a.Command)
	for _, alias := range a.Aliases {
		if !errors.Is(err, exec.ErrNotFound) {
			break
		}
		path, err = lookPath(alias)
	}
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

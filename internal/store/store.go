// Package store saves Skillparcel's settings and install records in the
// user's config folder.
package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// CustomAgent describes a user-defined agent folder saved in config.json.
type CustomAgent struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Folder string `json:"folder"`
}

// Config holds the user's saved choices.
type Config struct {
	// Agents lists the commands of the selected agents, such as "codex".
	Agents []string `json:"agents"`
	// Custom lists user-defined agents and their skills folders.
	Custom []CustomAgent `json:"custom,omitempty"`
}

// ConfigPath returns the path of config.json in the OS user config folder.
func ConfigPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "skillparcel", "config.json"), nil
}

// CacheDir returns the skillparcel folder in the OS user cache folder. It
// holds approved copies of skills in <sha256>/<name>. Its loss costs only a
// new download.
func CacheDir() (string, error) {
	dir, err := os.UserCacheDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "skillparcel"), nil
}

// Load reads the config at path. found is false if the file does not exist.
func Load(path string) (c Config, found bool, err error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return Config{}, false, nil
	}
	if err != nil {
		return Config{}, false, err
	}
	if err := json.Unmarshal(data, &c); err != nil {
		return Config{}, false, fmt.Errorf("%s is not valid JSON: %w", path, err)
	}
	return c, true, nil
}

// Save writes c to path. It writes a temporary file first and then renames
// it, so a failed write never leaves a partial config. If path is a symbolic
// link, Save writes to the link's target and keeps the link.
func Save(path string, c Config) error {
	return writeJSON(path, c)
}

// State holds the install records. It is separate from the user's choices.
type State struct {
	Skills []SkillRecord `json:"skills"`
}

// SkillRecord is one approved version of a skill from one source.
type SkillRecord struct {
	Name   string `json:"name"`
	Source string `json:"source"`
	Hash   string `json:"hash"`
	// Revision is the commit of a GitHub source, empty for a folder.
	Revision string `json:"revision,omitempty"`
	// Agents lists the agents that should have this skill.
	Agents []string `json:"agents"`
	// Owned lists the real paths of the folders where Skillparcel made the
	// copy. Older records can hold the path without links resolved. Only these
	// copies are Skillparcel's to change or remove.
	Owned []string `json:"owned"`
	// Results holds the last install result for each agent.
	Results map[string]Result `json:"results"`
	// Depends lists normalized names of skills this skill depends on.
	Depends []string `json:"depends,omitempty"`
}

// Result is the outcome of an install for one agent.
type Result struct {
	Path      string `json:"path"`
	Installed bool   `json:"installed"`
	Reason    string `json:"reason,omitempty"` // Why the install failed or was skipped.
}

// StatePath returns the path of state.json beside config.json.
func StatePath() (string, error) {
	path, err := ConfigPath()
	if err != nil {
		return "", err
	}
	return filepath.Join(filepath.Dir(path), "state.json"), nil
}

// LoadState reads the state at path. A missing file gives an empty state.
func LoadState(path string) (State, error) {
	var s State
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	if err := json.Unmarshal(data, &s); err != nil {
		return State{}, fmt.Errorf("%s is not valid JSON: %w", path, err)
	}
	return s, nil
}

// SaveState writes s to path in the same safe way as Save.
func SaveState(path string, s State) error {
	return writeJSON(path, s)
}

// WriteJSON writes v to path the same way Save and SaveState do.
func WriteJSON(path string, v any) error {
	return writeJSON(path, v)
}

// writeJSON writes v to path through a temporary file and a rename.
func writeJSON(path string, v any) error {
	if target, err := filepath.EvalSymlinks(path); err == nil {
		path = target
	} else if _, err := os.Readlink(path); err == nil {
		return fmt.Errorf("%s links to a missing file. Create that file or remove the link", path)
	}
	data, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, "."+strings.TrimSuffix(filepath.Base(path), ".json")+"-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // Fails without harm after the rename.
	if _, err := tmp.Write(append(data, '\n')); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

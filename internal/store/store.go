// Package store saves Skillparcel's settings in the user's config folder.
package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
)

// Config holds the user's saved choices.
type Config struct {
	// Agents lists the commands of the selected agents, such as "codex".
	Agents []string `json:"agents"`
}

// ConfigPath returns the path of config.json in the OS user config folder.
func ConfigPath() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "skillparcel", "config.json"), nil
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
	if target, err := filepath.EvalSymlinks(path); err == nil {
		path = target
	} else if _, err := os.Readlink(path); err == nil {
		return fmt.Errorf("%s links to a missing file. Create that file or remove the link", path)
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".config-*.json")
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

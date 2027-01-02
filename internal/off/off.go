// Package off moves skills out of the agent folders and back again.
//
// It only renames. It never copies, deletes, or overwrites a skill.
package off

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/zaki2993/skillparcel/internal/agents"
	"github.com/zaki2993/skillparcel/internal/skills"
	"github.com/zaki2993/skillparcel/internal/store"
)

// Entry is one folder or link that Skillparcel moved out of an agent folder.
type Entry struct {
	Path   string `json:"path"`   // The place it came from.
	Stored string `json:"stored"` // Where it is now, relative to Dir.
}

// Skill is one skill that is off.
type Skill struct {
	Name    string    `json:"name"`
	Time    time.Time `json:"time"`
	Entries []Entry   `json:"entries"`
}

// Index lists the skills that are off.
type Index struct {
	Skills []Skill `json:"skills"`
}

// Problem is an entry that TurnOn left off.
type Problem struct {
	Path   string
	Reason string
}

var rename = os.Rename

var errOtherDisk = errors.New("Skillparcel can only turn off skills on the same disk as its config folder.")

// Dir is the folder that holds the skills that are off.
func Dir(statePath string) string { return filepath.Join(filepath.Dir(statePath), "off") }

func indexPath(statePath string) string { return filepath.Join(filepath.Dir(statePath), "off.json") }

// Message tells why a command leaves an off skill alone.
func Message(name string) string { return name + " is off. Turn it on first." }

// Load reads the index. It drops each entry whose stored item is not there,
// for example after a crash between the write of the index and the move.
func Load(statePath string) (Index, error) {
	var ix Index
	if statePath == "" {
		return ix, nil
	}
	data, err := os.ReadFile(indexPath(statePath))
	if errors.Is(err, fs.ErrNotExist) {
		return ix, nil
	} else if err != nil {
		return ix, err
	}
	if err := json.Unmarshal(data, &ix); err != nil {
		return Index{}, fmt.Errorf("cannot read %s: %w", indexPath(statePath), err)
	}
	for i := range ix.Skills {
		ix.Skills[i].Entries = slices.DeleteFunc(ix.Skills[i].Entries, func(e Entry) bool {
			if !filepath.IsLocal(e.Stored) {
				return false // Keep it, so TurnOn can report it.
			}
			_, err := os.Lstat(filepath.Join(Dir(statePath), e.Stored))
			return errors.Is(err, fs.ErrNotExist)
		})
	}
	ix.Skills = slices.DeleteFunc(ix.Skills, func(s Skill) bool { return len(s.Entries) == 0 })
	return ix, nil
}

// Find returns the off skill with this name, or nil.
func (ix Index) Find(name string) *Skill {
	for i := range ix.Skills {
		if strings.EqualFold(ix.Skills[i].Name, name) {
			return &ix.Skills[i]
		}
	}
	return nil
}

// Has reports whether the skill is off.
func (ix Index) Has(name string) bool { return ix.Find(name) != nil }

// Check returns an error when the skill is off, or when that cannot be known.
func Check(statePath, name string) error {
	ix, err := Load(statePath)
	if err != nil {
		return err
	}
	if ix.Has(name) {
		return errors.New(Message(name))
	}
	return nil
}

// folders returns each skills folder of all once, also when two paths lead to it.
func folders(all []agents.Agent) []string {
	var out []string
	seen := map[string]bool{}
	for _, a := range all {
		for _, f := range a.Folders {
			if real := agents.ResolvePath(f); !seen[real] {
				seen[real] = true
				out = append(out, f)
			}
		}
	}
	return out
}

// Present returns the folders and links with this name in the agent folders.
func Present(all []agents.Agent, name string) []string {
	if !skills.ValidName(name) {
		return nil
	}
	var out []string
	for _, folder := range folders(all) {
		path := filepath.Join(folder, name)
		if info, err := os.Lstat(path); err == nil && (info.IsDir() || info.Mode()&fs.ModeSymlink != 0) {
			out = append(out, path)
		}
	}
	return out
}

// TurnOff moves the entries of name into Dir and returns the places they came
// from. only limits it to these places. Nil means all of them. On an error,
// nothing stays moved.
func TurnOff(statePath string, all []agents.Agent, name string, only []string) ([]string, error) {
	if statePath == "" {
		return nil, errors.New("there is no config folder")
	}
	if !skills.ValidName(name) {
		return nil, fmt.Errorf("%q is not a valid skill name", name)
	}
	ix, err := Load(statePath)
	if err != nil {
		return nil, err
	}
	paths := Present(all, name)
	if only != nil {
		paths = slices.DeleteFunc(paths, func(p string) bool { return !slices.Contains(only, p) })
	}
	old := ix.Find(name)
	if len(paths) == 0 {
		if old != nil {
			return nil, errors.New("it is off already")
		}
		return nil, fmt.Errorf("%s is not in an agent folder", name)
	}
	for _, path := range paths {
		if old != nil && slices.ContainsFunc(old.Entries, func(e Entry) bool { return e.Path == path }) {
			return nil, fmt.Errorf("%s is off, and something else is now at %s. Move it first", name, path)
		}
		// A skills folder of an agent inside the entry would go with it.
		real := filepath.Join(agents.ResolvePath(filepath.Dir(path)), name)
		for _, folder := range folders(all) {
			if rel, err := filepath.Rel(real, agents.ResolvePath(folder)); err == nil && filepath.IsLocal(rel) {
				return nil, fmt.Errorf("%s holds a skills folder of an agent, so Skillparcel leaves it", path)
			}
		}
	}

	if err := os.MkdirAll(Dir(statePath), 0o700); err != nil {
		return nil, err
	}
	var added []Entry
	cleanup := func() {
		for _, e := range added {
			_ = os.Remove(filepath.Join(Dir(statePath), filepath.Dir(e.Stored))) // Only if empty.
		}
	}
	for _, path := range paths {
		tmp, err := os.MkdirTemp(Dir(statePath), "")
		if err != nil {
			cleanup()
			return nil, err
		}
		added = append(added, Entry{Path: path, Stored: filepath.Join(filepath.Base(tmp), name)})
	}
	if old == nil {
		ix.Skills = append(ix.Skills, Skill{Name: name})
		old = &ix.Skills[len(ix.Skills)-1]
	}
	kept := slices.Clone(old.Entries)
	old.Time = time.Now()
	old.Entries = append(old.Entries, added...)
	// The index goes first, so a crash never leaves a skill that it does not list.
	if err := save(statePath, ix); err != nil {
		cleanup()
		return nil, err
	}

	for i, e := range added {
		err := rename(e.Path, filepath.Join(Dir(statePath), e.Stored))
		if err == nil {
			continue
		}
		var stuck []string
		for _, moved := range added[:i] {
			if _, lerr := os.Lstat(moved.Path); errors.Is(lerr, fs.ErrNotExist) &&
				rename(filepath.Join(Dir(statePath), moved.Stored), moved.Path) == nil {
				continue
			}
			kept = append(kept, moved)
			stuck = append(stuck, moved.Path)
		}
		old.Entries = kept
		ix.Skills = slices.DeleteFunc(ix.Skills, func(s Skill) bool { return len(s.Entries) == 0 })
		_ = save(statePath, ix) // Load drops what this leaves behind.
		cleanup()
		if errors.Is(err, syscall.EXDEV) {
			err = errOtherDisk
		}
		if len(stuck) > 0 {
			err = fmt.Errorf("%w These stay off: %s", err, strings.Join(stuck, ", "))
		}
		return nil, err
	}
	return paths, nil
}

// TurnOn moves the entries of name back. only limits it to these places. Nil
// means all of them. It never overwrites: an entry whose place is in use stays
// off and is a Problem.
func TurnOn(statePath string, all []agents.Agent, name string, only []string) ([]string, []Problem, error) {
	ix, err := Load(statePath)
	if err != nil {
		return nil, nil, err
	}
	s := ix.Find(name)
	if s == nil {
		return nil, nil, fmt.Errorf("%s is not off", name)
	}
	var done []string
	var problems []Problem
	var back []Entry
	for _, e := range s.Entries {
		if only != nil && !slices.Contains(only, e.Path) {
			continue
		}
		if err := restore(statePath, all, s.Name, e); err != nil {
			problems = append(problems, Problem{Path: e.Path, Reason: err.Error()})
			continue
		}
		done = append(done, e.Path)
		back = append(back, e)
	}
	if len(back) == 0 {
		return nil, problems, nil
	}
	s.Entries = slices.DeleteFunc(s.Entries, func(e Entry) bool { return slices.Contains(back, e) })
	ix.Skills = slices.DeleteFunc(ix.Skills, func(s Skill) bool { return len(s.Entries) == 0 })
	// After a failed write, Load drops the entries that are back.
	err = save(statePath, ix)
	for _, e := range back {
		_ = os.Remove(filepath.Join(Dir(statePath), filepath.Dir(e.Stored))) // Only if empty.
	}
	return done, problems, err
}

func restore(statePath string, all []agents.Agent, name string, e Entry) error {
	if reason := Refuse(statePath, all, name, e); reason != "" {
		return errors.New(reason)
	}
	if _, err := os.Lstat(e.Path); err == nil {
		return errors.New("something else is in its place")
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(e.Path), 0o755); err != nil {
		return err
	}
	err := rename(filepath.Join(Dir(statePath), e.Stored), e.Path)
	if errors.Is(err, syscall.EXDEV) {
		return errOtherDisk
	}
	return err
}

// Refuse returns why an index entry must not be trusted, or "". The index file
// can be edited.
func Refuse(statePath string, all []agents.Agent, name string, e Entry) string {
	dirName, base := filepath.Split(e.Stored)
	dirName = strings.TrimSuffix(dirName, string(filepath.Separator))
	switch {
	case !skills.ValidName(name):
		return "the skill name is not valid"
	case !filepath.IsAbs(e.Path) || filepath.Clean(e.Path) != e.Path || filepath.Base(e.Path) != name:
		return "the path in the index is not valid"
	case !filepath.IsLocal(e.Stored) || filepath.Clean(e.Stored) != e.Stored || base != name ||
		dirName == "" || filepath.Base(dirName) != dirName || dirName == ".":
		return "the stored path in the index is not valid"
	}
	if info, err := os.Lstat(filepath.Join(Dir(statePath), dirName)); err != nil || !info.IsDir() {
		return "the stored copy is not there"
	}
	parent := agents.ResolvePath(filepath.Dir(e.Path))
	if !slices.ContainsFunc(folders(all), func(f string) bool { return agents.ResolvePath(f) == parent }) {
		return "the path is not in a skills folder of a known agent"
	}
	return ""
}

// Readable returns a path where the files of an off entry can be read. A
// relative link does not work in Dir, so this follows it from its old place.
func Readable(statePath string, e Entry) string {
	if !filepath.IsLocal(e.Stored) {
		return ""
	}
	stored := filepath.Join(Dir(statePath), e.Stored)
	target, err := os.Readlink(stored)
	if err != nil {
		return stored
	}
	if !filepath.IsAbs(target) {
		target = filepath.Join(agents.ResolvePath(filepath.Dir(e.Path)), target)
	}
	return target
}

func save(statePath string, ix Index) error {
	if ix.Skills == nil {
		ix.Skills = []Skill{}
	}
	return store.WriteJSON(indexPath(statePath), ix)
}

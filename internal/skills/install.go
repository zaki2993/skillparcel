package skills

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/zaki2993/skillparcel/internal/agents"
)

// Target is one skills folder that gets one copy of a skill.
type Target struct {
	Folder string
	Agents []agents.Agent // The selected agents that read this copy.
	Others []string       // Names of other agents that also read the folder, chosen or not.
}

// Targets returns the folders that give each selected agent one copy.
// exists reports whether a folder already has an entry with the skill's
// name. An agent uses such a folder first, so it never gets a second skill
// with the same name. An agent that reads a folder already in the list
// gets no second copy.
func Targets(selected, all []agents.Agent, exists func(folder string) bool) []Target {
	// Agents with fewer folders go first. They have the fewest choices.
	order := slices.Clone(selected)
	slices.SortStableFunc(order, func(a, b agents.Agent) int { return len(a.Folders) - len(b.Folders) })

	var targets []Target
	for _, a := range order {
		folder := agents.Destination(a, all)
		if j := slices.IndexFunc(a.Folders, exists); j >= 0 {
			folder = a.Folders[j]
		} else if j := slices.IndexFunc(targets, func(t Target) bool { return agents.Reads(a, t.Folder) }); j >= 0 {
			folder = targets[j].Folder
		}
		// Reads follows links, so two paths to one folder give one target.
		only := agents.Agent{Folders: []string{folder}}
		i := slices.IndexFunc(targets, func(t Target) bool { return agents.Reads(only, t.Folder) })
		if i < 0 {
			targets = append(targets, Target{Folder: folder})
			i = len(targets) - 1
		}
		targets[i].Agents = append(targets[i].Agents, a)
	}

	for i := range targets {
		t := &targets[i]
		// Show agents in the usual order.
		slices.SortFunc(t.Agents, func(a, b agents.Agent) int {
			return slices.IndexFunc(all, func(x agents.Agent) bool { return x.Name == a.Name }) -
				slices.IndexFunc(all, func(x agents.Agent) bool { return x.Name == b.Name })
		})
		for _, name := range agents.Readers(t.Folder, "", all) {
			if !slices.ContainsFunc(t.Agents, func(a agents.Agent) bool { return a.Name == name }) {
				t.Others = append(t.Others, name)
			}
		}
	}
	return targets
}

// Status tells what an install would do in one folder.
type Status int

const (
	New     Status = iota // No copy exists. Install one.
	Present               // An identical copy exists.
	Blocked               // Something else uses the name. Leave it alone.
)

// Check reports what an install of s into folder would do. For Blocked,
// reason explains why.
func Check(s *Skill, folder string) (status Status, reason string) {
	dest := filepath.Join(folder, s.Name)
	info, err := os.Lstat(dest)
	if errors.Is(err, fs.ErrNotExist) {
		return New, ""
	} else if err != nil {
		return Blocked, fmt.Sprintf("cannot check %s: %v", dest, err)
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		return Blocked, fmt.Sprintf("%s is a link, not a copy. Skillparcel left it unchanged", s.Name)
	}
	if files, err := readTree(dest); err == nil && hash(files) == s.Hash {
		return Present, ""
	}
	return Blocked, fmt.Sprintf("a different copy of %s is already there. Skillparcel left it unchanged", s.Name)
}

// Install copies s into folder. It writes a staging folder beside the
// destination and renames it into place, so a failed copy leaves no
// partial skill and never replaces an existing one.
func Install(s *Skill, folder string) error {
	if err := os.MkdirAll(folder, 0o755); err != nil {
		return err
	}
	tmp, err := os.MkdirTemp(folder, ".skillparcel-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp) // Nothing is left to remove after the rename.

	for _, f := range s.Files {
		path := filepath.Join(tmp, filepath.FromSlash(f.Path))
		if f.Dir {
			err = os.Mkdir(path, 0o755)
		} else {
			mode := fs.FileMode(0o644)
			if f.Exec {
				mode = 0o755
			}
			err = writeNew(path, f.Data, mode)
		}
		if err != nil {
			return err
		}
	}
	if err := os.Chmod(tmp, 0o755); err != nil {
		return err
	}

	// Check again just before the move. Another program may have made the folder.
	dest := filepath.Join(folder, s.Name)
	if _, err := os.Lstat(dest); err == nil {
		return fmt.Errorf("%s appeared during the install. Skillparcel left it unchanged", dest)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	return os.Rename(tmp, dest)
}

var replaceRenameFn = os.Rename

// Replace atomically replaces an unchanged managed skill copy at dest with
// newSkill. It verifies expectedReal (when non-empty) and expectedOldHash before
// staging and before swapping, re-checks the moved backup before deleting it,
// and rolls back the backup if the rename fails. Locally edited, missing, or
// symlinked copies are refused without modifying disk.
func Replace(newSkill *Skill, dest, expectedOldHash, expectedReal string) error {
	if newSkill == nil {
		return errors.New("no replacement skill provided")
	}
	state, err := Compare(dest, expectedOldHash)
	if err != nil {
		return err
	}
	switch state {
	case Missing:
		return errors.New("the copy is missing. Skillparcel did not recreate it")
	case Link:
		return errors.New("the copy is a symbolic link. Skillparcel left it unchanged")
	case Changed:
		return errors.New("the copy was edited locally. Skillparcel left it unchanged")
	}
	target := dest
	if expectedReal != "" {
		if now, err := filepath.EvalSymlinks(dest); err != nil || now != expectedReal {
			return errors.New("a link now leads to another folder. Skillparcel left it unchanged")
		}
		target = expectedReal
	}

	parent := filepath.Dir(target)
	staged, err := os.MkdirTemp(parent, ".skillparcel-update-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(staged)

	for _, f := range newSkill.Files {
		path := filepath.Join(staged, filepath.FromSlash(f.Path))
		if f.Dir {
			err = os.Mkdir(path, 0o755)
		} else {
			mode := fs.FileMode(0o644)
			if f.Exec {
				mode = 0o755
			}
			err = writeNew(path, f.Data, mode)
		}
		if err != nil {
			return err
		}
	}
	if err := os.Chmod(staged, 0o755); err != nil {
		return err
	}

	// Re-verify hash and real path right before moving target out of the way.
	if state, err := Compare(target, expectedOldHash); err != nil {
		return err
	} else if state != Same {
		return errors.New("the copy changed before update. Skillparcel left it unchanged")
	}
	if expectedReal != "" {
		if now, err := filepath.EvalSymlinks(dest); err != nil || now != expectedReal {
			return errors.New("a link now leads to another folder. Skillparcel left it unchanged")
		}
	}

	backupDir, err := os.MkdirTemp(parent, ".skillparcel-backup-*")
	if err != nil {
		return err
	}
	backup := filepath.Join(backupDir, filepath.Base(target))
	if err := os.Rename(target, backup); err != nil {
		os.Remove(backupDir)
		return err
	}

	// Verify the moved copy did not change in the window before rename.
	if state, err := Compare(backup, expectedOldHash); err != nil || state != Same {
		if rerr := os.Rename(backup, target); rerr != nil {
			return fmt.Errorf("the copy changed during update; kept at %s", backup)
		}
		os.Remove(backupDir)
		return errors.New("the copy changed before update. Skillparcel left it unchanged")
	}

	if err := replaceRenameFn(staged, target); err != nil {
		if rerr := os.Rename(backup, target); rerr != nil {
			return fmt.Errorf("update failed (%v) and rollback failed (%v); previous copy kept at %s", err, rerr, backup)
		}
		os.Remove(backupDir)
		return fmt.Errorf("update failed; previous copy restored: %w", err)
	}
	_ = os.RemoveAll(backupDir)
	return nil
}

// writeNew writes a file that must not exist yet. On a volume that ignores
// case, A.txt and a.txt are one file, so the second write fails and does
// not replace the first.
func writeNew(path string, data []byte, mode fs.FileMode) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

// CopyState tells how a copy on disk compares with an approved version.
type CopyState int

const (
	Missing CopyState = iota // Nothing is at the path.
	Same                     // The full folder matches the approved version.
	Changed                  // The folder differs, for example after a local edit.
	Link                     // A link is at the path. Skillparcel does not follow it.
)

// Compare reads the full folder at dest and compares it with the version
// whose hash is want. An error means that Skillparcel cannot tell.
func Compare(dest, want string) (CopyState, error) {
	info, err := os.Lstat(dest)
	if errors.Is(err, fs.ErrNotExist) {
		return Missing, nil
	} else if err != nil {
		return Changed, err
	}
	if info.Mode()&fs.ModeSymlink != 0 {
		return Link, nil
	}
	if !info.IsDir() {
		return Changed, nil
	}
	files, err := readTree(dest)
	if err != nil {
		return Changed, err
	}
	if hash(files) != want {
		return Changed, nil
	}
	return Same, nil
}

// Remove deletes the copy at dest if the full folder still matches the
// version whose hash is want. It first moves the copy into a hidden folder
// beside it and checks it again there. A copy that changed goes back
// to its place, so a late edit is never lost. A missing copy is no error.
// real is the real path of the copy that the user approved. If a link now
// leads dest to another folder, Remove keeps that folder.
func Remove(dest, want, real string) error {
	state, err := Compare(dest, want)
	if err != nil {
		return err
	}
	if state == Missing {
		return nil // Already gone, for example through a second path to the folder.
	}
	if state != Same {
		return errors.New("the copy changed after the preview. Skillparcel left it unchanged")
	}
	if now, err := filepath.EvalSymlinks(dest); err != nil || now != real {
		return errors.New("a link now leads to another folder. Skillparcel left it unchanged")
	}
	tmp, err := os.MkdirTemp(filepath.Dir(dest), ".skillparcel-remove-*")
	if err != nil {
		return err
	}
	moved := filepath.Join(tmp, filepath.Base(dest))
	if err := os.Rename(dest, moved); err != nil {
		os.Remove(tmp)
		return err
	}
	if state, err := Compare(moved, want); err != nil || state != Same {
		if err := os.Rename(moved, dest); err != nil {
			return fmt.Errorf("the copy changed during the removal. Skillparcel kept it at %s", moved)
		}
		os.Remove(tmp)
		return errors.New("the copy changed after the preview. Skillparcel left it unchanged")
	}
	if err := os.RemoveAll(tmp); err != nil {
		return fmt.Errorf("cannot delete every file: %v. The rest is in %s", err, tmp)
	}
	return nil
}

// Found is one entry that Scan found in a skills folder.
type Found struct {
	Path  string // The entry in the skills folder.
	Real  string // Path with links resolved.
	Skill *Skill // Nil if Err is set.
	Err   error
}

// Scan reads each entry in folders as a skill. It skips hidden entries,
// files, and missing folders, and reports each entry once. A link entry
// gets an error, because Skillparcel copies only real folders.
func Scan(folders []string) []Found {
	var found []Found
	var seen []string
	for _, folder := range folders {
		entries, err := os.ReadDir(folder)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		} else if err != nil {
			found = append(found, Found{Path: folder, Real: folder, Err: err})
			continue
		}
		// A linked skills folder can show one entry twice. Compare the
		// entries themselves, so a link entry cannot hide the folder it
		// leads to.
		realFolder, err := filepath.EvalSymlinks(folder)
		if err != nil {
			realFolder = folder
		}
		for _, e := range entries {
			if strings.HasPrefix(e.Name(), ".") {
				continue
			}
			entry := filepath.Join(realFolder, e.Name())
			if slices.Contains(seen, entry) {
				continue
			}
			seen = append(seen, entry)
			path := filepath.Join(folder, e.Name())
			real, err := filepath.EvalSymlinks(path)
			if err != nil {
				found = append(found, Found{Path: path, Real: path, Err: err})
				continue
			}
			switch {
			case e.Type()&fs.ModeSymlink != 0:
				found = append(found, Found{Path: path, Real: real, Err: errors.New("it is a link, not a real folder")})
			case e.IsDir():
				skill, err := Read(path)
				found = append(found, Found{Path: path, Real: real, Skill: skill, Err: err})
			}
		}
	}
	return found
}

// PersonalStatus reports how agent a sees the personal skill represented by
// group (valid real folders for one skill name). A symlink whose resolved
// target matches any folder in group counts as Same. A broken symlink or a
// symlink to another target counts as Link. Any other conflicting entry
// counts as Changed. It never writes to disk.
func PersonalStatus(a agents.Agent, group []Found) (path string, status CopyState) {
	for _, f := range group {
		if agents.Reads(a, filepath.Dir(f.Path)) {
			return f.Path, Same
		}
	}
	var basenames, reals []string
	for _, f := range group {
		if base := filepath.Base(f.Path); base != "" && base != "." && !slices.Contains(basenames, base) {
			basenames = append(basenames, base)
		}
		real := f.Real
		if real == "" {
			real = agents.ResolvePath(f.Path)
		}
		if real != "" && !slices.Contains(reals, real) {
			reals = append(reals, real)
		}
	}
	var fallbackPath string
	fallbackState := Missing
	for _, folder := range a.Folders {
		for _, base := range basenames {
			candidate := filepath.Join(folder, base)
			info, err := os.Lstat(candidate)
			if err != nil {
				continue
			}
			if info.Mode()&fs.ModeSymlink != 0 {
				target, err := filepath.EvalSymlinks(candidate)
				if err == nil && slices.Contains(reals, target) {
					return candidate, Same
				}
				if fallbackState == Missing || fallbackState == Changed {
					fallbackPath, fallbackState = candidate, Link
				}
				continue
			}
			if fallbackState == Missing {
				fallbackPath, fallbackState = candidate, Changed
			}
		}
	}
	return fallbackPath, fallbackState
}

// ValidSymlinkTo reports whether path is a symbolic link whose resolved target
// is in allowedTargets and holds the exact files matching hash. It never writes to disk.
func ValidSymlinkTo(path, hash string, allowedTargets []string) bool {
	if len(allowedTargets) == 0 {
		return false
	}
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&fs.ModeSymlink == 0 {
		return false
	}
	target, err := filepath.EvalSymlinks(path)
	if err != nil || !slices.Contains(allowedTargets, target) {
		return false
	}
	st, err := Compare(target, hash)
	return err == nil && st == Same
}

// maxFound limits the bytes of all skills that Find reads. Tests lower it.
var maxFound = 200 << 20

// Find reads each folder under root that holds a SKILL.md file. Path in
// each result is relative to root, with forward slashes, and "." for root.
func Find(root string) []Found {
	var found []Found
	total := 0
	filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			rel, _ := filepath.Rel(root, path)
			found = append(found, Found{Path: filepath.ToSlash(rel), Real: path, Err: err})
			return nil
		}
		if d.Name() != "SKILL.md" || d.IsDir() {
			return nil
		}
		dir := filepath.Dir(path)
		rel, err := filepath.Rel(root, dir)
		if err != nil {
			return err
		}
		skill, err := Read(dir)
		if skill != nil {
			for _, f := range skill.Files {
				total += len(f.Data)
			}
			// Nested skills hold the same files again. Stop before they fill
			// the memory.
			if total > maxFound {
				err = fmt.Errorf("the skills hold more than %d MB in all, so Skillparcel stopped reading", maxFound>>20)
				found = append(found, Found{Path: filepath.ToSlash(rel), Real: dir, Err: err})
				return filepath.SkipAll
			}
		}
		found = append(found, Found{Path: filepath.ToSlash(rel), Real: dir, Skill: skill, Err: err})
		return nil
	})
	return found
}

package history

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"

	"github.com/zaki2993/skillparcel/internal/agents"
	"github.com/zaki2993/skillparcel/internal/off"
	"github.com/zaki2993/skillparcel/internal/skills"
	"github.com/zaki2993/skillparcel/internal/store"
)

// Action is what undo does with one copy.
type Action int

const (
	Nothing Action = iota // The copy is already as it was.
	Delete                // Delete a copy that the action created.
	Restore               // Put back a removed copy.
	Revert                // Put back the old version of an updated copy.
	Keep                  // Leave the copy. Reason says why.
	TurnOn                // Turn on a copy that was turned off.
	TurnOff               // Turn off a copy that was turned on.
	Relink                // Make a removed link again.
)

// Step is the undo of one FileChange.
type Step struct {
	Change FileChange
	Action Action
	Reason string
}

// Describe says in a few words what undo does with the copy.
func (s Step) Describe() string {
	switch s.Action {
	case Delete:
		return "delete"
	case Restore:
		return "restore"
	case Revert:
		return "put back the old version"
	case TurnOn:
		return "turn on"
	case TurnOff:
		return "turn off"
	case Relink:
		return "make the link again"
	case Keep:
		return "keep: " + s.Reason
	}
	return "no change"
}

// UndoPlan tells what undo will do.
type UndoPlan struct {
	Entry     Entry
	Steps     []Step
	Records   []string // Skills whose saved record goes back.
	Conflicts []string // Skills that undo leaves alone, record and files.
}

// Deletes reports whether undo deletes a copy.
func (p UndoPlan) Deletes() bool {
	return slices.ContainsFunc(p.Steps, func(s Step) bool { return s.Action == Delete })
}

// Stuck reports whether undo cannot do anything for the entry now.
func (p UndoPlan) Stuck() bool {
	for _, s := range p.Steps {
		if s.Action != Keep && s.Action != Nothing {
			return false
		}
	}
	if len(p.Records) > 0 {
		return false
	}
	return len(p.Conflicts) > 0 || slices.ContainsFunc(p.Steps, func(s Step) bool { return s.Action == Keep })
}

// StuckNote says what the user loses and keeps when they forget the entry.
func (p UndoPlan) StuckNote() string {
	if slices.ContainsFunc(p.Entry.Files, func(c FileChange) bool { return c.Before != "" }) {
		return "Your skills do not change, but the copy that was saved for undo is deleted."
	}
	return "Your skills do not change."
}

// Forget deletes the entry id without an undo, so that the one before it can
// be undone. It does not change skills or records. It refuses an entry that
// undo can use now, because the disk can change while the user reads the plan.
func Forget(statePath, id string, all []agents.Agent) error {
	list := List(statePath)
	if len(list) == 0 || list[0].ID != id {
		return errors.New("this is no longer the newest change. Try again")
	}
	state, err := store.LoadState(statePath)
	if err != nil {
		return err
	}
	if !Plan(statePath, list[0], state, all).Stuck() {
		return errors.New("this change can be undone now. Try again")
	}
	if err := os.Remove(entryPath(statePath, id)); err != nil {
		return err
	}
	prune(statePath)
	return nil
}

func recordName(c RecordChange) string {
	switch {
	case c.After != nil:
		return c.After.Name
	case c.Before != nil:
		return c.Before.Name
	}
	return ""
}

// Plan checks the disk and state against e. all lists the agents whose skills
// folders undo may change.
func Plan(statePath string, e Entry, state store.State, all []agents.Agent) UndoPlan {
	p := UndoPlan{Entry: e}
	for _, rc := range e.Records {
		if name := recordName(rc); !sameRecord(find(state, name), rc.After) {
			p.Conflicts = append(p.Conflicts, name)
		}
	}

	// The entry file can be edited, so only these folders are allowed.
	allowed := map[string]bool{}
	for _, a := range all {
		for _, f := range a.Folders {
			allowed[agents.ResolvePath(f)] = true
		}
	}
	for _, r := range state.Skills {
		for _, owned := range r.Owned {
			allowed[agents.ResolvePath(filepath.Dir(owned))] = true
		}
	}

	for _, c := range slices.Backward(e.Files) {
		step := Step{Change: c, Action: Keep}
		if slices.Contains(p.Conflicts, c.Name) {
			step.Reason = "the record of this skill changed after the action"
		} else if reason := refuse(c, allowed); reason != "" {
			step.Reason = reason
		} else {
			step.Action, step.Reason = judge(statePath, c)
		}
		p.Steps = append(p.Steps, step)
	}
	for _, rc := range e.Records {
		name := recordName(rc)
		if !slices.Contains(p.Conflicts, name) && !sameRecord(revertRecord(rc, name, p.Steps), rc.After) {
			p.Records = append(p.Records, name)
		}
	}
	return p
}

// refuse returns why undo must not trust c, or "".
func refuse(c FileChange, allowed map[string]bool) string {
	before, after := validHash(c.Before), validHash(c.After)
	var hashes bool
	switch c.Kind {
	case Created:
		hashes = after && c.Before == ""
	case Removed:
		hashes = before && c.After == ""
	case Replaced:
		hashes = before && after
	case TurnedOff, TurnedOn:
		hashes = c.Before == "" && c.After == ""
	case Unlinked:
		hashes = c.Before == "" && c.After == "" && c.Target != ""
	}
	switch {
	case !hashes:
		return "the history entry is not valid"
	case !filepath.IsAbs(c.Path) || filepath.Clean(c.Path) != c.Path:
		return "the path is not a full, clean path"
	case !skills.ValidName(filepath.Base(c.Path)) || filepath.Base(c.Path) != c.Name:
		return "the folder name is not a valid skill name"
	case !allowed[agents.ResolvePath(filepath.Dir(c.Path))]:
		return "the path is not in a skills folder of a known agent"
	case realPath(c.Path) != c.Real:
		return "a link now leads to another folder"
	}
	return ""
}

func judge(statePath string, c FileChange) (Action, string) {
	_, statErr := os.Lstat(c.Path)
	missing := errors.Is(statErr, fs.ErrNotExist)
	is := func(hash string) bool {
		state, err := skills.Compare(c.Path, hash)
		return err == nil && state == skills.Same
	}
	backup := func(action Action) (Action, string) {
		if _, err := readBackup(statePath, c.Before, c.Name); err != nil {
			return Keep, "the saved copy is missing or damaged"
		}
		return action, ""
	}
	ix, err := off.Load(statePath)
	if err != nil {
		return Keep, "the list of off skills cannot be read"
	}
	at := func(e off.Entry) bool { return e.Path == c.Path }
	isOff := ix.Has(c.Name) && slices.ContainsFunc(ix.Find(c.Name).Entries, at)
	switch c.Kind {
	case TurnedOff:
		switch {
		case isOff && missing:
			return TurnOn, ""
		case isOff:
			return Keep, "something else is in its place"
		case missing:
			return Keep, "it is gone"
		}
		return Nothing, ""
	case TurnedOn:
		switch {
		case isOff && missing:
			return Nothing, ""
		case isOff:
			return Keep, "something else is in its place"
		case missing:
			return Keep, "it is gone"
		}
		return TurnOff, ""
	}
	// A dead link is not a skill, even with the name of one.
	if c.Kind != Unlinked && ix.Has(c.Name) {
		return Keep, "the skill is off"
	}
	switch c.Kind {
	case Unlinked:
		if missing {
			return Relink, ""
		}
		if target, err := os.Readlink(c.Path); err == nil && target == c.Target {
			return Nothing, ""
		}
		return Keep, "something else is there now"
	case Created:
		switch {
		case missing:
			return Nothing, ""
		case is(c.After):
			return Delete, ""
		}
		return Keep, "the copy changed after the action"
	case Removed:
		switch {
		case missing:
			return backup(Restore)
		case is(c.Before):
			return Nothing, ""
		}
		return Keep, "something else is there now"
	default:
		switch {
		case is(c.After):
			return backup(Revert)
		case is(c.Before):
			return Nothing, ""
		case missing:
			return Keep, "the copy is gone"
		}
		return Keep, "the copy changed after the action"
	}
}

// Result tells what Undo did.
type Result struct {
	Steps     []Step   // Keep steps were not undone.
	Conflicts []string // Skills that Undo did not touch.
}

// Complete reports whether every part of the entry was undone.
func (r Result) Complete() bool {
	return len(r.Conflicts) == 0 && !slices.ContainsFunc(r.Steps, func(s Step) bool { return s.Action == Keep })
}

// Undo reverses the newest entry, which must be id. It deletes the entry only
// when every part worked. Otherwise the entry keeps the parts that are left.
func Undo(statePath, id string, all []agents.Agent) (Result, error) {
	list := List(statePath)
	if len(list) == 0 || list[0].ID != id {
		return Result{}, errors.New("this is no longer the newest change. Try again")
	}
	state, err := store.LoadState(statePath)
	if err != nil {
		return Result{}, err
	}
	p := Plan(statePath, list[0], state, all)
	for i := range p.Steps {
		if err := apply(statePath, p.Steps[i], all); err != nil {
			p.Steps[i].Action, p.Steps[i].Reason = Keep, err.Error()
		}
	}
	res := Result{Steps: p.Steps, Conflicts: p.Conflicts}

	left := p.Entry
	left.Files, left.Records = nil, nil
	for _, s := range slices.Backward(p.Steps) {
		if s.Action == Keep {
			left.Files = append(left.Files, s.Change)
		}
	}
	changed := false
	for _, rc := range p.Entry.Records {
		name := recordName(rc)
		if slices.Contains(p.Conflicts, name) {
			left.Records = append(left.Records, rc)
			continue
		}
		next := revertRecord(rc, name, p.Steps)
		setRecord(&state, name, next)
		changed = true
		if slices.ContainsFunc(left.Files, func(c FileChange) bool { return c.Name == name }) {
			left.Records = append(left.Records, RecordChange{Before: rc.Before, After: cloneRecord(next)})
		}
	}
	if changed {
		if err := store.SaveState(statePath, state); err != nil {
			return res, fmt.Errorf("cannot save state: %w", err)
		}
	}

	if res.Complete() {
		if err := os.Remove(entryPath(statePath, id)); err != nil {
			return res, fmt.Errorf("undone, but cannot delete the history entry: %w", err)
		}
		prune(statePath)
		return res, nil
	}
	// A later try then starts from the record that is saved now.
	_ = store.WriteJSON(entryPath(statePath, id), left)
	return res, nil
}

func apply(statePath string, s Step, all []agents.Agent) error {
	c := s.Change
	switch s.Action {
	case TurnOn:
		_, problems, err := off.TurnOn(statePath, all, c.Name, []string{c.Path})
		if len(problems) > 0 {
			return errors.New(problems[0].Reason)
		}
		return err
	case TurnOff:
		_, err := off.TurnOff(statePath, all, c.Name, []string{c.Path})
		return err
	case Relink:
		// Symlink fails if something is there, so it never overwrites.
		if err := os.MkdirAll(filepath.Dir(c.Path), 0o755); err != nil {
			return err
		}
		return os.Symlink(c.Target, c.Path)
	case Delete:
		// c.Real differs from the EvalSymlinks result only if c.Path is a link.
		return skills.Remove(c.Path, c.After, c.Real)
	case Restore, Revert:
		old, err := readBackup(statePath, c.Before, c.Name)
		if err != nil {
			return err
		}
		if s.Action == Restore {
			return skills.Install(old, filepath.Dir(c.Path))
		}
		return skills.Replace(old, c.Path, c.After, c.Real)
	}
	return nil
}

// revertRecord returns the record to save for name. It is the record from
// before the action, changed where a copy could not be undone, so that it
// still describes the disk. nil means no record.
func revertRecord(rc RecordChange, name string, steps []Step) *store.SkillRecord {
	var kept []FileChange
	reverted, allKept := false, true
	for _, s := range steps {
		if s.Change.Name != name {
			continue
		}
		if s.Action == Keep {
			kept = append(kept, s.Change)
			continue
		}
		allKept = false
		if s.Change.Kind == Replaced {
			reverted = true
		}
	}
	if len(kept) > 0 && allKept {
		return cloneRecord(rc.After)
	}

	// A record has one version. Without any old copy back, the new one stays.
	if !reverted && slices.ContainsFunc(kept, func(c FileChange) bool { return c.Kind == Replaced }) {
		return cloneRecord(rc.After)
	}

	rec := cloneRecord(rc.Before)
	for _, c := range kept {
		at := func(path string) bool { return isCopy(path, c) }
		switch c.Kind {
		case Created: // The copy stays on disk, so it stays owned.
			if rc.After == nil || !slices.ContainsFunc(rc.After.Owned, at) {
				continue
			}
			if rec == nil || rec.Hash != rc.After.Hash {
				rec = withoutDeleted(rc.After, name, steps)
			}
			if !slices.ContainsFunc(rec.Owned, at) {
				rec.Owned = append(rec.Owned, rc.After.Owned[slices.IndexFunc(rc.After.Owned, at)])
			}
			for id, result := range rc.After.Results {
				if !at(result.Path) {
					continue
				}
				if rec.Results == nil {
					rec.Results = map[string]store.Result{}
				}
				rec.Results[id] = result
				if slices.Contains(rc.After.Agents, id) && !slices.Contains(rec.Agents, id) {
					rec.Agents = append(rec.Agents, id)
				}
			}
		case Removed: // The copy did not come back, so do not claim it.
			if rec == nil {
				continue
			}
			rec.Owned = slices.DeleteFunc(rec.Owned, at)
			for id, result := range rec.Results {
				if at(result.Path) {
					rec.Results[id] = store.Result{Path: result.Path, Reason: "undo did not restore this copy"}
				}
			}
		}
	}
	return rec
}

// isCopy reports whether path is the copy of c. Links can lead to another place
// now, so the recorded paths count first.
func isCopy(path string, c FileChange) bool {
	return path != "" && (path == c.Path || path == c.Real || realPath(path) == c.Real)
}

// withoutDeleted returns a copy of after without the copies that undo deleted
// or that were gone already.
func withoutDeleted(after *store.SkillRecord, name string, steps []Step) *store.SkillRecord {
	rec := cloneRecord(after)
	for _, s := range steps {
		if s.Change.Name != name || s.Change.Kind != Created || s.Action == Keep {
			continue
		}
		at := func(path string) bool { return isCopy(path, s.Change) }
		rec.Owned = slices.DeleteFunc(rec.Owned, at)
		for id, result := range rec.Results {
			if at(result.Path) {
				delete(rec.Results, id)
				rec.Agents = slices.DeleteFunc(rec.Agents, func(a string) bool { return a == id })
			}
		}
	}
	return rec
}

func setRecord(state *store.State, name string, rec *store.SkillRecord) {
	i := slices.IndexFunc(state.Skills, func(r store.SkillRecord) bool { return r.Name == name })
	switch {
	case rec == nil && i >= 0:
		state.Skills = slices.Delete(state.Skills, i, i+1)
	case rec == nil:
	case i >= 0:
		state.Skills[i] = *rec
	default:
		state.Skills = append(state.Skills, *rec)
	}
}

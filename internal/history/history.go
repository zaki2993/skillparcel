// Package history records the changes Skillparcel makes to skill folders and
// install records, so that the newest change can be undone.
package history

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/zaki2993/skillparcel/internal/agents"
	"github.com/zaki2993/skillparcel/internal/skills"
	"github.com/zaki2993/skillparcel/internal/store"
)

// keep is the number of entries that stay on disk.
const keep = 20

// Kind tells what an action did to one copy.
type Kind string

const (
	Created  Kind = "created"
	Replaced Kind = "replaced"
	Removed  Kind = "removed"

	TurnedOff Kind = "off"
	TurnedOn  Kind = "on"
	Unlinked  Kind = "unlinked" // A broken link that was removed.
)

// FileChange is one change to one skill copy.
type FileChange struct {
	Path   string `json:"path"`
	Real   string `json:"real"` // Path with the links of its folder resolved, at the time of the change.
	Kind   Kind   `json:"kind"`
	Before string `json:"before,omitempty"` // Hash. Empty for a created copy.
	After  string `json:"after,omitempty"`  // Hash. Empty for a removed copy.
	Name   string `json:"name"`
	Target string `json:"target,omitempty"` // The text of a removed link.
}

// RecordChange is one change to one install record. A nil side means no record.
type RecordChange struct {
	Before *store.SkillRecord `json:"before"`
	After  *store.SkillRecord `json:"after"`
}

// Entry is one action that can be undone.
type Entry struct {
	ID      string         `json:"id"`
	Time    time.Time      `json:"time"`
	Title   string         `json:"title"`
	Files   []FileChange   `json:"files,omitempty"`
	Records []RecordChange `json:"records,omitempty"`
}

// Txn collects the changes of one action. A nil Txn does nothing.
type Txn struct {
	statePath string
	title     string
	backedUp  map[string]string // Path to the hash of its saved copy.
	files     []FileChange
	saved     bool
}

// Begin starts the record of one action. It returns nil without a state path.
func Begin(statePath, title string) *Txn {
	if statePath == "" {
		return nil
	}
	return &Txn{statePath: statePath, title: title, backedUp: map[string]string{}}
}

// SetTitle changes the title of the entry before Commit.
func (t *Txn) SetTitle(title string) {
	if t != nil {
		t.title = title
	}
}

// Saved reports whether Commit wrote an entry.
func (t *Txn) Saved() bool { return t != nil && t.saved }

// Backup saves the exact files of the copy at path before an update or a
// removal. If it returns an error, the caller must not make the change.
func (t *Txn) Backup(path, hash string) error {
	if t == nil {
		return nil
	}
	state, err := skills.Compare(path, hash)
	switch {
	case err != nil:
		return err
	case state == skills.Missing:
		return nil // Nothing to save. The change does nothing or refuses.
	case state == skills.Link:
		return errors.New("the copy is a symbolic link. Skillparcel left it unchanged")
	case state != skills.Same:
		return errors.New("the copy was edited locally. Skillparcel left it unchanged")
	}
	if err := saveBackup(t.statePath, path, hash); err != nil {
		return fmt.Errorf("cannot save a copy for undo, so nothing changed here: %w", err)
	}
	t.backedUp[path] = hash
	return nil
}

func backupDir(statePath, hash string) string {
	return filepath.Join(dir(statePath), "files", hash)
}

func dir(statePath string) string {
	return filepath.Join(filepath.Dir(statePath), "history")
}

func readBackup(statePath, hash, name string) (*skills.Skill, error) {
	s, err := skills.ReadSource(filepath.Join(backupDir(statePath, hash), name))
	if err != nil {
		return nil, err
	}
	if s.Hash != hash || s.Name != name {
		return nil, errors.New("the saved copy does not match the original")
	}
	return s, nil
}

func saveBackup(statePath, path, hash string) error {
	if !validHash(hash) {
		return errors.New("the copy has no valid hash")
	}
	s, err := skills.ReadSource(path)
	if err != nil {
		return err
	}
	if s.Hash != hash || s.Name != filepath.Base(path) {
		return errors.New("the copy does not match the approved version")
	}
	if _, err := readBackup(statePath, hash, s.Name); err == nil {
		return nil
	}
	folder := backupDir(statePath, hash)
	if err := os.MkdirAll(folder, 0o700); err != nil {
		return err
	}
	if err := os.RemoveAll(filepath.Join(folder, s.Name)); err != nil {
		return err
	}
	return skills.Install(s, folder)
}

// Created records a new copy. Call it after the copy is on disk.
func (t *Txn) Created(path, hash string) {
	t.add(FileChange{Path: path, Kind: Created, After: hash})
}

// Replaced records an update of a copy that Backup saved.
func (t *Txn) Replaced(path, oldHash, newHash string) {
	if t != nil && t.backedUp[path] == oldHash {
		t.add(FileChange{Path: path, Kind: Replaced, Before: oldHash, After: newHash})
	}
}

// Removed records the removal of a copy that Backup saved.
func (t *Txn) Removed(path, oldHash string) {
	if t != nil && t.backedUp[path] == oldHash {
		t.add(FileChange{Path: path, Kind: Removed, Before: oldHash})
	}
}

func (t *Txn) add(c FileChange) {
	if t == nil {
		return
	}
	c.Name = filepath.Base(c.Path)
	c.Real = realPath(c.Path)
	t.files = append(t.files, c)
}

// realPath resolves the links of the folder that holds path, not of path itself.
func realPath(path string) string {
	return filepath.Join(agents.ResolvePath(filepath.Dir(path)), filepath.Base(path))
}

// Commit writes the entry. before and after are the state around the action.
// Without a change, there is no entry. before must not share memory with after.
func (t *Txn) Commit(before, after store.State) error {
	if t == nil {
		return nil
	}
	records := diff(before, after)
	if len(t.files) == 0 && len(records) == 0 {
		return nil
	}
	now := time.Now()
	e := Entry{ID: newID(t.statePath, now), Time: now, Title: t.title, Files: t.files, Records: records}
	if err := os.MkdirAll(dir(t.statePath), 0o700); err != nil {
		return err
	}
	if err := store.WriteJSON(entryPath(t.statePath, e.ID), e); err != nil {
		return err
	}
	t.saved = true
	prune(t.statePath)
	return nil
}

// newID sorts after every earlier ID, also when the clock goes back.
func newID(statePath string, now time.Time) string {
	n := now.UnixNano()
	if list := List(statePath); len(list) > 0 {
		head, _, _ := strings.Cut(list[0].ID, "-")
		if last, err := strconv.ParseInt(head, 10, 64); err == nil && n <= last {
			n = last + 1
		}
	}
	random := make([]byte, 4)
	_, _ = rand.Read(random)
	return fmt.Sprintf("%020d-%s", n, hex.EncodeToString(random))
}

func entryPath(statePath, id string) string {
	return filepath.Join(dir(statePath), id+".json")
}

// List returns the entries, newest first. It skips files it cannot read.
func List(statePath string) []Entry {
	if statePath == "" {
		return nil
	}
	files, err := os.ReadDir(dir(statePath))
	if err != nil {
		return nil
	}
	var out []Entry
	for _, f := range files {
		id, ok := strings.CutSuffix(f.Name(), ".json")
		if !ok || strings.HasPrefix(id, ".") || !f.Type().IsRegular() {
			continue
		}
		data, err := os.ReadFile(entryPath(statePath, id))
		if err != nil {
			continue
		}
		var e Entry
		if json.Unmarshal(data, &e) != nil || e.ID != id {
			continue
		}
		out = append(out, e)
	}
	slices.SortFunc(out, func(a, b Entry) int { return strings.Compare(b.ID, a.ID) })
	return out
}

// prune drops old entries and the saved copies that no entry uses. Errors
// leave extra files, so it ignores them.
func prune(statePath string) {
	list := List(statePath)
	for _, e := range list[min(len(list), keep):] {
		_ = os.Remove(entryPath(statePath, e.ID))
	}
	used := map[string]bool{}
	for _, e := range list[:min(len(list), keep)] {
		for _, c := range e.Files {
			used[c.Before] = true
		}
	}
	root := filepath.Join(dir(statePath), "files")
	saved, err := os.ReadDir(root)
	if err != nil {
		return
	}
	for _, f := range saved {
		if validHash(f.Name()) && !used[f.Name()] {
			_ = os.RemoveAll(filepath.Join(root, f.Name()))
		}
	}
}

func validHash(h string) bool {
	if len(h) != 64 {
		return false
	}
	_, err := hex.DecodeString(h)
	return err == nil
}

// Clone returns a copy of s that shares no memory with it.
func Clone(s store.State) store.State {
	var out store.State
	copyJSON(s, &out)
	return out
}

func cloneRecord(r *store.SkillRecord) *store.SkillRecord {
	if r == nil {
		return nil
	}
	var out store.SkillRecord
	copyJSON(r, &out)
	return &out
}

func copyJSON(from, to any) {
	data, err := json.Marshal(from)
	if err == nil {
		err = json.Unmarshal(data, to)
	}
	if err != nil {
		panic(err) // These types hold only strings, slices, and maps.
	}
}

func find(s store.State, name string) *store.SkillRecord {
	for i := range s.Skills {
		if s.Skills[i].Name == name {
			return &s.Skills[i]
		}
	}
	return nil
}

func diff(before, after store.State) []RecordChange {
	var names []string
	for _, r := range slices.Concat(before.Skills, after.Skills) {
		if !slices.Contains(names, r.Name) {
			names = append(names, r.Name)
		}
	}
	var out []RecordChange
	for _, name := range names {
		b, a := find(before, name), find(after, name)
		if !sameRecord(b, a) {
			out = append(out, RecordChange{Before: cloneRecord(b), After: cloneRecord(a)})
		}
	}
	return out
}

// sameRecord compares two records. Empty and nil lists and maps are equal, and
// the order of a list does not matter. For one version of a skill, the commit does not matter: an update check moves it
// forward without a change to the files, and that is not a step to undo.
func sameRecord(a, b *store.SkillRecord) bool {
	if a == nil || b == nil {
		return a == b
	}
	sameHash := a.Hash == b.Hash
	norm := func(r store.SkillRecord) store.SkillRecord {
		if sameHash && r.Revision != "" {
			r.Source, r.Revision = strings.ReplaceAll(r.Source, r.Revision, ""), ""
		}
		r.Agents = slices.Sorted(slices.Values(r.Agents)) // Nil when empty.
		r.Owned = slices.Sorted(slices.Values(r.Owned))
		if len(r.Depends) == 0 {
			r.Depends = nil
		}
		if len(r.Results) == 0 {
			r.Results = nil
		}
		return r
	}
	return reflect.DeepEqual(norm(*a), norm(*b))
}

// Title names an action on skills, for example "Install tdd" or "Update 3
// skills". When nothing was written, planned gives the names.
func Title(verb string, done, planned []string) string {
	if len(done) == 0 {
		done = planned
	}
	if len(done) == 1 {
		return verb + " " + done[0]
	}
	return fmt.Sprintf("%s %d skills", verb, len(done))
}

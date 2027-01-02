package parcel

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/zaki2993/skillparcel/internal/agents"
	"github.com/zaki2993/skillparcel/internal/catalog"
	"github.com/zaki2993/skillparcel/internal/github"
	"github.com/zaki2993/skillparcel/internal/off"
	"github.com/zaki2993/skillparcel/internal/skills"
	"github.com/zaki2993/skillparcel/internal/store"
	"github.com/zaki2993/skillparcel/internal/update"
)

const (
	maxDownloads = 4
	// FetchTimeout is for a parcel with many repositories on a slow network.
	FetchTimeout = 10 * time.Minute
)

// maxFetched limits the bytes of all skills of a parcel. Tests lower it.
var maxFetched = 200 << 20

// ErrMismatch means that the downloaded skill is not the one that was packed.
var ErrMismatch = errors.New("The content does not match the parcel.")

// Fetched is one skill of a parcel file after the download.
type Fetched struct {
	Entry   Entry
	Repo    github.Repo
	SHA     string
	Path    string        // The folder in the repository.
	Skill   *skills.Skill // Nil when Err is set.
	Missing []skills.MissingDep
	Err     error
}

// Fetch downloads each skill at its commit and compares its hash. It writes
// nothing outside a temporary folder. done, when set, gets each result as it
// is ready, one call at a time. The error is set only when ctx ends.
func Fetch(ctx context.Context, s Shared, done func(Fetched)) ([]Fetched, error) {
	out := make([]Fetched, len(s.Skills))
	groups := map[string][]int{}
	var order []string
	for i, e := range s.Skills {
		repo, sha, dir, ok := parseSource(e.Source)
		if !ok {
			return nil, fmt.Errorf("The source of %s is not valid.", e.Name)
		}
		out[i] = Fetched{Entry: e, Repo: repo, SHA: sha, Path: dir}
		key := strings.ToLower(repo.String()) + "@" + sha
		if groups[key] == nil {
			order = append(order, key)
		}
		groups[key] = append(groups[key], i)
	}
	tmp, err := os.MkdirTemp("", "skillparcel-open-*")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)

	var wg sync.WaitGroup
	var mu sync.Mutex
	total := 0 // Bytes in memory. mu protects it.
	slots := make(chan struct{}, maxDownloads)
	for n, key := range order {
		wg.Add(1)
		slots <- struct{}{}
		go func(dest string, members []int) {
			defer wg.Done()
			defer func() { <-slots }()
			defer os.RemoveAll(dest) // Many downloads can fill the disk.
			first := out[members[0]]
			err := github.Download(ctx, first.Repo, first.SHA, dest)
			for _, i := range members {
				if err != nil {
					out[i].Err = fmt.Errorf("cannot download %s: %w", first.Repo, err)
				} else {
					readFetched(dest, &out[i], s)
				}
				mu.Lock()
				if out[i].Skill != nil {
					for _, f := range out[i].Skill.Files {
						total += len(f.Data)
					}
				}
				if total > maxFetched {
					out[i].Skill = nil
					out[i].Err = fmt.Errorf("The skills of the parcel are larger than %d MB in all.", maxFetched>>20)
				}
				if done != nil && ctx.Err() == nil {
					done(out[i])
				}
				mu.Unlock()
			}
		}(filepath.Join(tmp, fmt.Sprint(n)), groups[key])
	}
	wg.Wait()
	return out, ctx.Err()
}

func readFetched(root string, f *Fetched, s Shared) {
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		f.Err = err
		return
	}
	dir, rel, err := update.ResolveSafeRepoDir(root, realRoot, f.Path)
	if err != nil {
		f.Err = ErrMismatch
		return
	}
	skill, err := skills.ReadSource(dir)
	if err != nil || skill.Name != f.Entry.Name || skill.Hash != f.Entry.Hash {
		f.Err = ErrMismatch
		return
	}
	skill.Source = f.Repo.Tree(f.SHA, rel)
	skill.Revision = f.SHA
	graph := skills.ResolveRepoDeps(root, []string{dir}, catalog.IgnoredSkillPath)
	skill.Depends = slices.Clone(graph.DepsBySkill[strings.ToLower(skill.Name)])
	f.Skill = skill

	// Only the skills in the file are installed. Tell about the others.
	inParcel := func(name string) bool {
		return slices.ContainsFunc(s.Skills, func(e Entry) bool { return strings.EqualFold(e.Name, name) })
	}
	for _, m := range graph.Missing {
		if strings.EqualFold(m.RequiredBy, skill.Name) && !inParcel(m.Name) {
			f.Missing = append(f.Missing, m)
		}
	}
	for _, d := range graph.Resolved {
		if !inParcel(d.Name) && slices.ContainsFunc(d.RequiredBy, func(r string) bool { return strings.EqualFold(r, skill.Name) }) {
			f.Missing = append(f.Missing, skills.MissingDep{Name: d.Name, Raw: d.RelPath, Source: "frontmatter", RequiredBy: skill.Name})
		}
	}
}

// Keep returns why the copy on this computer stays, or "" when the skill of a
// parcel file can be installed. Only the folders of the selected agents count.
func Keep(ix off.Index, selected []agents.Agent, state store.State, e Entry) string {
	if ix.Has(e.Name) {
		return off.Message(e.Name)
	}
	different := fmt.Sprintf("You have a different %s. Skillparcel keeps yours.", e.Name)
	for _, p := range off.Present(selected, e.Name) {
		if got, err := skills.ReadSource(p); err != nil || got.Hash != e.Hash {
			return different
		}
	}
	for _, r := range state.Skills {
		if r.Name != e.Name || r.Hash == e.Hash {
			continue
		}
		for _, p := range r.Owned {
			if _, err := os.Lstat(p); err == nil {
				return different
			}
		}
	}
	return ""
}

// openedName returns the name for the parcel of an opened file, and whether f
// has this parcel already. A parcel with other skills keeps its name.
func openedName(f File, s Shared) (string, bool) {
	members := s.Names()
	slices.Sort(members)
	name := s.Name
	for n := 2; ; n++ {
		i := f.Index(name)
		if i < 0 {
			break
		}
		have := slices.Clone(f.Parcels[i].Skills)
		slices.Sort(have)
		if slices.Equal(have, members) {
			return f.Parcels[i].Name, true
		}
		suffix := fmt.Sprintf(" %d", n)
		base := []rune(s.Name)
		base = base[:min(len(base), maxName-len(suffix))]
		name = strings.TrimSpace(string(base)) + suffix
	}
	return name, false
}

// IsSaved reports whether the parcel of an opened file is saved already.
func IsSaved(statePath string, s Shared) (bool, error) {
	f, err := Load(statePath)
	if err != nil {
		return false, err
	}
	_, saved := openedName(f, s)
	return saved, nil
}

// SaveOpened saves the parcel of an opened file and returns the name it got.
// It never replaces a parcel that has other skills.
func SaveOpened(statePath string, s Shared) (string, error) {
	f, err := Load(statePath)
	if err != nil {
		return "", err
	}
	name, saved := openedName(f, s)
	if saved {
		return name, nil
	}
	members := s.Names()
	slices.Sort(members)
	if err := f.Put("", Parcel{Name: name, Skills: members}); err != nil {
		return "", err
	}
	return name, Save(statePath, f)
}

package parcel

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	slashpath "path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/zaki2993/skillparcel/internal/agents"
	"github.com/zaki2993/skillparcel/internal/github"
	"github.com/zaki2993/skillparcel/internal/off"
	"github.com/zaki2993/skillparcel/internal/skills"
	"github.com/zaki2993/skillparcel/internal/store"
	"github.com/zaki2993/skillparcel/internal/update"
)

// A shared parcel is one file that names skills and their exact versions.
const (
	shareVersion = 1
	maxShareSize = 1 << 20
	maxShared    = 200
)

var (
	commitPattern = regexp.MustCompile(`^[0-9a-f]{40}$`)
	hashPattern   = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// ErrNewer means that a newer version of Skillparcel wrote the file.
var ErrNewer = errors.New("This parcel needs a newer Skillparcel.")

// Shared is the content of a parcel file.
type Shared struct {
	Version int     `json:"skillparcel"`
	Name    string  `json:"name"`
	Skills  []Entry `json:"skills"`
}

// Entry is one skill of a parcel file.
type Entry struct {
	Name   string `json:"name"`
	Source string `json:"source"`
	Hash   string `json:"hash"`
}

// Names returns the skill names.
func (s Shared) Names() []string {
	out := make([]string, len(s.Skills))
	for i, e := range s.Skills {
		out[i] = e.Name
	}
	return out
}

// FileName is the default file name for a parcel.
func FileName(name string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(name) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') {
			if dash && b.Len() > 0 {
				b.WriteByte('-')
			}
			dash = false
			b.WriteRune(r)
		} else {
			dash = true
		}
	}
	if b.Len() == 0 {
		b.WriteString("skills")
	}
	return b.String() + ".parcel.json"
}

// Encode returns the bytes of the file. They are the bytes that
// store.WriteJSON writes.
func (s Shared) Encode() ([]byte, error) {
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(data, '\n'), nil
}

// WriteFile writes the file. Other users may read it, because it is made to share.
// It does not write through a link, because the link names another file.
func (s Shared) WriteFile(path string) error {
	if info, err := os.Lstat(path); err == nil && !info.Mode().IsRegular() {
		return fmt.Errorf("%s is not a regular file. Choose another name.", path)
	}
	if err := store.WriteJSON(path, s); err != nil {
		return err
	}
	return os.Chmod(path, 0o644)
}

// Decode reads and checks a parcel file. Treat the file as untrusted.
func Decode(data []byte) (Shared, error) {
	var s Shared
	bad := errors.New("This is not a parcel file.")
	if len(data) > maxShareSize {
		return s, errors.New("The parcel file is larger than 1 MB.")
	}
	var head struct {
		Version int `json:"skillparcel"`
	}
	if err := json.Unmarshal(data, &head); err != nil || head.Version < 1 {
		return s, bad
	}
	if head.Version > shareVersion {
		return s, ErrNewer
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&s); err != nil {
		return Shared{}, bad
	}
	if _, err := dec.Token(); err != io.EOF {
		return Shared{}, bad
	}
	if err := CheckName(s.Name); err != nil {
		return Shared{}, errors.New("The parcel name is not valid.")
	}
	switch {
	case len(s.Skills) == 0:
		return Shared{}, errors.New("The parcel has no skills.")
	case len(s.Skills) > maxShared:
		return Shared{}, fmt.Errorf("The parcel has more than %d skills.", maxShared)
	}
	seen := map[string]bool{}
	for _, e := range s.Skills {
		if !skills.ValidName(e.Name) || seen[e.Name] {
			return Shared{}, fmt.Errorf("The parcel has a bad or repeated skill name: %q.", e.Name)
		}
		seen[e.Name] = true
		if _, _, _, ok := parseSource(e.Source); !ok {
			return Shared{}, fmt.Errorf("The source of %s is not a GitHub folder at a full commit.", e.Name)
		}
		if !hashPattern.MatchString(e.Hash) {
			return Shared{}, fmt.Errorf("The hash of %s is not valid.", e.Name)
		}
	}
	return s, nil
}

// parseSource reads https://github.com/OWNER/REPO/tree/SHA[/PATH].
func parseSource(src string) (repo github.Repo, sha, dir string, ok bool) {
	rest, found := strings.CutPrefix(src, "https://github.com/")
	parts := strings.Split(rest, "/")
	if !found || len(parts) < 4 || parts[2] != "tree" || !commitPattern.MatchString(parts[3]) {
		return repo, "", "", false
	}
	repo, ok = github.Parse(parts[0] + "/" + parts[1])
	if !ok {
		return repo, "", "", false
	}
	segs := []string{"."}
	for _, p := range parts[4:] {
		s, err := url.PathUnescape(p)
		if err != nil || s == "" || s == "." || s == ".." || strings.ContainsAny(s, `/\`) ||
			strings.ContainsFunc(s, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
			return repo, "", "", false
		}
		segs = append(segs, s)
	}
	return repo, parts[3], slashpath.Join(segs...), true
}

// LeftOut is a skill that cannot go into a parcel file.
type LeftOut struct{ Name, Reason string }

const (
	reasonPersonal = "personal, no source"
	reasonFolder   = "installed from a local folder"
	reasonEdited   = "edited on this computer"
	reasonGone     = "not on this computer"
)

// Pack makes the shared form of the parcel name with these members.
func Pack(statePath string, all []agents.Agent, name string, members []string) (Shared, []LeftOut, error) {
	s := Shared{Version: shareVersion, Name: name, Skills: []Entry{}}
	state, err := store.LoadState(statePath)
	if err != nil {
		return s, nil, err
	}
	ix, err := off.Load(statePath)
	if err != nil {
		return s, nil, err
	}
	members = slices.Clone(members)
	slices.Sort(members)
	var left []LeftOut
	for _, member := range slices.Compact(members) {
		i := slices.IndexFunc(state.Skills, func(r store.SkillRecord) bool { return r.Name == member })
		if i < 0 {
			reason := reasonPersonal
			if StatusOf(ix, all, member) == Missing {
				reason = reasonGone
			}
			left = append(left, LeftOut{member, reason})
			continue
		}
		rec := state.Skills[i]
		repo, dir, ok := update.ParseGitHubSource(rec.Source)
		if !ok || !strings.HasPrefix(rec.Source, "https://github.com/") ||
			!commitPattern.MatchString(rec.Revision) || !skills.ValidName(rec.Name) {
			left = append(left, LeftOut{member, reasonFolder})
			continue
		}
		mine := slices.Clone(rec.Owned) // The copies that Skillparcel made.
		if stored := ix.Find(member); stored != nil {
			for _, e := range stored.Entries {
				if off.Refuse(statePath, all, stored.Name, e) == "" {
					mine = append(mine, off.Readable(statePath, e))
				}
			}
		}
		there, same, edited := false, false, false
		for _, c := range slices.Concat(mine, off.Present(all, member)) {
			if _, err := os.Stat(c); err != nil {
				continue
			}
			there = true
			if got, err := skills.ReadSource(c); err == nil && got.Hash == rec.Hash {
				same = true
			} else if slices.Contains(mine, c) {
				edited = true
			}
		}
		switch {
		case !there:
			left = append(left, LeftOut{member, reasonGone})
		case edited || !same:
			left = append(left, LeftOut{member, reasonEdited})
		default:
			// Repo.Tree gives no commit for the top folder, so build it here.
			src := repo.URL() + "/tree/" + rec.Revision
			if dir != "." {
				src = repo.Tree(rec.Revision, dir)
			}
			s.Skills = append(s.Skills, Entry{rec.Name, src, rec.Hash})
		}
	}
	if len(s.Skills) > maxShared {
		return s, left, fmt.Errorf("A parcel file has %d skills at most.", maxShared)
	}
	return s, left, nil
}

// Everything returns the names of all skills on this computer, on or off.
func Everything(statePath string, all []agents.Agent) ([]string, error) {
	state, err := store.LoadState(statePath)
	if err != nil {
		return nil, err
	}
	ix, err := off.Load(statePath)
	if err != nil {
		return nil, err
	}
	var names, folders []string
	for _, r := range state.Skills {
		names = append(names, r.Name)
	}
	for _, s := range ix.Skills {
		names = append(names, s.Name)
	}
	for _, a := range all {
		folders = append(folders, a.Folders...)
	}
	for _, f := range skills.Scan(folders) {
		if f.Skill != nil {
			names = append(names, f.Skill.Name)
		}
	}
	slices.Sort(names)
	return slices.Compact(names), nil
}

// ReadShared reads a parcel file from disk, or from the top folder of a public
// GitHub repository when arg is OWNER/REPO or its URL.
func ReadShared(ctx context.Context, arg string) (Shared, error) {
	if info, err := os.Stat(arg); err == nil && info.Mode().IsRegular() {
		return readShared(arg)
	}
	// "downloads/web.json" also looks like OWNER/REPO.
	if strings.HasSuffix(arg, ".json") && !strings.Contains(arg, "://") {
		return Shared{}, fmt.Errorf("There is no file %s.", arg)
	}
	repo, ok := github.Parse(update.NormalizeGitHubLink(arg))
	if !ok {
		return Shared{}, errors.New("Give a parcel file or OWNER/REPO.")
	}
	sha, err := github.Resolve(ctx, repo)
	if err != nil {
		return Shared{}, fmt.Errorf("cannot resolve %s: %w", repo, err)
	}
	tmp, err := os.MkdirTemp("", "skillparcel-open-*")
	if err != nil {
		return Shared{}, err
	}
	defer os.RemoveAll(tmp)
	dest := filepath.Join(tmp, "repo")
	if err := github.Download(ctx, repo, sha, dest); err != nil {
		return Shared{}, fmt.Errorf("cannot download %s: %w", repo, err)
	}
	entries, err := os.ReadDir(dest)
	if err != nil {
		return Shared{}, err
	}
	var found []string
	for _, e := range entries {
		if !e.Type().IsRegular() {
			continue
		}
		if e.Name() == "skillparcel.json" {
			return readShared(filepath.Join(dest, e.Name()))
		}
		if strings.HasSuffix(e.Name(), ".parcel.json") {
			found = append(found, e.Name())
		}
	}
	switch len(found) {
	case 0:
		return Shared{}, errors.New("The repository has no parcel file.")
	case 1:
		return readShared(filepath.Join(dest, found[0]))
	}
	return Shared{}, errors.New("The repository has more than one parcel file.")
}

func readShared(file string) (Shared, error) {
	f, err := os.Open(file)
	if errors.Is(err, fs.ErrNotExist) {
		return Shared{}, errors.New("The parcel file is not there.")
	} else if err != nil {
		return Shared{}, err
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxShareSize+1))
	if err != nil {
		return Shared{}, err
	}
	return Decode(data)
}

// Command check checks a change to catalog.json before a maintainer
// reviews it.
//
//	go run ./internal/catalog/check -base old.json internal/catalog/catalog.json
//
// It fails if the change adds, removes, or edits more than one entry. A new
// star count does not count. With -live, it also reads each changed entry
// from GitHub at its commit (each entry without -base). It checks that the
// folder exists, that the skill is valid, and that the hash matches. Then
// it lists the files and scripts that the maintainer must read.
//
// The live check needs the network, so it runs apart from the unit tests.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/zaki2993/skillparcel/internal/catalog"
	"github.com/zaki2993/skillparcel/internal/github"
	"github.com/zaki2993/skillparcel/internal/skills"
)

func main() {
	base := flag.String("base", "", "the catalog.json before the change")
	live := flag.Bool("live", false, "read the entries from GitHub")
	flag.Parse()
	if flag.NArg() != 1 {
		fmt.Fprintln(os.Stderr, "usage: check [-base old.json] [-live] catalog.json")
		os.Exit(2)
	}
	if err := run(flag.Arg(0), *base, *live); err != nil {
		fmt.Fprintf(os.Stderr, "check: %v\n", err)
		os.Exit(1)
	}
}

func run(path, base string, live bool) error {
	next, err := load(path)
	if err != nil {
		return err
	}
	entries := next.Skills
	if base != "" {
		prev, err := load(base)
		if err != nil {
			return err
		}
		changed := catalog.Changed(prev, next)
		if len(changed) > 1 {
			return fmt.Errorf("change one catalog entry per pull request. This change touches %d: %s", len(changed), strings.Join(changed, ", "))
		}
		if len(changed) == 0 {
			fmt.Println("No entry changed.")
		} else {
			fmt.Printf("Changed entry: %s\n", changed[0])
		}
		entries = slices.DeleteFunc(slices.Clone(entries), func(e catalog.Entry) bool { return !slices.Contains(changed, e.Name) })
	}
	if !live {
		return nil
	}

	failed := false
	for _, e := range entries {
		fmt.Printf("\n%s (%s at %s, %s)\n", e.Name, e.Repo, e.Commit, e.Path)
		skill, err := read(e)
		if err != nil {
			fmt.Printf("  FAIL: %v\n", err)
			failed = true
			continue
		}
		for _, f := range skill.Files {
			if f.Dir {
				continue
			}
			if f.Script() {
				fmt.Printf("  %s (script)\n", f.Path)
			} else {
				fmt.Printf("  %s\n", f.Path)
			}
		}
		if skill.Hash != e.Hash {
			fmt.Printf("  FAIL: the files have hash %s, and the catalog says %s\n", skill.Hash, e.Hash)
			failed = true
			continue
		}
		fmt.Println("  OK: the folder, the skill, and the hash match.")
	}
	if failed {
		return errors.New("one or more entries failed")
	}
	return nil
}

func load(path string) (catalog.Catalog, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return catalog.Catalog{}, err
	}
	c, err := catalog.Parse(b)
	if err != nil {
		return c, fmt.Errorf("%s is not valid JSON: %w", path, err)
	}
	return c, nil
}

// read downloads the entry's commit and reads its skill folder, as the CLI
// does when it installs the entry.
func read(e catalog.Entry) (*skills.Skill, error) {
	// The entry comes from a pull request, so its name and path must not
	// lead out of the temporary folder.
	if err := e.Safe(); err != nil {
		return nil, err
	}
	repo, ok := github.Parse(e.Repo)
	if !ok {
		return nil, fmt.Errorf("%q is not a GitHub repository", e.Repo)
	}
	tmp, err := os.MkdirTemp("", "skillparcel-check-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(tmp)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	root := filepath.Join(tmp, "repo")
	if err := github.Download(ctx, repo, e.Commit, root); err != nil {
		return nil, err
	}
	// A link in the archive must not lead out of the folder.
	src := root
	for _, part := range strings.Split(e.Path, "/") {
		src = filepath.Join(src, part)
		if info, err := os.Lstat(src); err != nil || !info.IsDir() {
			return nil, fmt.Errorf("the commit has no folder %s", e.Path)
		}
	}
	// The folder takes the skill's name, as the CLI does at install.
	dir := filepath.Join(tmp, "skills", e.Name)
	if err := os.MkdirAll(filepath.Dir(dir), 0o755); err != nil {
		return nil, err
	}
	if err := os.Rename(src, dir); err != nil {
		return nil, err
	}
	return skills.Read(dir)
}

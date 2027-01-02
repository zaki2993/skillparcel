package history

import (
	"errors"
	"fmt"
	"io/fs"
	"os"

	"github.com/zaki2993/skillparcel/internal/store"
)

// Unlink removes links whose target does not exist, and records them as one
// entry. It checks each path again and leaves all other things.
func Unlink(statePath string, paths []string) (removed, problems []string, saved bool, err error) {
	tx := Begin(statePath, "Remove broken links")
	for _, path := range paths {
		target, lerr := os.Readlink(path)
		if lerr != nil {
			problems = append(problems, path+": it is not a link")
			continue
		}
		if _, serr := os.Stat(path); !errors.Is(serr, fs.ErrNotExist) {
			problems = append(problems, path+": its target is there")
			continue
		}
		if rerr := os.Remove(path); rerr != nil {
			problems = append(problems, fmt.Sprintf("%s: %v", path, rerr))
			continue
		}
		tx.add(FileChange{Path: path, Kind: Unlinked, Target: target})
		removed = append(removed, path)
	}
	word := "links"
	if len(removed) == 1 {
		word = "link"
	}
	tx.SetTitle(fmt.Sprintf("Remove %d broken %s", len(removed), word))
	err = tx.Commit(store.State{}, store.State{})
	return removed, problems, tx.Saved(), err
}

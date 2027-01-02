// Package usage counts how often the user uses each skill. It reads the local
// session logs of Claude Code and Codex. The only file it writes is its cache.
package usage

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"
)

// Use is the use of one skill.
type Use struct {
	Count int
	Last  time.Time
}

// Options tells Count where to look. Each empty field gets its default.
type Options struct {
	ClaudeDir string // Default ~/.claude.
	CodexDir  string // Default ~/.codex.
	CachePath string // Empty means no cache.
	Names     []string
	Workers   int // Default min(4, NumCPU).
}

// Result is what Count found.
type Result struct {
	Uses    map[string]Use // Keyed by the names in Options.Names. Never nil.
	Files   int            // Log files found.
	Cached  int            // Log files taken from the cache.
	Skipped int            // Files and folders that could not be read.
	// Since is when the logs of each tool have started. Claude Code deletes old
	// logs, so an earlier use is not known. With two tools it is the later start.
	Since time.Time
}

// maxLine drops a longer line, so one broken file cannot fill the memory.
const maxLine = 64 << 20

const cacheVersion = 1

// hit is one use in one log file.
type hit struct {
	Skill string `json:"s"`
	Time  int64  `json:"t"`           // Unix milliseconds.
	ID    string `json:"i,omitempty"` // Short hash that finds copied lines.
}

type fileEntry struct {
	Size    int64 `json:"size"`
	ModTime int64 `json:"mtime"`
	Hits    []hit `json:"hits,omitempty"`
}

type cacheFile struct {
	Version int                  `json:"version"`
	Files   map[string]fileEntry `json:"files"`
}

type logFile struct {
	path  string
	codex bool
	size  int64
	mtime time.Time
}

// Count returns the uses of the skills in opts.Names. A missing log folder
// means no uses. The error is ctx.Err() or a missing home folder.
func Count(ctx context.Context, opts Options) (Result, error) {
	res := Result{Uses: map[string]Use{}}
	if opts.ClaudeDir == "" || opts.CodexDir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return res, err
		}
		if opts.ClaudeDir == "" {
			opts.ClaudeDir = filepath.Join(home, ".claude")
		}
		if opts.CodexDir == "" {
			opts.CodexDir = filepath.Join(home, ".codex")
		}
	}
	if opts.Workers <= 0 {
		opts.Workers = min(4, runtime.NumCPU())
	}

	var files []logFile
	for _, root := range []struct {
		dir   string
		codex bool
	}{
		{filepath.Join(opts.ClaudeDir, "projects"), false},
		{filepath.Join(opts.CodexDir, "sessions"), true},
		{filepath.Join(opts.CodexDir, "archived_sessions"), true},
	} {
		list(ctx, root.dir, root.codex, &files, &res.Skipped)
	}
	res.Files = len(files)
	var oldest [2]time.Time // Claude Code, Codex.
	for _, f := range files {
		i := 0
		if f.codex {
			i = 1
		}
		if oldest[i].IsZero() || f.mtime.Before(oldest[i]) {
			oldest[i] = f.mtime
		}
	}
	res.Since = oldest[0]
	if oldest[1].After(res.Since) {
		res.Since = oldest[1]
	}

	old := readCache(opts.CachePath)
	next := cacheFile{Version: cacheVersion, Files: make(map[string]fileEntry, len(files))}
	var todo []logFile
	for _, f := range files {
		if e, ok := old.Files[f.path]; ok && e.Size == f.size && e.ModTime == f.mtime.UnixNano() {
			next.Files[f.path] = e
			res.Cached++
			continue
		}
		todo = append(todo, f)
	}

	var mu sync.Mutex
	var wg sync.WaitGroup
	jobs := make(chan logFile)
	for range opts.Workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for f := range jobs {
				hits, err := scan(ctx, f)
				mu.Lock()
				if err != nil {
					res.Skipped++
				} else {
					next.Files[f.path] = fileEntry{Size: f.size, ModTime: f.mtime.UnixNano(), Hits: hits}
				}
				mu.Unlock()
			}
		}()
	}
	for _, f := range todo {
		if ctx.Err() != nil {
			break
		}
		jobs <- f
	}
	close(jobs)
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return res, err
	}

	wanted := make(map[string]bool, len(opts.Names))
	for _, n := range opts.Names {
		wanted[n] = true
	}
	seen := map[string]bool{}
	for _, f := range files {
		for _, h := range next.Files[f.path].Hits {
			if !wanted[h.Skill] || (h.ID != "" && seen[h.ID]) {
				continue
			}
			seen[h.ID] = true
			u := res.Uses[h.Skill]
			u.Count++
			if t := time.UnixMilli(h.Time); t.After(u.Last) {
				u.Last = t
			}
			res.Uses[h.Skill] = u
		}
	}

	if opts.CachePath != "" && (len(todo) > 0 || len(old.Files) != len(next.Files)) {
		// A failed write only makes the next run slower.
		_ = writeCache(opts.CachePath, next)
	}
	return res, nil
}

// list adds the regular *.jsonl files under dir to files.
func list(ctx context.Context, dir string, codex bool, files *[]logFile, skipped *int) {
	// WalkDir does not enter a root that is a link.
	root, err := filepath.EvalSymlinks(dir)
	if err != nil {
		if !os.IsNotExist(err) {
			*skipped++
		}
		return
	}
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if ctx.Err() != nil {
			return filepath.SkipAll
		}
		if err != nil {
			*skipped++
			return nil
		}
		if !d.Type().IsRegular() || !strings.HasSuffix(d.Name(), ".jsonl") {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			*skipped++
			return nil
		}
		*files = append(*files, logFile{path: path, codex: codex, size: info.Size(), mtime: info.ModTime()})
		return nil
	})
}

// eachLine calls fn for each line of r. fn must not keep the slice.
func eachLine(ctx context.Context, r io.Reader, fn func([]byte)) error {
	br := bufio.NewReaderSize(r, 256<<10)
	var long []byte
	tooLong := false
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		chunk, err := br.ReadSlice('\n')
		if err == bufio.ErrBufferFull {
			if tooLong = tooLong || len(long)+len(chunk) > maxLine; !tooLong {
				long = append(long, chunk...)
			}
			continue
		}
		if err != nil && err != io.EOF {
			return err
		}
		if len(long) > 0 {
			long = append(long, chunk...)
			chunk = long
		}
		if !tooLong && len(chunk) > 0 {
			fn(chunk)
		}
		if err == io.EOF {
			return nil
		}
		tooLong = false
		if cap(long) > 8<<20 {
			long = nil
		} else {
			long = long[:0]
		}
	}
}

func readCache(path string) cacheFile {
	var c cacheFile
	if path == "" {
		return c
	}
	data, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(data, &c) != nil || c.Version != cacheVersion {
		return cacheFile{}
	}
	return c
}

func writeCache(path string, c cacheFile) error {
	data, err := json.Marshal(c)
	if err != nil {
		return err
	}
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".usage-*") // Mode 0600.
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name()) // Nothing is left to remove after the rename.
	_, err = tmp.Write(data)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// sortHits keeps the cache file and the count order stable.
func sortHits(hits []hit) {
	slices.SortFunc(hits, func(a, b hit) int {
		if c := strings.Compare(a.Skill, b.Skill); c != 0 {
			return c
		}
		return int(a.Time - b.Time)
	})
}

package skills

import (
	"bytes"
	"cmp"
	"slices"
	"strings"
)

// FileChangeKind classifies how one file changed between two skill versions.
type FileChangeKind string

const (
	FileAdded       FileChangeKind = "added"
	FileRemoved     FileChangeKind = "removed"
	FileModified    FileChangeKind = "modified"
	FileExecChanged FileChangeKind = "exec"
)

// DiffLineKind marks one line inside a unified diff hunk.
type DiffLineKind int

const (
	DiffContext DiffLineKind = iota
	DiffAdded
	DiffRemoved
)

// DiffLine is one line in a unified diff hunk.
type DiffLine struct {
	Kind DiffLineKind
	Text string
}

// DiffHunk is one context-trimmed unified diff hunk.
type DiffHunk struct {
	OldStart int
	OldCount int
	NewStart int
	NewCount int
	Lines    []DiffLine
}

// FileDiff describes the change to a single file between two skill versions.
type FileDiff struct {
	Path      string
	Kind      FileChangeKind
	Binary    bool
	OldSize   int
	NewSize   int
	OldExec   bool
	NewExec   bool
	Hunks     []DiffHunk
	Truncated bool
}

// DiffSummary summarizes file, line, script, and risk changes between two skill versions.
type DiffSummary struct {
	Added       int
	Removed     int
	Modified    int
	ExecChanged int
	Files       []FileDiff
	NewScripts  []string
	NewRisks    []Finding
}

// HasChanges reports whether any file was added, removed, modified, or had its execute bit changed.
func (d DiffSummary) HasChanges() bool {
	return len(d.Files) > 0
}

// HasHighNewRisk reports whether any newly introduced risk finding has High severity.
func (d DiffSummary) HasHighNewRisk() bool {
	return HasHighRisk(d.NewRisks)
}

const (
	diffContextLines = 3
	maxDiffLines     = 1500
	maxDiffCells     = 250000
)

// Diff computes file-level and context-trimmed line diffs from oldSkill to newSkill,
// plus newly added scripts and newly introduced static safety risks.
func Diff(oldSkill, newSkill *Skill) DiffSummary {
	var summary DiffSummary
	oldMap := make(map[string]File)
	if oldSkill != nil {
		for _, f := range oldSkill.Files {
			if !f.Dir {
				oldMap[f.Path] = f
			}
		}
	}
	newMap := make(map[string]File)
	if newSkill != nil {
		for _, f := range newSkill.Files {
			if !f.Dir {
				newMap[f.Path] = f
			}
		}
	}

	seen := make(map[string]bool, len(oldMap)+len(newMap))
	var paths []string
	for p := range oldMap {
		seen[p] = true
		paths = append(paths, p)
	}
	for p := range newMap {
		if !seen[p] {
			paths = append(paths, p)
		}
	}

	for _, p := range paths {
		oldF, hadOld := oldMap[p]
		newF, hasNew := newMap[p]
		switch {
		case !hadOld && hasNew:
			summary.Added++
			fd := FileDiff{
				Path:    p,
				Kind:    FileAdded,
				Binary:  IsBinary(newF.Data),
				NewSize: len(newF.Data),
				NewExec: newF.Exec,
			}
			if !fd.Binary {
				fd.Hunks, fd.Truncated = computeUnifiedHunks(nil, splitDiffLines(newF.Data))
			}
			summary.Files = append(summary.Files, fd)
			if newF.Script() {
				summary.NewScripts = append(summary.NewScripts, p)
			}
		case hadOld && !hasNew:
			summary.Removed++
			fd := FileDiff{
				Path:    p,
				Kind:    FileRemoved,
				Binary:  IsBinary(oldF.Data),
				OldSize: len(oldF.Data),
				OldExec: oldF.Exec,
			}
			if !fd.Binary {
				fd.Hunks, fd.Truncated = computeUnifiedHunks(splitDiffLines(oldF.Data), nil)
			}
			summary.Files = append(summary.Files, fd)
		case hadOld && hasNew:
			sameData := bytes.Equal(oldF.Data, newF.Data)
			if sameData && oldF.Exec == newF.Exec {
				continue
			}
			if newF.Script() && !oldF.Script() {
				summary.NewScripts = append(summary.NewScripts, p)
			}
			if sameData {
				summary.ExecChanged++
				summary.Files = append(summary.Files, FileDiff{
					Path:    p,
					Kind:    FileExecChanged,
					Binary:  IsBinary(newF.Data),
					OldSize: len(oldF.Data),
					NewSize: len(newF.Data),
					OldExec: oldF.Exec,
					NewExec: newF.Exec,
				})
				continue
			}
			summary.Modified++
			bin := IsBinary(oldF.Data) || IsBinary(newF.Data)
			fd := FileDiff{
				Path:    p,
				Kind:    FileModified,
				Binary:  bin,
				OldSize: len(oldF.Data),
				NewSize: len(newF.Data),
				OldExec: oldF.Exec,
				NewExec: newF.Exec,
			}
			if !bin {
				fd.Hunks, fd.Truncated = computeUnifiedHunks(splitDiffLines(oldF.Data), splitDiffLines(newF.Data))
			}
			summary.Files = append(summary.Files, fd)
		}
	}

	sortFileDiffs(summary.Files)
	slices.Sort(summary.NewScripts)
	summary.NewRisks = diffNewRisks(oldSkill, newSkill)
	return summary
}

func sortFileDiffs(files []FileDiff) {
	rank := func(f FileDiff) int {
		if strings.EqualFold(f.Path, "SKILL.md") {
			return 0
		}
		if f.NewExec || f.OldExec || strings.HasPrefix(f.Path, "scripts/") {
			return 1
		}
		return 2
	}
	slices.SortStableFunc(files, func(a, b FileDiff) int {
		if r := cmp.Compare(rank(a), rank(b)); r != 0 {
			return r
		}
		if c := strings.Compare(strings.ToLower(a.Path), strings.ToLower(b.Path)); c != 0 {
			return c
		}
		return strings.Compare(a.Path, b.Path)
	})
}

func diffNewRisks(oldSkill, newSkill *Skill) []Finding {
	if newSkill == nil {
		return nil
	}
	type riskKey struct {
		path string
		rule string
		msg  string
	}
	oldCounts := make(map[riskKey]int)
	if oldSkill != nil {
		for _, f := range RiskFindings(Audit(oldSkill)) {
			oldCounts[riskKey{path: f.Path, rule: f.Rule, msg: f.Message}]++
		}
	}
	var out []Finding
	for _, f := range RiskFindings(Audit(newSkill)) {
		k := riskKey{path: f.Path, rule: f.Rule, msg: f.Message}
		if oldCounts[k] > 0 {
			oldCounts[k]--
			continue
		}
		out = append(out, f)
	}
	return out
}

func splitDiffLines(data []byte) []string {
	if len(data) == 0 {
		return nil
	}
	if bytes.HasPrefix(data, []byte{0xEF, 0xBB, 0xBF}) {
		data = data[3:]
	}
	text := strings.ReplaceAll(string(data), "\r\n", "\n")
	lines := strings.Split(text, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	return lines
}

type rawOp struct {
	kind   DiffLineKind
	oldIdx int // 1-based line number in old (0 if added)
	newIdx int // 1-based line number in new (0 if removed)
	text   string
}

func computeUnifiedHunks(oldLines, newLines []string) ([]DiffHunk, bool) {
	if len(oldLines) == 0 && len(newLines) == 0 {
		return nil, false
	}

	// Trim common prefix and suffix before running DP to keep memory and CPU small.
	prefix := 0
	for prefix < len(oldLines) && prefix < len(newLines) && oldLines[prefix] == newLines[prefix] {
		prefix++
	}
	oldEnd := len(oldLines)
	newEnd := len(newLines)
	for oldEnd > prefix && newEnd > prefix && oldLines[oldEnd-1] == newLines[newEnd-1] {
		oldEnd--
		newEnd--
	}

	midOld := oldLines[prefix:oldEnd]
	midNew := newLines[prefix:newEnd]
	if len(midOld) == 0 && len(midNew) == 0 {
		return nil, false
	}

	if len(midOld) > maxDiffLines || len(midNew) > maxDiffLines || len(midOld)*len(midNew) > maxDiffCells {
		return nil, true
	}

	// Materialize only up to diffContextLines of common prefix/suffix so large
	// files with a small change never allocate millions of unchanged ops.
	prefixStart := max(0, prefix-diffContextLines)
	suffixLen := min(len(oldLines)-oldEnd, diffContextLines)
	ops := make([]rawOp, 0, (prefix-prefixStart)+len(midOld)+len(midNew)+suffixLen)
	for i := prefixStart; i < prefix; i++ {
		ops = append(ops, rawOp{kind: DiffContext, oldIdx: i + 1, newIdx: i + 1, text: oldLines[i]})
	}

	// Standard LCS DP over midOld x midNew.
	m, n := len(midOld), len(midNew)
	dp := make([]int, (m+1)*(n+1))
	stride := n + 1
	for i := m - 1; i >= 0; i-- {
		for j := n - 1; j >= 0; j-- {
			if midOld[i] == midNew[j] {
				dp[i*stride+j] = dp[(i+1)*stride+(j+1)] + 1
			} else if dp[(i+1)*stride+j] >= dp[i*stride+(j+1)] {
				dp[i*stride+j] = dp[(i+1)*stride+j]
			} else {
				dp[i*stride+j] = dp[i*stride+(j+1)]
			}
		}
	}

	i, j := 0, 0
	for i < m || j < n {
		switch {
		case i < m && j < n && midOld[i] == midNew[j]:
			ops = append(ops, rawOp{kind: DiffContext, oldIdx: prefix + i + 1, newIdx: prefix + j + 1, text: midOld[i]})
			i++
			j++
		case j < n && (i == m || dp[i*stride+(j+1)] > dp[(i+1)*stride+j]):
			ops = append(ops, rawOp{kind: DiffAdded, newIdx: prefix + j + 1, text: midNew[j]})
			j++
		default:
			ops = append(ops, rawOp{kind: DiffRemoved, oldIdx: prefix + i + 1, text: midOld[i]})
			i++
		}
	}

	for k := 0; k < suffixLen; k++ {
		ops = append(ops, rawOp{kind: DiffContext, oldIdx: oldEnd + k + 1, newIdx: newEnd + k + 1, text: oldLines[oldEnd+k]})
	}

	return groupHunks(ops, diffContextLines), false
}

func groupHunks(ops []rawOp, ctx int) []DiffHunk {
	// Mark changed op indices and group overlapping [idx-ctx, idx+ctx] windows.
	type span struct{ lo, hi int }
	var spans []span
	for i, op := range ops {
		if op.kind == DiffContext {
			continue
		}
		lo := max(0, i-ctx)
		hi := min(len(ops)-1, i+ctx)
		if len(spans) > 0 && lo <= spans[len(spans)-1].hi+1 {
			if hi > spans[len(spans)-1].hi {
				spans[len(spans)-1].hi = hi
			}
		} else {
			spans = append(spans, span{lo: lo, hi: hi})
		}
	}

	hunks := make([]DiffHunk, 0, len(spans))
	for _, sp := range spans {
		var h DiffHunk
		for _, op := range ops[sp.lo : sp.hi+1] {
			if op.kind != DiffAdded {
				if h.OldStart == 0 {
					h.OldStart = op.oldIdx
				}
				h.OldCount++
			}
			if op.kind != DiffRemoved {
				if h.NewStart == 0 {
					h.NewStart = op.newIdx
				}
				h.NewCount++
			}
			h.Lines = append(h.Lines, DiffLine{Kind: op.kind, Text: op.text})
		}
		if h.OldCount == 0 {
			h.OldStart = 0
		}
		if h.NewCount == 0 {
			h.NewStart = 0
		}
		hunks = append(hunks, h)
	}
	return hunks
}

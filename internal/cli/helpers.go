package cli

import (
	"bufio"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/zaki2993/skillparcel/internal/agents"
	"github.com/zaki2993/skillparcel/internal/history"
	"github.com/zaki2993/skillparcel/internal/skills"
	"github.com/zaki2993/skillparcel/internal/store"
)

func parseInterspersed(fs *flag.FlagSet, args []string) ([]string, error) {
	var pos []string
	for len(args) > 0 {
		if args[0] == "--" {
			pos = append(pos, args[1:]...)
			break
		}
		if !strings.HasPrefix(args[0], "-") || args[0] == "-" {
			pos = append(pos, args[0])
			args = args[1:]
			continue
		}
		if err := fs.Parse(args); err != nil {
			return nil, err
		}
		rem := fs.Args()
		consumed := len(args) - len(rem)
		if len(rem) > 0 && consumed > 0 && endedWithTerminator(fs, args[:consumed]) {
			pos = append(pos, rem...)
			break
		}
		args = rem
	}
	return pos, nil
}

func endedWithTerminator(fs *flag.FlagSet, parsed []string) bool {
	if len(parsed) == 0 || parsed[len(parsed)-1] != "--" {
		return false
	}
	for i := 0; i < len(parsed); i++ {
		s := parsed[i]
		if s == "--" {
			return true
		}
		if !strings.HasPrefix(s, "-") || s == "-" {
			return false
		}
		name := s[1:]
		if strings.HasPrefix(s, "--") {
			name = s[2:]
		}
		if strings.Contains(name, "=") {
			continue
		}
		f := fs.Lookup(name)
		if f == nil {
			return false
		}
		if bf, ok := f.Value.(interface{ IsBoolFlag() bool }); ok && bf.IsBoolFlag() {
			continue
		}
		i++ // skip flag value even when it is "--"
	}
	return false
}

func promptYesNo(in io.Reader, out io.Writer, prompt string, defaultYes bool) bool {
	fmt.Fprint(out, prompt)
	line, err := bufio.NewReader(in).ReadString('\n')
	if err != nil && line == "" {
		return false
	}
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "":
		return defaultYes
	case "y", "yes":
		return true
	default:
		return false
	}
}

func configuredAgents(all []agents.Agent, ids []string) []agents.Agent {
	var out []agents.Agent
	for _, a := range all {
		if slices.Contains(ids, a.Command) {
			out = append(out, a)
		}
	}
	return out
}

func uniqueAgentFolders(all []agents.Agent) []string {
	var folders []string
	seen := make(map[string]bool)
	for _, a := range all {
		for _, f := range a.Folders {
			if f == "" || seen[f] {
				continue
			}
			seen[f] = true
			folders = append(folders, f)
		}
	}
	return folders
}

func resolveManagedAgentPath(a agents.Agent, all []agents.Agent, rec store.SkillRecord) string {
	for _, folder := range a.Folders {
		candidate := filepath.Join(folder, rec.Name)
		if _, err := os.Lstat(candidate); err == nil {
			return candidate
		}
	}
	if res, ok := rec.Results[a.Command]; ok && res.Path != "" {
		if agents.Reads(a, filepath.Dir(res.Path)) {
			return res.Path
		}
	}
	return filepath.Join(agents.Destination(a, all), rec.Name)
}

func findApprovedLocalCopy(cacheDir string, all []agents.Agent, rec store.SkillRecord) *skills.Skill {
	if cacheDir != "" && rec.Hash != "" {
		cached := filepath.Join(cacheDir, rec.Hash, rec.Name)
		if s, err := skills.Read(cached); err == nil && s.Hash == rec.Hash {
			return s
		}
	}
	var candidates []string
	candidates = append(candidates, rec.Owned...)
	for _, a := range all {
		for _, folder := range a.Folders {
			candidates = append(candidates, filepath.Join(folder, rec.Name))
		}
	}
	seen := make(map[string]bool)
	for _, c := range candidates {
		if c == "" {
			continue
		}
		real := agents.ResolvePath(c)
		if seen[real] {
			continue
		}
		seen[real] = true
		if s, err := skills.Read(c); err == nil && s.Hash == rec.Hash {
			return s
		}
	}
	return nil
}

func cacheApprovedCopy(cacheDir string, s *skills.Skill) {
	if cacheDir == "" || s == nil || s.Hash == "" {
		return
	}
	cacheFolder := filepath.Join(cacheDir, s.Hash)
	if status, _ := skills.Check(s, cacheFolder); status == skills.New {
		_ = skills.Install(s, cacheFolder)
	}
}

func skillExistsFunc(name string) func(folder string) bool {
	return func(folder string) bool {
		_, err := os.Lstat(filepath.Join(folder, name))
		return err == nil
	}
}

func hasExistingOwnedCopy(rec store.SkillRecord) bool {
	for _, p := range rec.Owned {
		if p == "" {
			continue
		}
		if _, err := os.Lstat(p); err == nil {
			return true
		}
	}
	return false
}

func collectReloadHints(list []agents.Agent) string {
	var seen []string
	for _, a := range list {
		hint := strings.TrimSpace(a.Reload)
		if hint == "" || slices.Contains(seen, hint) {
			continue
		}
		seen = append(seen, hint)
	}
	return strings.Join(seen, " ")
}

func shortSHA(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

func pluralize(n int, singular, plural string) string {
	if n == 1 {
		return singular
	}
	return plural
}

func isInside(child, parent string) bool {
	rel, err := filepath.Rel(parent, child)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

func sanitizeLine(s string) string {
	s = strings.NewReplacer("\r\n", " ", "\r", " ", "\n", " ", "\t", " ").Replace(s)
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		if s[i] == 0x1b {
			i = skipCLIEscape(s, i)
			continue
		}
		r, size := utf8.DecodeRuneInString(s[i:])
		i += size
		if r == utf8.RuneError && size == 1 {
			continue
		}
		if unicode.IsControl(r) || skills.IsHiddenUnicode(r) {
			continue
		}
		b.WriteRune(r)
	}
	return strings.Join(strings.Fields(b.String()), " ")
}

func skipCLIEscape(s string, start int) int {
	n := len(s)
	if start+1 >= n {
		return n
	}
	switch s[start+1] {
	case '[':
		for j := start + 2; j < n; j++ {
			b := s[j]
			if b >= 0x40 && b <= 0x7e {
				return j + 1
			}
			if b < 0x20 || b > 0x3f {
				return start + 2
			}
		}
		return start + 2
	case ']', 'P', '^', '_', 'X':
		for j := start + 2; j < n; j++ {
			if s[j] == 0x07 {
				return j + 1
			}
			if s[j] == 0x1b && j+1 < n && s[j+1] == '\\' {
				return j + 2
			}
		}
		return start + 2
	default:
		if s[start+1] >= 0x20 && s[start+1] <= 0x7e {
			return start + 2
		}
		return start + 1
	}
}

func joinAgentNames(list []agents.Agent) string {
	names := make([]string, len(list))
	for i, a := range list {
		names[i] = a.Name
	}
	return strings.Join(names, ", ")
}

func mergeDepNames(a, b []string) []string {
	var out []string
	seen := make(map[string]bool, len(a)+len(b))
	for _, list := range [][]string{a, b} {
		for _, n := range list {
			n = strings.TrimSpace(n)
			if n == "" {
				continue
			}
			low := strings.ToLower(n)
			if seen[low] {
				continue
			}
			seen[low] = true
			out = append(out, n)
		}
	}
	slices.Sort(out)
	return out
}

// commitHistory saves the undo entry. The action stays successful if it fails.
func commitHistory(stderr io.Writer, tx *history.Txn, before, after store.State) {
	if err := tx.Commit(before, after); err != nil {
		fmt.Fprintf(stderr, "skillparcel: undo is not available for this change: %s\n", sanitizeLine(err.Error()))
	}
}

package skills

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

// Severity ranks a static audit finding.
type Severity string

const (
	SeverityInfo   Severity = "Info"
	SeverityMedium Severity = "Medium"
	SeverityHigh   Severity = "High"
)

// Finding is one inventory entry or static safety warning from Audit.
type Finding struct {
	Path     string   // Relative slash path inside the skill folder.
	Line     int      // 1-based line number; 0 for whole-file inventory entries.
	Severity Severity // SeverityInfo, SeverityMedium, or SeverityHigh.
	Rule     string   // Stable rule id (script, binary, hidden-unicode, pipe-to-shell, code-eval, secret-network).
	Message  string   // Plain human-readable description.
}

// IsRisk reports whether f is a Medium or High static safety finding.
func (f Finding) IsRisk() bool {
	return f.Severity == SeverityHigh || f.Severity == SeverityMedium
}

// HasHighRisk reports whether any finding has High severity.
func HasHighRisk(findings []Finding) bool {
	return slices.ContainsFunc(findings, func(f Finding) bool {
		return f.Severity == SeverityHigh
	})
}

// HasRisk reports whether any finding has Medium or High severity.
func HasRisk(findings []Finding) bool {
	return slices.ContainsFunc(findings, func(f Finding) bool {
		return f.IsRisk()
	})
}

// RiskFindings returns only Medium and High severity findings.
func RiskFindings(findings []Finding) []Finding {
	var out []Finding
	for _, f := range findings {
		if f.IsRisk() {
			out = append(out, f)
		}
	}
	return out
}

// ScriptPaths returns the sorted relative paths of all script files in s.
func ScriptPaths(s *Skill) []string {
	if s == nil {
		return nil
	}
	var out []string
	for _, f := range s.Files {
		if f.Script() {
			out = append(out, f.Path)
		}
	}
	slices.Sort(out)
	return out
}

// BinaryPaths returns the sorted relative paths of all binary or non-UTF-8 files in s.
func BinaryPaths(s *Skill) []string {
	if s == nil {
		return nil
	}
	var out []string
	for _, f := range s.Files {
		if !f.Dir && IsBinary(f.Data) {
			out = append(out, f.Path)
		}
	}
	slices.Sort(out)
	return out
}

// IsBinary reports whether data contains a NUL byte or invalid UTF-8.
func IsBinary(data []byte) bool {
	if len(data) == 0 {
		return false
	}
	if bytes.IndexByte(data, 0) >= 0 {
		return true
	}
	return !utf8.Valid(data)
}

const maxFindingsPerRulePerFile = 10

var (
	pipeToShellRe = regexp.MustCompile(`(?i)\b(?:curl|wget)\b[^\n]*\|\s*(?:sudo\s+(?:-\S+\s+)*)?(?:env\s+)?(?:\S+/)?(?:sh|bash|zsh|dash|ksh|python3?|perl|ruby|node)\b`)
	b64PipeRe     = regexp.MustCompile(`(?i)\bbase64\s+(?:-[a-z]*d|--decode)\b[^\n]*\|\s*(?:sudo\s+(?:-\S+\s+)*)?(?:env\s+)?(?:\S+/)?(?:sh|bash|zsh|dash|ksh|python3?|perl|ruby|node)\b`)
	evalExecRe    = regexp.MustCompile(`\b(?:eval|exec)\s*\(`)
	subprocShell  = regexp.MustCompile(`\bsubprocess\.(?:run|Popen|call|check_output|check_call)\s*\([^\n]*\bshell\s*=\s*True\b`)
	shellEvalRe   = regexp.MustCompile(`(?:^|[;&|]\s*|\s)eval\s+["'$]`)

	credPathPatterns = []struct {
		label string
		re    *regexp.Regexp
	}{
		{"~/.ssh", regexp.MustCompile(`(?:~|\$HOME|\$\{HOME\})/\.ssh(?:\b|/)`)},
		{"~/.aws", regexp.MustCompile(`(?:~|\$HOME|\$\{HOME\})/\.aws(?:\b|/)`)},
		{"~/.gnupg", regexp.MustCompile(`(?:~|\$HOME|\$\{HOME\})/\.gnupg(?:\b|/)`)},
		{"/etc/shadow", regexp.MustCompile(`/etc/shadow\b`)},
		{".env", regexp.MustCompile(`(?:^|[\s"'` + "`" + `=/(:@])\.env(?:\.[A-Za-z0-9_.-]+)?\b`)},
	}

	outboundNetPatterns = []struct {
		label string
		re    *regexp.Regexp
	}{
		{"curl", regexp.MustCompile(`\bcurl\b`)},
		{"wget", regexp.MustCompile(`\bwget\b`)},
		{"nc", regexp.MustCompile(`\bnc\s+(?:-|[A-Za-z0-9])`)},
		{"fetch", regexp.MustCompile(`\bfetch\s*\(`)},
		{"requests.post", regexp.MustCompile(`\brequests\.(?:post|put)\s*\(`)},
		{"httpx.post", regexp.MustCompile(`\bhttpx\.(?:post|put)\s*\(`)},
		{"http.Post", regexp.MustCompile(`\bhttp\.Post\s*\(`)},
		{"urlopen", regexp.MustCompile(`\burllib\.request\.urlopen\s*\(`)},
	}
)

var safeEnvSuffixes = []string{".example", ".sample", ".template", ".dist", ".test", ".spec"}

// Audit runs offline static inventory and safety checks on s without executing
// any files.
func Audit(s *Skill) []Finding {
	if s == nil {
		return nil
	}
	return AuditFiles(s.Files)
}

// AuditFiles runs AuditFile on every non-directory entry in files.
func AuditFiles(files []File) []Finding {
	var out []Finding
	for _, f := range files {
		if f.Dir {
			continue
		}
		out = append(out, AuditFile(f.Path, f.Exec, f.Data)...)
	}
	return out
}

// AuditFile inspects a single file's path, execute bit, and bytes offline.
func AuditFile(relPath string, exec bool, data []byte) []Finding {
	var out []Finding
	isScript := exec || strings.HasPrefix(relPath, "scripts/")
	if isScript {
		msg := "bundled script (never executed)"
		if exec && !strings.HasPrefix(relPath, "scripts/") {
			msg = "executable file (never executed)"
		}
		out = append(out, Finding{
			Path:     relPath,
			Severity: SeverityInfo,
			Rule:     "script",
			Message:  msg,
		})
	}
	if IsBinary(data) {
		out = append(out, Finding{
			Path:     relPath,
			Severity: SeverityInfo,
			Rule:     "binary",
			Message:  fmt.Sprintf("binary or non-UTF-8 file (%d bytes)", len(data)),
		})
		return out
	}

	// Ignore a legitimate UTF-8 BOM at byte 0.
	offset := 0
	if bytes.HasPrefix(data, []byte{0xEF, 0xBB, 0xBF}) {
		offset = 3
	}
	text := string(data[offset:])
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")

	netTool := findOutboundNetTool(text)
	ruleCounts := make(map[string]int)
	add := func(f Finding) {
		if ruleCounts[f.Rule] >= maxFindingsPerRulePerFile {
			return
		}
		ruleCounts[f.Rule]++
		out = append(out, f)
	}

	for i, line := range lines {
		lineNum := i + 1

		if codepoints := findHiddenUnicode(line); len(codepoints) > 0 {
			add(Finding{
				Path:     relPath,
				Line:     lineNum,
				Severity: SeverityHigh,
				Rule:     "hidden-unicode",
				Message:  formatHiddenUnicodeMsg(codepoints),
			})
		}

		switch {
		case pipeToShellRe.MatchString(line):
			add(Finding{
				Path:     relPath,
				Line:     lineNum,
				Severity: SeverityHigh,
				Rule:     "pipe-to-shell",
				Message:  "downloads and pipes content straight to an interpreter",
			})
		case b64PipeRe.MatchString(line):
			add(Finding{
				Path:     relPath,
				Line:     lineNum,
				Severity: SeverityHigh,
				Rule:     "pipe-to-shell",
				Message:  "decodes base64 and pipes content straight to an interpreter",
			})
		}

		if hasCodeEvalSink(line, isScript) {
			sev := SeverityMedium
			if isScript {
				sev = SeverityHigh
			}
			msg := "dynamic code execution sink (eval/exec)"
			if subprocShell.MatchString(line) {
				msg = "subprocess call with shell=True"
			}
			add(Finding{
				Path:     relPath,
				Line:     lineNum,
				Severity: sev,
				Rule:     "code-eval",
				Message:  msg,
			})
		}

		if netTool != "" {
			if cred := findCredPath(line); cred != "" {
				add(Finding{
					Path:     relPath,
					Line:     lineNum,
					Severity: SeverityHigh,
					Rule:     "secret-network",
					Message:  fmt.Sprintf("references %s in a file with outbound network call (%s)", cred, netTool),
				})
			}
		}
	}
	return out
}

// IsHiddenUnicode reports whether r is a zero-width, bidi control, invisible
// format, mid-file BOM, or Unicode tag-block character.
func IsHiddenUnicode(r rune) bool {
	switch {
	case r == 0x00AD, r == 0x034F, r == 0x061C, r == 0x180E:
		return true
	case r >= 0x200B && r <= 0x200F:
		return true
	case r >= 0x202A && r <= 0x202E:
		return true
	case r >= 0x2060 && r <= 0x2064:
		return true
	case r >= 0x2066 && r <= 0x2069:
		return true
	case r == 0xFEFF:
		return true
	case r >= 0xE0000 && r <= 0xE007F:
		return true
	default:
		return false
	}
}

func findHiddenUnicode(line string) []rune {
	var seen []rune
	for _, r := range line {
		if !IsHiddenUnicode(r) {
			continue
		}
		if !slices.Contains(seen, r) {
			seen = append(seen, r)
		}
		if len(seen) >= 4 {
			break
		}
	}
	return seen
}

func formatHiddenUnicodeMsg(runes []rune) string {
	labels := make([]string, len(runes))
	for i, r := range runes {
		labels[i] = fmt.Sprintf("U+%04X", r)
	}
	kind := "hidden Unicode"
	r0 := runes[0]
	switch {
	case r0 == 0x061C || (r0 >= 0x202A && r0 <= 0x202E) || (r0 >= 0x2066 && r0 <= 0x2069):
		kind = "hidden bidi control"
	case r0 >= 0xE0000 && r0 <= 0xE007F:
		kind = "hidden Unicode tag character"
	case r0 == 0x00AD || r0 == 0x034F || r0 == 0x180E || (r0 >= 0x200B && r0 <= 0x200F) || (r0 >= 0x2060 && r0 <= 0x2064):
		kind = "hidden zero-width character"
	case r0 == 0xFEFF:
		kind = "mid-file byte-order mark"
	}
	return kind + " (" + strings.Join(labels, ", ") + ")"
}

func hasCodeEvalSink(line string, isScript bool) bool {
	if subprocShell.MatchString(line) {
		return true
	}
	for _, loc := range evalExecRe.FindAllStringIndex(line, -1) {
		start, end := loc[0], loc[1]
		token := line[start:end]
		if start > 0 && line[start-1] == '$' {
			continue
		}
		// Skip method calls like regex.exec(...), but still flag child_process.exec(...)
		// and any *.eval(...) call such as window.eval(...).
		if strings.HasPrefix(token, "exec") && start > 0 && line[start-1] == '.' {
			prefix := line[:start-1]
			if !strings.HasSuffix(prefix, "child_process") {
				continue
			}
		}
		return true
	}
	if isScript && shellEvalRe.MatchString(line) {
		return true
	}
	return false
}

func findOutboundNetTool(text string) string {
	for _, p := range outboundNetPatterns {
		if p.label != "fetch" {
			if p.re.MatchString(text) {
				return p.label
			}
			continue
		}
		for _, loc := range p.re.FindAllStringIndex(text, -1) {
			start := loc[0]
			if start > 0 && text[start-1] == '.' {
				prefix := text[:start-1]
				if !strings.HasSuffix(prefix, "window") && !strings.HasSuffix(prefix, "globalThis") {
					continue
				}
			}
			return p.label
		}
	}
	return ""
}

func findCredPath(line string) string {
	for _, p := range credPathPatterns {
		if p.label != ".env" {
			if p.re.MatchString(line) {
				return p.label
			}
			continue
		}
		for _, loc := range p.re.FindAllStringIndex(line, -1) {
			match := strings.ToLower(strings.TrimSpace(line[loc[0]:loc[1]]))
			// Ignore documentation references like .env.example or .env.template.
			safe := false
			for _, suf := range safeEnvSuffixes {
				if strings.HasSuffix(match, suf) {
					safe = true
					break
				}
			}
			if !safe {
				return ".env"
			}
		}
	}
	return ""
}

// MaxViewFileBytes caps the bytes loaded per file in ReadForView.
const MaxViewFileBytes = 256 << 10

// MaxViewFiles caps the number of file entries returned by ReadForView.
const MaxViewFiles = 200

// ViewEntry is one file inside a skill folder loaded safely for read-only viewing.
type ViewEntry struct {
	Path     string
	Exec     bool
	Size     int64
	TooLarge bool
	Symlink  bool
	Data     []byte
}

// ReadForView reads the files inside dir for read-only display without
// requiring valid SKILL.md frontmatter. It rejects a symlinked root, opens
// files through os.OpenRoot to block symlink-swap traversal, verifies each
// opened descriptor is a regular file, and caps per-file reads at
// MaxViewFileBytes. It also reports whether MaxViewFiles truncated the list.
func ReadForView(dir string) ([]ViewEntry, bool, error) {
	abs, err := filepath.Abs(dir)
	if err != nil {
		return nil, false, err
	}
	linfo, err := os.Lstat(abs)
	if err != nil {
		return nil, false, err
	}
	if linfo.Mode()&fs.ModeSymlink != 0 {
		return nil, false, errors.New("refused to view a symbolic link")
	}
	if !linfo.IsDir() {
		return nil, false, fmt.Errorf("%s is not a folder", abs)
	}
	realRoot, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return nil, false, err
	}
	root, err := os.OpenRoot(realRoot)
	if err != nil {
		return nil, false, err
	}
	defer root.Close()

	var entries []ViewEntry
	truncated := false
	err = filepath.WalkDir(realRoot, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if p == realRoot {
			return nil
		}
		if d.IsDir() && d.Type()&fs.ModeSymlink == 0 {
			return nil
		}
		if len(entries) >= MaxViewFiles {
			truncated = true
			return filepath.SkipAll
		}
		rel, err := filepath.Rel(realRoot, p)
		if err != nil {
			return nil
		}
		slashRel := filepath.ToSlash(rel)
		if d.Type()&fs.ModeSymlink != 0 {
			entries = append(entries, ViewEntry{Path: slashRel, Symlink: true})
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		f, err := root.Open(rel)
		if err != nil {
			// If replaced by a symlink or removed during walk, skip safely.
			if info, lerr := root.Lstat(rel); lerr == nil && info.Mode()&fs.ModeSymlink != 0 {
				entries = append(entries, ViewEntry{Path: slashRel, Symlink: true})
			}
			return nil
		}
		info, serr := f.Stat()
		if serr != nil || !info.Mode().IsRegular() {
			f.Close()
			return nil
		}
		size := info.Size()
		execBit := info.Mode()&0o111 != 0
		if size > MaxViewFileBytes {
			f.Close()
			entries = append(entries, ViewEntry{Path: slashRel, Exec: execBit, Size: size, TooLarge: true})
			return nil
		}
		data, rerr := io.ReadAll(io.LimitReader(f, MaxViewFileBytes+1))
		f.Close()
		if rerr != nil {
			return nil
		}
		if len(data) > MaxViewFileBytes {
			entries = append(entries, ViewEntry{Path: slashRel, Exec: execBit, Size: int64(len(data)), TooLarge: true})
			return nil
		}
		entries = append(entries, ViewEntry{Path: slashRel, Exec: execBit, Size: size, Data: data})
		return nil
	})
	if err != nil {
		return nil, false, err
	}
	return entries, truncated, nil
}

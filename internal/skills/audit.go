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
	"unicode"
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
	curlWgetRe    = regexp.MustCompile(`(?i)\b(?:curl|wget)\b`)
	b64DecodeRe   = regexp.MustCompile(`(?i)\bbase64\s+(?:-[a-z]*d[a-z]*|--decode)\b`)
	evalExecRe    = regexp.MustCompile(`\b(?:eval|exec|execSync|execFile)\s*\(`)
	subprocCallRe = regexp.MustCompile(`\bsubprocess\.(?:run|Popen|call|check_output|check_call)\s*\(`)
	shellTrueRe   = regexp.MustCompile(`\bshell\s*=\s*True\b`)
	shellEvalRe   = regexp.MustCompile(`(?:^|[;&|]\s*|\s)eval\s+["'$]`)
	envAssignRe   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*=`)
	childProcRe   = regexp.MustCompile(`\bchild_process\b`)
	versionedPyRe = regexp.MustCompile(`^python[23]?(?:\.\d+)*$`)

	sudoValueFlags = map[string]bool{
		"-u": true, "-g": true, "-h": true, "-p": true, "-r": true, "-t": true, "-C": true, "-D": true, "-R": true, "-T": true, "-U": true,
		"--user": true, "--group": true, "--host": true, "--prompt": true, "--role": true, "--type": true, "--close-from": true, "--chdir": true, "--chroot": true, "--other-user": true,
	}

	envValueFlags = map[string]bool{
		"-u": true, "-C": true, "-S": true,
		"--unset": true, "--chdir": true, "--split-string": true,
	}

	interpreterNames = map[string]bool{
		"sh": true, "bash": true, "zsh": true, "dash": true, "ksh": true,
		"python": true, "python3": true, "perl": true, "ruby": true, "node": true, "nodejs": true,
	}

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
	if codepoints := findHiddenUnicode(relPath); len(codepoints) > 0 {
		out = append(out, Finding{
			Path:     relPath,
			Line:     0,
			Severity: SeverityHigh,
			Rule:     "hidden-unicode",
			Message:  "filename contains " + formatHiddenUnicodeMsg(codepoints),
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

		if msg, ok := matchesPipeToInterpreter(line); ok {
			add(Finding{
				Path:     relPath,
				Line:     lineNum,
				Severity: SeverityHigh,
				Rule:     "pipe-to-shell",
				Message:  msg,
			})
		}

		if hasCodeEvalSink(line, isScript) {
			sev := SeverityMedium
			if isScript {
				sev = SeverityHigh
			}
			add(Finding{
				Path:     relPath,
				Line:     lineNum,
				Severity: sev,
				Rule:     "code-eval",
				Message:  "dynamic code execution sink (eval/exec)",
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

	for _, lineNum := range findSubprocessShellTrueLines(strings.ReplaceAll(text, "\r\n", "\n")) {
		sev := SeverityMedium
		if isScript {
			sev = SeverityHigh
		}
		add(Finding{
			Path:     relPath,
			Line:     lineNum,
			Severity: sev,
			Rule:     "code-eval",
			Message:  "subprocess call with shell=True",
		})
	}
	return out
}

// IsHiddenUnicode reports whether r is a zero-width, bidi control, Unicode
// format control (Cf), invisible joiner, variation selector, mid-file BOM,
// or tag-block character.
func IsHiddenUnicode(r rune) bool {
	if unicode.Is(unicode.Cf, r) {
		return true
	}
	if (r >= 0xFE00 && r <= 0xFE0F) || (r >= 0xE0100 && r <= 0xE01EF) {
		return true
	}
	switch r {
	case 0x034F, 0x180E, 0xE0000:
		return true
	}
	return false
}

func findHiddenUnicode(line string) []rune {
	var seen []rune
	runes := []rune(line)
	for i, r := range runes {
		if !IsHiddenUnicode(r) || partOfEmoji(runes, i) {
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

// partOfEmoji reports whether the hidden rune at i only changes how the
// visible characters around it look.
func partOfEmoji(runes []rune, i int) bool {
	if i == 0 {
		return false
	}
	prev := runes[i-1]
	switch runes[i] {
	case 0xFE0E, 0xFE0F:
		if strings.ContainsRune("0123456789#*‼⁉〰〽ℹ", prev) {
			return true
		}
		return prev > unicode.MaxASCII && unicode.IsSymbol(prev)
	case 0x200D:
		// The emoji before the joiner can have a selector or a skin tone.
		if (prev == 0xFE0F || isSkinTone(prev)) && i > 1 {
			prev = runes[i-2]
		}
		return isEmoji(prev) && i+1 < len(runes) && isEmoji(runes[i+1])
	}
	return false
}

func isSkinTone(r rune) bool { return r >= 0x1F3FB && r <= 0x1F3FF }

func isEmoji(r rune) bool { return r >= 0x2000 && unicode.IsSymbol(r) }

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

func matchesPipeToInterpreter(line string) (string, bool) {
	if !strings.ContainsRune(line, '|') {
		return "", false
	}
	hasCurl := curlWgetRe.MatchString(line)
	hasB64 := b64DecodeRe.MatchString(line)
	if !hasCurl && !hasB64 {
		return "", false
	}
	// Replace logical OR (||) before splitting so "curl ... || sh" is not treated
	// as a pipe. Normalize |& to | so bash combined stdout+stderr pipes split cleanly.
	normalized := strings.ReplaceAll(line, "||", " ; ")
	normalized = strings.ReplaceAll(normalized, "|&", "|")
	stages := strings.Split(normalized, "|")
	if len(stages) < 2 {
		return "", false
	}
	sourceIdx := -1
	msg := ""
	for i, stage := range stages {
		if sourceIdx == -1 {
			switch {
			case curlWgetRe.MatchString(stage):
				sourceIdx = i
				msg = "downloads and pipes content straight to an interpreter"
			case b64DecodeRe.MatchString(stage):
				sourceIdx = i
				msg = "decodes base64 and pipes content straight to an interpreter"
			}
			continue
		}
		if stageRunsInterpreter(stage) {
			return msg, true
		}
	}
	return "", false
}

func stageRunsInterpreter(stage string) bool {
	fields := strings.Fields(stage)
	i := 0
	for i < len(fields) {
		tok := cleanCommandToken(fields[i])
		base := strings.ToLower(baseCommandName(tok))
		switch base {
		case "sudo":
			i++
			for i < len(fields) && strings.HasPrefix(fields[i], "-") {
				flag := fields[i]
				i++
				if sudoValueFlags[flag] && i < len(fields) {
					i++
				}
			}
		case "env":
			i++
			for i < len(fields) {
				tok := fields[i]
				if strings.HasPrefix(tok, "-") {
					i++
					if envValueFlags[tok] && i < len(fields) {
						i++
					}
					continue
				}
				if envAssignRe.MatchString(tok) {
					i++
					continue
				}
				break
			}
		case "command":
			i++
			for i < len(fields) && strings.HasPrefix(fields[i], "-") {
				i++
			}
		case "timeout":
			i++
			for i < len(fields) && strings.HasPrefix(fields[i], "-") {
				i++
			}
			if i < len(fields) {
				i++ // duration operand
			}
		case "busybox":
			i++
		default:
			return isInterpreterName(base)
		}
	}
	return false
}

func cleanCommandToken(tok string) string {
	tok = strings.Trim(tok, "\"'`();&")
	if idx := strings.IndexAny(tok, "><;"); idx >= 0 {
		tok = tok[:idx]
	}
	return strings.Trim(tok, "\"'`();&")
}

func isInterpreterName(base string) bool {
	return interpreterNames[base] || versionedPyRe.MatchString(base)
}

func baseCommandName(tok string) string {
	if idx := strings.LastIndexByte(tok, '/'); idx >= 0 {
		return tok[idx+1:]
	}
	return tok
}

func findSubprocessShellTrueLines(text string) []int {
	var lines []int
	locs := subprocCallRe.FindAllStringIndex(text, -1)
	for _, loc := range locs {
		openIdx := loc[1] - 1
		endIdx := findMatchingParen(text, openIdx)
		if endIdx < 0 {
			endIdx = len(text)
		}
		args := stripCommentsAndStrings(text[openIdx+1 : endIdx])
		if shellTrueRe.MatchString(args) {
			lineNum := 1 + strings.Count(text[:loc[0]], "\n")
			lines = append(lines, lineNum)
		}
	}
	return lines
}

func findMatchingParen(s string, openIdx int) int {
	depth := 0
	var quote byte
	triple := false
	inComment := false
	for i := openIdx; i < len(s); i++ {
		c := s[i]
		if inComment {
			if c == '\n' {
				inComment = false
			}
			continue
		}
		if quote != 0 {
			if c == '\\' && i+1 < len(s) {
				i++
				continue
			}
			if triple {
				if c == quote && i+2 < len(s) && s[i+1] == quote && s[i+2] == quote {
					quote = 0
					triple = false
					i += 2
				}
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '#':
			inComment = true
		case '\'', '"':
			quote = c
			if i+2 < len(s) && s[i+1] == c && s[i+2] == c {
				triple = true
				i += 2
			}
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return i
			}
		}
	}
	return -1
}

func stripCommentsAndStrings(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	var quote byte
	triple := false
	inComment := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if inComment {
			if c == '\n' {
				inComment = false
				b.WriteByte(c)
			}
			continue
		}
		if quote != 0 {
			if c == '\\' && i+1 < len(s) {
				i++
				continue
			}
			if triple {
				if c == quote && i+2 < len(s) && s[i+1] == quote && s[i+2] == quote {
					quote = 0
					triple = false
					i += 2
				}
				continue
			}
			if c == quote {
				quote = 0
			}
			continue
		}
		switch c {
		case '#':
			inComment = true
		case '\'', '"':
			quote = c
			if i+2 < len(s) && s[i+1] == c && s[i+2] == c {
				triple = true
				i += 2
			}
		default:
			b.WriteByte(c)
		}
	}
	return b.String()
}

func hasCodeEvalSink(line string, isScript bool) bool {
	for _, loc := range evalExecRe.FindAllStringIndex(line, -1) {
		start, end := loc[0], loc[1]
		token := line[start:end]
		if start > 0 && line[start-1] == '$' {
			continue
		}
		// Skip method calls like regex.exec(...) or regex.exec (...), but still flag
		// child_process.exec(...) (including require('child_process').exec(...)),
		// execSync/execFile, and *.eval(...).
		if strings.TrimSpace(strings.TrimSuffix(token, "(")) == "exec" && start > 0 && line[start-1] == '.' {
			if !childProcRe.MatchString(line[:start]) {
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

func hasWordSuffix(prefix, word string) bool {
	if !strings.HasSuffix(prefix, word) {
		return false
	}
	if len(prefix) == len(word) {
		return true
	}
	prev := prefix[len(prefix)-len(word)-1]
	return !((prev >= 'a' && prev <= 'z') || (prev >= 'A' && prev <= 'Z') || (prev >= '0' && prev <= '9') || prev == '_')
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
				if !hasWordSuffix(prefix, "window") && !hasWordSuffix(prefix, "globalThis") &&
					!hasWordSuffix(prefix, "global") && !hasWordSuffix(prefix, "self") {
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
	var firstErr error
	truncated := false
	err = filepath.WalkDir(realRoot, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			if p == realRoot {
				return err
			}
			if firstErr == nil {
				firstErr = err
			}
			return nil
		}
		if p == realRoot {
			return nil
		}
		if d.IsDir() && d.Type()&fs.ModeSymlink == 0 {
			// The many files of a git folder would fill the list.
			if d.Name() == ".git" {
				return filepath.SkipDir
			}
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
			} else if firstErr == nil {
				firstErr = err
			}
			return nil
		}
		info, serr := f.Stat()
		if serr != nil || !info.Mode().IsRegular() {
			f.Close()
			if serr != nil && firstErr == nil {
				firstErr = serr
			}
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
			if firstErr == nil {
				firstErr = rerr
			}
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
	if len(entries) == 0 && firstErr != nil {
		return nil, false, firstErr
	}
	return entries, truncated, nil
}

package skills

import (
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"unicode"

	"github.com/zaki2993/skillparcel/internal/agents"
	"go.yaml.in/yaml/v4"
)

// MaxResolvedDeps caps transitive dependency traversal per install batch.
const MaxResolvedDeps = 20

// DepRef is one dependency declared in a SKILL.md file.
type DepRef struct {
	Name   string // Normalized skill name when valid, empty for external refs.
	Raw    string // Original frontmatter value, link target, or mentioned slug.
	Source string // "frontmatter", "frontmatter-alias", "link", "folder-link", or "mention".
}

// ResolvedDep is a dependency found inside the same repository or parent folder.
type ResolvedDep struct {
	Name       string
	Dir        string   // Real directory path on disk.
	RelPath    string   // Slash path relative to root ("." or "skills/foo").
	RequiredBy []string // Skill names that require this dependency.
}

// MissingDep is a declared dependency that could not be resolved locally.
type MissingDep struct {
	Name       string
	Raw        string
	Source     string
	RequiredBy string
}

// DepGraph holds resolved local dependencies and unresolved references.
type DepGraph struct {
	Resolved []ResolvedDep
	Missing  []MissingDep
	// DepsBySkill maps each visited skill's lowercase name to its resolved + declared dependency names.
	DepsBySkill map[string][]string
	Capped      bool
}

// DepStatus describes whether a required skill is present on disk.
type DepStatus struct {
	Name    string
	Present bool
	Path    string // First matching copy on disk, if present.
}

var (
	markdownLinkPattern = regexp.MustCompile(`!?\[[^\]]*\]\(([^)]+)\)`)
	urlPattern          = regexp.MustCompile(`https?://[^\s<>()]+`)
	htmlAttrURLPattern  = regexp.MustCompile(`(?i)\b(?:href|src)\s*=\s*(?:"[^"]*"|'[^']*')`)
)

// ParseDeps extracts optional dependency references from SKILL.md YAML
// frontmatter ("depends") and relative markdown links to SKILL.md files.
// Invalid frontmatter shapes and code blocks are ignored without errors.
func ParseDeps(data []byte) []DepRef {
	yamlBlock, body := splitFrontmatterAndBody(data)
	var refs []DepRef
	seen := make(map[string]bool)
	add := func(ref DepRef) {
		key := ref.Source + "\x00" + strings.ToLower(ref.Name) + "\x00" + ref.Raw
		if seen[key] {
			return
		}
		seen[key] = true
		refs = append(refs, ref)
	}

	if yamlBlock != "" {
		for _, ref := range parseFrontmatterDepends(yamlBlock) {
			add(ref)
		}
	}
	if body != "" {
		for _, ref := range parseBodySkillLinks(body) {
			add(ref)
		}
	}
	return refs
}

// DeclaredDepNames returns sorted, deduplicated normalized dependency names
// declared in data, excluding selfName and links that escape more than one
// parent directory (such as ../../etc/SKILL.md).
func DeclaredDepNames(selfName string, data []byte) []string {
	var names []string
	seen := make(map[string]bool)
	for _, ref := range ParseDeps(data) {
		if ref.Source == "frontmatter-alias" || ref.Source == "folder-link" {
			continue
		}
		if ref.Name == "" || strings.EqualFold(ref.Name, selfName) {
			continue
		}
		if ref.Source == "link" {
			cleaned := path.Clean(ref.Raw)
			if cleaned == ".." || strings.HasPrefix(cleaned, "../../") {
				continue
			}
		}
		low := strings.ToLower(ref.Name)
		if seen[low] {
			continue
		}
		seen[low] = true
		names = append(names, ref.Name)
	}
	slices.Sort(names)
	return names
}

// ReadSkillMDDeps reads dir/SKILL.md with a regular-file check and 256 KiB cap
// and returns its DeclaredDepNames.
func ReadSkillMDDeps(dir, selfName string) []string {
	raw := ReadFileLimited(filepath.Join(dir, "SKILL.md"), 256<<10)
	if len(raw) == 0 {
		return nil
	}
	return DeclaredDepNames(selfName, raw)
}

func splitFrontmatterAndBody(data []byte) (yamlBlock, body string) {
	text := strings.ReplaceAll(string(data), "\r\n", "\n")
	lines := strings.Split(text, "\n")
	if len(lines) == 0 || strings.TrimRight(lines[0], " \t") != "---" {
		return "", text
	}
	for i := 1; i < len(lines); i++ {
		if strings.TrimRight(lines[i], " \t") == "---" {
			return strings.Join(lines[1:i], "\n"), strings.Join(lines[i+1:], "\n")
		}
	}
	return "", ""
}

// MergeDepNames returns sorted, deduplicated dependency names across a and b.
func MergeDepNames(a, b []string) []string {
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

// AliasDepNames returns normalized candidate names from frontmatter aliases
// (requires / dependencies). Callers should keep only names that match a real
// sibling skill so package lists like [git, node] never become false deps.
func AliasDepNames(selfName string, data []byte) []string {
	yamlBlock, _ := splitFrontmatterAndBody(data)
	if yamlBlock == "" {
		return nil
	}
	var names []string
	seen := make(map[string]bool)
	for _, ref := range parseFrontmatterDepends(yamlBlock) {
		if ref.Source != "frontmatter-alias" || ref.Name == "" || strings.EqualFold(ref.Name, selfName) {
			continue
		}
		low := strings.ToLower(ref.Name)
		if seen[low] {
			continue
		}
		seen[low] = true
		names = append(names, ref.Name)
	}
	slices.Sort(names)
	return names
}

// ResolveSkillDeps returns sorted, deduplicated dependency names for selfName
// from raw SKILL.md bytes and a known list of real sibling skill names.
// It combines explicit depends:/SKILL.md links, frontmatter aliases
// (requires/dependencies) matching a sibling, relative folder links
// (../<sibling>) matching a sibling, and SiblingMentions.
func ResolveSkillDeps(selfName string, data []byte, siblings []string) []string {
	if len(data) == 0 {
		return nil
	}
	sibByLow := make(map[string]string, len(siblings))
	for _, s := range siblings {
		low := strings.ToLower(strings.TrimSpace(s))
		if low != "" && !strings.EqualFold(low, selfName) {
			if _, exists := sibByLow[low]; !exists {
				sibByLow[low] = s
			}
		}
	}
	out := DeclaredDepNames(selfName, data)
	var extra []string
	for _, ref := range ParseDeps(data) {
		if ref.Source != "frontmatter-alias" && ref.Source != "folder-link" {
			continue
		}
		if ref.Name == "" || strings.EqualFold(ref.Name, selfName) {
			continue
		}
		if canon, ok := sibByLow[strings.ToLower(ref.Name)]; ok {
			extra = append(extra, canon)
		}
	}
	extra = append(extra, SiblingMentions(selfName, data, siblings)...)
	return MergeDepNames(out, extra)
}

// SiblingMentions finds sibling skill names from siblings that appear in
// SKILL.md's body outside fenced code blocks, URLs, and link targets.
// To avoid false positives with common English words (like "plan" or "test"),
// a sibling matches only when:
//   - it is a backticked hyphenated slug or /command (including with arguments,
//     e.g. `babysit-pr`, `/council`, or `/babysit-pr 123`),
//   - it appears as a slash command on word/emphasis boundaries (e.g. /council
//     or **/council**), or
//   - it is a hyphenated slug appearing on strict slug boundaries in prose.
//
// Results are sorted, deduplicated, and exclude selfName.
func SiblingMentions(selfName string, data []byte, siblings []string) []string {
	if len(siblings) == 0 || len(data) == 0 {
		return nil
	}
	_, body := splitFrontmatterAndBody(data)
	if body == "" {
		return nil
	}
	stripped := stripFencedCode(body)
	if stripped == "" {
		return nil
	}

	sibByLow := make(map[string]string, len(siblings))
	var hyphenated []string
	var singleWord []string
	for _, s := range siblings {
		s = strings.TrimSpace(s)
		if s == "" || strings.EqualFold(s, selfName) || len(s) > 64 || !namePattern.MatchString(strings.ToLower(s)) {
			continue
		}
		low := strings.ToLower(s)
		if _, exists := sibByLow[low]; exists {
			continue
		}
		sibByLow[low] = s
		if strings.ContainsRune(low, '-') {
			hyphenated = append(hyphenated, low)
		} else {
			singleWord = append(singleWord, low)
		}
	}
	if len(sibByLow) == 0 {
		return nil
	}

	found := make(map[string]string)
	record := func(low string) {
		if orig, ok := sibByLow[low]; ok {
			found[low] = orig
		}
	}

	// Pass 1: inline backtick tokens. Require a hyphen or leading '/' to avoid
	// matching plain words like `plan`, `test`, or `docs`. Support arguments
	// after the command token (e.g. `/babysit-pr 123` or `babysit-pr <url>`).
	for _, span := range extractInlineCodeSpans(stripped) {
		trimmed := strings.TrimSpace(span)
		if trimmed == "" {
			continue
		}
		fields := strings.Fields(trimmed)
		if len(fields) == 0 {
			continue
		}
		first := strings.TrimRight(fields[0], ",:;")
		hasSlash := strings.HasPrefix(first, "/")
		tok := strings.ToLower(strings.TrimPrefix(first, "/"))
		if tok == "" {
			continue
		}
		if hasSlash || strings.ContainsRune(tok, '-') {
			// Skip bare paths like foo/bar or filenames like full-send.md.
			if strings.ContainsRune(tok, '/') || strings.ContainsRune(tok, '.') {
				continue
			}
			record(tok)
		}
	}

	// Pass 2: prose outside inline code spans, URLs, markdown link targets, and HTML URL attrs.
	noCode := stripInlineCodeLines(stripped)
	noCode = htmlAttrURLPattern.ReplaceAllString(noCode, " ")
	noCode = stripMarkdownLinkTargets(noCode)
	noCode = urlPattern.ReplaceAllString(noCode, " ")
	// Lowercase ONCE and reuse across all siblings (avoids O(siblings * body) allocations).
	lower := strings.ToLower(noCode)

	for _, low := range hyphenated {
		if hasSlashCommandMention(lower, low) || hasHyphenatedSlugMention(lower, low) {
			record(low)
		}
	}
	for _, low := range singleWord {
		if hasSlashCommandMention(lower, low) {
			record(low)
		}
	}

	if len(found) == 0 {
		return nil
	}
	out := make([]string, 0, len(found))
	for _, name := range found {
		out = append(out, name)
	}
	slices.Sort(out)
	return out
}

func extractInlineCodeSpans(text string) []string {
	var spans []string
	for _, line := range strings.Split(text, "\n") {
		for i := 0; i < len(line); {
			if line[i] != '`' {
				i++
				continue
			}
			j := i
			for j < len(line) && line[j] == '`' {
				j++
			}
			tickLen := j - i
			closeStart := -1
			closeEnd := -1
			for k := j; k+tickLen <= len(line); k++ {
				if line[k] == '`' {
					end := k
					for end < len(line) && line[end] == '`' {
						end++
					}
					if end-k == tickLen {
						closeStart = k
						closeEnd = end
						break
					}
					k = end - 1
				}
			}
			if closeStart >= 0 {
				spans = append(spans, line[j:closeStart])
				i = closeEnd
				continue
			}
			i = j
		}
	}
	return spans
}

func stripMarkdownLinkTargets(text string) string {
	var b strings.Builder
	b.Grow(len(text))
	for i := 0; i < len(text); {
		if text[i] == ']' && i+1 < len(text) && text[i+1] == '(' {
			b.WriteString("] ")
			depth := 1
			j := i + 2
			for j < len(text) && depth > 0 {
				if text[j] == '\n' {
					break
				}
				switch text[j] {
				case '(':
					depth++
				case ')':
					depth--
				}
				j++
			}
			if depth == 0 {
				i = j
				continue
			}
			// Unclosed '(' — skip just "](" so remaining text stays intact.
			i += 2
			continue
		}
		b.WriteByte(text[i])
		i++
	}
	return b.String()
}

func stripInlineCodeLines(text string) string {
	lines := strings.Split(text, "\n")
	for i, line := range lines {
		lines[i] = stripInlineCode(line)
	}
	return strings.Join(lines, "\n")
}

func hasSlashCommandMention(lower, slug string) bool {
	needle := "/" + slug
	offset := 0
	for {
		idx := strings.Index(lower[offset:], needle)
		if idx < 0 {
			return false
		}
		start := offset + idx
		end := start + len(needle)
		leftOK := start == 0 || isSlashPrefixBoundary(lower[start-1])
		rightOK := end == len(lower) || isSlugEndBoundary(lower[end], lower, end)
		if leftOK && rightOK {
			return true
		}
		offset = start + 1
	}
}

func hasHyphenatedSlugMention(lower, slug string) bool {
	offset := 0
	for {
		idx := strings.Index(lower[offset:], slug)
		if idx < 0 {
			return false
		}
		start := offset + idx
		end := start + len(slug)
		leftOK := start == 0 || isSlugStartBoundary(lower[start-1])
		rightOK := end == len(lower) || isSlugEndBoundary(lower[end], lower, end)
		if leftOK && rightOK {
			return true
		}
		offset = start + 1
	}
}

func isSlashPrefixBoundary(b byte) bool {
	switch b {
	case ' ', '\t', '\n', '\r', '(', '[', '{', '\'', '"', '<', '*', '_', ':':
		return true
	}
	return false
}

func isSlugStartBoundary(b byte) bool {
	switch b {
	case '-', '_', '/', '.', '=', '#', '?', '&', '%':
		return false
	}
	if (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9') {
		return false
	}
	return true
}

func isSlugEndBoundary(b byte, s string, pos int) bool {
	if (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9') || b == '-' || b == '_' || b == '/' {
		return false
	}
	// Avoid matching filenames like full-stop.md or my-skill.go.
	if b == '.' && pos+1 < len(s) {
		next := s[pos+1]
		if (next >= 'a' && next <= 'z') || (next >= '0' && next <= '9') {
			return false
		}
	}
	return true
}

func parseFrontmatterDepends(yamlBlock string) []DepRef {
	var raw struct {
		Depends      any `yaml:"depends"`
		Requires     any `yaml:"requires"`
		Dependencies any `yaml:"dependencies"`
	}
	if err := yaml.Unmarshal([]byte(yamlBlock), &raw); err != nil {
		return nil
	}

	var out []DepRef
	collect := func(field any, source string) {
		var values []string
		switch v := field.(type) {
		case string:
			values = []string{v}
		case []any:
			for _, item := range v {
				if s, ok := item.(string); ok {
					values = append(values, s)
				}
			}
		default:
			return
		}
		for _, s := range values {
			trimmed := strings.TrimSpace(s)
			if trimmed == "" || len(trimmed) > 256 || hasControlChars(trimmed) {
				continue
			}
			if len(trimmed) <= 64 && namePattern.MatchString(trimmed) {
				out = append(out, DepRef{
					Name:   trimmed,
					Raw:    trimmed,
					Source: source,
				})
				continue
			}
			// Keep repo/URL-like entries on explicit depends as unresolved external refs.
			if source == "frontmatter" && (strings.Contains(trimmed, "/") || strings.Contains(trimmed, "://")) {
				out = append(out, DepRef{
					Raw:    trimmed,
					Source: source,
				})
			}
		}
	}
	collect(raw.Depends, "frontmatter")
	collect(raw.Requires, "frontmatter-alias")
	collect(raw.Dependencies, "frontmatter-alias")
	return out
}

func parseBodySkillLinks(body string) []DepRef {
	stripped := stripFencedCode(body)
	var out []DepRef
	for _, line := range strings.Split(stripped, "\n") {
		cleanLine := stripInlineCode(line)
		matches := markdownLinkPattern.FindAllStringSubmatch(cleanLine, -1)
		for _, m := range matches {
			if len(m) < 2 {
				continue
			}
			// Ignore image syntax ![alt](path).
			if strings.HasPrefix(m[0], "!") {
				continue
			}
			target := cleanMarkdownLinkTarget(m[1])
			if target == "" || hasControlChars(target) || strings.ContainsRune(target, '\\') {
				continue
			}
			if strings.HasPrefix(target, "/") || strings.Contains(target, ":") {
				continue
			}
			cleaned := path.Clean(target)
			if cleaned == "." || cleaned == ".." || cleaned == "SKILL.md" {
				continue
			}
			var name string
			source := "link"
			switch {
			case path.Base(cleaned) == "SKILL.md":
				dirBase := path.Base(path.Dir(cleaned))
				if dirBase != "" && dirBase != "." && dirBase != ".." && len(dirBase) <= 64 && namePattern.MatchString(dirBase) {
					name = dirBase
				}
			case strings.HasPrefix(cleaned, "../"):
				// Support relative sibling folder links like ../babysit-pr or ../babysit-pr/.
				// Tag as folder-link so non-skill folders (e.g. ../docs) never become fake deps.
				rest := strings.TrimPrefix(cleaned, "../")
				if strings.ContainsRune(rest, '/') || strings.ContainsRune(rest, '.') {
					continue
				}
				if len(rest) <= 64 && namePattern.MatchString(rest) {
					name = rest
					source = "folder-link"
				} else {
					continue
				}
			default:
				continue
			}
			out = append(out, DepRef{
				Name:   name,
				Raw:    target,
				Source: source,
			})
		}
	}
	return out
}

func stripFencedCode(body string) string {
	lines := strings.Split(body, "\n")
	var out []string
	var fence byte
	fenceLen := 0
	for _, line := range lines {
		trimmed := strings.TrimLeft(line, " \t")
		if fence == 0 {
			if ch, n := leadingFence(trimmed); n >= 3 {
				fence = ch
				fenceLen = n
				continue
			}
			out = append(out, line)
		} else {
			if ch, n := leadingFence(trimmed); ch == fence && n >= fenceLen && strings.TrimSpace(trimmed[n:]) == "" {
				fence = 0
				fenceLen = 0
			}
		}
	}
	return strings.Join(out, "\n")
}

func leadingFence(s string) (byte, int) {
	if len(s) == 0 || (s[0] != '`' && s[0] != '~') {
		return 0, 0
	}
	ch := s[0]
	n := 0
	for n < len(s) && s[n] == ch {
		n++
	}
	return ch, n
}

func stripInlineCode(line string) string {
	var b strings.Builder
	b.Grow(len(line))
	for i := 0; i < len(line); {
		if line[i] != '`' {
			b.WriteByte(line[i])
			i++
			continue
		}
		j := i
		for j < len(line) && line[j] == '`' {
			j++
		}
		tickLen := j - i
		closeIdx := -1
		for k := j; k+tickLen <= len(line); k++ {
			if line[k] == '`' {
				end := k
				for end < len(line) && line[end] == '`' {
					end++
				}
				if end-k == tickLen {
					closeIdx = end
					break
				}
				k = end - 1
			}
		}
		if closeIdx >= 0 {
			i = closeIdx
			continue
		}
		b.WriteString(line[i:j])
		i = j
	}
	return b.String()
}

func cleanMarkdownLinkTarget(raw string) string {
	s := strings.TrimSpace(raw)
	if strings.HasPrefix(s, "<") {
		if end := strings.IndexByte(s, '>'); end > 1 {
			s = strings.TrimSpace(s[1:end])
		} else {
			return ""
		}
	} else {
		// Drop optional markdown link title: path "title".
		if idx := strings.IndexAny(s, " \t"); idx >= 0 {
			s = s[:idx]
		}
	}
	if idx := strings.IndexAny(s, "#?"); idx >= 0 {
		s = s[:idx]
	}
	return strings.TrimSpace(s)
}

func hasControlChars(s string) bool {
	for _, r := range s {
		if unicode.IsControl(r) {
			return true
		}
	}
	return false
}

type depCandidate struct {
	realDir  string
	relDir   string
	fmName   string
	baseName string
}

func (c depCandidate) displayName() string {
	if c.fmName != "" {
		return c.fmName
	}
	return c.baseName
}

// ResolveRepoDeps walks repoRoot (skipping symlinks and ignored paths) and
// resolves transitive dependencies starting from seedDirs. It never follows
// symlinks or leaves repoRoot.
func ResolveRepoDeps(repoRoot string, seedDirs []string, ignore func(slashFile string) bool) DepGraph {
	realRoot, err := filepath.EvalSymlinks(repoRoot)
	if err != nil {
		return DepGraph{}
	}
	var cands []depCandidate
	_ = filepath.WalkDir(repoRoot, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		if d.IsDir() || d.Name() != "SKILL.md" {
			return nil
		}
		relFile, err := filepath.Rel(repoRoot, p)
		if err != nil {
			return nil
		}
		slashFile := filepath.ToSlash(relFile)
		if ignore != nil && ignore(slashFile) {
			return nil
		}
		dir := filepath.Dir(p)
		realDir, err := filepath.EvalSymlinks(dir)
		if err != nil || !isInsideDir(realDir, realRoot) {
			return nil
		}
		relDir := path.Dir(slashFile)
		if relDir == "" {
			relDir = "."
		}
		fmName := readSkillNameLimited(p)
		baseName := path.Base(relDir)
		if relDir == "." {
			baseName = ""
		}
		cands = append(cands, depCandidate{
			realDir:  realDir,
			relDir:   relDir,
			fmName:   fmName,
			baseName: baseName,
		})
		return nil
	})
	return resolveFromCandidates(realRoot, seedDirs, cands)
}

// ResolveLocalSiblingDeps resolves transitive dependencies among immediate
// sibling folders of skillDir inside parentDir. It refuses to scan "/" or home.
func ResolveLocalSiblingDeps(skillDir, parentDir, home string) DepGraph {
	if parentDir == "" {
		return DepGraph{}
	}
	cleanParent := filepath.Clean(parentDir)
	if cleanParent == filepath.Dir(cleanParent) {
		return DepGraph{}
	}
	if home != "" && cleanParent == filepath.Clean(home) {
		return DepGraph{}
	}
	realParent, err := filepath.EvalSymlinks(cleanParent)
	if err != nil {
		return DepGraph{}
	}
	if realParent == filepath.Dir(realParent) {
		return DepGraph{}
	}
	if home != "" {
		if realHome, herr := filepath.EvalSymlinks(home); herr == nil && realParent == realHome {
			return DepGraph{}
		}
	}

	entries, err := os.ReadDir(realParent)
	if err != nil {
		return DepGraph{}
	}
	var cands []depCandidate
	for _, entry := range entries {
		if entry.Type()&fs.ModeSymlink != 0 || !entry.IsDir() {
			continue
		}
		dir := filepath.Join(realParent, entry.Name())
		skillMD := filepath.Join(dir, "SKILL.md")
		info, err := os.Lstat(skillMD)
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		realDir, err := filepath.EvalSymlinks(dir)
		if err != nil || !isInsideDir(realDir, realParent) {
			continue
		}
		cands = append(cands, depCandidate{
			realDir:  realDir,
			relDir:   entry.Name(),
			fmName:   readSkillNameLimited(skillMD),
			baseName: entry.Name(),
		})
	}
	return resolveFromCandidates(realParent, []string{skillDir}, cands)
}

func resolveFromCandidates(realRoot string, seedDirs []string, cands []depCandidate) DepGraph {
	graph := DepGraph{
		DepsBySkill: make(map[string][]string, len(seedDirs)),
	}
	if len(seedDirs) == 0 {
		return graph
	}

	byReal := make(map[string]depCandidate, len(cands))
	siblingNames := make([]string, 0, len(cands)*2)
	seenSib := make(map[string]bool, len(cands)*2)
	addSib := func(s string) {
		low := strings.ToLower(strings.TrimSpace(s))
		if low == "" || seenSib[low] {
			return
		}
		seenSib[low] = true
		siblingNames = append(siblingNames, s)
	}
	for _, c := range cands {
		byReal[c.realDir] = c
		addSib(c.fmName)
		addSib(c.baseName)
	}

	type queueItem struct {
		name    string
		realDir string
		relDir  string
		isSeed  bool
	}

	seedSet := make(map[string]bool, len(seedDirs))
	seedNames := make(map[string]bool, len(seedDirs))
	var queue []queueItem
	for _, d := range seedDirs {
		realDir, err := filepath.EvalSymlinks(d)
		if err != nil || !isInsideDir(realDir, realRoot) {
			continue
		}
		if seedSet[realDir] {
			continue
		}
		seedSet[realDir] = true
		c, ok := byReal[realDir]
		if !ok {
			rel, rerr := filepath.Rel(realRoot, realDir)
			if rerr != nil {
				continue
			}
			relDir := filepath.ToSlash(rel)
			if relDir == "" {
				relDir = "."
			}
			base := path.Base(relDir)
			if relDir == "." {
				base = ""
			}
			c = depCandidate{
				realDir:  realDir,
				relDir:   relDir,
				fmName:   readSkillNameLimited(filepath.Join(realDir, "SKILL.md")),
				baseName: base,
			}
			byReal[realDir] = c
		}
		name := c.displayName()
		if name == "" {
			continue
		}
		seedNames[strings.ToLower(name)] = true
		queue = append(queue, queueItem{name: name, realDir: realDir, relDir: c.relDir, isSeed: true})
	}
	if len(queue) == 0 {
		// No seed is inside realRoot (such as a symlinked source), so nothing was
		// resolved. A nil DepsBySkill tells callers to keep the declared names.
		return DepGraph{}
	}

	resolvedIdx := make(map[string]int)
	seenMissing := make(map[string]bool)
	visited := make(map[string]bool)
	addMissing := func(m MissingDep) {
		key := strings.ToLower(m.Name) + "\x00" + m.Raw + "\x00" + strings.ToLower(m.RequiredBy)
		if seenMissing[key] {
			return
		}
		seenMissing[key] = true
		graph.Missing = append(graph.Missing, m)
	}
	addSkillDep := func(ownerName, depName string) {
		if depName == "" || strings.EqualFold(ownerName, depName) {
			return
		}
		lowOwner := strings.ToLower(ownerName)
		if !slices.ContainsFunc(graph.DepsBySkill[lowOwner], func(s string) bool {
			return strings.EqualFold(s, depName)
		}) {
			graph.DepsBySkill[lowOwner] = append(graph.DepsBySkill[lowOwner], depName)
		}
	}

	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		if visited[cur.realDir] {
			continue
		}
		visited[cur.realDir] = true

		raw := ReadFileLimited(filepath.Join(cur.realDir, "SKILL.md"), 256<<10)
		if len(raw) == 0 {
			continue
		}
		refs := ParseDeps(raw)
		seenRefName := make(map[string]bool, len(refs))
		for _, ref := range refs {
			if ref.Name != "" {
				seenRefName[strings.ToLower(ref.Name)] = true
			}
		}
		for _, mName := range SiblingMentions(cur.name, raw, siblingNames) {
			low := strings.ToLower(mName)
			if seenRefName[low] {
				continue
			}
			seenRefName[low] = true
			refs = append(refs, DepRef{
				Name:   mName,
				Raw:    mName,
				Source: "mention",
			})
		}
		for _, ref := range refs {
			if ref.Name != "" && strings.EqualFold(ref.Name, cur.name) {
				continue
			}

			var target depCandidate
			found := false
			escaped := false
			if ref.Source == "link" || ref.Source == "folder-link" {
				target, found, escaped = resolveLinkCandidate(realRoot, cur.realDir, ref.Raw, byReal)
				if !found && !escaped && ref.Name != "" && ref.Source == "link" {
					target, found = matchDepCandidate(cands, ref.Name)
				}
			} else if ref.Name != "" {
				target, found = matchDepCandidate(cands, ref.Name)
			}

			if !found {
				// Only explicit depends: and SKILL.md links create missing-dep entries.
				// Mentions, folder-links (../docs), and frontmatter aliases (requires: [git])
				// resolve only when they match a real sibling skill.
				if ref.Source == "mention" || ref.Source == "folder-link" || ref.Source == "frontmatter-alias" {
					continue
				}
				addMissing(MissingDep{
					Name:       ref.Name,
					Raw:        ref.Raw,
					Source:     ref.Source,
					RequiredBy: cur.name,
				})
				if ref.Name != "" && !escaped {
					addSkillDep(cur.name, ref.Name)
				}
				continue
			}

			targetName := target.displayName()
			if targetName == "" || target.realDir == cur.realDir || strings.EqualFold(targetName, cur.name) {
				continue
			}
			addSkillDep(cur.name, targetName)
			if seedSet[target.realDir] || seedNames[strings.ToLower(targetName)] {
				continue
			}

			if idx, exists := resolvedIdx[target.realDir]; exists {
				if !slices.ContainsFunc(graph.Resolved[idx].RequiredBy, func(s string) bool {
					return strings.EqualFold(s, cur.name)
				}) {
					graph.Resolved[idx].RequiredBy = append(graph.Resolved[idx].RequiredBy, cur.name)
				}
				continue
			}

			if len(graph.Resolved) >= MaxResolvedDeps {
				graph.Capped = true
				continue
			}
			resolvedIdx[target.realDir] = len(graph.Resolved)
			graph.Resolved = append(graph.Resolved, ResolvedDep{
				Name:       targetName,
				Dir:        target.realDir,
				RelPath:    target.relDir,
				RequiredBy: []string{cur.name},
			})
			queue = append(queue, queueItem{
				name:    targetName,
				realDir: target.realDir,
				relDir:  target.relDir,
			})
		}
	}

	for k := range graph.DepsBySkill {
		slices.Sort(graph.DepsBySkill[k])
	}
	return graph
}

func resolveLinkCandidate(realRoot, curDir, rawLink string, byReal map[string]depCandidate) (cand depCandidate, found bool, escaped bool) {
	cleaned := path.Clean(rawLink)
	if cleaned == "." || cleaned == ".." {
		return depCandidate{}, false, false
	}
	var relDir string
	if path.Base(cleaned) == "SKILL.md" {
		relDir = path.Dir(cleaned)
	} else if strings.HasPrefix(cleaned, "../") {
		rest := strings.TrimPrefix(cleaned, "../")
		if strings.ContainsRune(rest, '/') || strings.ContainsRune(rest, '.') {
			return depCandidate{}, false, false
		}
		relDir = cleaned
	} else {
		return depCandidate{}, false, false
	}
	candDir := filepath.Clean(filepath.Join(curDir, filepath.FromSlash(relDir)))
	if !isInsideDir(candDir, realRoot) {
		return depCandidate{}, false, true
	}
	// Reject symlinks anywhere on the final skill directory or SKILL.md.
	if info, err := os.Lstat(candDir); err != nil || info.Mode()&fs.ModeSymlink != 0 || !info.IsDir() {
		return depCandidate{}, false, false
	}
	skillMD := filepath.Join(candDir, "SKILL.md")
	if info, err := os.Lstat(skillMD); err != nil || !info.Mode().IsRegular() {
		return depCandidate{}, false, false
	}
	resolvedDir, err := filepath.EvalSymlinks(candDir)
	if err != nil {
		return depCandidate{}, false, false
	}
	if !isInsideDir(resolvedDir, realRoot) {
		return depCandidate{}, false, true
	}
	if c, ok := byReal[resolvedDir]; ok {
		return c, true, false
	}
	return depCandidate{}, false, false
}

func matchDepCandidate(cands []depCandidate, want string) (depCandidate, bool) {
	for _, c := range cands {
		if c.fmName != "" && c.fmName == want {
			return c, true
		}
	}
	for _, c := range cands {
		if c.fmName != "" && strings.EqualFold(c.fmName, want) {
			return c, true
		}
	}
	for _, c := range cands {
		if c.baseName != "" && c.baseName == want {
			return c, true
		}
	}
	for _, c := range cands {
		if c.baseName != "" && strings.EqualFold(c.baseName, want) {
			return c, true
		}
	}
	return depCandidate{}, false
}

func readSkillNameLimited(skillMD string) string {
	raw := ReadFileLimited(skillMD, 64<<10)
	if len(raw) == 0 {
		return ""
	}
	name, _ := ParseFrontmatter(raw)
	name = strings.TrimSpace(name)
	if len(name) > 64 || !namePattern.MatchString(name) {
		return ""
	}
	return name
}

// ReadFileLimited reads up to limit bytes from p only if p is a regular file
// (never following symlinks or reading special files such as FIFOs).
func ReadFileLimited(p string, limit int64) []byte {
	info, err := os.Lstat(p)
	if err != nil || !info.Mode().IsRegular() {
		return nil
	}
	f, err := os.Open(p)
	if err != nil {
		return nil
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, limit))
	if err != nil {
		return nil
	}
	return data
}

func isInsideDir(child, parent string) bool {
	rel, err := filepath.Rel(parent, child)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

// PresentSkillPaths indexes installed skills (lowercased name -> first path)
// across active agents. Valid symlinks to real skill folders count as present.
func PresentSkillPaths(activeAgents []agents.Agent, found []Found) map[string]string {
	out := make(map[string]string)
	for _, a := range activeAgents {
		for _, f := range found {
			if f.Skill == nil {
				continue
			}
			if !agents.Reads(a, filepath.Dir(f.Path)) {
				continue
			}
			low := strings.ToLower(f.Skill.Name)
			if _, exists := out[low]; !exists {
				out[low] = f.Path
			}
		}
		for _, folder := range a.Folders {
			if folder == "" {
				continue
			}
			entries, err := os.ReadDir(folder)
			if err != nil {
				continue
			}
			for _, e := range entries {
				if e.Type()&fs.ModeSymlink == 0 {
					continue
				}
				linkPath := filepath.Join(folder, e.Name())
				resolved, err := filepath.EvalSymlinks(linkPath)
				if err != nil {
					continue
				}
				name := Name(resolved)
				if name == "" {
					continue
				}
				low := strings.ToLower(name)
				if _, exists := out[low]; !exists {
					out[low] = linkPath
				}
			}
		}
	}
	return out
}

// CheckDeps returns a sorted DepStatus slice for deps against presentPaths.
func CheckDeps(selfName string, deps []string, presentPaths map[string]string) []DepStatus {
	if len(deps) == 0 {
		return nil
	}
	var out []DepStatus
	seen := make(map[string]bool, len(deps))
	for _, d := range deps {
		d = strings.TrimSpace(d)
		if d == "" || strings.EqualFold(d, selfName) {
			continue
		}
		low := strings.ToLower(d)
		if seen[low] {
			continue
		}
		seen[low] = true
		p, ok := presentPaths[low]
		out = append(out, DepStatus{
			Name:    d,
			Present: ok,
			Path:    p,
		})
	}
	slices.SortFunc(out, func(a, b DepStatus) int {
		return strings.Compare(strings.ToLower(a.Name), strings.ToLower(b.Name))
	})
	return out
}

// Dependents returns sorted skill names (excluding target) whose dependency
// list contains target (case-insensitive).
func Dependents(target string, skillDeps map[string][]string) []string {
	var out []string
	for name, deps := range skillDeps {
		if strings.EqualFold(name, target) {
			continue
		}
		if slices.ContainsFunc(deps, func(d string) bool {
			return strings.EqualFold(d, target)
		}) {
			out = append(out, name)
		}
	}
	slices.SortFunc(out, func(a, b string) int {
		return strings.Compare(strings.ToLower(a), strings.ToLower(b))
	})
	return out
}

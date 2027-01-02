// Package catalog loads the embedded skill catalog and provides category
// classification, filtering, and sorting.
package catalog

import (
	"bytes"
	"compress/gzip"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"path"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

//go:embed catalog.json.gz
var embedded []byte

const (
	maxCatalogBytes = 32 << 20
	maxDescRunes    = 600
)

var skillNamePattern = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)

// IgnoredSkillPath reports whether a SKILL.md repository path should be
// excluded from the catalog and live lookup results. Standard agent skill
// dot-folders are allowed; other dot-folders, test/fixture ancestors, and
// template-skill folders are ignored.
func IgnoredSkillPath(filePath string) bool {
	dir := path.Dir(filePath)
	if dir == "." {
		return false
	}
	parts := strings.Split(dir, "/")
	for _, seg := range parts {
		if strings.HasPrefix(seg, ".") && !isAllowedDotFolder(seg) {
			return true
		}
	}
	for _, parent := range parts[:len(parts)-1] {
		switch strings.ToLower(parent) {
		case "test", "tests", "testdata", "fixtures", "__tests__":
			return true
		}
	}
	return strings.EqualFold(parts[len(parts)-1], "template-skill")
}

func isAllowedDotFolder(seg string) bool {
	switch strings.ToLower(seg) {
	case ".claude", ".agents", ".agent", ".cursor", ".codex", ".opencode", ".gemini", ".pi":
		return true
	}
	return false
}

// ValidSkillName reports whether name matches the Agent Skills naming rule
// (lowercase alphanumeric words separated by single hyphens, max 64 chars).
func ValidSkillName(name string) bool {
	return len(name) <= 64 && skillNamePattern.MatchString(name)
}

// Categories is the fixed, ordered list of catalog categories.
var Categories = []string{
	"Frontend",
	"Backend",
	"Testing",
	"DevOps",
	"Design",
	"Security",
	"AI",
	"Docs",
	"General",
}

// Entry is one skill in the catalog.
type Entry struct {
	Name        string   `json:"name"`
	Repo        string   `json:"repo"`
	Path        string   `json:"path"`
	GitHubURL   string   `json:"github_url"`
	Description string   `json:"description"`
	Stars       int      `json:"stars"`
	Installs    int      `json:"installs"`
	License     string   `json:"license,omitempty"`
	Official    bool     `json:"official,omitempty"`
	Categories  []string `json:"categories"`
	Depends     []string `json:"depends,omitempty"`
	Copies      int      `json:"-"` // Other repositories with this skill. Filter sets it.
}

// Catalog is the serialized skill index.
type Catalog struct {
	GeneratedAt string  `json:"generated_at"`
	Entries     []Entry `json:"entries"`
}

// Load parses the embedded catalog.json.gz.
func Load() (Catalog, error) {
	return ParseGzip(embedded)
}

// ParseGzip decompresses and decodes a gzip-compressed catalog JSON payload.
func ParseGzip(data []byte) (Catalog, error) {
	gr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return Catalog{}, fmt.Errorf("cannot open catalog gzip: %w", err)
	}
	defer gr.Close()

	raw, err := io.ReadAll(io.LimitReader(gr, maxCatalogBytes+1))
	if err != nil {
		return Catalog{}, fmt.Errorf("cannot read catalog gzip: %w", err)
	}
	if len(raw) > maxCatalogBytes {
		return Catalog{}, fmt.Errorf("catalog exceeds %d MB limit", maxCatalogBytes>>20)
	}

	var c Catalog
	if err := json.Unmarshal(raw, &c); err != nil {
		return Catalog{}, fmt.Errorf("cannot decode catalog JSON: %w", err)
	}
	return c, nil
}

// EncodeGzip encodes c as gzip-compressed JSON.
func EncodeGzip(c Catalog) ([]byte, error) {
	raw, err := json.Marshal(c)
	if err != nil {
		return nil, fmt.Errorf("cannot encode catalog JSON: %w", err)
	}
	var buf bytes.Buffer
	gw, err := gzip.NewWriterLevel(&buf, gzip.BestCompression)
	if err != nil {
		return nil, err
	}
	if _, err := gw.Write(raw); err != nil {
		gw.Close()
		return nil, err
	}
	if err := gw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

type categoryRule struct {
	name    string
	pattern *regexp.Regexp
}

func compileTerms(terms ...string) *regexp.Regexp {
	escaped := make([]string, len(terms))
	for i, t := range terms {
		escaped[i] = regexp.QuoteMeta(t)
	}
	return regexp.MustCompile(`(?:^|[^a-z0-9])(?:` + strings.Join(escaped, "|") + `)(?:$|[^a-z0-9])`)
}

var categoryRules = []categoryRule{
	{
		name: "Frontend",
		pattern: compileTerms(
			"frontend", "react", "nextjs", "next.js", "vue", "nuxt", "svelte", "sveltekit",
			"angular", "astro", "remix", "tailwind", "tailwindcss", "css", "html", "dom",
			"vite", "webpack", "typescript", "javascript", "jsx", "tsx", "shadcn", "radix",
			"zustand", "redux", "tanstack", "pwa", "swiftui", "flutter", "react native",
			"react-native", "expo", "ios", "android", "mobile app", "mobile apps", "web app",
			"components", "browser",
		),
	},
	{
		name: "Backend",
		pattern: compileTerms(
			"backend", "api", "apis", "rest", "restful", "graphql", "grpc", "trpc",
			"database", "databases", "sql", "postgres", "postgresql", "mysql", "sqlite",
			"mongodb", "mongo", "redis", "supabase", "firebase", "prisma", "drizzle", "orm",
			"nodejs", "node.js", "express", "fastapi", "django", "flask", "rails", "spring",
			"golang", "rust", "elixir", "phoenix", "laravel", "dotnet", "serverless",
			"webhook", "webhooks", "oauth", "jwt", "migration", "migrations", "schema",
			"microservices", "queue", "kafka",
		),
	},
	{
		name: "Testing",
		pattern: compileTerms(
			"test", "tests", "testing", "tdd", "bdd", "e2e", "unit test", "unit tests",
			"integration test", "integration tests", "pytest", "jest", "vitest", "playwright",
			"cypress", "selenium", "qa", "benchmark", "benchmarking", "fuzz", "fuzzing",
			"coverage", "assertion", "assertions", "mock", "mocking", "debugging", "bugfix",
			"eval", "evals", "regression", "verification", "verify",
		),
	},
	{
		name: "DevOps",
		pattern: compileTerms(
			"devops", "docker", "kubernetes", "k8s", "helm", "terraform", "ansible",
			"ci", "cd", "ci/cd", "cicd", "github actions", "gitlab", "jenkins", "deploy",
			"deployment", "deployments", "vercel cli", "vercel deploy", "netlify", "cloudflare", "aws", "gcp",
			"azure", "cloud", "linux", "bash", "shell", "nginx", "prometheus", "grafana",
			"opentelemetry", "observability", "monitoring", "infra", "infrastructure",
			"container", "containers", "sre", "pipeline", "pipelines", "release",
		),
	},
	{
		name: "Design",
		pattern: compileTerms(
			"design", "ui", "ux", "ui/ux", "figma", "sketch", "wireframe", "prototype",
			"typography", "palette", "theme", "themes", "layout", "animation", "animations",
			"motion", "brand", "branding", "logo", "icons", "svg", "canvas", "video",
			"remotion", "hyperframes", "slides", "presentation", "deck", "accessibility",
			"a11y", "wcag", "visual", "graphic", "style", "styling",
		),
	},
	{
		name: "Security",
		pattern: compileTerms(
			"security", "auth", "authz", "authn", "cve", "vulnerability", "vulnerabilities",
			"owasp", "xss", "csrf", "sql injection", "pentest", "pentesting", "security audit",
			"code audit", "vulnerability audit", "secrets", "encryption", "crypto", "tls", "ssl", "security compliance", "regulatory compliance",
			"gdpr", "soc2", "firewall", "malware", "threat", "hardening", "sandbox",
			"rbac", "appsec", "devsecops",
		),
	},
	{
		name: "AI",
		pattern: compileTerms(
			"ai", "llm", "llms", "gpt", "openai", "gemini", "anthropic", "mcp", "rag",
			"prompt", "prompts", "prompting", "embedding", "embeddings", "vector",
			"langchain", "langgraph", "llama", "ollama", "ml", "machine learning",
			"deep learning", "inference", "fine-tune", "fine-tuning", "finetune",
			"huggingface", "neural", "transformer", "chatbot", "agentic", "subagent",
			"subagents", "evals",
		),
	},
	{
		name: "Docs",
		pattern: compileTerms(
			"doc", "docs", "documentation", "readme", "markdown", "mdx", "pdf", "docx",
			"pptx", "xlsx", "spreadsheet", "spreadsheets", "document", "documents",
			"writing", "writer", "technical writing", "changelog", "adr", "rfc",
			"specification", "wiki", "notion", "confluence", "openapi", "swagger",
			"jsdoc", "godoc", "tutorial", "guide", "manual", "summarize", "summary",
			"report", "reports", "seo", "copywriting", "blog",
		),
	},
}

// Classify maps skill metadata deterministically to one or more values from
// Categories. It classifies from name and description first so repository-level
// topics do not over-tag unrelated skills, falling back to repo and topics only
// when name and description match nothing. It returns []string{"General"} when
// no specific rule matches.
func Classify(name, description, repo string, topics []string) []string {
	if matched := matchCategories(name, description); len(matched) > 0 {
		return matched
	}
	fallback := make([]string, 0, len(topics)+1)
	fallback = append(fallback, repo)
	fallback = append(fallback, topics...)
	if matched := matchCategories(fallback...); len(matched) > 0 {
		return matched
	}
	return []string{"General"}
}

func matchCategories(parts ...string) []string {
	var b strings.Builder
	for i, part := range parts {
		if i > 0 {
			b.WriteByte(' ')
		}
		b.WriteString(part)
	}
	text := strings.ToLower(strings.ReplaceAll(b.String(), "_", " "))

	var matched []string
	for _, rule := range categoryRules {
		if rule.pattern.MatchString(text) {
			matched = append(matched, rule.name)
		}
	}
	return matched
}

// CleanDescription removes control and format characters, collapses whitespace
// to single spaces, and truncates cleanly at a word boundary to at most 600
// runes.
func CleanDescription(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		switch {
		case unicode.IsSpace(r):
			b.WriteByte(' ')
		case unicode.IsControl(r) || unicode.Is(unicode.Cf, r):
			// Strip control and bidi/format characters.
		default:
			b.WriteRune(r)
		}
	}
	clean := strings.Join(strings.Fields(b.String()), " ")
	if utf8.RuneCountInString(clean) <= maxDescRunes {
		return clean
	}

	runes := []rune(clean)
	cut := maxDescRunes - 1 // Leave room for ellipsis rune.
	// Walk back to a word boundary when possible without dropping too much text.
	if lastSpace := lastRuneSpace(runes[:cut+1]); lastSpace >= cut/2 {
		cut = lastSpace
	}
	trimmed := strings.TrimRightFunc(string(runes[:cut]), func(r rune) bool {
		return unicode.IsSpace(r) || r == ',' || r == ';' || r == ':' || r == '-'
	})
	if trimmed == "" {
		return string(runes[:maxDescRunes-1]) + "…"
	}
	return trimmed + "…"
}

func lastRuneSpace(runes []rune) int {
	for i := len(runes) - 1; i >= 0; i-- {
		if runes[i] == ' ' {
			return i
		}
	}
	return -1
}

func isValidCategory(cat string) bool {
	for _, c := range Categories {
		if c == cat {
			return true
		}
	}
	return false
}

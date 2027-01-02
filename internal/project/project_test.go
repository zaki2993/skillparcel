package project

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/zaki2993/skillparcel/internal/catalog"
)

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func techs(list []Tech) []string {
	var out []string
	for _, t := range list {
		out = append(out, t.Name)
	}
	slices.Sort(out)
	return out
}

func TestDetectSignals(t *testing.T) {
	tests := []struct {
		file, content, want string
	}{
		{"go.mod", "module x", "go"},
		{"package.json", `{"dependencies":{"react":"1","next":"1","vue":"1","nuxt":"1","svelte":"1","@angular/core":"1","expo":"1","react-native":"1","@prisma/client":"1","@supabase/supabase-js":"1"}}`,
			"angular expo next nuxt prisma react react-native supabase svelte vue"},
		{"package.json", `{"devDependencies":{"tailwindcss":"1","stripe":"1","@playwright/test":"1","convex":"1","@clerk/nextjs":"1","firebase":"1","three":"1","gsap":"1","remotion":"1","sanity":"1","ai":"1"}}`,
			"ai clerk convex firebase gsap playwright remotion sanity stripe tailwindcss three"},
		{"package.json", `{"dependencies":`, ""},
		{"components.json", "{}", "shadcn"},
		{"wrangler.toml", "", "cloudflare"},
		{"wrangler.jsonc", "", "cloudflare"},
		{"main.tf", "", "terraform"},
		{"Dockerfile", "", "docker"},
		{"pyproject.toml", "[project]\ndependencies = [\n  \"django>=5\",\n  \"fastapi[all]\",\n]\n", "django fastapi python"},
		{"requirements.txt", "Flask==3.0\ndjango-environ\n# rails\n", "flask python"},
		{"pyproject.toml", "dependencies = [\n  # \"django>=5\",\n]\n", "python"},
		{"Gemfile", "# gem \"rails\", '~> 8'\n", "ruby"},
		{"pubspec.yaml", "", "flutter"},
		{"Package.swift", "", "swift"},
		{"App.xcodeproj/project.pbxproj", "", "swift"},
		{"Cargo.toml", "", "rust"},
		{"build.gradle", "plugins { id 'java' }\n", ""},
		{"build.gradle", "plugins { id 'com.android.application' }\n", "android"},
		{"build.gradle.kts", "alias(libs.plugins.android.application)\nalias(libs.plugins.kotlin.android)\n", "android kotlin"},
		{"composer.json", `{"require":{"laravel/framework":"^11"}}`, "laravel php"},
		{"Gemfile", "gem 'rails', '~> 8'\n", "rails ruby"},
		{"Dockerfile", strings.Repeat("x", maxFileSize+1), ""},
	}
	for _, tt := range tests {
		home := t.TempDir()
		dir := filepath.Join(home, "p")
		write(t, filepath.Join(dir, tt.file), tt.content)
		if got := strings.Join(techs(Detect(dir, home)), " "); got != tt.want {
			t.Errorf("Detect(%s) = %q, want %q", tt.file, got, tt.want)
		}
	}
}

func TestDetectFolders(t *testing.T) {
	home := t.TempDir()
	write(t, filepath.Join(home, "go.mod"), "")
	write(t, filepath.Join(home, "repo", ".git", "HEAD"), "")
	write(t, filepath.Join(home, "repo", "Cargo.toml"), "")
	write(t, filepath.Join(home, "repo", "a", "b", "Dockerfile"), "")
	write(t, filepath.Join(home, "repo", "a", "components.json"), "")

	// The start folder and the git root, not the folders between them.
	if got := techs(Detect(filepath.Join(home, "repo", "a", "b"), home)); !slices.Equal(got, []string{"docker", "rust"}) {
		t.Errorf("Detect in repository = %v", got)
	}
	if got := Detect(home, home); got != nil {
		t.Errorf("Detect(home) = %v, want nothing", got)
	}
	// A repository in the home folder does not make the home folder a root.
	write(t, filepath.Join(home, ".git", "HEAD"), "")
	write(t, filepath.Join(home, "plain", "Gemfile"), "")
	if got := techs(Detect(filepath.Join(home, "plain"), home)); !slices.Equal(got, []string{"ruby"}) {
		t.Errorf("Detect below home = %v, want ruby only", got)
	}
}

func TestReason(t *testing.T) {
	home := t.TempDir()
	write(t, filepath.Join(home, "p", "package.json"), `{"dependencies":{"react":"1"}}`)
	got := Detect(filepath.Join(home, "p"), home)
	if len(got) != 1 || got[0].Reason() != "Suggested because package.json lists react." {
		t.Errorf("reason = %+v", got)
	}
}

func TestSuggestMatches(t *testing.T) {
	c := catalog.Catalog{Entries: []catalog.Entry{
		{Name: "go-to-market", Repo: "m/m", Description: "Go to market.", Stars: 900},
		{Name: "golang-tests", Repo: "g/g", Stars: 5},
		{Name: "lint", Repo: "o/golang-skills", Stars: 1},
		{Name: "api-design", Repo: "d/d", Description: "APIs in golang.", Stars: 800},
		{Name: "next-steps", Repo: "n/n", Stars: 700},
		{Name: "nextjs-app", Repo: "n/x", Stars: 2},
		{Name: "routing", Repo: "n/next.js", Stars: 3},
	}}
	names := func(tech string) string {
		var out []string
		for _, s := range Suggest([]Tech{{Name: tech}}, c) {
			out = append(out, s.Entry.Name)
		}
		return strings.Join(out, " ")
	}
	if got := names("go"); got != "golang-tests lint" {
		t.Errorf("go = %q", got)
	}
	if got := names("next"); got != "routing nextjs-app" {
		t.Errorf("next = %q", got)
	}
}

func TestSuggestMixesAndLimits(t *testing.T) {
	var c catalog.Catalog
	for _, tech := range []string{"rust", "docker"} {
		for i := range 20 {
			n := tech + "-" + string(rune('a'+i))
			c.Entries = append(c.Entries, catalog.Entry{Name: n, Repo: "o/" + n, Stars: 100 - i, Installs: 100})
		}
	}
	got := Suggest([]Tech{{Name: "rust"}, {Name: "docker"}}, c)
	if len(got) != maxSuggestions || got[0].Entry.Name != "rust-a" || got[1].Entry.Name != "docker-a" || got[2].Entry.Name != "rust-b" {
		t.Fatalf("len=%d first=%+v", len(got), got[:3])
	}
}

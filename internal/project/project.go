// Package project finds the technologies of a folder from its files, and the
// catalog skills for them. It works offline and sends nothing.
package project

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

const (
	maxLevels   = 6
	maxFileSize = 1 << 20
	maxEntries  = 4096
)

// Tech is one technology that a file of the folder shows.
type Tech struct {
	Name    string
	File    string // The file that shows it.
	Package string // The entry of File that names it, if one does.
}

// Reason says why skills for t are suggested.
func (t Tech) Reason() string {
	if t.Package != "" {
		return fmt.Sprintf("Suggested because %s lists %s.", t.File, t.Package)
	}
	return fmt.Sprintf("Suggested because %s is here.", t.File)
}

// Detect reads the known files in dir and in the root of its git repository.
// It never reads the home folder.
func Detect(dir, home string) []Tech {
	start, err := filepath.Abs(dir)
	if err != nil || dir == "" {
		return nil
	}
	start, home = real(start), real(home)
	if start == home {
		return nil
	}
	folders := []string{start}
	if root := gitRoot(start, home); root != start && root != "" {
		folders = append(folders, root)
	}

	var out []Tech
	seen := make(map[string]bool)
	add := func(name, file, pkg string) {
		if !seen[name] {
			seen[name] = true
			out = append(out, Tech{Name: name, File: file, Package: pkg})
		}
	}
	for _, folder := range folders {
		scan(folder, add)
	}
	return out
}

func real(path string) string {
	if r, err := filepath.EvalSymlinks(path); err == nil {
		return r
	}
	return path
}

func gitRoot(dir, home string) string {
	for range maxLevels + 1 {
		if dir == home {
			break
		}
		if _, err := os.Lstat(filepath.Join(dir, ".git")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return ""
}

// read returns the text of a regular file of at most 1 MB.
func read(path string) ([]byte, bool) {
	// Stat first: to open a named pipe would block.
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Size() > maxFileSize {
		return nil, false
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, false
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, maxFileSize))
	return data, err == nil
}

// packages maps an npm package to a technology. A name that ends with "/"
// stands for every package of that scope.
var packages = []struct{ pkg, tech string }{
	{"react", "react"}, {"next", "next"}, {"vue", "vue"}, {"nuxt", "nuxt"}, {"svelte", "svelte"},
	{"@angular/core", "angular"}, {"tailwindcss", "tailwindcss"}, {"expo", "expo"},
	{"react-native", "react-native"}, {"prisma", "prisma"}, {"@prisma/client", "prisma"},
	{"@supabase/", "supabase"}, {"supabase", "supabase"}, {"stripe", "stripe"}, {"@stripe/", "stripe"},
	{"playwright", "playwright"}, {"@playwright/test", "playwright"}, {"convex", "convex"},
	{"@clerk/", "clerk"}, {"firebase", "firebase"}, {"firebase-admin", "firebase"},
	{"three", "three"}, {"gsap", "gsap"}, {"remotion", "remotion"}, {"@remotion/", "remotion"},
	{"sanity", "sanity"}, {"@sanity/", "sanity"}, {"ai", "ai"}, {"@ai-sdk/", "ai"},
}

// presence maps a file that only has to exist to its technologies.
var presence = []struct {
	file  string
	techs []string
}{
	{"go.mod", []string{"go"}},
	{"components.json", []string{"shadcn"}},
	{"wrangler.toml", []string{"cloudflare"}},
	{"wrangler.jsonc", []string{"cloudflare"}},
	{"Dockerfile", []string{"docker"}},
	{"pubspec.yaml", []string{"flutter"}},
	{"Package.swift", []string{"swift"}},
	{"Cargo.toml", []string{"rust"}},
}

// listed are the files that show a language, and the packages to look for.
var listed = []struct {
	file, tech string
	packages   []string
}{
	{"pyproject.toml", "python", []string{"django", "fastapi", "flask"}},
	{"requirements.txt", "python", []string{"django", "fastapi", "flask"}},
	{"composer.json", "php", []string{"laravel"}},
	{"Gemfile", "ruby", []string{"rails"}},
}

func scan(folder string, add func(name, file, pkg string)) {
	scanPackageJSON(filepath.Join(folder, "package.json"), add)
	for _, p := range presence {
		if _, ok := read(filepath.Join(folder, p.file)); ok {
			for _, tech := range p.techs {
				add(tech, p.file, "")
			}
		}
	}
	for _, l := range listed {
		data, ok := read(filepath.Join(folder, l.file))
		if !ok {
			continue
		}
		add(l.tech, l.file, "")
		for _, pkg := range l.packages {
			if names(data, pkg) {
				add(pkg, l.file, pkg)
			}
		}
	}

	// Gradle is also for plain Java.
	for _, file := range []string{"build.gradle", "build.gradle.kts"} {
		data, _ := read(filepath.Join(folder, file))
		for _, tech := range []string{"android", "kotlin"} {
			if bytes.Contains(data, []byte(tech)) {
				add(tech, file, tech)
			}
		}
	}

	f, err := os.Open(folder)
	if err != nil {
		return
	}
	defer f.Close()
	entries, _ := f.ReadDir(maxEntries)
	slices.SortFunc(entries, func(a, b os.DirEntry) int { return strings.Compare(a.Name(), b.Name()) })
	for _, e := range entries {
		switch {
		case strings.HasSuffix(e.Name(), ".tf") && e.Type().IsRegular():
			add("terraform", e.Name(), "")
		case strings.HasSuffix(e.Name(), ".xcodeproj") && e.IsDir():
			add("swift", e.Name(), "")
		}
	}
}

// names reports whether a dependency file names pkg: at the start of a line,
// or as a quoted string. "laravel/framework" and "rails" count, comments and
// "django-environ" do not.
func names(data []byte, pkg string) bool {
	end := `\s*(?:$|[\[=<>~!;,"' ])`
	if pkg == "laravel" {
		end = `/framework["']`
	}
	return regexp.MustCompile(`(?im)(?:^\s*(?:gem\s+)?|^[^#\n]*["'])` + pkg + end).Match(data)
}

func scanPackageJSON(path string, add func(name, file, pkg string)) {
	data, ok := read(path)
	if !ok {
		return
	}
	var pj struct {
		Dependencies    map[string]any `json:"dependencies"`
		DevDependencies map[string]any `json:"devDependencies"`
	}
	if json.Unmarshal(data, &pj) != nil {
		return
	}
	var deps []string
	for _, m := range []map[string]any{pj.Dependencies, pj.DevDependencies} {
		for name := range m {
			deps = append(deps, name)
		}
	}
	slices.Sort(deps)
	for _, p := range packages {
		for _, dep := range deps {
			if dep == p.pkg || strings.HasSuffix(p.pkg, "/") && strings.HasPrefix(dep, p.pkg) {
				add(p.tech, "package.json", dep)
				break
			}
		}
	}
}

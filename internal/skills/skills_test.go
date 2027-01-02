package skills

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/zaki2993/skillparcel/internal/agents"
)

const validSKILL = "---\nname: demo\ndescription: A demo skill.\n---\n# Demo\n"

// writeSkill makes a skill folder under a new temporary folder. files maps
// relative paths to contents. It returns the skill folder.
func writeSkill(t *testing.T, name string, files map[string]string) string {
	t.Helper()
	dir := filepath.Join(t.TempDir(), name)
	for rel, data := range files {
		path := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

func TestReadValid(t *testing.T) {
	dir := writeSkill(t, "demo", map[string]string{
		"SKILL.md":          strings.ReplaceAll(validSKILL, "\n", "\r\n"),
		"scripts/run.sh":    "echo hi\n",
		"references/doc.md": "doc\n",
	})
	if err := os.Chmod(filepath.Join(dir, "scripts", "run.sh"), 0o755); err != nil {
		t.Fatal(err)
	}
	s, err := Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	if s.Name != "demo" || s.Description != "A demo skill." || s.Source != dir {
		t.Errorf("Read = %q, %q, %q", s.Name, s.Description, s.Source)
	}
	var paths []string
	for _, f := range s.Files {
		paths = append(paths, f.Path)
		if f.Path == "scripts/run.sh" && (!f.Exec || !f.Script()) {
			t.Errorf("scripts/run.sh: Exec = %v, Script = %v, want both true", f.Exec, f.Script())
		}
	}
	want := "SKILL.md references references/doc.md scripts scripts/run.sh"
	if got := strings.Join(paths, " "); got != want {
		t.Errorf("paths = %q, want %q", got, want)
	}

	again, err := Read(dir)
	if err != nil || again.Hash != s.Hash {
		t.Errorf("second Read hash = %q, %v, want %q", again.Hash, err, s.Hash)
	}
	if err := os.Chmod(filepath.Join(dir, "scripts", "run.sh"), 0o644); err != nil {
		t.Fatal(err)
	}
	if changed, _ := Read(dir); changed.Hash == s.Hash {
		t.Error("hash did not change after the execute bit changed")
	}
}

func TestReadLooseFields(t *testing.T) {
	skill := "---\nname: demo\ndescription: |\n  Line one.\n  Line two.\nallowed-tools:\n  - Read\n  - Bash\nmetadata:\n  tags: [a, b]\n---\n"
	s, err := Read(writeSkill(t, "demo", map[string]string{"SKILL.md": skill}))
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if s.Description != "Line one.\nLine two." {
		t.Errorf("description = %q", s.Description)
	}
}

func TestReadProblems(t *testing.T) {
	long := strings.Repeat("x", 1025)
	tests := []struct {
		name, folder, skill, want string
	}{
		{"no header", "demo", "# Demo\n", "must start with a YAML header"},
		{"no closing line", "demo", "---\nname: demo\n", "no closing --- line"},
		{"bad YAML", "demo", "---\nname: [\n---\n", "not valid"},
		{"no name", "demo", "---\ndescription: d\n---\n", "has no name"},
		{"upper case", "Demo", "---\nname: Demo\ndescription: d\n---\n", "may only use"},
		{"double hyphen", "a--b", "---\nname: a--b\ndescription: d\n---\n", "may only use"},
		{"end hyphen", "ab-", "---\nname: ab-\ndescription: d\n---\n", "may only use"},
		{"folder mismatch", "other", validSKILL, `must match the folder name "other"`},
		{"no description", "demo", "---\nname: demo\n---\n", "has no description"},
		{"long description", "demo", "---\nname: demo\ndescription: " + long + "\n---\n", "more than 1024"},
		{"long compatibility", "demo", "---\nname: demo\ndescription: d\ncompatibility: " + long + "\n---\n", "more than 500"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := Read(writeSkill(t, tt.folder, map[string]string{"SKILL.md": tt.skill}))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Errorf("Read error = %v, want it to contain %q", err, tt.want)
			}
		})
	}

	t.Run("no SKILL.md", func(t *testing.T) {
		_, err := Read(writeSkill(t, "demo", map[string]string{"README.md": "x"}))
		if err == nil || !strings.Contains(err.Error(), "no SKILL.md") {
			t.Errorf("Read error = %v", err)
		}
	})
}

func TestReadRejectsLinks(t *testing.T) {
	outside := filepath.Join(t.TempDir(), "secret.txt")
	if err := os.WriteFile(outside, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{outside, "SKILL.md"} {
		dir := writeSkill(t, "demo", map[string]string{"SKILL.md": validSKILL})
		if err := os.Symlink(target, filepath.Join(dir, "link.txt")); err != nil {
			t.Fatal(err)
		}
		_, err := Read(dir)
		if err == nil || !strings.Contains(err.Error(), "link.txt is a link") {
			t.Errorf("link to %s: Read error = %v, want a link error", target, err)
		}
	}
}

func TestReadAcceptsLinkedRoot(t *testing.T) {
	dir := writeSkill(t, "demo", map[string]string{"SKILL.md": validSKILL})
	link := filepath.Join(t.TempDir(), "demo")
	if err := os.Symlink(dir, link); err != nil {
		t.Fatal(err)
	}
	if _, err := Read(link); err != nil {
		t.Errorf("Read through a linked folder: %v", err)
	}
}

func TestTargets(t *testing.T) {
	home := t.TempDir()
	all := agents.Known(home, func(string) string { return "" })
	byName := map[string]agents.Agent{}
	for _, a := range all {
		byName[a.Name] = a
	}
	pick := func(names ...string) []agents.Agent {
		var list []agents.Agent
		for _, n := range names {
			list = append(list, byName[n])
		}
		return list
	}
	describe := func(targets []Target) string {
		var parts []string
		for _, tg := range targets {
			rel, _ := filepath.Rel(home, tg.Folder)
			parts = append(parts, rel+"="+agentList(tg.Agents)+"/"+strings.Join(tg.Others, ","))
		}
		return strings.Join(parts, " ")
	}

	tests := []struct {
		selected []string
		want     string
	}{
		{[]string{"Pi"}, ".pi/agent/skills=Pi/"},
		{[]string{"Codex", "Pi"}, ".agents/skills=Codex,Pi/OpenCode,Antigravity CLI,Cursor,GitHub Copilot CLI,Gemini CLI"},
		{[]string{"Codex", "Claude Code"}, ".agents/skills=Codex/Pi,OpenCode,Antigravity CLI,Cursor,GitHub Copilot CLI,Gemini CLI .claude/skills=Claude Code/OpenCode,Cursor"},
		{[]string{"Claude Code", "OpenCode"}, ".claude/skills=Claude Code,OpenCode/Cursor"},
	}
	for _, tt := range tests {
		if got := describe(Targets(pick(tt.selected...), all, none)); got != tt.want {
			t.Errorf("Targets(%v) = %q, want %q", tt.selected, got, tt.want)
		}
	}
}

func none(string) bool { return false }

// An existing copy in a folder that an agent reads wins over the usual
// destination, so the agent does not get a second skill with that name.
func TestTargetsUseExistingCopy(t *testing.T) {
	home := t.TempDir()
	all := agents.Known(home, func(string) string { return "" })
	shared := filepath.Join(home, ".agents", "skills")
	exists := func(folder string) bool { return folder == shared }
	pi := all[2]
	got := Targets([]agents.Agent{pi}, all, exists)
	if len(got) != 1 || got[0].Folder != shared {
		t.Errorf("Targets(Pi) = %+v, want the shared folder that has the copy", got)
	}
}

func agentList(list []agents.Agent) string {
	var names []string
	for _, a := range list {
		names = append(names, a.Name)
	}
	return strings.Join(names, ",")
}

func TestInstallAndCheck(t *testing.T) {
	s, err := Read(writeSkill(t, "demo", map[string]string{"SKILL.md": validSKILL, "scripts/x.sh": "x"}))
	if err != nil {
		t.Fatal(err)
	}
	folder := filepath.Join(t.TempDir(), "skills")
	if status, _ := Check(s, folder); status != New {
		t.Fatalf("Check before install = %v, want New", status)
	}
	if err := Install(s, folder); err != nil {
		t.Fatal(err)
	}
	if status, _ := Check(s, folder); status != Present {
		t.Errorf("Check after install = %v, want Present", status)
	}
	entries, _ := os.ReadDir(folder)
	if len(entries) != 1 {
		t.Errorf("folder has %d entries, want only the skill", len(entries))
	}

	// A local edit makes the copy different. Install must not replace it.
	edited := filepath.Join(folder, "demo", "SKILL.md")
	if err := os.WriteFile(edited, []byte("my edit"), 0o644); err != nil {
		t.Fatal(err)
	}
	if status, reason := Check(s, folder); status != Blocked || !strings.Contains(reason, "different copy") {
		t.Errorf("Check after edit = %v, %q, want Blocked", status, reason)
	}
	if err := Install(s, folder); err == nil {
		t.Error("Install over an existing copy succeeded, want an error")
	}
	if data, _ := os.ReadFile(edited); string(data) != "my edit" {
		t.Errorf("edited file = %q, want it unchanged", data)
	}
	entries, _ = os.ReadDir(folder)
	if len(entries) != 1 {
		t.Errorf("folder has %d entries after the failed install, want 1", len(entries))
	}
}

func TestCheckRefusesLink(t *testing.T) {
	dir := writeSkill(t, "demo", map[string]string{"SKILL.md": validSKILL})
	s, err := Read(dir)
	if err != nil {
		t.Fatal(err)
	}
	folder := t.TempDir()
	if err := os.Symlink(dir, filepath.Join(folder, "demo")); err != nil {
		t.Fatal(err)
	}
	if status, reason := Check(s, folder); status != Blocked || !strings.Contains(reason, "is a link") {
		t.Errorf("Check = %v, %q, want Blocked for a link", status, reason)
	}
}

func TestWriteNewRefusesExistingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a.txt")
	if err := writeNew(path, []byte("first"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := writeNew(path, []byte("second"), 0o644); err == nil {
		t.Error("second write succeeded, want an error")
	}
	if data, _ := os.ReadFile(path); string(data) != "first" {
		t.Errorf("file = %q, want the first content", data)
	}
}

func TestCompareAndRemove(t *testing.T) {
	s, err := Read(writeSkill(t, "demo", map[string]string{"SKILL.md": validSKILL, "scripts/x.sh": "x"}))
	if err != nil {
		t.Fatal(err)
	}
	folder := t.TempDir()
	dest := filepath.Join(folder, "demo")
	if state, err := Compare(dest, s.Hash); state != Missing || err != nil {
		t.Errorf("Compare before install = %v, %v, want Missing", state, err)
	}
	if err := Install(s, folder); err != nil {
		t.Fatal(err)
	}
	real, err := filepath.EvalSymlinks(dest)
	if err != nil {
		t.Fatal(err)
	}
	if state, err := Compare(dest, s.Hash); state != Same || err != nil {
		t.Errorf("Compare after install = %v, %v, want Same", state, err)
	}

	// An edit makes the copy different, so Remove keeps it.
	edited := filepath.Join(dest, "scripts", "x.sh")
	if err := os.WriteFile(edited, []byte("my edit"), 0o644); err != nil {
		t.Fatal(err)
	}
	if state, _ := Compare(dest, s.Hash); state != Changed {
		t.Errorf("Compare after edit = %v, want Changed", state)
	}
	if err := Remove(dest, s.Hash, real); err == nil {
		t.Error("Remove of an edited copy succeeded, want an error")
	}
	if data, _ := os.ReadFile(edited); string(data) != "my edit" {
		t.Errorf("edited file = %q, want it unchanged", data)
	}

	// An unchanged copy goes, and no staging folder stays behind.
	if err := os.WriteFile(edited, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := Remove(dest, s.Hash, real); err != nil {
		t.Fatalf("Remove of an unchanged copy: %v", err)
	}
	if entries, _ := os.ReadDir(folder); len(entries) != 0 {
		t.Errorf("folder has %d entries after Remove, want 0", len(entries))
	}
}

func TestRemoveRefusesLink(t *testing.T) {
	s, err := Read(writeSkill(t, "demo", map[string]string{"SKILL.md": validSKILL}))
	if err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(t.TempDir(), "demo")
	if err := os.Symlink(s.Source, dest); err != nil {
		t.Fatal(err)
	}
	if state, _ := Compare(dest, s.Hash); state != Link {
		t.Errorf("Compare of a link = %v, want Link", state)
	}
	if err := Remove(dest, s.Hash, s.Source); err == nil {
		t.Error("Remove of a link succeeded, want an error")
	}
	if !fileExists(filepath.Join(s.Source, "SKILL.md")) || !fileExists(dest) {
		t.Error("Remove changed the link or its target")
	}
}

func fileExists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

func TestRemoveMissingCopy(t *testing.T) {
	if err := Remove(filepath.Join(t.TempDir(), "demo"), "x", ""); err != nil {
		t.Errorf("Remove of a missing copy = %v, want nil", err)
	}
}

// A skills folder that became a link leads to a copy that the user did not
// approve. Remove keeps it, even if its content matches.
func TestRemoveRefusesOtherRealPath(t *testing.T) {
	s, err := Read(writeSkill(t, "demo", map[string]string{"SKILL.md": validSKILL}))
	if err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	approved, theirs := filepath.Join(root, "skills"), filepath.Join(root, "theirs")
	for _, folder := range []string{approved, theirs} {
		if err := Install(s, folder); err != nil {
			t.Fatal(err)
		}
	}
	real, err := filepath.EvalSymlinks(filepath.Join(approved, "demo"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(approved, approved+".old"); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(theirs, approved); err != nil {
		t.Fatal(err)
	}
	if err := Remove(filepath.Join(approved, "demo"), s.Hash, real); err == nil {
		t.Error("Remove through a new link succeeded, want an error")
	}
	if !fileExists(filepath.Join(theirs, "demo", "SKILL.md")) {
		t.Error("Remove deleted a copy that the user did not approve")
	}
}

// Scan skips hidden entries, files, and missing folders, reports links,
// and reads a folder once even if two paths lead to it.
func TestScan(t *testing.T) {
	root := t.TempDir()
	a, b := filepath.Join(root, "a"), filepath.Join(root, "b")
	if err := os.MkdirAll(filepath.Join(a, ".hidden"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.CopyFS(filepath.Join(a, "demo"), os.DirFS(writeSkill(t, "demo", map[string]string{"SKILL.md": validSKILL}))); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(a, "file.txt"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(a, "demo"), filepath.Join(a, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(a, b); err != nil {
		t.Fatal(err)
	}

	found := Scan([]string{a, b, filepath.Join(root, "missing")})
	if len(found) != 2 || found[0].Skill == nil || found[0].Path != filepath.Join(a, "demo") ||
		found[1].Path != filepath.Join(a, "link") || found[1].Err == nil {
		t.Fatalf("found = %+v, want demo and the link error once", found)
	}

	// A link seen first is reported, and it does not hide the real folder.
	if err := os.Mkdir(filepath.Join(root, "c"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(a, "demo"), filepath.Join(root, "c", "demo")); err != nil {
		t.Fatal(err)
	}
	found = Scan([]string{filepath.Join(root, "c"), a})
	if len(found) != 3 || found[0].Err == nil || !strings.Contains(found[0].Err.Error(), "link") ||
		found[1].Skill == nil || found[1].Path != filepath.Join(a, "demo") {
		t.Errorf("found = %+v, want the link error, then demo", found)
	}
}

func TestFind(t *testing.T) {
	skill := func(name string) string { return "---\nname: " + name + "\ndescription: Test.\n---\n" }
	root := writeSkill(t, "repo", map[string]string{
		"a/SKILL.md":   skill("a"),
		"a/b/SKILL.md": skill("b"),
		"a/b/big":      strings.Repeat("x", 100),
		"c/SKILL.md":   "no header",
	})
	found := Find(root)
	if len(found) != 3 || found[0].Path != "a" || found[0].Skill == nil || found[1].Path != "a/b" || found[1].Skill == nil ||
		found[2].Path != "c" || found[2].Err == nil {
		t.Errorf("found = %+v", found)
	}
	if err := os.Symlink(filepath.Join(root, "a", "SKILL.md"), filepath.Join(root, "SKILL.md")); err != nil {
		t.Fatal(err)
	}
	if Name(filepath.Join(root, "a")) != "a" || Name(filepath.Join(root, "c")) != "" || Name(root) != "" {
		t.Error("Name returned a wrong name")
	}
	os.Remove(filepath.Join(root, "SKILL.md"))

	old := maxFound
	t.Cleanup(func() { maxFound = old })
	maxFound = 250 // a holds about 180 bytes, b about 140.
	found = Find(root)
	if len(found) != 2 || found[0].Skill == nil || found[1].Err == nil || !strings.Contains(found[1].Err.Error(), "stopped reading") {
		t.Errorf("limit: found = %+v", found)
	}
}

func TestParseFrontmatter(t *testing.T) {
	tests := []struct {
		name     string
		input    string
		wantName string
		wantDesc string
	}{
		{"valid", "---\nname:  my-skill  \ndescription:  Helps with Go. \n---\n# Body\n", "my-skill", "Helps with Go."},
		{"crlf", "---\r\nname: demo\r\ndescription: Line one.\r\n---\r\n", "demo", "Line one."},
		{"no header", "# Just markdown\n", "", ""},
		{"unclosed", "---\nname: demo\n", "", ""},
		{"invalid yaml", "---\nname: [\n---\n", "", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotName, gotDesc := ParseFrontmatter([]byte(tt.input))
			if gotName != tt.wantName || gotDesc != tt.wantDesc {
				t.Errorf("ParseFrontmatter() = (%q, %q), want (%q, %q)", gotName, gotDesc, tt.wantName, tt.wantDesc)
			}
		})
	}
}

func TestReadSource(t *testing.T) {
	t.Run("allows mismatched folder name", func(t *testing.T) {
		dir := writeSkill(t, "react-best-practices", map[string]string{
			"SKILL.md":       "---\nname: vercel-react-best-practices\ndescription: Best practices for React.\n---\n# Guide\n",
			"scripts/run.sh": "echo ok\n",
		})
		if _, err := Read(dir); err == nil || !strings.Contains(err.Error(), "must match the folder name") {
			t.Fatalf("Read error = %v, want folder mismatch error", err)
		}
		s, err := ReadSource(dir)
		if err != nil {
			t.Fatalf("ReadSource: %v", err)
		}
		if s.Name != "vercel-react-best-practices" {
			t.Errorf("Name = %q, want vercel-react-best-practices", s.Name)
		}
		if s.Description != "Best practices for React." {
			t.Errorf("Description = %q", s.Description)
		}
		if s.Hash == "" {
			t.Error("Hash is empty")
		}
	})

	t.Run("rejects symlinks", func(t *testing.T) {
		dir := writeSkill(t, "repo-folder", map[string]string{
			"SKILL.md": "---\nname: different-name\ndescription: Desc.\n---\n",
		})
		if err := os.Symlink("SKILL.md", filepath.Join(dir, "alias.md")); err != nil {
			t.Fatal(err)
		}
		if _, err := ReadSource(dir); err == nil || !strings.Contains(err.Error(), "is a link") {
			t.Fatalf("ReadSource symlink error = %v, want link error", err)
		}
	})

	t.Run("rejects invalid frontmatter", func(t *testing.T) {
		tests := []struct {
			name, skill, want string
		}{
			{"bad name", "---\nname: Bad_Name\ndescription: d\n---\n", "may only use"},
			{"missing description", "---\nname: valid-name\n---\n", "has no description"},
			{"missing header", "# No frontmatter\n", "must start with a YAML header"},
			{"long compatibility", "---\nname: valid-name\ndescription: d\ncompatibility: " + strings.Repeat("c", 501) + "\n---\n", "more than 500"},
		}
		for _, tt := range tests {
			t.Run(tt.name, func(t *testing.T) {
				dir := writeSkill(t, "other-folder", map[string]string{"SKILL.md": tt.skill})
				if _, err := ReadSource(dir); err == nil || !strings.Contains(err.Error(), tt.want) {
					t.Errorf("ReadSource error = %v, want %q", err, tt.want)
				}
			})
		}
	})
}

func TestPersonalStatus(t *testing.T) {
	root := t.TempDir()
	shared := filepath.Join(root, "shared")
	claude := filepath.Join(root, "claude")
	other := filepath.Join(root, "other")
	for _, dir := range []string{shared, claude, other} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	skillDir := filepath.Join(shared, "demo")
	if err := os.CopyFS(skillDir, os.DirFS(writeSkill(t, "demo", map[string]string{"SKILL.md": validSKILL}))); err != nil {
		t.Fatal(err)
	}
	realSkill, err := filepath.EvalSymlinks(skillDir)
	if err != nil {
		t.Fatal(err)
	}
	group := []Found{{Path: skillDir, Real: realSkill}}

	codexAgent := agents.Agent{Name: "Codex", Command: "codex", Folders: []string{shared}}
	if p, st := PersonalStatus(codexAgent, group); st != Same || p != skillDir {
		t.Fatalf("direct read = (%q, %v), want (%q, Same)", p, st, skillDir)
	}

	claudeAgent := agents.Agent{Name: "Claude Code", Command: "claude", Folders: []string{claude}}
	if p, st := PersonalStatus(claudeAgent, group); st != Missing || p != "" {
		t.Fatalf("missing = (%q, %v), want (\"\", Missing)", p, st)
	}

	// Valid symlink to the same real folder counts as Same.
	linkPath := filepath.Join(claude, "demo")
	if err := os.Symlink(skillDir, linkPath); err != nil {
		t.Fatal(err)
	}
	if p, st := PersonalStatus(claudeAgent, group); st != Same || p != linkPath {
		t.Fatalf("valid symlink = (%q, %v), want (%q, Same)", p, st, linkPath)
	}

	// Symlink to another folder counts as Link.
	if err := os.Remove(linkPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(other, linkPath); err != nil {
		t.Fatal(err)
	}
	if p, st := PersonalStatus(claudeAgent, group); st != Link || p != linkPath {
		t.Fatalf("other symlink = (%q, %v), want (%q, Link)", p, st, linkPath)
	}

	// Conflicting regular file or folder counts as Changed.
	if err := os.Remove(linkPath); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(linkPath, 0o755); err != nil {
		t.Fatal(err)
	}
	if p, st := PersonalStatus(claudeAgent, group); st != Changed || p != linkPath {
		t.Fatalf("conflicting dir = (%q, %v), want (%q, Changed)", p, st, linkPath)
	}

	// Multi-folder agent: valid symlink in second folder wins over stray link in first.
	second := filepath.Join(root, "second")
	if err := os.MkdirAll(second, 0o755); err != nil {
		t.Fatal(err)
	}
	validSecond := filepath.Join(second, "demo")
	if err := os.Symlink(skillDir, validSecond); err != nil {
		t.Fatal(err)
	}
	multiAgent := agents.Agent{Name: "Multi", Command: "multi", Folders: []string{claude, second}}
	if p, st := PersonalStatus(multiAgent, group); st != Same || p != validSecond {
		t.Fatalf("multi-folder = (%q, %v), want (%q, Same)", p, st, validSecond)
	}

	// ValidSymlinkTo checks allowedTargets and hash.
	s, err := Read(skillDir)
	if err != nil {
		t.Fatal(err)
	}
	if !ValidSymlinkTo(validSecond, s.Hash, []string{realSkill}) {
		t.Error("ValidSymlinkTo returned false for matching allowed symlink")
	}
	if ValidSymlinkTo(validSecond, s.Hash, []string{other}) {
		t.Error("ValidSymlinkTo returned true for disallowed target")
	}
	if ValidSymlinkTo(skillDir, s.Hash, []string{realSkill}) {
		t.Error("ValidSymlinkTo returned true for real directory")
	}
	if ValidSymlinkTo(validSecond, strings.Repeat("0", len(s.Hash)), []string{realSkill}) {
		t.Error("ValidSymlinkTo returned true for mismatched hash")
	}
}

package agents

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"testing"
)

func noEnv(string) string { return "" }

func find(t *testing.T, all []Agent, name string) Agent {
	t.Helper()
	for _, a := range all {
		if a.Name == name {
			return a
		}
	}
	t.Fatalf("agent %q not found", name)
	return Agent{}
}

func TestDestinationPrefersPrivateFolder(t *testing.T) {
	home := "/home/u"
	all := Known(home, noEnv)
	want := map[string]string{
		"Codex":              "/home/u/.agents/skills",
		"Claude Code":        "/home/u/.claude/skills",
		"Pi":                 "/home/u/.pi/agent/skills",
		"OpenCode":           "/home/u/.config/opencode/skills",
		"Antigravity CLI":    "/home/u/.gemini/config/skills",
		"Cursor":             "/home/u/.cursor/skills",
		"GitHub Copilot CLI": "/home/u/.copilot/skills",
		// Antigravity CLI reads ~/.gemini/skills too, so the shared folder is used.
		"Gemini CLI": "/home/u/.agents/skills",
	}
	for name, folder := range want {
		if got := Destination(find(t, all, name), all); got != filepath.FromSlash(folder) {
			t.Errorf("Destination(%s) = %s, want %s", name, got, folder)
		}
	}
}

func TestReaders(t *testing.T) {
	all := Known("/home/u", noEnv)
	tests := []struct {
		folder, skip string
		want         []string
	}{
		{"/home/u/.agents/skills", "Codex", []string{"Pi", "OpenCode", "Antigravity CLI", "Cursor", "GitHub Copilot CLI", "Gemini CLI"}},
		{"/home/u/.claude/skills", "Claude Code", []string{"OpenCode", "Cursor"}},
		{"/home/u/.pi/agent/skills", "Pi", nil},
	}
	for _, tt := range tests {
		got := Readers(filepath.FromSlash(tt.folder), tt.skip, all)
		if !reflect.DeepEqual(got, tt.want) {
			t.Errorf("Readers(%s) = %v, want %v", tt.folder, got, tt.want)
		}
	}
}

func TestPiAgentDir(t *testing.T) {
	env := func(key string) string {
		if key == "PI_CODING_AGENT_DIR" {
			return "/opt/pi"
		}
		return ""
	}
	pi := find(t, Known("/home/u", env), "Pi")
	if pi.ConfigDir != filepath.FromSlash("/opt/pi") || pi.Folders[0] != filepath.FromSlash("/opt/pi/skills") {
		t.Errorf("Pi folders = %s and %v, want /opt/pi and /opt/pi/skills first", pi.ConfigDir, pi.Folders)
	}

	// A relative value becomes absolute, so a saved path means one folder.
	rel := func(key string) string {
		if key == "PI_CODING_AGENT_DIR" {
			return ".pi"
		}
		return ""
	}
	pi = find(t, Known("/home/u", rel), "Pi")
	if !filepath.IsAbs(pi.Folders[0]) {
		t.Errorf("Pi folder = %s, want an absolute path", pi.Folders[0])
	}
}

func TestDetect(t *testing.T) {
	home := t.TempDir()
	if err := os.Mkdir(filepath.Join(home, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	lookPath := func(cmd string) (string, error) {
		switch cmd {
		case "codex":
			return "/bin/codex", nil
		case "agy":
			return "", errors.New("permission denied")
		}
		return "", &exec.Error{Name: cmd, Err: exec.ErrNotFound}
	}

	want := map[string]State{
		"Codex":           Installed, // command on PATH
		"Claude Code":     Unknown,   // config folder without command
		"Pi":              Absent,
		"OpenCode":        Absent,
		"Antigravity CLI": Unknown, // command check failed
	}
	for _, d := range Detect(Known(home, noEnv), lookPath) {
		if d.State != want[d.Agent.Name] {
			t.Errorf("%s: state = %d, want %d (%s)", d.Agent.Name, d.State, want[d.Agent.Name], d.Detail)
		}
	}
}

func TestReadersFollowsSymlinks(t *testing.T) {
	home := t.TempDir()
	shared := filepath.Join(home, ".agents", "skills")
	if err := os.MkdirAll(shared, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(home, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	// The user links Claude's folder to the shared folder.
	claudeSkills := filepath.Join(home, ".claude", "skills")
	if err := os.Symlink(shared, claudeSkills); err != nil {
		t.Fatal(err)
	}
	all := Known(home, noEnv)

	got := Readers(claudeSkills, "Claude Code", all)
	want := []string{"Codex", "Pi", "OpenCode", "Antigravity CLI", "Cursor", "GitHub Copilot CLI", "Gemini CLI"}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Readers(%q) = %q, want %q", claudeSkills, got, want)
	}
}

func TestReadersFollowsLinksToMissingFolders(t *testing.T) {
	home := t.TempDir()
	if err := os.MkdirAll(filepath.Join(home, ".pi"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(home, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}
	// ~/.claude/skills links to ~/.agents/skills, which does not exist yet.
	claudeSkills := filepath.Join(home, ".claude", "skills")
	if err := os.Symlink(filepath.Join(home, ".agents", "skills"), claudeSkills); err != nil {
		t.Fatal(err)
	}
	// ~/.pi/agent links to ~/.claude, and Pi's skills folder resolves through it.
	if err := os.Symlink(filepath.Join(home, ".claude"), filepath.Join(home, ".pi", "agent")); err != nil {
		t.Fatal(err)
	}
	all := Known(home, noEnv)

	tests := []struct {
		folder, skip string
		want         []string
	}{
		{claudeSkills, "Claude Code", []string{"Codex", "Pi", "OpenCode", "Antigravity CLI", "Cursor", "GitHub Copilot CLI", "Gemini CLI"}},
		{filepath.Join(home, ".pi", "agent", "skills"), "Pi", []string{"Codex", "Claude Code", "OpenCode", "Antigravity CLI", "Cursor", "GitHub Copilot CLI", "Gemini CLI"}},
	}
	for _, tt := range tests {
		if got := Readers(tt.folder, tt.skip, all); !reflect.DeepEqual(got, tt.want) {
			t.Errorf("Readers(%q) = %q, want %q", tt.folder, got, tt.want)
		}
	}
}

func TestReadersFollowsRelativeLinksUnderLinkedParent(t *testing.T) {
	home := t.TempDir()
	dotfiles := filepath.Join(home, "dotfiles", "claude")
	if err := os.MkdirAll(dotfiles, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(home, ".pi"), 0o755); err != nil {
		t.Fatal(err)
	}
	// ~/.claude and ~/.pi/agent link to ~/dotfiles/claude. Its skills folder is a
	// relative link to ~/.agents/skills, which does not exist yet.
	for _, link := range []string{filepath.Join(home, ".claude"), filepath.Join(home, ".pi", "agent")} {
		if err := os.Symlink(dotfiles, link); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(filepath.Join("..", "..", ".agents", "skills"), filepath.Join(dotfiles, "skills")); err != nil {
		t.Fatal(err)
	}
	all := Known(home, noEnv)

	tests := []struct {
		folder, skip string
		want         []string
	}{
		{filepath.Join(home, ".claude", "skills"), "Claude Code", []string{"Codex", "Pi", "OpenCode", "Antigravity CLI", "Cursor", "GitHub Copilot CLI", "Gemini CLI"}},
		{filepath.Join(home, ".pi", "agent", "skills"), "Pi", []string{"Codex", "Claude Code", "OpenCode", "Antigravity CLI", "Cursor", "GitHub Copilot CLI", "Gemini CLI"}},
	}
	for _, tt := range tests {
		if got := Readers(tt.folder, tt.skip, all); !reflect.DeepEqual(got, tt.want) {
			t.Errorf("Readers(%q) = %q, want %q", tt.folder, got, tt.want)
		}
	}
}

func TestResolveStopsOnLoop(t *testing.T) {
	dir := t.TempDir()
	a, b := filepath.Join(dir, "a"), filepath.Join(dir, "b")
	if err := os.Symlink(b, a); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(a, b); err != nil {
		t.Fatal(err)
	}
	resolve(filepath.Join(a, "skills")) // must return
}

func TestCustomID(t *testing.T) {
	tests := []struct {
		name     string
		existing []string
		want     string
	}{
		{"Cursor", nil, "custom:cursor"},
		{"My Custom Agent!", nil, "custom:my-custom-agent"},
		{"  Foo   Bar  ", nil, "custom:foo-bar"},
		{"***", nil, "custom:agent"},
		{"Cursor", []string{"custom:cursor"}, "custom:cursor-2"},
		{"Cursor", []string{"CUSTOM:CURSOR", "custom:cursor-2"}, "custom:cursor-3"},
	}
	for _, tt := range tests {
		if got := CustomID(tt.name, tt.existing); got != tt.want {
			t.Errorf("CustomID(%q, %v) = %q, want %q", tt.name, tt.existing, got, tt.want)
		}
	}
}

func TestExpandFolder(t *testing.T) {
	home := filepath.FromSlash("/home/u")
	tests := []struct {
		raw     string
		home    string
		want    string
		wantErr bool
	}{
		{"~/.cursor/skills", home, filepath.FromSlash("/home/u/.cursor/skills"), false},
		{"  ~/a/../b/skills/  ", home, filepath.FromSlash("/home/u/b/skills"), false},
		{"/opt/skills/", home, filepath.FromSlash("/opt/skills"), false},
		{"/home/user2/skills", home, filepath.FromSlash("/home/user2/skills"), false},
		{"/home/u/..foo", home, filepath.FromSlash("/home/u/..foo"), false},
		{"/", home, "", true},
		{"/", "", "", true},
		{"~", home, "", true},
		{"~/..", home, "", true},
		{"/home", home, "", true},
		{"/home/u", home, "", true},
		{"", home, "", true},
		{"   ", home, "", true},
		{"relative/skills", home, "", true},
		{"~other/skills", home, "", true},
		{"~/.cursor/\x00skills", home, "", true},
		{"~/.cursor/\nskills", home, "", true},
		{"~/.cursor/\x7fskills", home, "", true},
		{"~/skills", "", "", true},
	}
	for _, tt := range tests {
		got, err := ExpandFolder(tt.home, tt.raw)
		if (err != nil) != tt.wantErr {
			t.Errorf("ExpandFolder(%q, %q) err = %v, wantErr %v", tt.home, tt.raw, err, tt.wantErr)
			continue
		}
		if !tt.wantErr && got != tt.want {
			t.Errorf("ExpandFolder(%q, %q) = %q, want %q", tt.home, tt.raw, got, tt.want)
		}
	}
}

func TestExpandFolderRejectsSymlinksToRootOrHome(t *testing.T) {
	home := t.TempDir()
	homeLink := filepath.Join(home, "homelink")
	if err := os.Symlink(home, homeLink); err != nil {
		t.Fatal(err)
	}
	rootLink := filepath.Join(home, "rootlink")
	if err := os.Symlink(string(filepath.Separator), rootLink); err != nil {
		t.Fatal(err)
	}
	parentLink := filepath.Join(home, "parentlink")
	if err := os.Symlink(filepath.Dir(home), parentLink); err != nil {
		t.Fatal(err)
	}

	for _, raw := range []string{"~/homelink", "~/rootlink", "~/parentlink"} {
		if got, err := ExpandFolder(home, raw); err == nil {
			t.Errorf("ExpandFolder(%q, %q) = %q, want error", home, raw, got)
		}
	}
}

func TestFromCustomAndAll(t *testing.T) {
	home := filepath.FromSlash("/home/u")
	specs := []CustomSpec{
		{ID: "", Name: "Cursor", Folder: "~/.cursor/skills"},
		{ID: "custom:cursor", Name: "Duplicate ID", Folder: "~/.dup/skills"},
		{ID: "codex", Name: "Built-in Clash", Folder: "~/.clash/skills"},
		{ID: "", Name: "", Folder: "~/.noname/skills"},
		{ID: "", Name: "Bad\tName", Folder: "~/.badname/skills"},
		{ID: "", Name: "Relative", Folder: "relative/skills"},
		{ID: "custom:windsurf", Name: "Windsurf", Folder: "/opt/windsurf/skills"},
		{ID: "", Name: "Cursor", Folder: "~/.cursor-2/skills"},
	}

	got := FromCustom(home, specs)
	if len(got) != 3 {
		t.Fatalf("FromCustom returned %d agents (%+v), want 3", len(got), got)
	}
	if got[0].Command != "custom:cursor" || !got[0].Custom || got[0].Folders[0] != filepath.FromSlash("/home/u/.cursor/skills") {
		t.Errorf("got[0] = %+v", got[0])
	}
	if got[1].Command != "custom:windsurf" || got[1].Name != "Windsurf" || got[1].Folders[0] != filepath.FromSlash("/opt/windsurf/skills") {
		t.Errorf("got[1] = %+v", got[1])
	}
	if got[2].Command != "custom:cursor-2" || got[2].Name != "Cursor" {
		t.Errorf("got[2] = %+v", got[2])
	}

	all := All(home, noEnv, specs)
	if len(all) != len(Known(home, noEnv))+2 { // custom:cursor replaces Cursor
		t.Errorf("All returned %d agents, want %d", len(all), len(Known(home, noEnv))+2)
	}
}

func TestDetectCustomAgents(t *testing.T) {
	home := t.TempDir()
	existingDir := filepath.Join(home, "exists")
	if err := os.Mkdir(existingDir, 0o755); err != nil {
		t.Fatal(err)
	}
	notADir := filepath.Join(home, "file")
	if err := os.WriteFile(notADir, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	missingDir := filepath.Join(home, "missing")
	brokenLink := filepath.Join(home, "broken-link")
	if err := os.Symlink(filepath.Join(home, "does-not-exist"), brokenLink); err != nil {
		t.Fatal(err)
	}

	specs := []CustomSpec{
		{ID: "custom:exists", Name: "Exists", Folder: existingDir},
		{ID: "custom:missing", Name: "Missing", Folder: missingDir},
		{ID: "custom:file", Name: "File", Folder: notADir},
		{ID: "custom:broken", Name: "Broken", Folder: brokenLink},
	}
	lookPathCalled := false
	lookPath := func(string) (string, error) {
		lookPathCalled = true
		return "", &exec.Error{Err: exec.ErrNotFound}
	}

	dets := Detect(FromCustom(home, specs), lookPath)
	if lookPathCalled {
		t.Fatal("Detect called lookPath for custom agents")
	}
	want := []struct {
		name   string
		state  State
		detail string
	}{
		{"Exists", Installed, "custom folder exists"},
		{"Missing", Absent, "folder will be created on install"},
		{"File", Unknown, "path exists but is not a folder"},
		{"Broken", Unknown, "broken symbolic link"},
	}
	for i, w := range want {
		if dets[i].Agent.Name != w.name || dets[i].State != w.state || dets[i].Detail != w.detail {
			t.Errorf("det[%d] = %+v, want %+v", i, dets[i], w)
		}
	}
}

func TestReadersAndDestinationWithCustomFolders(t *testing.T) {
	home := t.TempDir()
	shared := filepath.Join(home, ".agents", "skills")
	priv := filepath.Join(home, ".cursor", "skills")
	all := All(home, noEnv, []CustomSpec{
		{ID: "custom:cursor", Name: "Cursor", Folder: priv},
		{ID: "custom:shared", Name: "Shared", Folder: shared},
	})

	cursor := find(t, all, "Cursor")
	if got := Destination(cursor, all); got != priv {
		t.Errorf("Destination(Cursor) = %q, want %q", got, priv)
	}
	if readers := Readers(priv, cursor.Name, all); len(readers) != 0 {
		t.Errorf("Readers(Cursor private folder) = %v, want none", readers)
	}

	readers := Readers(shared, "Codex", all)
	// The custom Cursor agent replaces the built-in one.
	want := []string{"Pi", "OpenCode", "Antigravity CLI", "GitHub Copilot CLI", "Gemini CLI", "Shared"}
	if !reflect.DeepEqual(readers, want) {
		t.Errorf("Readers(shared, Codex) = %v, want %v", readers, want)
	}
}

func TestNewAgentsShareOneFolderWithCodex(t *testing.T) {
	all := Known("/home/u", noEnv)
	shared := filepath.FromSlash("/home/u/.agents/skills")
	for _, name := range []string{"Cursor", "GitHub Copilot CLI", "Gemini CLI"} {
		if !Reads(find(t, all, name), shared) {
			t.Errorf("%s does not read %s", name, shared)
		}
	}
}

func TestDetectTriesAliases(t *testing.T) {
	home := t.TempDir()
	cursor := find(t, Known(home, noEnv), "Cursor")
	lookPath := func(name string) (string, error) {
		if name == "cursor-agent" {
			return "/bin/cursor-agent", nil
		}
		return "", &exec.Error{Err: exec.ErrNotFound}
	}
	if d := Detect([]Agent{cursor}, lookPath)[0]; d.State != Installed {
		t.Errorf("Detect = %+v, want Installed", d)
	}
}

func TestCustomAgentReplacesNewBuiltIn(t *testing.T) {
	home := t.TempDir()
	for _, spec := range []CustomSpec{
		{ID: "custom:my-gemini", Name: "Mine", Folder: "~/.gemini/skills"},
		{ID: "custom:x", Name: "gemini cli", Folder: "~/x/skills"},
		{ID: "gemini", Name: "Old", Folder: "~/old/skills"},
	} {
		all := All(home, noEnv, []CustomSpec{spec})
		if len(all) != len(Known(home, noEnv)) || all[len(all)-1].Command != spec.ID {
			t.Errorf("All(%+v) = %+v, want the custom agent in place of Gemini CLI", spec, all)
		}
	}
}

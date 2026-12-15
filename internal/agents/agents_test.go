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
		"Codex":           "/home/u/.agents/skills",
		"Claude Code":     "/home/u/.claude/skills",
		"Pi":              "/home/u/.pi/agent/skills",
		"OpenCode":        "/home/u/.config/opencode/skills",
		"Antigravity CLI": "/home/u/.gemini/config/skills",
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
		{"/home/u/.agents/skills", "Codex", []string{"Pi", "OpenCode", "Antigravity CLI"}},
		{"/home/u/.claude/skills", "Claude Code", []string{"OpenCode"}},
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
	want := []string{"Codex", "Pi", "OpenCode", "Antigravity CLI"}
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
		{claudeSkills, "Claude Code", []string{"Codex", "Pi", "OpenCode", "Antigravity CLI"}},
		{filepath.Join(home, ".pi", "agent", "skills"), "Pi", []string{"Codex", "Claude Code", "OpenCode", "Antigravity CLI"}},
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
		{filepath.Join(home, ".claude", "skills"), "Claude Code", []string{"Codex", "Pi", "OpenCode", "Antigravity CLI"}},
		{filepath.Join(home, ".pi", "agent", "skills"), "Pi", []string{"Codex", "Claude Code", "OpenCode", "Antigravity CLI"}},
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

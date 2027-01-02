package cli

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func doctorHome(t *testing.T) string {
	t.Helper()
	home := setupAgents(t, "claude")
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CODEX_HOME", "")
	return home
}

func TestDoctorText(t *testing.T) {
	home := doctorHome(t)
	skills := filepath.Join(home, ".claude", "skills")
	writeSkillDir(t, skills, "good", "Good.", nil, nil)

	code, out := runCLI(t, "doctor")
	if code != 0 || !strings.Contains(out, "1 skill, ") || !strings.Contains(out, "of 8000 characters") || !strings.Contains(out, "No problems found.") {
		t.Fatalf("clean: %d %q", code, out)
	}

	writeSkillDir(t, skills, "empty", "", nil, nil)
	if err := os.WriteFile(filepath.Join(skills, "empty", "SKILL.md"), []byte("---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	code, out = runCLI(t, "doctor")
	if code != 1 || !strings.Contains(out, "[High] An agent cannot load this skill: empty") ||
		!strings.Contains(out, "Agents: Claude Code") || !strings.Contains(out, "Fix: ") || !strings.Contains(out, "~/.claude/skills/empty") {
		t.Fatalf("high: %d %q", code, out)
	}
}

func TestDoctorJSONAndUsage(t *testing.T) {
	home := doctorHome(t)
	writeSkillDir(t, filepath.Join(home, ".claude", "skills"), "lax", "Use when: always", nil, nil)
	writeSkillDir(t, filepath.Join(home, ".claude", "projects"), "p", "x", map[string]string{"s.jsonl": "{}\n"}, nil)

	code, out := runCLI(t, "doctor", "--json")
	var got struct {
		Agents []map[string]any `json:"agents"`
		Issues []map[string]any `json:"issues"`
		Usage  []map[string]any `json:"usage"`
	}
	if err := json.Unmarshal([]byte(out), &got); err != nil {
		t.Fatal(err, out)
	}
	if code != 0 || len(got.Agents) != 1 || got.Agents[0]["limit_known"] != true || len(got.Issues) != 1 ||
		got.Issues[0]["severity"] != "Medium" || got.Issues[0]["fix"] == "" || got.Usage != nil {
		t.Fatalf("%d %s", code, out)
	}

	code, out = runCLI(t, "doctor", "--usage")
	if code != 0 || !strings.Contains(out, "lax  no use in the last day") {
		t.Fatalf("usage: %d %q", code, out)
	}
}

func TestDoctorArgs(t *testing.T) {
	doctorHome(t)
	if code, out := runCLI(t, "doctor", "-h"); code != 0 || !strings.Contains(out, "session") {
		t.Errorf("help: %d %q", code, out)
	}
	if code, _ := runCLI(t, "doctor", "x"); code != 2 {
		t.Errorf("argument: %d", code)
	}
}

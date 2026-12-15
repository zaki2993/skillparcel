package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

// fakeAgents puts empty executables with the given names in a new PATH folder.
func fakeAgents(t *testing.T, names ...string) {
	t.Helper()
	bin := t.TempDir()
	for _, name := range names {
		if err := os.WriteFile(filepath.Join(bin, name), []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("PATH", bin)
}

// lines maps each agent name to its output line, with runs of spaces
// collapsed to one space.
func lines(out string) map[string]string {
	m := map[string]string{}
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		line = strings.Join(strings.Fields(line), " ")
		for _, name := range []string{"Codex", "Claude Code", "Pi", "OpenCode", "Antigravity CLI"} {
			if strings.HasPrefix(line[strings.Index(line, " ")+1:], name+" ") {
				m[name] = line
			}
		}
	}
	return m
}

func TestAgentsCodexAndPiShareFolder(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("PI_CODING_AGENT_DIR", "")
	fakeAgents(t, "codex", "pi")

	var stdout, stderr bytes.Buffer
	if code := Run([]string{"agents"}, &stdout, &stderr); code != 0 {
		t.Fatalf("exit code = %d, stderr = %q", code, stderr.String())
	}
	for _, line := range strings.Split(stdout.String(), "\n") {
		if strings.HasSuffix(line, " ") {
			t.Errorf("line %q ends with a space", line)
		}
	}
	got := lines(stdout.String())

	want := map[string]string{
		"Codex":           "✓ Codex ~/.agents/skills shared with Pi, OpenCode, Antigravity CLI",
		"Pi":              "✓ Pi ~/.pi/agent/skills",
		"Claude Code":     "✗ Claude Code not installed",
		"OpenCode":        "✗ OpenCode not installed",
		"Antigravity CLI": "✗ Antigravity CLI not installed",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("agents output = %q\nwant %q", got, want)
	}
}

func TestAgentsUnknownState(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	fakeAgents(t)
	if err := os.Mkdir(filepath.Join(home, ".claude"), 0o755); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	Run([]string{"agents"}, &stdout, &stderr)
	want := "? Claude Code ~/.claude/skills shared with OpenCode (no claude command on PATH, but ~/.claude exists)"
	if got := lines(stdout.String())["Claude Code"]; got != want {
		t.Errorf("Claude Code line = %q, want %q", got, want)
	}
}

func TestAgentsArguments(t *testing.T) {
	tests := []struct {
		args       []string
		wantCode   int
		wantStdout string
		wantStderr string
	}{
		{[]string{"agents", "--help"}, 0, agentsHelpText, ""},
		{[]string{"agents", "extra"}, 2, "", `agents takes no arguments, got "extra"`},
		{[]string{"agents", "--bogus"}, 2, "", "flag provided but not defined: -bogus"},
	}
	for _, tt := range tests {
		var stdout, stderr bytes.Buffer
		code := Run(tt.args, &stdout, &stderr)
		if code != tt.wantCode || stdout.String() != tt.wantStdout || !strings.Contains(stderr.String(), tt.wantStderr) {
			t.Errorf("Run(%q) = %d, stdout %q, stderr %q", tt.args, code, stdout.String(), stderr.String())
		}
	}
}

func TestShort(t *testing.T) {
	tests := []struct{ home, in, want string }{
		{"/home/ann", "/home/ann/.agents/skills", "~/.agents/skills"},
		{"/home/ann/", "/home/ann/.agents/skills", "~/.agents/skills"},
		{"/home/ann", "/mnt/home/ann/pi/skills", "/mnt/home/ann/pi/skills"},
		{"/home/ann", "no claude command on PATH, but /home/ann/.claude exists", "no claude command on PATH, but ~/.claude exists"},
	}
	for _, tt := range tests {
		if got := short(tt.home, tt.in); got != tt.want {
			t.Errorf("short(%q, %q) = %q, want %q", tt.home, tt.in, got, tt.want)
		}
	}
}

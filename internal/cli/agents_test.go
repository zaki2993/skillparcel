package cli

import (
	"bytes"
	"os"
	"path/filepath"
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

// sections maps each agent name to its block of output.
func sections(out string) map[string]string {
	m := map[string]string{}
	for _, block := range strings.Split(out, "\n\n") {
		name, _, _ := strings.Cut(block, ":")
		m[name] = block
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
	got := sections(stdout.String())

	checks := map[string][]string{
		"Codex": {
			"Codex: installed",
			"Install folder: ~/.agents/skills\n",
			"Shared with: Pi, OpenCode, Antigravity CLI\n",
		},
		"Pi": {
			"Pi: installed",
			"Install folder: ~/.pi/agent/skills\n",
			"Also reads: ~/.agents/skills\n",
			"Reload: Run /reload",
		},
		"Claude Code": {
			"Claude Code: not found (no claude command on PATH)",
			"Shared with: OpenCode\n",
		},
		"OpenCode":        {"OpenCode: not found"},
		"Antigravity CLI": {"Antigravity CLI: not found"},
	}
	for name, wants := range checks {
		for _, want := range wants {
			if !strings.Contains(got[name], want) {
				t.Errorf("%s section = %q, want it to contain %q", name, got[name], want)
			}
		}
	}
	if strings.Contains(got["Pi"], "Shared with") {
		t.Errorf("Pi section = %q, want a private folder", got["Pi"])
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
	want := "Claude Code: unknown (no claude command on PATH, but ~/.claude exists)"
	if !strings.Contains(stdout.String(), want) {
		t.Errorf("stdout = %q, want it to contain %q", stdout.String(), want)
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

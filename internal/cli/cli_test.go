package cli

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

func TestRun(t *testing.T) {
	tests := []struct {
		name       string
		args       []string
		wantCode   int
		wantStdout string
		wantStderr string
	}{
		{"no arguments", nil, 0, helpText, ""},
		{"long help", []string{"--help"}, 0, helpText, ""},
		{"single dash help", []string{"-help"}, 0, helpText, ""},
		{"short help", []string{"-h"}, 0, helpText, ""},
		{"version", []string{"--version"}, 0, "skillparcel dev\n", ""},
		{"help wins over version", []string{"--version", "--help"}, 0, helpText, ""},
		{"version wins over a command", []string{"--version", "agents"}, 0, "skillparcel dev\n", ""},
		{"help with extra word", []string{"--help", "add"}, 0, helpText, ""},
		{"short help before unknown flag", []string{"-h", "--bogus"}, 0, helpText, ""},
		{"unknown flag", []string{"--bogus"}, 2, "", "flag provided but not defined: -bogus"},
		{"unknown command", []string{"upgrade"}, 2, "", `unknown command "upgrade"`},
		{"agents with an argument", []string{"agents", "x"}, 2, "", `agents takes no arguments, got "x"`},
		{"import with an argument", []string{"import", "x"}, 2, "", `import takes no arguments, got "x"`},
		{"list with an argument", []string{"list", "x"}, 2, "", `list takes no arguments, got "x"`},
		{"sync with an argument", []string{"sync", "x"}, 2, "", `sync takes no arguments, got "x"`},
		{"unknown add flag", []string{"add", "--bogus"}, 2, "", "flag provided but not defined: -bogus"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			code := Run(tt.args, &stdout, &stderr)

			if code != tt.wantCode {
				t.Errorf("exit code = %d, want %d", code, tt.wantCode)
			}
			if stdout.String() != tt.wantStdout {
				t.Errorf("stdout = %q, want %q", stdout.String(), tt.wantStdout)
			}
			if tt.wantStderr == "" && stderr.Len() > 0 {
				t.Errorf("stderr = %q, want empty", stderr.String())
			}
			if !strings.Contains(stderr.String(), tt.wantStderr) {
				t.Errorf("stderr = %q, want it to contain %q", stderr.String(), tt.wantStderr)
			}
		})
	}
}

func TestRunCreatesNoUserFiles(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home+"/config")
	t.Setenv("XDG_CACHE_HOME", home+"/cache")

	for _, args := range [][]string{nil, {"--help"}, {"--version"}, {"add"}, {"agents"}} {
		var stdout, stderr bytes.Buffer
		Run(args, &stdout, &stderr)
	}

	entries, err := os.ReadDir(home)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) > 0 {
		t.Errorf("Run created %d entries in the home folder, want 0", len(entries))
	}
}
